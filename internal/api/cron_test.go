package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"phpship/internal/cron"
	"phpship/internal/store"
)

func cronTestServer(t *testing.T) (*Server, *http.ServeMux, *stubDocker) {
	t.Helper()
	s, mux, stub := envTestServer(t)
	s.SetScheduler(&cron.Scheduler{
		Store:      s.store,
		Docker:     stub,
		ResolveEnv: s.ResolveEnv,
	})
	return s, mux, stub
}

func waitCronRun(t *testing.T, mux *http.ServeMux, cookie string, pid int64, job string) map[string]any {
	t.Helper()
	path := fmt.Sprintf("/api/projects/%d/cron/%s/runs?limit=1", pid, job)
	deadline := time.Now().Add(15 * time.Second)
	for {
		rec := do(t, mux, "GET", path, "", "Cookie", cookie)
		var runs []map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &runs)
		if len(runs) == 1 && runs[0]["status"] != store.RunRunning {
			return runs[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("run never finished: %s", rec.Body.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCronCRUD(t *testing.T) {
	_, mux, _ := cronTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)
	base := fmt.Sprintf("/api/projects/%d/cron", pid)

	// Members manage cron on granted projects.
	rec := do(t, mux, "POST", base, `{"name":"nightly","schedule":"0 2 * * *","command":"php artisan backup"}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"name":"nightly","schedule":"* * * * *","command":"x"}`, http.StatusConflict},
		{`{"name":"bad","schedule":"nonsense","command":"x"}`, http.StatusBadRequest},
		{`{"name":"bad","schedule":"* * * * *","command":""}`, http.StatusBadRequest},
		{`{"name":"bad","schedule":"* * * * *","command":"x","timeout_secs":0}`, http.StatusBadRequest},
		{`{"name":"bad","schedule":"* * * * *","command":"x","timeout_secs":99999}`, http.StatusBadRequest},
	} {
		rec = do(t, mux, "POST", base, tc.body, "Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != tc.want {
			t.Fatalf("%s: %d, want %d", tc.body, rec.Code, tc.want)
		}
	}
	// Get by id and by name.
	for _, ref := range []string{fmt.Sprint(int64(created["id"].(float64))), "nightly"} {
		rec = do(t, mux, "GET", base+"/"+ref, "", "Cookie", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("get %s: %d", ref, rec.Code)
		}
	}
	rec = do(t, mux, "GET", base, "", "Cookie", cookie)
	var list []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 1 || list[0]["last_run"] != nil {
		t.Fatalf("list: %s", rec.Body.String())
	}
	// Partial update.
	rec = do(t, mux, "PUT", base+"/nightly", `{"schedule":"0 3 * * *","enabled":false}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF)
	var updated map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &updated)
	if rec.Code != http.StatusOK || updated["schedule"] != "0 3 * * *" || updated["enabled"] != false {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	if updated["command"] != "php artisan backup" {
		t.Fatalf("update dropped command: %s", rec.Body.String())
	}
	rec = do(t, mux, "DELETE", base+"/nightly", "", "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec = do(t, mux, "GET", base+"/nightly", "", "Cookie", cookie)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete: %d", rec.Code)
	}
}

func TestCronTrigger(t *testing.T) {
	s, mux, _ := cronTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))

	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/cron", pid),
		`{"name":"j","schedule":"* * * * *","command":"echo hi"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d", rec.Code)
	}
	// Trigger with no live deployment records a failed run.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/cron/j/run", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("trigger: %d %s", rec.Code, rec.Body.String())
	}
	run := waitCronRun(t, mux, cookie, pid, "j")
	if run["status"] != store.RunFailed {
		t.Fatalf("run without deploy: %v", run)
	}
	// Deploy, then a trigger succeeds through the stub.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	waitStatus(t, mux, cookie, pid, int64(accepted["id"].(float64)), store.StatusReady)

	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/cron/j/run", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("trigger: %d", rec.Code)
	}
	run = waitCronRun(t, mux, cookie, pid, "j")
	if run["status"] != store.RunSuccess {
		t.Fatalf("run: %v", run)
	}
	// Scheduler-less servers 503.
	s.scheduler = nil
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/cron/j/run", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no scheduler: %d, want 503", rec.Code)
	}
}

func TestWorkerAPI(t *testing.T) {
	_, mux, stub := cronTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid := createProject(t, mux, cookie, csrf, gitFixture(t))
	mCookie, mCSRF := memberSession(t, mux, cookie, csrf, pid)
	path := fmt.Sprintf("/api/projects/%d/worker", pid)

	rec := do(t, mux, "GET", path, "", "Cookie", cookie)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get unset: %d, want 404", rec.Code)
	}
	// Set before any deployment: stored, nothing started.
	rec = do(t, mux, "PUT", path, `{"command":"php artisan queue:work"}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rec.Code, rec.Body.String())
	}
	stub.mu.Lock()
	_, started := stub.running["phpship-acme-worker"]
	stub.mu.Unlock()
	if started {
		t.Fatal("worker started without a live deployment")
	}
	// Deploy starts the worker from the new image.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", pid), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	waitStatus(t, mux, cookie, pid, int64(accepted["id"].(float64)), store.StatusReady)
	stub.mu.Lock()
	_, started = stub.running["phpship-acme-worker"]
	img := stub.images["phpship-acme-worker"]
	stub.mu.Unlock()
	if !started || !strings.HasSuffix(img, ":d1") {
		t.Fatalf("worker not started from prod image: %v %q", started, img)
	}
	// Logs come from the worker container.
	rec = do(t, mux, "GET", path+"/logs", "", "Cookie", mCookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "phpship-acme-worker") {
		t.Fatalf("logs: %d %q", rec.Code, rec.Body.String())
	}
	// Disable stops and clears the container.
	rec = do(t, mux, "PUT", path, `{"enabled":false}`, "Cookie", mCookie, "X-CSRF-Token", mCSRF)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: %d", rec.Code)
	}
	stub.mu.Lock()
	_, stillThere := stub.running["phpship-acme-worker"]
	stub.mu.Unlock()
	if stillThere {
		t.Fatal("worker still running after disable")
	}
	// Ghost projects 404.
	rec = do(t, mux, "PUT", "/api/projects/999/worker", `{"enabled":true}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ghost project: %d, want 404", rec.Code)
	}
	// Delete removes the row.
	rec = do(t, mux, "DELETE", path, "", "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec = do(t, mux, "GET", path, "", "Cookie", cookie)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete: %d", rec.Code)
	}
}
