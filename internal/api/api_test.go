package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"phpship/internal/store"
)

func testServer(t *testing.T) (*Server, *http.ServeMux) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := NewServer(st, false)
	return s, s.mux
}

func do(t *testing.T, mux http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	var r *strings.Reader
	if body == "" {
		r = strings.NewReader("")
	} else {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestSetupLoginFlow(t *testing.T) {
	_, mux := testServer(t)
	rec := do(t, mux, "POST", "/api/setup", `{"email":"admin@example.com","password":"password-123"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: code=%d body=%s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created["role"] != "admin" || created["csrf"] == "" {
		t.Fatalf("bad setup response: %v", created)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].HttpOnly != true {
		t.Fatalf("missing HttpOnly session cookie: %v", cookies)
	}
	// Second setup must 404.
	rec = do(t, mux, "POST", "/api/setup", `{"email":"x@example.com","password":"password-123"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second setup: code=%d, want 404", rec.Code)
	}
	// Login works.
	rec = do(t, mux, "POST", "/api/login", `{"email":"admin@example.com","password":"password-123"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Wrong password 401s.
	rec = do(t, mux, "POST", "/api/login", `{"email":"admin@example.com","password":"nope-nope-no"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad login: code=%d, want 401", rec.Code)
	}
}

func adminSession(t *testing.T, mux http.Handler) (cookie, csrf string) {
	t.Helper()
	rec := do(t, mux, "POST", "/api/setup", `{"email":"admin@example.com","password":"password-123"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup: %d", rec.Code)
	}
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return rec.Result().Cookies()[0].Name + "=" + rec.Result().Cookies()[0].Value, v["csrf"].(string)
}

func TestProjectsAndCSRF(t *testing.T) {
	_, mux := testServer(t)
	cookie, csrf := adminSession(t, mux)

	// Unauthenticated list 401s.
	if rec := do(t, mux, "GET", "/api/projects", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon list: code=%d, want 401", rec.Code)
	}
	// Mutating without CSRF 403s.
	rec := do(t, mux, "POST", "/api/projects", `{"name":"acme","repo_url":"https://x/acme"}`,
		"Cookie", cookie, "Content-Type", "application/json")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no csrf: code=%d, want 403", rec.Code)
	}
	// With CSRF it works.
	rec = do(t, mux, "POST", "/api/projects", `{"name":"acme","repo_url":"https://x/acme"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf, "Content-Type", "application/json")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Bad slug rejected.
	rec = do(t, mux, "POST", "/api/projects", `{"name":"Not A Slug!","repo_url":"https://x"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf, "Content-Type", "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad slug: code=%d, want 400", rec.Code)
	}
	// List shows one.
	rec = do(t, mux, "GET", "/api/projects", "", "Cookie", cookie)
	var list []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 1 || list[0]["slug"] != "acme" {
		t.Fatalf("bad list: %s", rec.Body.String())
	}
}

func TestMemberRestrictions(t *testing.T) {
	_, mux := testServer(t)
	adminCookie, adminCSRF := adminSession(t, mux)
	// Admin creates member with no grants.
	rec := do(t, mux, "POST", "/api/users",
		`{"email":"m@example.com","password":"password-123","role":"member"}`,
		"Cookie", adminCookie, "X-CSRF-Token", adminCSRF, "Content-Type", "application/json")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create member: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Member cannot create users.
	rec = do(t, mux, "POST", "/api/login", `{"email":"m@example.com","password":"password-123"}`)
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	mCookie := rec.Result().Cookies()[0].Name + "=" + rec.Result().Cookies()[0].Value
	mCSRF := v["csrf"].(string)
	rec = do(t, mux, "POST", "/api/users",
		`{"email":"z@example.com","password":"password-123","role":"member"}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF, "Content-Type", "application/json")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create user: code=%d, want 403", rec.Code)
	}
	// Member cannot create projects.
	rec = do(t, mux, "POST", "/api/projects", `{"name":"mproj","repo_url":"https://x"}`,
		"Cookie", mCookie, "X-CSRF-Token", mCSRF, "Content-Type", "application/json")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create project: code=%d, want 403", rec.Code)
	}
	// Member sees no projects.
	rec = do(t, mux, "GET", "/api/projects", "", "Cookie", mCookie)
	var list []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list) != 0 {
		t.Fatalf("member sees projects: %s", rec.Body.String())
	}
}

func TestTokenAuth(t *testing.T) {
	_, mux := testServer(t)
	cookie, csrf := adminSession(t, mux)
	rec := do(t, mux, "POST", "/api/tokens", `{"name":"ci"}`,
		"Cookie", cookie, "X-CSRF-Token", csrf, "Content-Type", "application/json")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token: code=%d", rec.Code)
	}
	var v map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	tok, ok := v["token"].(string)
	if !ok || !strings.HasPrefix(tok, "phpship_") {
		t.Fatalf("bad token value: %v", v)
	}
	// Bearer works without cookie or CSRF.
	rec = do(t, mux, "GET", "/api/projects", "", "Authorization", "Bearer "+tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer list: code=%d", rec.Code)
	}
	// The token lists back (without its secret).
	rec = do(t, mux, "GET", "/api/tokens", "", "Cookie", cookie)
	var toks []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &toks)
	if rec.Code != http.StatusOK || len(toks) != 1 || toks[0]["name"] != "ci" {
		t.Fatalf("list tokens: %d %s", rec.Code, rec.Body.String())
	}
	if _, leaked := toks[0]["token"]; leaked {
		t.Fatalf("token secret listed: %v", toks[0])
	}
	// Garbage bearer 401s.
	rec = do(t, mux, "GET", "/api/projects", "", "Authorization", "Bearer phpship_deadbeef")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad bearer: code=%d, want 401", rec.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	_, mux := testServer(t)
	adminSession(t, mux)
	var last int
	for i := 0; i < 12; i++ {
		rec := do(t, mux, "POST", "/api/login", `{"email":"admin@example.com","password":"wrong-wrong-wrong"}`)
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("after 12 failures: code=%d, want 429", last)
	}
}
