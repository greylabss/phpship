package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"phpship/internal/store"
)

func testRouter(t *testing.T) (*Router, *store.Store) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &Router{Store: s, Domain: "apps.test"}, s
}

func TestProxyToProduction(t *testing.T) {
	rt, s := testRouter(t)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "backend got host=%s path=%s", r.Host, r.URL.Path)
	}))
	t.Cleanup(backend.Close)
	var port int
	if _, err := fmt.Sscanf(backend.URL, "http://127.0.0.1:%d", &port); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject("demo", "demo", "https://example.com/r.git", "main")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.CreateDeployment(p.ID, "abc", "main", store.StatusDeploying)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetDeploymentRuntime(dep.ID, "c1", port); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkProduction(p.ID, dep.ID); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "http://demo.apps.test/hello", nil)
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
	}
	if want := "backend got host=demo.apps.test path=/hello"; rec.Body.String() != want {
		t.Fatalf("body=%q", rec.Body.String())
	}
}

func TestPinnedDeployment(t *testing.T) {
	rt, s := testRouter(t)
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "old") }))
	t.Cleanup(old.Close)
	var oldPort, newPort int
	if _, err := fmt.Sscanf(old.URL, "http://127.0.0.1:%d", &oldPort); err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreateProject("demo", "demo", "https://example.com/r.git", "main")
	d1, _ := s.CreateDeployment(p.ID, "a", "main", store.StatusDeploying)
	_ = s.SetDeploymentRuntime(d1.ID, "c1", oldPort)
	_ = s.MarkProduction(p.ID, d1.ID)
	d2, _ := s.CreateDeployment(p.ID, "b", "main", store.StatusDeploying)
	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "new") }))
	t.Cleanup(newSrv.Close)
	if _, err := fmt.Sscanf(newSrv.URL, "http://127.0.0.1:%d", &newPort); err != nil {
		t.Fatal(err)
	}
	_ = s.SetDeploymentRuntime(d2.ID, "c2", newPort)

	// Production still serves the old deployment.
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest("GET", "http://demo.apps.test/", nil))
	if rec.Body.String() != "old" {
		t.Fatalf("production=%q", rec.Body.String())
	}
	// Pinned host reaches the new one.
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest("GET", fmt.Sprintf("http://demo--%d.apps.test/", d2.ID), nil))
	if rec.Body.String() != "new" {
		t.Fatalf("pinned=%q", rec.Body.String())
	}
}

func TestNoLiveDeployment503(t *testing.T) {
	rt, s := testRouter(t)
	if _, err := s.CreateProject("demo", "demo", "https://example.com/r.git", "main"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest("GET", "http://demo.apps.test/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code=%d", rec.Code)
	}
}

func TestUnknownHost404(t *testing.T) {
	rt, _ := testRouter(t)
	for _, host := range []string{"nope.apps.test", "apps.test", "evil.com"} {
		rec := httptest.NewRecorder()
		rt.ServeHTTP(rec, httptest.NewRequest("GET", "http://"+host+"/", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("host=%s code=%d", host, rec.Code)
		}
	}
}
