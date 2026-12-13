package store

import (
	"path/filepath"
	"testing"
	"time"
)

func futureTime() time.Time { return time.Now().Add(time.Hour) }

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestUserCountAndCreate(t *testing.T) {
	s := openTest(t)
	n, err := s.UserCount()
	if err != nil || n != 0 {
		t.Fatalf("count=%d err=%v", n, err)
	}
	u, err := s.CreateUser("a@example.com", "hash", "admin", true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID == 0 || !u.AllProjects || u.Role != "admin" {
		t.Fatalf("bad user: %+v", u)
	}
	n, _ = s.UserCount()
	if n != 1 {
		t.Fatalf("count=%d, want 1", n)
	}
	if _, err := s.CreateUser("a@example.com", "hash", "member", false, nil); err == nil {
		t.Fatal("duplicate email accepted")
	}
	got, err := s.UserByEmail("a@example.com")
	if err != nil || got.ID != u.ID {
		t.Fatalf("lookup failed: %+v %v", got, err)
	}
}

func TestGrantsAndAccess(t *testing.T) {
	s := openTest(t)
	p1, _ := s.CreateProject("one", "one", "https://x/one", "")
	p2, _ := s.CreateProject("two", "two", "https://x/two", "")
	admin, _ := s.CreateUser("admin@example.com", "h", "admin", false, nil)
	member, _ := s.CreateUser("m@example.com", "h", "member", false, []int64{p1.ID})
	all, _ := s.CreateUser("all@example.com", "h", "member", true, nil)

	for _, tc := range []struct {
		u    *User
		pid  int64
		want bool
	}{
		{admin, p1.ID, true}, {admin, p2.ID, true},
		{member, p1.ID, true}, {member, p2.ID, false},
		{all, p1.ID, true}, {all, p2.ID, true},
	} {
		got, err := s.CanAccess(tc.u, tc.pid)
		if err != nil || got != tc.want {
			t.Fatalf("access u=%d p=%d: got %v want %v (err %v)", tc.u.ID, tc.pid, got, tc.want, err)
		}
	}
}

func TestSessions(t *testing.T) {
	s := openTest(t)
	u, _ := s.CreateUser("s@example.com", "h", "admin", true, nil)
	h := []byte("0123456789abcdef0123456789abcdef")
	if err := s.CreateSession(h, u.ID, "csrf", futureTime()); err != nil {
		t.Fatal(err)
	}
	sess, err := s.SessionByToken(h)
	if err != nil || sess.UserID != u.ID || sess.CSRFToken != "csrf" {
		t.Fatalf("bad session: %+v %v", sess, err)
	}
	if err := s.DeleteSession(h); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionByToken(h); err == nil {
		t.Fatal("deleted session still valid")
	}
}

func TestProjectsAndDeployments(t *testing.T) {
	s := openTest(t)
	p, err := s.CreateProject("acme", "acme", "https://x/acme", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Branch != "main" {
		t.Fatalf("branch=%q, want main", p.Branch)
	}
	if _, err := s.CreateProject("acme", "acme", "https://x", ""); err == nil {
		t.Fatal("duplicate slug accepted")
	}
	d1, _ := s.CreateDeployment(p.ID, "aaa", "main", StatusBuilding)
	_, _ = s.CreateDeployment(p.ID, "bbb", "main", StatusReady)
	if err := s.SetDeploymentStatus(d1.ID, StatusFailed, "boom", 1200); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Deployments(p.ID, 50)
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	if rows[1].Status != StatusFailed || rows[1].Error != "boom" || rows[1].DurationMs != 1200 {
		t.Fatalf("status update lost: %+v", rows[1])
	}
	if err := s.MarkProduction(p.ID, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ProjectByID(p.ID)
	if got.ProdSHA != "bbb" {
		t.Fatalf("prod_sha=%q, want bbb", got.ProdSHA)
	}
	rows, _ = s.Deployments(p.ID, 50)
	if !rows[0].Production || rows[0].Status != StatusReady {
		t.Fatalf("production marker wrong: %+v", rows[0])
	}
}

func TestProjectSettings(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	if p.MigrateCommand != "" || p.CPULimit != "" || p.MemoryLimit != "" || p.StoragePath != "" {
		t.Fatalf("fresh project has settings: %+v", p)
	}
	str := func(v string) *string { return &v }
	got, err := s.UpdateProjectSettings(p.ID, ProjectSettings{
		MigrateCommand: str("php artisan migrate --force"),
		CPULimit:       str("1.5"),
		MemoryLimit:    str("512m"),
		StoragePath:    str("/var/www/html/storage"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.MigrateCommand != "php artisan migrate --force" || got.CPULimit != "1.5" ||
		got.MemoryLimit != "512m" || got.StoragePath != "/var/www/html/storage" {
		t.Fatalf("settings lost: %+v", got)
	}
	// Nil leaves fields untouched; empty string clears them.
	got, err = s.UpdateProjectSettings(p.ID, ProjectSettings{CPULimit: str("")})
	if err != nil {
		t.Fatal(err)
	}
	if got.CPULimit != "" || got.MigrateCommand == "" || got.StoragePath == "" {
		t.Fatalf("partial update wrong: %+v", got)
	}
	got, err = s.UpdateProjectSettings(p.ID, ProjectSettings{})
	if err != nil || got.MigrateCommand == "" {
		t.Fatalf("empty update wrong: %+v err=%v", got, err)
	}
	if err := s.SetStoragePath(p.ID, "/data"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ProjectByID(p.ID)
	if got.StoragePath != "/data" {
		t.Fatalf("storage_path=%q", got.StoragePath)
	}
	// Projects() and BySlug carry the settings too.
	rows, _ := s.Projects()
	if len(rows) != 1 || rows[0].MemoryLimit != "512m" {
		t.Fatalf("list lost settings: %+v", rows)
	}
	bySlug, _ := s.ProjectBySlug("acme")
	if bySlug.StoragePath != "/data" {
		t.Fatalf("slug lookup lost settings: %+v", bySlug)
	}
}

func TestDeleteProject(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	u, _ := s.CreateUser("m@example.com", "h", "member", false, []int64{p.ID})
	d, _ := s.CreateDeployment(p.ID, "aaa", "main", StatusReady)
	_ = s.SetDeploymentRuntime(d.ID, "c1", 1234)
	if err := s.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProjectByID(p.ID); err == nil {
		t.Fatal("project still present")
	}
	if rows, _ := s.Deployments(p.ID, 50); len(rows) != 0 {
		t.Fatalf("%d deployments left", len(rows))
	}
	if grants, _ := s.Grants(u.ID); len(grants) != 0 {
		t.Fatalf("grants left: %v", grants)
	}
}

func TestProjectWebhookSecret(t *testing.T) {
	s := openTest(t)
	a, _ := s.CreateProject("a", "a", "https://x/a", "")
	b, _ := s.CreateProject("b", "b", "https://x/b", "")
	if a.WebhookSecret == "" || a.WebhookSecret == b.WebhookSecret {
		t.Fatal("secrets not unique")
	}
	got, _ := s.ProjectByID(a.ID)
	if got.WebhookSecret != a.WebhookSecret {
		t.Fatal("secret not persisted")
	}
}

func TestProjectCreatedAt(t *testing.T) {
	s := openTest(t)
	p, _ := s.CreateProject("acme", "acme", "https://x/acme", "")
	if p.CreatedAt.IsZero() {
		t.Fatal("create response has zero created_at")
	}
	got, _ := s.ProjectByID(p.ID)
	if got.CreatedAt.IsZero() {
		t.Fatal("ProjectByID has zero created_at")
	}
	all, _ := s.Projects()
	if len(all) != 1 || all[0].CreatedAt.IsZero() {
		t.Fatalf("Projects created_at: %+v", all)
	}
}

func TestAPITokens(t *testing.T) {
	s := openTest(t)
	u, _ := s.CreateUser("t@example.com", "h", "member", true, nil)
	h := []byte("abcdef0123456789abcdef0123456789")
	id, err := s.CreateAPIToken(h, u.ID, "cli")
	if err != nil || id == 0 {
		t.Fatal(err)
	}
	uid, err := s.APITokenUser(h)
	if err != nil || uid != u.ID {
		t.Fatalf("token lookup: uid=%d err=%v", uid, err)
	}
	if err := s.DeleteAPIToken(id, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.APITokenUser(h); err == nil {
		t.Fatal("deleted token still valid")
	}
}
