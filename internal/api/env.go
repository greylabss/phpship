package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"phpship/internal/secret"
	"phpship/internal/store"
)

// SetSecrets enables encrypted env and group storage. Without it, writes and
// deploys that need secret values fail; name listings still work.
func (s *Server) SetSecrets(box *secret.Box) { s.secrets = box }

var errNoSecrets = errors.New("secrets are not configured on this server")

func (s *Server) registerEnvRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/env", s.withUser(s.handleEnvList))
	m.HandleFunc("PUT /api/projects/{id}/env", s.withUser(s.handleEnvSet))
	m.HandleFunc("DELETE /api/projects/{id}/env/{name}", s.withUser(s.handleEnvDelete))
	m.HandleFunc("GET /api/groups", s.withUser(s.requireAdmin(s.handleGroups)))
	m.HandleFunc("POST /api/groups", s.withUser(s.requireAdmin(s.handleCreateGroup)))
	m.HandleFunc("GET /api/groups/{gid}", s.withUser(s.requireAdmin(s.handleGroup)))
	m.HandleFunc("DELETE /api/groups/{gid}", s.withUser(s.requireAdmin(s.handleDeleteGroup)))
	m.HandleFunc("PUT /api/groups/{gid}/vars", s.withUser(s.requireAdmin(s.handleGroupVarSet)))
	m.HandleFunc("DELETE /api/groups/{gid}/vars/{name}", s.withUser(s.requireAdmin(s.handleGroupVarDelete)))
	m.HandleFunc("POST /api/groups/{gid}/attach", s.withUser(s.requireAdmin(s.handleGroupAttach)))
	m.HandleFunc("POST /api/groups/{gid}/detach", s.withUser(s.requireAdmin(s.handleGroupDetach)))
	m.HandleFunc("POST /api/groups/{gid}/redeploy", s.withUser(s.requireAdmin(s.handleGroupRedeploy)))
	m.HandleFunc("GET /api/audit", s.withUser(s.requireAdmin(s.handleAudit)))
}

func validValue(v string) bool {
	return !strings.ContainsAny(v, "\n\r")
}

func (s *Server) handleEnvList(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	names, err := s.store.EnvNames(p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if names == nil {
		names = []store.EnvVar{}
	}
	writeJSON(w, http.StatusOK, names)
}

type envBody struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (s *Server) handleEnvSet(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if s.secrets == nil {
		writeErr(w, http.StatusServiceUnavailable, errNoSecrets.Error())
		return
	}
	var b envBody
	if !decodeBody(w, r, &b) {
		return
	}
	if !validValue(b.Value) {
		writeErr(w, http.StatusBadRequest, "value must be single-line (no newlines)")
		return
	}
	ct, err := s.secrets.Encrypt(b.Value)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "encryption error")
		return
	}
	if err := s.store.SetEnvVar(p.ID, b.Name, ct); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": b.Name})
}

func (s *Server) handleEnvDelete(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if err := s.store.DeleteEnvVar(p.ID, r.PathValue("name")); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "variable not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ResolveEnv merges a project's effective environment: data-service variables
// first (lowest precedence), then attached groups in attach order (later
// wins), then the project's own variables. Values are decrypted; without
// any variables no key is needed. Exported for the cron scheduler wiring.
func (s *Server) ResolveEnv(projectID int64) (map[string]string, error) {
	out := map[string]string{}
	svcs, err := s.store.Services(projectID)
	if err != nil {
		return nil, err
	}
	for _, svc := range svcs {
		svc := svc
		if s.secrets == nil {
			return nil, errNoSecrets
		}
		pw, err := s.secrets.Decrypt(svc.DBPassword)
		if err != nil {
			return nil, fmt.Errorf("cannot decrypt %s password: %v", svc.Engine, err)
		}
		for k, v := range serviceEnv(&svc, pw) {
			out[k] = v
		}
	}
	// Ciphertext layers in rising precedence: groups, then the project.
	var layers []map[string]string
	groups, err := s.store.ProjectGroups(projectID)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		raw, err := s.store.GroupVarsRaw(g.ID)
		if err != nil {
			return nil, err
		}
		layers = append(layers, raw)
	}
	own, err := s.store.ProjectEnvRaw(projectID)
	if err != nil {
		return nil, err
	}
	layers = append(layers, own)
	needKey := false
	for _, layer := range layers {
		if len(layer) > 0 {
			needKey = true
			break
		}
	}
	if needKey && s.secrets == nil {
		return nil, errNoSecrets
	}
	for _, layer := range layers {
		for k, v := range layer {
			plain, err := s.secrets.Decrypt(v)
			if err != nil {
				return nil, fmt.Errorf("cannot decrypt %s: %v", k, err)
			}
			out[k] = plain
		}
	}
	return out, nil
}

