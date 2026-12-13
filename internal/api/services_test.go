package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"phpship/internal/mysql"
	"phpship/internal/secret"
	"phpship/internal/store"
)

type fakeProvisioner struct {
	mu          sync.Mutex
	store       *store.Store
	box         *secret.Box
	name        string // engine name; "" = mysql
	provisioned int
	dropped     int
	rotated     int
}

func (f *fakeProvisioner) eng() string {
	if f.name != "" {
		return f.name
	}
	return mysql.Engine
}

func (f *fakeProvisioner) Provision(_ context.Context, projectID int64, slug string) (*store.Service, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.store.Service(projectID, f.eng()); err == nil {
		return nil, mysql.ErrExists
	}
	ct, _ := f.box.Encrypt(fmt.Sprintf("pw-%d", projectID))
	f.provisioned++
	return f.store.CreateService(projectID, f.eng(),
		mysql.DBName(projectID, slug), mysql.DBUser(projectID, slug), ct, mysql.Host)
}

func (f *fakeProvisioner) Drop(_ context.Context, svc *store.Service) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropped++
	return f.store.DeleteService(svc.ProjectID, svc.Engine)
}

func (f *fakeProvisioner) Rotate(_ context.Context, svc *store.Service) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	ct, _ := f.box.Encrypt("pw-rotated")
	f.rotated++
	return f.store.SetServicePassword(svc.ProjectID, svc.Engine, ct)
}

func (f *fakeProvisioner) Backup(_ context.Context, svc *store.Service, w io.Writer) error {
	_, err := io.WriteString(w, "-- fake dump of "+svc.DBName+"\n")
	return err
}

func (f *fakeProvisioner) Restore(_ context.Context, _ *store.Service, _ string, r io.Reader) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

func servicesTestServer(t *testing.T) (*Server, *http.ServeMux, *stubDocker, *fakeProvisioner) {
	t.Helper()
	s, mux, stub := envTestServer(t)
	box, err := secret.FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeProvisioner{store: s.store, box: box}
	s.SetProvisioner(fake)
	return s, mux, stub, fake
}

func TestServicesFlow(t *testing.T) {
	_, mux, _, _ := servicesTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)
	base := fmt.Sprintf("/api/projects/%d/services", pid)

	// Members with access can manage data services.
	rec := do(t, mux, "POST", base, `{"engine":"mysql"}`, "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("provision: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "pw-") {
		t.Fatalf("password leaked: %s", rec.Body.String())
	}
	rec = do(t, mux, "POST", base, `{"engine":"mysql"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second provision: %d, want 409", rec.Code)
	}
	rec = do(t, mux, "POST", base, `{"engine":"redis"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown engine: %d, want 400", rec.Code)
	}
	rec = do(t, mux, "GET", base, "", "Cookie", mCookie)
	var all []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &all)
	if len(all) != 1 || all[0]["db_name"] != "p1_acme" || all[0]["engine"] != "mysql" {
		t.Fatalf("list: %s", rec.Body.String())
	}
	rec = do(t, mux, "POST", base+"/mysql/rotate", ``, "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate: %d", rec.Code)
	}
	rec = do(t, mux, "DELETE", base+"/mysql", "", "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("drop: %d", rec.Code)
	}
	rec = do(t, mux, "DELETE", base+"/mysql", "", "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second drop: %d, want 404", rec.Code)
	}
}

func TestServicesNoProvisioner(t *testing.T) {
	_, mux, _ := envTestServer(t) // box but no provisioner
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, "https://example.com/r.git")
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/services", pid), `{"engine":"mysql"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("provision: %d, want 503", rec.Code)
	}
}

