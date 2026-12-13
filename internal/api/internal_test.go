package api

import (
	"net/http"
	"testing"
)

func TestHostKnown(t *testing.T) {
	s, mux := testServer(t)
	s.SetInternal("sekret", "apps.test")
	cookie, csrf := adminSession(t, mux)
	rec := do(t, mux, "POST", "/api/projects", `{"name":"acme","repo_url":"https://x/acme"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d", rec.Code)
	}
	cases := []struct {
		url  string
		want int
	}{
		{"/api/internal/host-known?token=sekret&domain=acme.apps.test", 200},
		{"/api/internal/host-known?token=sekret&domain=acme--7.apps.test", 200},
		{"/api/internal/host-known?token=sekret&domain=nope.apps.test", 404},
		{"/api/internal/host-known?token=sekret&domain=apps.test", 404},
		{"/api/internal/host-known?token=sekret&domain=evil.com", 404},
		{"/api/internal/host-known?token=sekret&domain=a.b.apps.test", 404},
		{"/api/internal/host-known?token=wrong&domain=acme.apps.test", 403},
		{"/api/internal/host-known?domain=acme.apps.test", 403},
	}
	for _, c := range cases {
		if rec := do(t, mux, "GET", c.url, ""); rec.Code != c.want {
			t.Fatalf("%s: code=%d, want %d", c.url, rec.Code, c.want)
		}
	}
}
