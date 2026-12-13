package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"phpship/internal/store"
)

func (s *Server) registerWebhookRoutes(m *http.ServeMux) {
	// Unauthenticated by design: the per-project HMAC secret is the auth.
	m.HandleFunc("POST /webhooks/github/{project}", s.handleGitHubWebhook)
}

// pushPayload is the slice of GitHub's push event the handler needs.
type pushPayload struct {
	Ref        string `json:"ref"`
	After      string `json:"after"`
	Deleted    bool   `json:"deleted"`
	Repository struct {
		FullName string `json:"full_name"`
		CloneURL string `json:"clone_url"`
	} `json:"repository"`
}

func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	p := s.webhookProject(w, r)
	if p == nil {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	_ = r.Body.Close()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "cannot read delivery")
		return
	}
	if p.WebhookSecret == "" || !validHMAC(body, p.WebhookSecret, r.Header.Get("X-Hub-Signature-256")) {
		writeErr(w, http.StatusUnauthorized, "bad signature")
		return
	}
	switch r.Header.Get("X-GitHub-Event") {
	case "ping":
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	case "push":
		// Handled below.
	case "":
		writeErr(w, http.StatusBadRequest, "missing X-GitHub-Event")
		return
	default:
		writeJSON(w, http.StatusOK, map[string]string{"ignored": r.Header.Get("X-GitHub-Event")})
		return
	}
	var push pushPayload
	if err := json.Unmarshal(body, &push); err != nil {
		writeErr(w, http.StatusBadRequest, "bad push payload")
		return
	}
	if push.Deleted {
		writeJSON(w, http.StatusOK, map[string]string{"ignored": "branch deleted"})
		return
	}
	branch, ok := strings.CutPrefix(push.Ref, "refs/heads/")
	if !ok || branch == "" {
		writeJSON(w, http.StatusOK, map[string]string{"ignored": "not a branch push"})
		return
	}
	if branch != p.Branch {
		writeJSON(w, http.StatusOK, map[string]string{"ignored": "branch " + branch + " is not production"})
		return
	}
	dep, err := s.startDeploy(p.ID, branch, push.After)
	if errors.Is(err, errNoDeployer) || errors.Is(err, errNoSecrets) {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": dep.ID, "status": store.StatusQueued})
}

// webhookProject resolves the {project} path value by id or slug.
func (s *Server) webhookProject(w http.ResponseWriter, r *http.Request) *store.Project {
	ref := r.PathValue("project")
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		if p, err := s.store.ProjectByID(id); err == nil {
			return p
		}
	}
	if p, err := s.store.ProjectBySlug(ref); err == nil {
		return p
	} else if !errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, "store error")
		return nil
	}
	writeErr(w, http.StatusNotFound, "project not found")
	return nil
}

// validHMAC checks a "sha256=<hex>" GitHub signature against the secret.
func validHMAC(body []byte, secret, sig string) bool {
	want, ok := strings.CutPrefix(sig, "sha256=")
	if !ok {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sum, err := hex.DecodeString(want)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(sum, mac.Sum(nil)) == 1
}
