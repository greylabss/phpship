package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"phpship/internal/backup"
	"phpship/internal/secret"
	"phpship/internal/store"
)

// tinyS3 is a minimal in-memory S3 for API backup tests.
type tinyS3 struct {
	mu      sync.Mutex
	buckets map[string]bool
	objects map[string][]byte
}

func (f *tinyS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.buckets == nil {
		f.buckets = map[string]bool{}
		f.objects = map[string][]byte{}
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	bucket, key, _ := strings.Cut(rest, "/")
	switch {
	case r.Method == http.MethodPut && key == "":
		if f.buckets[bucket] {
			http.Error(w, "exists", http.StatusConflict)
			return
		}
		f.buckets[bucket] = true
	case r.Method == http.MethodPut:
		if !f.buckets[bucket] {
			http.Error(w, "NoSuchBucket", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.objects[bucket+"/"+key] = body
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

func backupTestServer(t *testing.T) (*Server, *http.ServeMux, *stubDocker, *tinyS3) {
	t.Helper()
	s, mux, stub := envTestServer(t)
	fake := &fakeProvisioner{store: s.store}
	box, _ := secret.FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	fake.box = box
	s.SetProvisioner(fake)
	fs3 := &tinyS3{}
	s.SetBackupRunner(&backup.Runner{Store: s.store, Box: box, Docker: stub,
		Engines: map[string]backup.Engine{"mysql": fake}, WorkDir: t.TempDir()})
	return s, mux, stub, fs3
}

func setBackupConfig(t *testing.T, mux *http.ServeMux, cookie, csrf, endpoint string) {
	t.Helper()
	body := fmt.Sprintf(`{"endpoint":%q,"bucket":"bkt","access_key":"ak","secret_key":"sk"}`,
		endpoint)
	rec := do(t, mux, "PUT", "/api/backups/config", body,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("config: %d %s", rec.Code, rec.Body.String())
	}
}

func waitBackup(t *testing.T, mux *http.ServeMux, cookie string, pid int64) map[string]any {
	t.Helper()
	path := fmt.Sprintf("/api/projects/%d/backups", pid)
	deadline := time.Now().Add(15 * time.Second)
	for {
		rec := do(t, mux, "GET", path, "", "Cookie", cookie)
		var rows []map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &rows)
		for _, r := range rows {
			if r["status"] == store.BackupSuccess {
				return r
			}
			if r["status"] == store.BackupFailed {
				t.Fatalf("backup failed: %v", r["error"])
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no successful backup, last list: %s", rec.Body.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestBackupConfig(t *testing.T) {
	_, mux, _, fs3 := backupTestServer(t)
	cookie, csrf := adminSession(t, mux)

	rec := do(t, mux, "GET", "/api/backups/config", "", "Cookie", cookie)
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	if v["configured"] != false {
		t.Fatalf("fresh: %v", v)
	}
	if _, ok := v["secret_key"]; ok {
		t.Fatal("secret key exposed")
	}
	// Missing fields 400.
	rec = do(t, mux, "PUT", "/api/backups/config", `{"endpoint":"x"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("partial: %d, want 400", rec.Code)
	}
	// Unreachable store 502s (config saves, test fails).
	rec = do(t, mux, "PUT", "/api/backups/config",
		`{"endpoint":"http://127.0.0.1:1","bucket":"b","access_key":"a","secret_key":"s"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unreachable: %d, want 502", rec.Code)
	}
	// Real round-trip against the fake S3.
	srv := httptest.NewServer(fs3)
	defer srv.Close()
	setBackupConfig(t, mux, cookie, csrf, srv.URL)
	rec = do(t, mux, "GET", "/api/backups/config", "", "Cookie", cookie)
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	if v["configured"] != true || v["bucket"] != "bkt" || v["access_key"] != "ak" {
		t.Fatalf("config: %v", v)
	}
	if _, ok := v["secret_key"]; ok {
		t.Fatal("secret key exposed after save")
	}
	// Empty secret keeps the stored one.
	rec = do(t, mux, "PUT", "/api/backups/config",
		`{"endpoint":"`+srv.URL+`","bucket":"bkt","region":"us-east-1","access_key":"ak","secret_key":""}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("keep secret: %d %s", rec.Code, rec.Body.String())
	}
	// Members are locked out of storage config.
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)
	rec = do(t, mux, "GET", "/api/backups/config", "", "Cookie", mCookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member get: %d, want 403", rec.Code)
	}
	rec = do(t, mux, "PUT", "/api/backups/config", `{"endpoint":"x"}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member put: %d, want 403", rec.Code)
	}
}

func TestBackupRunListRestore(t *testing.T) {
	_, mux, _, fs3 := backupTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))

	// Unconfigured store 503s the trigger.
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/backups/run", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured run: %d, want 503", rec.Code)
	}
	srv := httptest.NewServer(fs3)
	defer srv.Close()
	setBackupConfig(t, mux, cookie, csrf, srv.URL)

	// Provision a database so the run has a slot.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/services", pid),
		`{"engine":"mysql"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("provision: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/backups/run", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
	}
	row := waitBackup(t, mux, cookie, pid)
	if row["kind"] != "mysql" || row["checksum"] == "" || row["object_key"] == "" {
		t.Fatalf("row: %v", row)
	}
	// List with kind filter.
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/backups?kind=mysql", pid), "", "Cookie", cookie)
	var rows []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &rows)
	if len(rows) != 1 {
		t.Fatalf("filtered list: %d", len(rows))
	}
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/backups?kind=volume", pid), "", "Cookie", cookie)
	_ = json.Unmarshal(rec.Body.Bytes(), &rows)
	if len(rows) != 0 {
		t.Fatalf("volume list: %d", len(rows))
	}
	// Restore into a scratch database.
	bid := int64(row["id"].(float64))
	rec = do(t, mux, "POST", fmt.Sprintf("/api/backups/%d/restore", bid),
		`{"database":"scratch9"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body.String())
	}
	var done map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &done)
	if done["target"] != "scratch9" || done["kind"] != "mysql" {
		t.Fatalf("done: %v", done)
	}
	// Ghost backup 404s; outsider member 403s.
	rec = do(t, mux, "POST", "/api/backups/999/restore", ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ghost: %d, want 404", rec.Code)
	}
	rec = do(t, mux, "POST", "/api/users",
		`{"email":"o2@example.com","password":"password-123","role":"member","projects":[]}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	rec = do(t, mux, "POST", "/api/login", `{"email":"o2@example.com","password":"password-123"}`)
	var ov map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	oCookie := rec.Result().Cookies()[0].Name + "=" + rec.Result().Cookies()[0].Value
	rec = do(t, mux, "POST", fmt.Sprintf("/api/backups/%d/restore", bid), ``,
		"Cookie", oCookie, "X-CSRF-Token", ov["csrf"].(string))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider restore: %d, want 403", rec.Code)
	}
}

// TestBackupRunSurvivesRequestCancel reproduces what a real server does:
// the trigger request's context dies the moment the handler returns, but
// the backup must still complete.
func TestBackupRunSurvivesRequestCancel(t *testing.T) {
	_, mux, _, fs3 := backupTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	srv := httptest.NewServer(fs3)
	defer srv.Close()
	setBackupConfig(t, mux, cookie, csrf, srv.URL)
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/services", pid),
		`{"engine":"mysql"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("provision: %d", rec.Code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the server cancels this once the 202 goes out
	req := httptest.NewRequest("POST", fmt.Sprintf("/api/projects/%d/backups/run", pid),
		strings.NewReader(""))
	req = req.WithContext(ctx)
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("run: %d", rec.Code)
	}
	row := waitBackup(t, mux, cookie, pid)
	if row["status"] != store.BackupSuccess {
		t.Fatalf("row: %v", row)
	}
}

func TestProjectBackupSettingsValidation(t *testing.T) {
	_, mux := testServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	path := fmt.Sprintf("/api/projects/%d", pid)
	put := func(body string) (int, map[string]any) {
		rec := do(t, mux, "PUT", path, body, "Cookie", cookie, "X-CSRF-Token", csrf)
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}
	code, v := put(`{"backup_enabled":false,"backup_schedule":"@hourly","backup_keep_daily":3,"backup_keep_weekly":2}`)
	if code != http.StatusOK {
		t.Fatalf("put: %d %v", code, v)
	}
	if v["backup_enabled"] != false || v["backup_schedule"] != "@hourly" ||
		v["backup_keep_daily"] != float64(3) || v["backup_keep_weekly"] != float64(2) {
		t.Fatalf("echo: %v", v)
	}
	for _, bad := range []string{
		`{"backup_schedule":"not a schedule"}`,
		`{"backup_schedule":"* * *"}`,
		`{"backup_keep_daily":-1}`,
		`{"backup_keep_daily":367}`,
		`{"backup_keep_weekly":-1}`,
		`{"backup_keep_weekly":521}`,
	} {
		if code, _ := put(bad); code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want 400", bad, code)
		}
	}
}
