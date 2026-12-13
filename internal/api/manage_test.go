package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/store"
)

func TestDeleteProject(t *testing.T) {
	s, mux := testServer(t)
	stub := &stubDocker{}
	logDir := t.TempDir()
	s.SetDeployer(&runtime.Deployer{Store: s.store, Docker: stub, LogDir: logDir,
		HealthInterval: 5 * time.Millisecond, HealthTimeout: 5 * time.Second,
		Get: func(string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}})
	cookie, csrf := adminSession(t, mux)
	repo := gitFixture(t)
	pid := createProject(t, mux, cookie, csrf, repo)

	// One live deploy so there is a container, image and build log.
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	depID := int64(accepted["id"].(float64))
	waitStatus(t, mux, cookie, pid, depID, store.StatusReady)

	stub.mu.Lock()
	if len(stub.running) != 1 {
		stub.mu.Unlock()
		t.Fatalf("want 1 running container, %#v", stub.running)
	}
	stub.mu.Unlock()

	rec = do(t, mux, "DELETE", fmt.Sprintf("/api/projects/%d", pid), "",
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	stub.mu.Lock()
	defer stub.mu.Unlock()
	if len(stub.running) != 0 || len(stub.built) != 0 {
		t.Fatalf("leftovers: running=%v built=%v", stub.running, stub.built)
	}
	if _, err := os.Stat(filepath.Join(logDir, fmt.Sprintf("deploy-%d.log", depID))); !os.IsNotExist(err) {
		t.Fatal("build log left behind")
	}
	if _, err := s.store.ProjectByID(pid); err == nil {
		t.Fatal("project row left behind")
	}
	// Second delete 404s.
	rec = do(t, mux, "DELETE", fmt.Sprintf("/api/projects/%d", pid), "",
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d, want 404", rec.Code)
	}
}

func TestDeleteProjectMemberForbidden(t *testing.T) {
	_, mux := testServer(t)
	adminCookie, adminCSRF := adminSession(t, mux)
	rec := do(t, mux, "POST", "/api/users",
		`{"email":"m@example.com","password":"password-123","role":"member","all_projects":true}`,
		"Cookie", adminCookie, "X-CSRF-Token", adminCSRF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create member: %d", rec.Code)
	}
	rec = do(t, mux, "POST", "/api/login", `{"email":"m@example.com","password":"password-123"}`)
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	mCookie := rec.Result().Cookies()[0].Name + "=" + rec.Result().Cookies()[0].Value
	rec = do(t, mux, "POST", "/api/projects", `{"name":"acme","repo_url":"https://x"}`,
		"Cookie", adminCookie, "X-CSRF-Token", adminCSRF)
	var p map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	rec = do(t, mux, "DELETE", fmt.Sprintf("/api/projects/%v", p["id"]), "",
		"Cookie", mCookie, "X-CSRF-Token", v["csrf"].(string))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member delete: %d, want 403", rec.Code)
	}
}

func TestMeAndMeta(t *testing.T) {
	s, mux := testServer(t)
	s.SetInternal("sekret", "apps.test")
	cookie, _ := adminSession(t, mux)
	rec := do(t, mux, "GET", "/api/me", "", "Cookie", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("me: %d", rec.Code)
	}
	var me map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me["email"] != "admin@example.com" || me["role"] != "admin" {
		t.Fatalf("bad me: %v", me)
	}
	if me["csrf"] == nil || me["csrf"] == "" {
		t.Fatalf("me lacks csrf: %v", me)
	}
	if rec := do(t, mux, "GET", "/api/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon me: %d, want 401", rec.Code)
	}
	// Meta is public.
	rec = do(t, mux, "GET", "/api/meta", "")
	var meta map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &meta)
	if rec.Code != http.StatusOK || meta["apps_domain"] != "apps.test" {
		t.Fatalf("bad meta: %d %v", rec.Code, meta)
	}
}
