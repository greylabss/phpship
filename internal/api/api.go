// Package api serves the REST API with session-cookie and API-token auth.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"phpship/internal/backup"
	"phpship/internal/cron"
	"phpship/internal/engine"
	"phpship/internal/runtime"
	"phpship/internal/secret"
	"phpship/internal/store"
	"phpship/internal/users"
)

func contextWithUser(r *http.Request, u *store.User) context.Context {
	return context.WithValue(r.Context(), ctxKey{}, u)
}

type csrfKey struct{}

func contextWithCSRF(ctx context.Context, csrf string) context.Context {
	return context.WithValue(ctx, csrfKey{}, csrf)
}

func csrfFrom(r *http.Request) string {
	csrf, _ := r.Context().Value(csrfKey{}).(string)
	return csrf
}

const (
	sessionCookie = "phpship_session"
	sessionTTL    = 30 * 24 * time.Hour
)

var slugRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

type Server struct {
	store         *store.Store
	secureCookie  bool
	mux           *http.ServeMux
	deployer      *runtime.Deployer
	internalToken string
	appsDomain    string
	secrets       *secret.Box
	provisioners  map[string]engine.Provisioner
	scheduler     *cron.Scheduler
	backups       *backup.Runner
	defCPU        string
	defMemory     string

	rlMu sync.Mutex
	// failures tracks recent failed logins by key (ip + email).
	failures map[string][]time.Time
}

// SetDeployer enables the deploy, rollback, stop and log endpoints.
func (s *Server) SetDeployer(d *runtime.Deployer) { s.deployer = d }

// SetLimits sets the default --cpus/--memory values for app containers
// whose project sets no limits.
func (s *Server) SetLimits(cpu, mem string) { s.defCPU, s.defMemory = cpu, mem }

func NewServer(st *store.Store, secureCookie bool) *Server {
	s := &Server{store: st, secureCookie: secureCookie, failures: map[string][]time.Time{}}
	m := http.NewServeMux()
	m.HandleFunc("POST /api/setup", s.handleSetup)
	m.HandleFunc("POST /api/login", s.handleLogin)
	m.HandleFunc("POST /api/logout", s.withUser(s.handleLogout))
	m.HandleFunc("GET /api/projects", s.withUser(s.handleProjects))
	m.HandleFunc("POST /api/projects", s.withUser(s.handleCreateProject))
	m.HandleFunc("GET /api/projects/{id}", s.withUser(s.handleProject))
	m.HandleFunc("GET /api/projects/{id}/deployments", s.withUser(s.handleDeployments))
	m.HandleFunc("POST /api/users", s.withUser(s.requireAdmin(s.handleCreateUser)))
	m.HandleFunc("GET /api/tokens", s.withUser(s.handleListTokens))
	m.HandleFunc("POST /api/tokens", s.withUser(s.handleCreateToken))
	m.HandleFunc("DELETE /api/tokens/{id}", s.withUser(s.handleDeleteToken))
	s.registerDeployRoutes(m)
	s.registerProjectRoutes(m)
	s.registerBackupRoutes(m)
	s.registerInternalRoutes(m)
	s.registerManageRoutes(m)
	s.registerWebhookRoutes(m)
	s.registerEnvRoutes(m)
	s.registerServiceRoutes(m)
	s.registerCronRoutes(m)
	s.registerWorkerRoutes(m)
	s.mux = m
	return s
}

func (s *Server) Handler() http.Handler { return s.mux }

type ctxKey struct{}

func userFrom(r *http.Request) *store.User {
	u, _ := r.Context().Value(ctxKey{}).(*store.User)
	return u
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	defer r.Body.Close()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return b, err
}

func hashToken(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:]
}

