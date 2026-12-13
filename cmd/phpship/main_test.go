package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"phpship/internal/backup"
	"phpship/internal/secret"
	"phpship/internal/store"
	"phpship/internal/users"
)

// memS3 is a minimal in-memory S3 for state round-trip tests.
type memS3 struct {
	mu      sync.Mutex
	buckets map[string]bool
	objects map[string][]byte
}

func (f *memS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.buckets == nil {
		f.buckets = map[string]bool{"bkt": true}
		f.objects = map[string][]byte{}
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	bucket, key, _ := strings.Cut(rest, "/")
	switch {
	case r.Method == http.MethodPut && key == "":
		f.buckets[bucket] = true
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.objects[bucket+"/"+key] = body
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		prefix := r.URL.Query().Get("prefix")
		var sb strings.Builder
		sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><IsTruncated>false</IsTruncated>`)
		for k := range f.objects {
			name := strings.TrimPrefix(k, bucket+"/")
			if strings.HasPrefix(k, bucket+"/") && strings.HasPrefix(name, prefix) {
				sb.WriteString("<Contents><Key>" + name + "</Key></Contents>")
			}
		}
		sb.WriteString(`</ListBucketResult>`)
		_, _ = w.Write([]byte(sb.String()))
	case r.Method == http.MethodGet:
		body, ok := f.objects[bucket+"/"+key]
		if !ok {
			http.Error(w, "NoSuchKey", http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	case r.Method == http.MethodDelete:
		delete(f.objects, bucket+"/"+key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "nope", http.StatusNotImplemented)
	}
}

func TestStateBackupRestoreRoundtrip(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	dir := t.TempDir()
	st, err := openDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("acme", "acme", "https://x/acme", "")
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secret.FromHex(key)
	srv := httptest.NewServer(&memS3{})
	defer srv.Close()
	if err := backup.SaveConfig(st, box, backup.Config{
		Endpoint: srv.URL, Bucket: "bkt", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if err := runStateBackup([]string{"--data-dir", dir, "--master-key", key}, &out, &errOut); err != nil {
		t.Fatalf("backup: %v %s", err, errOut.String())
	}
	// Wipe the project, then restore it from the backup.
	st, _ = openDataDir(dir)
	rows, _ := st.StateBackups(10)
	if len(rows) != 1 || rows[0].Status != store.BackupSuccess {
		t.Fatalf("rows: %+v", rows)
	}
	bid := rows[0].ID
	if err := st.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	st.Close()

	out.Reset()
	errOut.Reset()
	args := []string{"--data-dir", dir, "--master-key", key,
		"--endpoint", srv.URL, "--bucket", "bkt", "--region", "us-east-1",
		"--access-key", "ak", "--secret-key", "sk", "--yes", strconv.FormatInt(bid, 10)}
	if err := runStateRestore(args, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("restore: %v %s", err, errOut.String())
	}
	st, _ = openDataDir(dir)
	defer st.Close()
	if _, err := st.ProjectByID(p.ID); err != nil {
		t.Fatalf("project not restored: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	found := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "phpship.db.pre-restore-") {
			found = true
		}
	}
	if !found {
		t.Fatal("safety copy missing")
	}
	// Refuses a non-state backup id.
	if _, err := st.CreateBackup(&p.ID, store.BackupMySQL); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = "999"
	if err := runStateRestore(args, strings.NewReader(""), &out, &errOut); err == nil {
		t.Fatal("ghost backup restored")
	}
}

// TestStateRestoreDisasterPath deletes the whole database, then restores
// by backup id with no local row: the object resolves from the bucket.
func TestStateRestoreDisasterPath(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	dir := t.TempDir()
	st, err := openDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("acme", "acme", "https://x/acme", "")
	if err != nil {
		t.Fatal(err)
	}
	box, _ := secret.FromHex(key)
	srv := httptest.NewServer(&memS3{})
	defer srv.Close()
	if err := backup.SaveConfig(st, box, backup.Config{
		Endpoint: srv.URL, Bucket: "bkt", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk",
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out, errOut bytes.Buffer
	if err := runStateBackup([]string{"--data-dir", dir, "--master-key", key}, &out, &errOut); err != nil {
		t.Fatalf("backup: %v %s", err, errOut.String())
	}
	st, _ = openDataDir(dir)
	rows, _ := st.StateBackups(10)
	st.Close()
	if len(rows) != 1 {
		t.Fatalf("rows: %+v", rows)
	}
	bid := rows[0].ID

	// Lose the database entirely: remove the file and start fresh.
	if err := os.Remove(filepath.Join(dir, "phpship.db")); err != nil {
		t.Fatal(err)
	}
	fresh, err := openDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Close()

	out.Reset()
	errOut.Reset()
	args := []string{"--data-dir", dir, "--master-key", key,
		"--endpoint", srv.URL, "--bucket", "bkt", "--region", "us-east-1",
		"--access-key", "ak", "--secret-key", "sk", "--yes", strconv.FormatInt(bid, 10)}
	if err := runStateRestore(args, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("restore: %v %s", err, errOut.String())
	}
	st, _ = openDataDir(dir)
	defer st.Close()
	if _, err := st.ProjectByID(p.ID); err != nil {
		t.Fatalf("project not restored: %v", err)
	}
	// Unknown ids still fail instead of restoring something else.
	args[len(args)-1] = "4242"
	if err := runStateRestore(args, strings.NewReader(""), &out, &errOut); err == nil {
		t.Fatal("ghost backup restored")
	}
}

func testPW(pw string) func(string) (string, error) {
	return func(string) (string, error) { return pw, nil }
}

func TestRunSetup(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	err := runSetup([]string{"--data-dir", dir, "--email", "Admin@Test.local", "--password", "password-123"},
		strings.NewReader(""), &out, &errOut, testPW("unused"))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if !strings.Contains(out.String(), "admin@test.local") {
		t.Fatalf("output: %q", out.String())
	}
	st, err := store.Open(filepath.Join(dir, "phpship.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.UserByEmail("admin@test.local")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != "admin" || !u.AllProjects || !users.Verify(u.PassHash, "password-123") {
		t.Fatalf("bad admin: %+v", u)
	}
	// Second setup refuses.
	if err := runSetup([]string{"--data-dir", dir}, strings.NewReader(""),
		&out, &errOut, testPW("x")); err == nil {
		t.Fatal("second setup succeeded")
	}
}

func TestRunSetupPrompts(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	err := runSetup([]string{"--data-dir", dir}, strings.NewReader("prompt@test.local\n"),
		&out, &errOut, testPW("prompted-123"))
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	st, _ := store.Open(filepath.Join(dir, "phpship.db"))
	defer st.Close()
	if _, err := st.UserByEmail("prompt@test.local"); err != nil {
		t.Fatalf("prompted user missing: %v", err)
	}
}

func TestRunSetupBadEmail(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := runSetup([]string{"--data-dir", t.TempDir(), "--email", "nope", "--password", "password-123"},
		strings.NewReader(""), &out, &errOut, testPW("x")); err == nil {
		t.Fatal("bad email accepted")
	}
}

func TestRunResetPassword(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "phpship.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, _ := users.Hash("old-password-1")
	u, _ := st.CreateUser("a@test.local", hash, "admin", true, nil)
	sessHash := bytes.Repeat([]byte{7}, 32)
	if err := st.CreateSession(sessHash, u.ID, "csrf", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if err := runResetPassword([]string{"--data-dir", dir, "--password", "new-password-2", "a@test.local"},
		&out, &errOut); err != nil {
		t.Fatalf("reset: %v", err)
	}
	got, _ := st.UserByEmail("a@test.local")
	if !users.Verify(got.PassHash, "new-password-2") {
		t.Fatal("password not changed")
	}
	if _, err := st.SessionByToken(sessHash); err == nil {
		t.Fatal("old session survived the reset")
	}
	// Unknown user errors.
	if err := runResetPassword([]string{"--data-dir", dir, "ghost@test.local"}, &out, &errOut); err == nil {
		t.Fatal("unknown user reset succeeded")
	}
}

func TestRunResetPasswordRandom(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "phpship.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, _ := users.Hash("old-password-1")
	_, _ = st.CreateUser("a@test.local", hash, "member", false, nil)

	var out bytes.Buffer
	if err := runResetPassword([]string{"--data-dir", dir, "a@test.local"}, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("reset: %v", err)
	}
	line := strings.TrimSpace(out.String())
	pw, ok := strings.CutPrefix(line, "Password reset for a@test.local. New password (shown once): ")
	if !ok || len(pw) != 20 {
		t.Fatalf("bad random output: %q", line)
	}
	got, _ := st.UserByEmail("a@test.local")
	if !users.Verify(got.PassHash, pw) {
		t.Fatal("printed password does not verify")
	}
}