func (s *Server) groupFor(w http.ResponseWriter, r *http.Request) *store.SecretGroup {
	ref := r.PathValue("gid")
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		if g, err := s.store.GroupByID(id); err == nil {
			return g
		}
	}
	if g, err := s.store.GroupByName(ref); err == nil {
		return g
	}
	writeErr(w, http.StatusNotFound, "group not found")
	return nil
}

func (s *Server) audit(r *http.Request, action, detail string) {
	u := userFrom(r)
	_ = s.store.Audit(u.ID, u.Email, action, detail)
}

func (s *Server) handleGroups(w http.ResponseWriter, r *http.Request) {
	all, err := s.store.Groups()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if all == nil {
		all = []store.SecretGroup{}
	}
	writeJSON(w, http.StatusOK, all)
}

type groupBody struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var b groupBody
	if !decodeBody(w, r, &b) {
		return
	}
	g, err := s.store.CreateGroup(strings.TrimSpace(b.Name), strings.TrimSpace(b.Description))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit(r, "group.create", g.Name)
	writeJSON(w, http.StatusCreated, g)
}

func (s *Server) handleGroup(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	vars, err := s.store.GroupVarNames(g.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	projects, err := s.store.GroupProjects(g.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if vars == nil {
		vars = []store.EnvVar{}
	}
	if projects == nil {
		projects = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": g.ID, "name": g.Name, "description": g.Description,
		"created_at": g.CreatedAt, "vars": vars, "projects": projects,
	})
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	if err := s.store.DeleteGroup(g.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	s.audit(r, "group.delete", g.Name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGroupVarSet(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	if s.secrets == nil {
		writeErr(w, http.StatusServiceUnavailable, errNoSecrets.Error())
		return
	}
	var b envBody
	if !decodeBody(w, r, &b) {
		return
	}
	if !validValue(b.Value) {
		writeErr(w, http.StatusBadRequest, "value must be single-line (no newlines)")
		return
	}
	ct, err := s.secrets.Encrypt(b.Value)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "encryption error")
		return
	}
	if err := s.store.SetGroupVar(g.ID, b.Name, ct); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.audit(r, "group.var_set", g.Name+"/"+b.Name)
	writeJSON(w, http.StatusOK, map[string]string{"name": b.Name})
}

func (s *Server) handleGroupVarDelete(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	name := r.PathValue("name")
	if err := s.store.DeleteGroupVar(g.ID, name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "variable not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	s.audit(r, "group.var_delete", g.Name+"/"+name)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type attachBody struct {
	ProjectID int64 `json:"project_id"`
}

func (s *Server) handleGroupAttach(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	var b attachBody
	if !decodeBody(w, r, &b) {
		return
	}
	p, err := s.store.ProjectByID(b.ProjectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project not found")
		return
	}
	isNew, err := s.store.AttachGroup(g.ID, p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if isNew {
		s.audit(r, "group.attach", fmt.Sprintf("%s -> %s", g.Name, p.Slug))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "attached": isNew})
}

func (s *Server) handleGroupDetach(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	var b attachBody
	if !decodeBody(w, r, &b) {
		return
	}
	p, err := s.store.ProjectByID(b.ProjectID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "project not found")
		return
	}
	if err := s.store.DetachGroup(g.ID, p.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "group is not attached to this project")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	s.audit(r, "group.detach", fmt.Sprintf("%s -/-> %s", g.Name, p.Slug))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGroupRedeploy(w http.ResponseWriter, r *http.Request) {
	g := s.groupFor(w, r)
	if g == nil {
		return
	}
	pids, err := s.store.GroupProjects(g.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	started := []int64{}
	skipped := []map[string]any{}
	for _, pid := range pids {
		p, err := s.store.ProjectByID(pid)
		if err != nil {
			skipped = append(skipped, map[string]any{"project_id": pid, "reason": "project gone"})
			continue
		}
		dep, err := s.startDeploy(p.ID, p.Branch, "")
		if err != nil {
			skipped = append(skipped, map[string]any{"project_id": pid, "reason": err.Error()})
			continue
		}
		started = append(started, dep.ID)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"started": started, "skipped": skipped})
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, http.StatusBadRequest, "bad limit value")
			return
		}
		limit = n
	}
	entries, err := s.store.AuditList(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if entries == nil {
		entries = []store.AuditEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}
