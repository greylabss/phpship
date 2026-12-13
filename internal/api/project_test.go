package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"phpship/internal/store"
)

func TestUpdateProjectSettings(t *testing.T) {
	_, mux := testServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	path := fmt.Sprintf("/api/projects/%d", pid)
	doPut := func(body, ck, cf string) (int, map[string]any) {
		rec := do(t, mux, "PUT", path, body, "Cookie", ck, "X-CSRF-Token", cf)
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		return rec.Code, v
	}

	// Full update echoes the stored settings.
	code, v := doPut(`{"migrate_command":"php artisan migrate --force","cpu_limit":"1.5","memory_limit":"512m","storage_path":"/data"}`, cookie, csrf)
	if code != http.StatusOK {
		t.Fatalf("put: %d %v", code, v)
	}
	for k, want := range map[string]string{
		"migrate_command": "php artisan migrate --force", "cpu_limit": "1.5",
		"memory_limit": "512m", "storage_path": "/data",
	} {
		if v[k] != want {
			t.Fatalf("%s=%v, want %q (full: %v)", k, v[k], want, v)
		}
	}
	// Partial update leaves the rest; "" clears one field.
	code, v = doPut(`{"cpu_limit":""}`, cookie, csrf)
	if code != http.StatusOK || v["cpu_limit"] != "" || v["migrate_command"] == "" {
		t.Fatalf("partial: %d %v", code, v)
	}
	// Accepted value shapes.
	for _, body := range []string{
		`{"cpu_limit":"2"}`, `{"cpu_limit":"0.25"}`,
		`{"memory_limit":"1073741824"}`, `{"memory_limit":"1G"}`,
		`{"memory_limit":"100k"}`, `{"memory_limit":"512m"}`,
		`{"storage_path":"/var/www/html/storage"}`,
		`{"migrate_command":""}`,
	} {
		if code, _ := doPut(body, cookie, csrf); code != http.StatusOK {
			t.Fatalf("%s: %d, want 200", body, code)
		}
	}
	// Rejected value shapes.
	for _, body := range []string{
		`{"cpu_limit":"abc"}`, `{"cpu_limit":"0"}`, `{"cpu_limit":"-1"}`,
		`{"cpu_limit":"Inf"}`, `{"cpu_limit":"1e3"}`, `{"cpu_limit":"1,5"}`,
		`{"memory_limit":"512x"}`, `{"memory_limit":"0"}`, `{"memory_limit":"1.5g"}`,
		`{"memory_limit":"mb"}`, `{"memory_limit":"-5m"}`,
		`{"storage_path":"relative/path"}`, `{"storage_path":"/"}`,
		`{"storage_path":"/a:b"}`,
		`{"migrate_command":"` + strings.Repeat("x", 2049) + `"}`,
	} {
		if code, _ := doPut(body, cookie, csrf); code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want 400", body[:min(40, len(body))], code)
		}
	}
	// A failed update keeps the previous values.
	rec := do(t, mux, "GET", path, "", "Cookie", cookie)
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["cpu_limit"] != "0.25" || got["storage_path"] != "/var/www/html/storage" {
		t.Fatalf("failed update clobbered state: %v", got)
	}
	// Member with access may edit; outsiders may not.
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)
	if code, _ := doPut(`{"cpu_limit":"1"}`, mCookie, mCSRF); code != http.StatusOK {
		t.Fatalf("member put: %d, want 200", code)
	}
	rec = do(t, mux, "POST", "/api/users",
		`{"email":"outsider@example.com","password":"password-123","role":"member","projects":[]}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create outsider: %d", rec.Code)
	}
	rec = do(t, mux, "POST", "/api/login", `{"email":"outsider@example.com","password":"password-123"}`)
	var ov map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ov)
	oCookie := rec.Result().Cookies()[0].Name + "=" + rec.Result().Cookies()[0].Value
	rec = do(t, mux, "PUT", path, `{"cpu_limit":"1"}`, "Cookie", oCookie, "X-CSRF-Token", ov["csrf"].(string))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("outsider put: %d, want 403", rec.Code)
	}
	// Ghost project, anonymous caller.
	rec = do(t, mux, "PUT", "/api/projects/999", `{"cpu_limit":"1"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ghost: %d, want 404", rec.Code)
	}
	if rec := do(t, mux, "PUT", path, `{"cpu_limit":"1"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon: %d, want 401", rec.Code)
	}
}

func TestDeleteProjectRemovesVolume(t *testing.T) {
	s, mux, stub := deployTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	rec := do(t, mux, "PUT", fmt.Sprintf("/api/projects/%d", pid),
		`{"storage_path":"/var/www/html/storage"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d", rec.Code)
	}
	rec = do(t, mux, "DELETE", fmt.Sprintf("/api/projects/%d", pid), "",
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.removedVol) != 1 || stub.removedVol[0] != "phpship-acme-storage" {
		t.Fatalf("volumes removed: %v", stub.removedVol)
	}
	if _, err := s.store.ProjectByID(pid); err == nil {
		t.Fatal("project row left behind")
	}
}

func TestWorkerSetMountsVolumeAndLimits(t *testing.T) {
	_, mux, stub := cronTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	rec := do(t, mux, "PUT", fmt.Sprintf("/api/projects/%d", pid),
		`{"storage_path":"/var/www/html/storage","cpu_limit":"1.5","memory_limit":"512m"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d", rec.Code)
	}
	// A live deployment gives the worker an image to start from.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	waitStatus(t, mux, cookie, pid, int64(accepted["id"].(float64)), store.StatusReady)
	rec = do(t, mux, "PUT", fmt.Sprintf("/api/projects/%d/worker", pid),
		`{"command":"php artisan queue:work","enabled":true}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("worker set: %d %s", rec.Code, rec.Body.String())
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	opts := stub.runOpts["phpship-acme-worker"]
	if len(opts.Volumes) != 1 || opts.Volumes[0] != "phpship-acme-storage:/var/www/html/storage" {
		t.Fatalf("worker volumes: %v", opts.Volumes)
	}
	if opts.CPUs != "1.5" || opts.Memory != "512m" {
		t.Fatalf("worker limits: %+v", opts)
	}
}
