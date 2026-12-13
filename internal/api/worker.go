package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"phpship/internal/runtime"
)

func (s *Server) registerWorkerRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/worker", s.withUser(s.handleWorkerGet))
	m.HandleFunc("PUT /api/projects/{id}/worker", s.withUser(s.handleWorkerSet))
	m.HandleFunc("DELETE /api/projects/{id}/worker", s.withUser(s.handleWorkerDelete))
	m.HandleFunc("GET /api/projects/{id}/worker/logs", s.withUser(s.handleWorkerLogs))
}

func (s *Server) handleWorkerGet(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	worker, err := s.store.GetWorker(p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if worker == nil {
		writeErr(w, http.StatusNotFound, "no worker configured")
		return
	}
	writeJSON(w, http.StatusOK, worker)
}

type workerBody struct {
	Command string `json:"command"`
	Enabled *bool  `json:"enabled"`
}

func (s *Server) handleWorkerSet(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	var b workerBody
	if !decodeBody(w, r, &b) {
		return
	}
	enabled := true
	if b.Enabled != nil {
		enabled = *b.Enabled
	}
	if enabled && b.Command == "" {
		// Allow enable-without-command only when a command is already stored.
		if cur, _ := s.store.GetWorker(p.ID); cur == nil || cur.Command == "" {
			writeErr(w, http.StatusBadRequest, "command is required")
			return
		} else {
			b.Command = cur.Command
		}
	}
	if err := s.store.SetWorker(p.ID, b.Command, enabled); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if !enabled {
		if s.deployer != nil {
			_ = s.deployer.Docker.RemoveContainer(r.Context(), runtime.WorkerContainerName(p.Slug))
		}
		worker, _ := s.store.GetWorker(p.ID)
		writeJSON(w, http.StatusOK, worker)
		return
	}
	// Enabled: (re)start from the current production image. With no live
	// deployment yet, the worker starts on the next deploy.
	live, err := s.store.ProductionDeployment(p.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			worker, _ := s.store.GetWorker(p.ID)
			writeJSON(w, http.StatusOK, worker)
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if s.deployer == nil {
		writeErr(w, http.StatusServiceUnavailable, "deploys are not enabled on this server")
		return
	}
	env, err := s.ResolveEnv(p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := runtime.WorkerContainerName(p.Slug)
	_ = s.deployer.Docker.RemoveContainer(r.Context(), name)
	envFile, cleanup, err := writeEnvTemp(env)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "env file: "+err.Error())
		return
	}
	defer cleanup()
	cpu, mem := runtime.ResolveLimits(p.CPULimit, p.MemoryLimit, s.defCPU, s.defMemory)
	opts := runtime.RunOptions{EnvFile: envFile, Command: []string{"sh", "-c", b.Command}, CPUs: cpu, Memory: mem}
	if p.StoragePath != "" {
		if err := s.deployer.Docker.EnsureVolume(r.Context(), runtime.StorageVolumeName(p.Slug)); err != nil {
			writeErr(w, http.StatusBadGateway, "storage: "+err.Error())
			return
		}
		opts.Volumes = []string{runtime.StorageVolumeName(p.Slug) + ":" + p.StoragePath}
	}
	if err := s.deployer.Docker.Run(r.Context(), name, runtime.ImageTag(p.Slug, live.ID), opts); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = s.store.SetWorkerContainer(p.ID, name)
	worker, _ := s.store.GetWorker(p.ID)
	writeJSON(w, http.StatusOK, worker)
}

func (s *Server) handleWorkerDelete(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if s.deployer != nil {
		_ = s.deployer.Docker.RemoveContainer(r.Context(), runtime.WorkerContainerName(p.Slug))
	}
	if err := s.store.DeleteWorker(p.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWorkerLogs(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	worker, err := s.store.GetWorker(p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if worker == nil || worker.Container == "" {
		writeErr(w, http.StatusNotFound, "worker is not running")
		return
	}
	if s.deployer == nil {
		writeErr(w, http.StatusServiceUnavailable, "deploys are not enabled on this server")
		return
	}
	tail := 200
	if v := r.URL.Query().Get("tail"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, http.StatusBadRequest, "bad tail value")
			return
		}
		tail = min(n, 5000)
	}
	out, err := s.deployer.Docker.Logs(r.Context(), worker.Container, tail)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out))
}
