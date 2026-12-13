package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/store"
)

type stubDocker struct {
	mu         sync.Mutex
	running    map[string]int
	built      map[string]bool
	envFiles   map[string]string
	images     map[string]string
	runOpts    map[string]runtime.RunOptions
	removedVol []string
	waitCode   int
	waitErr    error
}

func (s *stubDocker) Build(_ context.Context, _, tag string, log runtime.LogWriter) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.built == nil {
		s.built = map[string]bool{}
	}
	s.built[tag] = true
	if log != nil {
		_, _ = log.Write([]byte("stub build ok\n"))
	}
	return nil
}

func (s *stubDocker) Run(_ context.Context, name, image string, opts runtime.RunOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]int{}
	}
	s.running[name] = opts.Port
	if s.images == nil {
		s.images = map[string]string{}
	}
	s.images[name] = image
	if s.runOpts == nil {
		s.runOpts = map[string]runtime.RunOptions{}
	}
	s.runOpts[name] = opts
	if opts.EnvFile != "" {
		data, err := os.ReadFile(opts.EnvFile)
		if err != nil {
			return err
		}
		if s.envFiles == nil {
			s.envFiles = map[string]string{}
		}
		s.envFiles[name] = string(data)
	}
	return nil
}

func (s *stubDocker) Wait(_ context.Context, _ string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitCode, s.waitErr
}

func (s *stubDocker) RemoveContainer(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, name)
	return nil
}

func (s *stubDocker) RemoveImage(_ context.Context, tag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.built, tag)
	return nil
}

func (s *stubDocker) ImageExists(_ context.Context, tag string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.built[tag]
}

func (s *stubDocker) EnsureNetwork(_ context.Context, _ string) error { return nil }
func (s *stubDocker) EnsureVolume(_ context.Context, _ string) error { return nil }
func (s *stubDocker) RemoveVolume(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removedVol = append(s.removedVol, name)
	return nil
}
func (s *stubDocker) Exec(_ context.Context, _ string, _ runtime.ExecOptions) (string, error) {
	return "", nil
}

func (s *stubDocker) Port(_ context.Context, name string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running[name], nil
}

func (s *stubDocker) Logs(_ context.Context, name string, _ int) (string, error) {
	return "runtime logs for " + name, nil
}

func gitFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.php"), []byte("<?php echo 'hi';"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "master"}, {"add", "."}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

func deployTestServer(t *testing.T) (*Server, *http.ServeMux, *stubDocker) {
	t.Helper()
	s, mux := testServer(t)
	stub := &stubDocker{}
	d := &runtime.Deployer{
		Store:          serverStore(s),
		Docker:         stub,
		LogDir:         t.TempDir(),
		HealthInterval: 5 * time.Millisecond,
		HealthTimeout:  5 * time.Second,
		Get: func(string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		},
	}
	s.SetDeployer(d)
	return s, mux, stub
}

func serverStore(s *Server) *store.Store { return s.store }

func createProject(t *testing.T, mux *http.ServeMux, cookie, csrf, repo string) int64 {
	t.Helper()
	body := fmt.Sprintf(`{"name":"acme","repo_url":%q,"branch":"master"}`, repo)
	rec := do(t, mux, "POST", "/api/projects", body, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project: %d %s", rec.Code, rec.Body.String())
	}
	var p map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return int64(p["id"].(float64))
}

func waitStatus(t *testing.T, mux *http.ServeMux, cookie string, projectID, depID int64, want ...string) map[string]any {
	t.Helper()
	path := fmt.Sprintf("/api/projects/%d/deployments/%d", projectID, depID)
	deadline := time.Now().Add(30 * time.Second)
	for {
		rec := do(t, mux, "GET", path, "", "Cookie", cookie)
		if rec.Code != http.StatusOK {
			t.Fatalf("get deployment: %d %s", rec.Code, rec.Body.String())
		}
		var v map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		for _, s := range want {
			if v["status"] == s {
				return v
			}
		}
		if v["status"] == store.StatusFailed {
			t.Fatalf("deploy failed: %v", v["error"])
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %v, at %v", want, v["status"])
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestDeployFlow(t *testing.T) {
	_, mux, _ := deployTestServer(t)
	cookie, csrf := adminSession(t, mux)
	projectID := createProject(t, mux, cookie, csrf, gitFixture(t))

	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", projectID), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("deploy: %d %s", rec.Code, rec.Body.String())
	}
	var accepted map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	depID := int64(accepted["id"].(float64))

	got := waitStatus(t, mux, cookie, projectID, depID, store.StatusReady)
	if got["production"] != true || got["container"] == "" || got["port"] == float64(0) {
		t.Fatalf("bad ready deployment: %v", got)
	}

	// Build logs hold the stub output.
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/deployments/%d/logs", projectID, depID), "", "Cookie", cookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "stub build ok") {
		t.Fatalf("build logs: %d %q", rec.Code, rec.Body.String())
	}
	// Runtime logs come from the container.
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/deployments/%d/logs?type=runtime", projectID, depID), "", "Cookie", cookie)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "runtime logs") {
		t.Fatalf("runtime logs: %d %q", rec.Code, rec.Body.String())
	}

	// Second deploy, then rollback to the first.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", projectID), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	var second map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &second)
	secondID := int64(second["id"].(float64))
	waitStatus(t, mux, cookie, projectID, secondID, store.StatusReady)

	// A 409 here is transient: the row reads ready a breath before the
	// background goroutine releases the single-flight slot.
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/rollback", projectID),
			fmt.Sprintf(`{"deployment_id":%d}`, depID), "Cookie", cookie, "X-CSRF-Token", csrf)
		if rec.Code != http.StatusConflict || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback: %d %s", rec.Code, rec.Body.String())
	}
	var back map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &back)
	if back["id"] != float64(depID) || back["production"] != true {
		t.Fatalf("bad rollback: %v", back)
	}

	// Stop takes it down.
	rec = do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deployments/%d/stop", projectID, depID), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/deployments/%d", projectID, depID), "", "Cookie", cookie)
	var stopped map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &stopped)
	if stopped["status"] != store.StatusStopped {
		t.Fatalf("not stopped: %v", stopped)
	}
}

func TestDeployDisabledWithoutDeployer(t *testing.T) {
	_, mux := testServer(t)
	cookie, csrf := adminSession(t, mux)
	projectID := createProject(t, mux, cookie, csrf, "https://example.com/r.git")
	rec := do(t, mux, "POST", fmt.Sprintf("/api/projects/%d/deploy", projectID), ``,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("deploy without deployer: %d, want 503", rec.Code)
	}
}
