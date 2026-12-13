package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"phpship/internal/engine"
	"phpship/internal/mysql"
	"phpship/internal/postgres"
	"phpship/internal/rabbitmq"
	"phpship/internal/redis"
	"phpship/internal/store"
)

// AddProvisioner registers one engine's provisioner. Engines register
// here as their server credentials are configured.
func (s *Server) AddProvisioner(name string, p engine.Provisioner) {
	if s.provisioners == nil {
		s.provisioners = map[string]engine.Provisioner{}
	}
	s.provisioners[name] = p
}

// SetProvisioner registers the mysql provisioner (the common case);
// use AddProvisioner for the other engines.
func (s *Server) SetProvisioner(p engine.Provisioner) { s.AddProvisioner(mysql.Engine, p) }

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
	var b provisionBody
	if !decodeBody(w, r, &b) {
		return
	}
	prov, ok := s.provisioners[b.Engine]
	if !ok {
		if len(s.provisioners) == 0 {
			writeErr(w, http.StatusServiceUnavailable, "data services are not configured on this server")
			return
		}
		names := make([]string, 0, len(s.provisioners))
		for name := range s.provisioners {
			names = append(names, name)
		}
		sort.Strings(names)
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unknown engine %q (available: %s)", b.Engine, strings.Join(names, ", ")))
		return
	}
	svc, err := prov.Provision(r.Context(), p.ID, p.Slug)
	if err != nil {
		if errors.Is(err, engine.ErrExists) {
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
	engineName := r.PathValue("engine")
	svc, err := s.store.Service(p.ID, engineName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	prov, ok := s.provisioners[svc.Engine]
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, fmt.Sprintf("engine %q is not configured on this server", engineName))
		return
	}
	if err := prov.Drop(r.Context(), svc); err != nil {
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
	engineName := r.PathValue("engine")
	svc, err := s.store.Service(p.ID, engineName)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "service not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	prov, ok := s.provisioners[svc.Engine]
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, fmt.Sprintf("engine %q is not configured on this server", engineName))
		return
	}
	if err := prov.Rotate(r.Context(), svc); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// serviceEnv renders a service's injected variables. Callers merge these
// first so project and group variables override them.
func serviceEnv(svc *store.Service, password string) map[string]string {
	switch svc.Engine {
	case mysql.Engine:
		url := fmt.Sprintf("mysql://%s:%s@%s:%d/%s", svc.DBUser, password, svc.Host, mysql.Port, svc.DBName)
		return map[string]string{
			"DB_HOST":      svc.Host,
			"DB_PORT":      fmt.Sprintf("%d", mysql.Port),
			"DB_DATABASE":  svc.DBName,
			"DB_USERNAME":  svc.DBUser,
			"DB_PASSWORD":  password,
			"DATABASE_URL": url,
		}
	case postgres.Engine:
		url := fmt.Sprintf("postgres://%s:%s@%s:%d/%s", svc.DBUser, password, svc.Host, postgres.Port, svc.DBName)
		return map[string]string{
			"DB_HOST":      svc.Host,
			"DB_PORT":      fmt.Sprintf("%d", postgres.Port),
			"DB_DATABASE":  svc.DBName,
			"DB_USERNAME":  svc.DBUser,
			"DB_PASSWORD":  password,
			"DATABASE_URL": url,
		}
	case redis.Engine:
		url := fmt.Sprintf("redis://%s:%s@%s:%d/0", svc.DBUser, password, svc.Host, redis.Port)
		return map[string]string{
			"REDIS_HOST":     svc.Host,
			"REDIS_PORT":     fmt.Sprintf("%d", redis.Port),
			"REDIS_PASSWORD": password,
			"REDIS_URL":      url,
			"REDIS_PREFIX":   svc.DBName,
		}
	case rabbitmq.Engine:
		url := fmt.Sprintf("amqp://%s:%s@%s:%d/%s", svc.DBUser, password, svc.Host, rabbitmq.Port, svc.DBName)
		return map[string]string{
			"RABBITMQ_HOST":     svc.Host,
			"RABBITMQ_PORT":     fmt.Sprintf("%d", rabbitmq.Port),
			"RABBITMQ_USER":     svc.DBUser,
			"RABBITMQ_PASSWORD": password,
			"RABBITMQ_VHOST":    svc.DBName,
			"RABBITMQ_URL":      url,
		}
	default:
		return map[string]string{}
	}
}
