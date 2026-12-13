package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"phpship/internal/mysql"
	"phpship/internal/store"
)

// SetProvisioner enables per-project data services. Engines register here;
// mysql is the only one today.
func (s *Server) SetProvisioner(p mysql.Provisioner) { s.provisioner = p }

func (s *Server) registerServiceRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/services", s.withUser(s.handleServices))
	m.HandleFunc("POST /api/projects/{id}/services", s.withUser(s.handleProvisionService))
	m.HandleFunc("DELETE /api/projects/{id}/services/{engine}", s.withUser(s.handleDropService))
	m.HandleFunc("POST /api/projects/{id}/services/{engine}/rotate", s.withUser(s.handleRotateService))
}

func (s *Server) handleServices(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	all, err := s.store.Services(p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if all == nil {
		all = []store.Service{}
	}
	writeJSON(w, http.StatusOK, all)
}

type provisionBody struct {
	Engine string `json:"engine"`
}

func (s *Server) handleProvisionService(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if s.provisioner == nil {
		writeErr(w, http.StatusServiceUnavailable, "data services are not configured on this server")
		return
	}
	var b provisionBody
	if !decodeBody(w, r, &b) {
		return
	}
	if b.Engine != mysql.Engine {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unknown engine %q (only %q today)", b.Engine, mysql.Engine))
		return
	}
	svc, err := s.provisioner.Provision(r.Context(), p.ID, p.Slug)
	if err != nil {
		if errors.Is(err, mysql.ErrExists) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, svc)
}

func (s *Server) handleDropService(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	engine := r.PathValue("engine")
	svc, err := s.store.Service(p.ID, engine)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if s.provisioner == nil {
		writeErr(w, http.StatusServiceUnavailable, "data services are not configured on this server")
		return
	}
	if err := s.provisioner.Drop(r.Context(), svc); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRotateService(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	engine := r.PathValue("engine")
	svc, err := s.store.Service(p.ID, engine)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if s.provisioner == nil {
		writeErr(w, http.StatusServiceUnavailable, "data services are not configured on this server")
		return
	}
	if err := s.provisioner.Rotate(r.Context(), svc); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// serviceEnv renders a service's injected variables. Callers merge these
// first so project and group variables override them.
func serviceEnv(svc *store.Service, password string) map[string]string {
	if svc.Engine != mysql.Engine {
		return map[string]string{}
	}
	url := fmt.Sprintf("mysql://%s:%s@%s:%d/%s", svc.DBUser, password, svc.Host, mysql.Port, svc.DBName)
	return map[string]string{
		"DB_HOST":      svc.Host,
		"DB_PORT":      fmt.Sprintf("%d", mysql.Port),
		"DB_DATABASE":  svc.DBName,
		"DB_USERNAME":  svc.DBUser,
		"DB_PASSWORD":  password,
		"DATABASE_URL": url,
	}
}
