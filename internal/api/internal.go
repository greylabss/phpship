package api

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

// registerInternalRoutes adds the unauthenticated endpoints Caddy needs.
// They are guarded by the shared internal token instead of user auth.
func (s *Server) registerInternalRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/internal/host-known", s.handleHostKnown)
}

// SetInternal configures the Caddy on-demand TLS callback.
func (s *Server) SetInternal(token, appsDomain string) {
	s.internalToken = token
	s.appsDomain = appsDomain
}

// handleHostKnown answers Caddy's on-demand TLS "ask" check: 200 when host
// is an app subdomain of a known project, 404 otherwise.
func (s *Server) handleHostKnown(w http.ResponseWriter, r *http.Request) {
	if s.internalToken == "" || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("token")), []byte(s.internalToken)) != 1 {
		writeErr(w, http.StatusForbidden, "bad token")
		return
	}
	host := r.URL.Query().Get("domain")
	if host == "" {
		host = r.URL.Query().Get("host")
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	suffix := "." + strings.ToLower(s.appsDomain)
	slug, ok := strings.CutSuffix(host, suffix)
	if !ok || slug == "" || strings.Contains(slug, ".") {
		writeErr(w, http.StatusNotFound, "unknown host")
		return
	}
	slug, _, _ = strings.Cut(slug, "--") // pinned preview URLs share the cert
	if _, err := s.store.ProjectBySlug(slug); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "unknown host")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