// withUser resolves the session cookie or a Bearer API token into a user.
// Mutating requests with cookie auth must carry the session CSRF token.
func (s *Server) withUser(next func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		var u *store.User
		csrf := ""
		if c, err := r.Cookie(sessionCookie); err == nil {
			raw, err := hex.DecodeString(c.Value)
			if err == nil {
				if sess, err := s.store.SessionByToken(hashToken(raw)); err == nil {
					if u2, err := s.store.UserByID(sess.UserID); err == nil {
						u = u2
						csrf = sess.CSRFToken
						if r.Method != http.MethodGet && r.Method != http.MethodHead {
							if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(sess.CSRFToken)) != 1 {
								writeErr(w, http.StatusForbidden, "bad CSRF token")
								return
							}
						}
					}
				}
			}
		}
		if u == nil {
			if tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				raw, err := decodeAPIToken(tok)
				if err == nil {
					if uid, err := s.store.APITokenUser(hashToken(raw)); err == nil {
						u, _ = s.store.UserByID(uid)
					}
				}
			}
		}
		if u == nil {
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}
		next(w, r.WithContext(contextWithCSRF(contextWithUser(r, u), csrf)))
	}
}

func decodeAPIToken(tok string) ([]byte, error) {
	if !strings.HasPrefix(tok, "phpship_") {
		return nil, sql.ErrNoRows
	}
	return hex.DecodeString(strings.TrimPrefix(tok, "phpship_"))
}

func (s *Server) requireAdmin(next func(http.ResponseWriter, *http.Request)) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if userFrom(r).Role != "admin" {
			writeErr(w, http.StatusForbidden, "admin only")
			return
		}
		next(w, r)
	}
}

func (s *Server) setSession(w http.ResponseWriter, userID int64) (string, error) {
	raw, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	csrf, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	csrfHex := hex.EncodeToString(csrf)
	if err := s.store.CreateSession(hashToken(raw), userID, csrfHex, time.Now().Add(sessionTTL)); err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    hex.EncodeToString(raw),
		Path:     "/",
		HttpOnly: true,
		Secure:   s.secureCookie,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	return csrfHex, nil
}

func clientIP(r *http.Request) string {
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		if i := strings.Index(fwd, ","); i >= 0 {
			return strings.TrimSpace(fwd[:i])
		}
		return strings.TrimSpace(fwd)
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i >= 0 {
		return host[:i]
	}
	return host
}