func TestServiceEnvInjection(t *testing.T) {
	_, mux, stub, _ := servicesTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))

	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/services", pid), `{"engine":"mysql"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("provision: %d", rec.Code)
	}
	// Project vars override service vars.
	rec = do(t, mux, "PUT", fmt.Sprintf("/api/projects/%d/env", pid), `{"name":"DB_HOST","value":"override"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("env set: %d", rec.Code)
	}
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	got := waitStatus(t, mux, cookie, pid, int64(accepted["id"].(float64)), store.StatusReady)
	stub.mu.Lock()
	content := stub.envFiles[got["container"].(string)]
	stub.mu.Unlock()
	for _, want := range []string{
		"DB_HOST=override\n",
		"DB_DATABASE=p1_acme\n",
		"DB_USERNAME=u1_acme\n",
		"DB_PASSWORD=pw-1\n",
		"DATABASE_URL=mysql://u1_acme:pw-1@phpship-mysql:3306/p1_acme\n",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("missing %q in:\n%s", want, content)
		}
	}
}

func TestProvisionSecondEngine(t *testing.T) {
	s, mux, _, _ := servicesTestServer(t)
	box, err := secret.FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	s.AddProvisioner("postgres", &fakeProvisioner{store: s.store, box: box, name: "postgres"})
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, "https://example.com/r.git")
	base := fmt.Sprintf("/api/projects/%d/services", pid)
	for _, eng := range []string{"mysql", "postgres"} {
		rec := do(t, mux, "POST", base, `{"engine":"`+eng+`"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusCreated {
			t.Fatalf("provision %s: %d %s", eng, rec.Code, rec.Body.String())
		}
	}
	rec := do(t, mux, "GET", base, "", "Cookie", cookie)
	var all []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &all)
	if len(all) != 2 {
		t.Fatalf("list: %s", rec.Body.String())
	}
	// Unknown engines name the available ones.
	rec = do(t, mux, "POST", base, `{"engine":"oracle"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "mysql") ||
		!strings.Contains(rec.Body.String(), "postgres") {
		t.Fatalf("unknown engine: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDropRotateUnconfiguredEngine(t *testing.T) {
	s, mux, _, _ := servicesTestServer(t) // mysql only
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, "https://example.com/r.git")
	if _, err := s.store.CreateService(pid, "postgres", "p1_x", "u1_x", "ct", "h"); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/projects/%d/services", pid)
	rec := do(t, mux, "DELETE", base+"/postgres", "", "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("drop: %d, want 503", rec.Code)
	}
	rec = do(t, mux, "POST", base+"/postgres/rotate", ``, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("rotate: %d, want 503", rec.Code)
	}
}

func TestServiceEnvEngines(t *testing.T) {
	mk := func(eng, name, user string) *store.Service {
		return &store.Service{Engine: eng, DBName: name, DBUser: user, Host: eng + "-host"}
	}
	if got := serviceEnv(mk("mysql", "p1_a", "u1_a"), "pw"); got["DATABASE_URL"] != "mysql://u1_a:pw@mysql-host:3306/p1_a" ||
		got["DB_HOST"] != "mysql-host" || len(got) != 6 {
		t.Fatalf("mysql: %v", got)
	}
	if got := serviceEnv(mk("postgres", "p1_a", "u1_a"), "pw"); got["DATABASE_URL"] != "postgres://u1_a:pw@postgres-host:5432/p1_a" ||
		got["DB_PORT"] != "5432" {
		t.Fatalf("postgres: %v", got)
	}
	if got := serviceEnv(mk("redis", "p1_a", "u1_a"), "pw"); got["REDIS_URL"] != "redis://u1_a:pw@redis-host:6379/0" ||
		got["REDIS_PREFIX"] != "p1_a" || got["REDIS_PASSWORD"] != "pw" {
		t.Fatalf("redis: %v", got)
	}
	if got := serviceEnv(mk("rabbitmq", "p1_a", "u1_a"), "pw"); got["RABBITMQ_URL"] != "amqp://u1_a:pw@rabbitmq-host:5672/p1_a" ||
		got["RABBITMQ_VHOST"] != "p1_a" || got["RABBITMQ_USER"] != "u1_a" {
		t.Fatalf("rabbitmq: %v", got)
	}
	if got := serviceEnv(mk("oracle", "x", "y"), "pw"); len(got) != 0 {
		t.Fatalf("unknown: %v", got)
	}
}

func TestDeleteProjectDropsServices(t *testing.T) {
	_, mux, _, fake := servicesTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/services", pid), `{"engine":"mysql"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("provision: %d", rec.Code)
	}
	rec = do(t, mux, "DELETE", fmt.Sprintf("/api/projects/%d", pid), "",
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.dropped != 1 {
		t.Fatalf("dropped=%d, want 1", fake.dropped)
	}
}
