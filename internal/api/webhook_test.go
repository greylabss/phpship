package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/store"
)

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func webhookRequest(project, event, sig, body string) *http.Request {
	req := httptest.NewRequest("POST", "/webhooks/github/"+project, strings.NewReader(body))
	if event != "" {
		req.Header.Set("X-GitHub-Event", event)
	}
	if sig != "" {
		req.Header.Set("X-Hub-Signature-256", sig)
	}
	return req
}

func listDeployments(t *testing.T, mux *http.ServeMux, cookie string, pid int64) []map[string]any {
	t.Helper()
	rec := do(t, mux, "GET", fmt.Sprintf("/api/projects/%d/deployments", pid), "", "Cookie", cookie)
	var rows []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &rows)
	return rows
}

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func webhookTestServer(t *testing.T) (*Server, *http.ServeMux) {
	t.Helper()
	s, mux := testServer(t)
	s.SetDeployer(&runtime.Deployer{Store: s.store, Docker: &stubDocker{}, LogDir: t.TempDir(),
		HealthInterval: 5 * time.Millisecond, HealthTimeout: 5 * time.Second,
		Get: func(string) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
		}})
	return s, mux
}

func createProjectWithSecret(t *testing.T, mux *http.ServeMux, cookie, csrf, repo string) (int64, string) {
	t.Helper()
	body := fmt.Sprintf(`{"name":"acme","repo_url":%q,"branch":"master"}`, repo)
	rec := do(t, mux, "POST", "/api/projects", body, "Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var p map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	secret, _ := p["webhook_secret"].(string)
	if secret == "" {
		t.Fatal("creation response hides the webhook secret")
	}
	// Reads must never include it.
	rec = do(t, mux, "GET", "/api/projects", "", "Cookie", cookie)
	if strings.Contains(rec.Body.String(), "webhook_secret") {
		t.Fatalf("project list leaks the secret: %s", rec.Body.String())
	}
	return int64(p["id"].(float64)), secret
}

func postWebhook(t *testing.T, mux *http.ServeMux, project, event, secret, body string) *http.Response {
	t.Helper()
	sig := ""
	if secret != "" {
		sig = sign(secret, body)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, webhookRequest(project, event, sig, body))
	return rec.Result()
}

func TestGitHubPushDeploys(t *testing.T) {
	s, mux := webhookTestServer(t)
	cookie, csrf := adminSession(t, mux)
	repo := gitFixture(t)
	pid, secret := createProjectWithSecret(t, mux, cookie, csrf, repo)
	sha := gitHead(t, repo)

	body := fmt.Sprintf(`{"ref":"refs/heads/master","after":%q,"repository":{"full_name":"x/acme"}}`, sha)
	resp := postWebhook(t, mux, "acme", "push", secret, body)
	if resp.StatusCode != http.StatusAccepted {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("push: %d %s", resp.StatusCode, b)
	}
	var accepted map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&accepted)
	depID := int64(accepted["id"].(float64))
	got := waitStatus(t, mux, cookie, pid, depID, store.StatusReady)
	if got["production"] != true {
		t.Fatalf("webhook deploy not production: %v", got)
	}
	// Unknown project 404s even with a valid-looking signature.
	resp = postWebhook(t, mux, "nope", "push", secret, body)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown project: %d, want 404", resp.StatusCode)
	}
	_ = s
}

func TestGitHubWebhookGuards(t *testing.T) {
	_, mux := webhookTestServer(t)
	cookie, csrf := adminSession(t, mux)
	pid, secret := createProjectWithSecret(t, mux, cookie, csrf, gitFixture(t))

	push := `{"ref":"refs/heads/master","after":"abc123"}`
	cases := []struct {
		name    string
		project string
		event   string
		secret  string
		body    string
		want    int
	}{
		{"bad signature", "acme", "push", "wrong", push, 401},
		{"missing signature", "acme", "push", "", push, 401},
		{"missing event", "acme", "", secret, push, 400},
		{"other event ignored", "acme", "issues", secret, `{"action":"opened"}`, 200},
		{"wrong branch ignored", "acme", "push", secret, `{"ref":"refs/heads/dev","after":"x"}`, 200},
		{"tag ignored", "acme", "push", secret, `{"ref":"refs/tags/v1","after":"x"}`, 200},
		{"delete ignored", "acme", "push", secret, `{"ref":"refs/heads/master","deleted":true}`, 200},
		{"ping", "acme", "ping", secret, `{"zen":"hi"}`, 200},
		{"numeric id works", fmt.Sprint(pid), "push", secret, push, 202},
	}
	for _, tc := range cases {
		sig := ""
		if tc.secret != "" {
			sig = sign(tc.secret, tc.body)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, webhookRequest(tc.project, tc.event, sig, tc.body))
		if rec.Code != tc.want {
			t.Fatalf("%s: code=%d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	// Only the numeric-id push queued a deployment.
	rows := listDeployments(t, mux, cookie, pid)
	if len(rows) != 1 {
		t.Fatalf("%d deployments, want 1", len(rows))
	}
}

func TestWebhookDeployerDisabled(t *testing.T) {
	_, mux := testServer(t) // no deployer set
	cookie, csrf := adminSession(t, mux)
	pid, secret := createProjectWithSecret(t, mux, cookie, csrf, "https://example.com/r.git")
	_ = pid
	body := `{"ref":"refs/heads/master","after":"abc"}`
	resp := postWebhook(t, mux, "acme", "push", secret, body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("code=%d, want 503", resp.StatusCode)
	}
}