// tooManyFailures allows 10 failed logins per 10 minutes per ip+email.
func (s *Server) tooManyFailures(key string) bool {
	s.rlMu.Lock()
	defer s.rlMu.Unlock()
	cutoff := time.Now().Add(-10 * time.Minute)
	kept := s.failures[key][:0]
	for _, t := range s.failures[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	s.failures[key] = kept
	return len(kept) >= 10
}

func (s *Server) recordFailure(key string) {
	s.rlMu.Lock()
	defer s.rlMu.Unlock()
	s.failures[key] = append(s.failures[key], time.Now())
}

type loginBody struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.UserCount()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if n > 0 {
		// Setup is only possible on a fresh install; pretend it never existed.
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	var b loginBody
	if !decodeBody(w, r, &b) {
		return
	}
	if !validEmail(b.Email) {
		writeErr(w, http.StatusBadRequest, "invalid email")
		return
	}
	hash, err := users.Hash(b.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := s.store.CreateUser(strings.ToLower(b.Email), hash, "admin", true, nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	csrf, err := s.setSession(w, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "session error")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": u.ID, "email": u.Email, "role": u.Role, "csrf": csrf})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var b loginBody
	if !decodeBody(w, r, &b) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(b.Email))
	key := clientIP(r) + "\x00" + email
	if s.tooManyFailures(key) {
		writeErr(w, http.StatusTooManyRequests, "too many attempts, try again later")
		return
	}
	u, err := s.store.UserByEmail(email)
	if err != nil || !users.Verify(u.PassHash, b.Password) {
		s.recordFailure(key)
		writeErr(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	csrf, err := s.setSession(w, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "session error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email, "role": u.Role, "csrf": csrf})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if raw, err := hex.DecodeString(c.Value); err == nil {
			_ = s.store.DeleteSession(hashToken(raw))
		}
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type projectBody struct {
	Name    string `json:"name"`
	RepoURL string `json:"repo_url"`
	Branch  string `json:"branch"`
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	all, err := s.store.Projects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	visible := all[:0]
	for _, p := range all {
		ok, err := s.store.CanAccess(u, p.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "store error")
			return
		}
		if ok {
			visible = append(visible, p)
		}
	}
	if visible == nil {
		visible = []store.Project{}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	if u.Role != "admin" {
		writeErr(w, http.StatusForbidden, "members cannot create projects")
		return
	}
	var b projectBody
	if !decodeBody(w, r, &b) {
		return
	}
	slug := strings.ToLower(strings.TrimSpace(b.Name))
	if !slugRe.MatchString(slug) {
		writeErr(w, http.StatusBadRequest, "name must be a DNS-safe slug")
		return
	}
	p, err := s.store.CreateProject(slug, slug, strings.TrimSpace(b.RepoURL), strings.TrimSpace(b.Branch))
	if err != nil {
		writeErr(w, http.StatusConflict, "project already exists")
		return
	}
	// The webhook secret is shown once, here; reads never include it.
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": p.ID, "slug": p.Slug, "name": p.Name, "repo_url": p.RepoURL,
		"branch": p.Branch, "prod_sha": p.ProdSHA, "created_at": p.CreatedAt,
		"webhook_secret": p.WebhookSecret,
	})
}

func (s *Server) projectFor(w http.ResponseWriter, r *http.Request) *store.Project {
	u := userFrom(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad project id")
		return nil
	}
	p, err := s.store.ProjectByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project not found")
		return nil
	}
	ok, err := s.store.CanAccess(u, p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return nil
	}
	if !ok {
		writeErr(w, http.StatusForbidden, "no access to this project")
		return nil
	}
	return p
}

func (s *Server) handleProject(w http.ResponseWriter, r *http.Request) {
	if p := s.projectFor(w, r); p != nil {
		writeJSON(w, http.StatusOK, p)
	}
}

func (s *Server) handleDeployments(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	rows, err := s.store.Deployments(p.ID, 50)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if rows == nil {
		rows = []store.Deployment{}
	}
	writeJSON(w, http.StatusOK, rows)
}

type userBody struct {
	Email       string  `json:"email"`
	Password    string  `json:"password"`
	Role        string  `json:"role"`
	AllProjects bool    `json:"all_projects"`
	Projects    []int64 `json:"projects"`
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var b userBody
	if !decodeBody(w, r, &b) {
		return
	}
	if !validEmail(b.Email) {
		writeErr(w, http.StatusBadRequest, "invalid email")
		return
	}
	if b.Role != "admin" && b.Role != "member" {
		writeErr(w, http.StatusBadRequest, "role must be admin or member")
		return
	}
	hash, err := users.Hash(b.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := s.store.CreateUser(strings.ToLower(b.Email), hash, b.Role, b.AllProjects, b.Projects)
	if err != nil {
		writeErr(w, http.StatusConflict, "user already exists")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": u.ID, "email": u.Email, "role": u.Role})
}

type tokenBody struct {
	Name string `json:"name"`
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	all, err := s.store.APITokens(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if all == nil {
		all = []store.APIToken{}
	}
	writeJSON(w, http.StatusOK, all)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	var b tokenBody
	if !decodeBody(w, r, &b) {
		return
	}
	name := strings.TrimSpace(b.Name)
	if name == "" {
		name = "cli"
	}
	raw, err := randomBytes(32)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token error")
		return
	}
	id, err := s.store.CreateAPIToken(hashToken(raw), u.ID, name)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": id, "name": name, "token": "phpship_" + hex.EncodeToString(raw),
	})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad token id")
		return
	}
	if err := s.store.DeleteAPIToken(id, u.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func validEmail(e string) bool {
	e = strings.TrimSpace(e)
	at := strings.Index(e, "@")
	return at > 0 && strings.Contains(e[at:], ".") && !strings.Contains(e, " ")
}
