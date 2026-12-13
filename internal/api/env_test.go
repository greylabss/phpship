package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/secret"
	"phpship/internal/store"
)

func envTestServer(t *testing.T) (*Server, *http.ServeMux, *stubDocker) {
	t.Helper()
	s, mux := testServer(t)
	box, err := secret.FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	s.SetSecrets(box)
	stub := &stubDocker{}
	s.SetDeployer(&runtime.Deployer{Store: s.store, Docker: stub, LogDir: t.TempDir(),
		HealthInterval: 5 * time.Millisecond, HealthTimeout: 5 * time.Second,
		Get: func(string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}})
	return s, mux, stub
}

func memberSession(t *testing.T, mux *http.ServeMux, adminCookie, adminCSRF string, projectID int64) (string, string) {
	t.Helper()
	body := fmt.Sprintf(`{"email":"m@example.com","password":"password-123","role":"member","projects":[%d]}`, projectID)
	rec := do(t, mux, "POST", "/api/users", body, "Cookie", adminCookie, "X-CSRF-Token", adminCSRF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create member: %d", rec.Code)
	}
	rec = do(t, mux, "POST", "/api/login", `{"email":"m@example.com","password":"password-123"}`)
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return rec.Result().Cookies()[0].Name + "=" + rec.Result().Cookies()[0].Value, v["csrf"].(string)
}

func TestEnvCRUD(t *testing.T) {
	_, mux, _ := envTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)
	envPath := fmt.Sprintf("/api/projects/%d/env", pid)

	// Members with access can manage the project's env.
	rec := do(t, mux, "PUT", envPath, `{"name":"FOO","value":"bar"}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("member set: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, "GET", envPath, "", "Cookie", mCookie)
	var names []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &names)
	if len(names) != 1 || names[0]["name"] != "FOO" {
		t.Fatalf("names: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "bar") {
		t.Fatalf("value leaked in listing: %s", rec.Body.String())
	}
	// Bad names and multiline values are rejected.
	for _, body := range []string{`{"name":"9BAD","value":"x"}`, `{"name":"OK","value":"a\nb"}`} {
		rec = do(t, mux, "PUT", envPath, body, "Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want 400", body, rec.Code)
		}
	}
	rec = do(t, mux, "DELETE", envPath+"/FOO", "", "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec = do(t, mux, "DELETE", envPath+"/FOO", "", "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d, want 404", rec.Code)
	}
}

func TestEnvWithoutSecrets(t *testing.T) {
	s, mux := testServer(t) // no secrets box
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, "https://example.com/r.git")
	_ = s
	rec := do(t, mux, "PUT", fmt.Sprintf("/api/projects/%d/env", pid), `{"name":"A","value":"b"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("write without box: %d, want 503", rec.Code)
	}
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/env", pid), "", "Cookie", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("name listing without box: %d, want 200", rec.Code)
	}
}

func TestEnvPrecedenceAndInjection(t *testing.T) {
	_, mux, stub := envTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))

	put := func(path, body string) {
		t.Helper()
		rec := do(t, mux, "PUT", path, body, "Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	mkgroup := func(name string) int64 {
		t.Helper()
		rec := do(t, mux, "POST", "/api/groups", fmt.Sprintf(`{"name":%q}`, name),
			"Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create group: %d", rec.Code)
		}
		var g map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &g)
		return int64(g["id"].(float64))
	}
	gA, gB := mkgroup("a"), mkgroup("b")
	put(fmt.Sprintf("/api/groups/%d/vars", gA), `{"name":"X","value":"fromA"}`)
	put(fmt.Sprintf("/api/groups/%d/vars", gA), `{"name":"Y","value":"fromA"}`)
	put(fmt.Sprintf("/api/groups/%d/vars", gB), `{"name":"X","value":"fromB"}`)
	attach := func(gid int64) {
		t.Helper()
		rec := do(t, mux, "POST", fmt.Sprintf("/api/groups/%d/attach", gid),
			fmt.Sprintf(`{"project_id":%d}`, pid), "Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusOK {
			t.Fatalf("attach: %d %s", rec.Code, rec.Body.String())
		}
	}
	attach(gA)
	attach(gB)
	put(fmt.Sprintf("/api/projects/%d/env", pid), `{"name":"Y","value":"fromProject"}`)

	// Project's own Y wins; later-attached B wins X over A.
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	depID := int64(accepted["id"].(float64))
	got := waitStatus(t, mux, cookie, pid, depID, store.StatusReady)
	stub.mu.Lock()
	content := stub.envFiles[got["container"].(string)]
	stub.mu.Unlock()
	if !strings.Contains(content, "X=fromB\n") || !strings.Contains(content, "Y=fromProject\n") {
		t.Fatalf("injected env: %q", content)
	}
	// The deploy cleared the stale flag.
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d", pid), "", "Cookie", cookie)
	var proj map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &proj)
	if proj["needs_redeploy"] != false {
		t.Fatalf("flag not cleared: %v", proj)
	}
}

func TestGroupsAdminOnlyAndAudit(t *testing.T) {
	_, mux, _ := envTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)

	rec := do(t, mux, "POST", "/api/groups", `{"name":"g"}`, "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create group: %d, want 403", rec.Code)
	}
	rec = do(t, mux, "GET", "/api/audit", "", "Cookie", mCookie)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member audit: %d, want 403", rec.Code)
	}
	rec = do(t, mux, "POST", "/api/groups", `{"name":"stripe","description":"pay"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var g map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &g)
	gid := int64(g["id"].(float64))

	rec = do(t, mux, "PUT", fmt.Sprintf("/api/groups/%d/vars", gid), `{"name":"KEY","value":"sk-live"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("set var: %d", rec.Code)
	}
	rec = do(t, mux, "GET", fmt.Sprintf("/api/groups/%d", gid), "", "Cookie", cookie)
	if strings.Contains(rec.Body.String(), "sk-live") {
		t.Fatalf("group value leaked: %s", rec.Body.String())
	}
	rec = do(t, mux, "POST", fmt.Sprintf("/api/groups/%d/attach", gid), `{"project_id":99999}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("attach ghost project: %d, want 404", rec.Code)
	}
	rec = do(t, mux, "POST", fmt.Sprintf("/api/groups/%d/attach", gid), fmt.Sprintf(`{"project_id":%d}`, pid),
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("attach: %d", rec.Code)
	}
	rec = do(t, mux, "POST", fmt.Sprintf("/api/groups/%d/detach", gid), fmt.Sprintf(`{"project_id":%d}`, pid),
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("detach: %d", rec.Code)
	}
	rec = do(t, mux, "DELETE", fmt.Sprintf("/api/groups/%d", gid), "", "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}

	rec = do(t, mux, "GET", "/api/audit?limit=50", "", "Cookie", cookie)
	var entries []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &entries)
	actions := []string{}
	for _, e := range entries {
		actions = append(actions, e["action"].(string))
	}
	for _, want := range []string{"group.create", "group.var_set", "group.attach", "group.detach", "group.delete"} {
		found := false
		for _, a := range actions {
			if a == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("audit missing %s: %v", want, actions)
		}
	}
}

func TestGroupRedeploy(t *testing.T) {
	_, mux, _ := envTestServer(t)
	cookie, csrf := adminSession(t, mux)
	repo := gitFixture(t)
	p1 := createProject(t, mux, cookie, csrf, repo)

	// Second project needs its own slug; createProject hardcodes "acme".
	rec := do(t, mux, "POST", "/api/projects", fmt.Sprintf(`{"name":"shop","repo_url":%q,"branch":"master"}`, repo),
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var p map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	p2 := int64(p["id"].(float64))

	rec = do(t, mux, "POST", "/api/groups", `{"name":"shared"}`, "Cookie", cookie, "X-CSRF-Token", csrf)
	var g map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &g)
	gid := int64(g["id"].(float64))
	for _, pid := range []int64{p1, p2} {
		rec = do(t, mux, "POST", fmt.Sprintf("/api/groups/%d/attach", gid), fmt.Sprintf(`{"project_id":%d}`, pid),
			"Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusOK {
			t.Fatalf("attach %d: %d", pid, rec.Code)
		}
	}
	rec = do(t, mux, "POST", fmt.Sprintf("/api/groups/%d/redeploy", gid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("redeploy: %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out["started"].([]any)) != 2 || len(out["skipped"].([]any)) != 0 {
		t.Fatalf("redeploy result: %v", out)
	}
}
