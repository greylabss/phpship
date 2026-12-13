package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"phpship/internal/cron"
	"phpship/internal/store"
)

// SetScheduler enables manual cron triggers.
func (s *Server) SetScheduler(sched *cron.Scheduler) { s.scheduler = sched }

func (s *Server) registerCronRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/projects/{id}/cron", s.withUser(s.handleCronList))
	m.HandleFunc("POST /api/projects/{id}/cron", s.withUser(s.handleCronCreate))
	m.HandleFunc("GET /api/projects/{id}/cron/{job}", s.withUser(s.handleCronGet))
	m.HandleFunc("PUT /api/projects/{id}/cron/{job}", s.withUser(s.handleCronUpdate))
	m.HandleFunc("DELETE /api/projects/{id}/cron/{job}", s.withUser(s.handleCronDelete))
	m.HandleFunc("GET /api/projects/{id}/cron/{job}/runs", s.withUser(s.handleCronRuns))
	m.HandleFunc("POST /api/projects/{id}/cron/{job}/run", s.withUser(s.handleCronTrigger))
}

// jobFor resolves {job} by id or name within the project.
func (s *Server) jobFor(w http.ResponseWriter, r *http.Request, p *store.Project) *store.CronJob {
	ref := r.PathValue("job")
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		if j, err := s.store.JobByID(id); err == nil && j.ProjectID == p.ID {
			return j
		}
	}
	if j, err := s.store.JobByName(p.ID, ref); err == nil {
		return j
	}
	writeErr(w, http.StatusNotFound, "job not found")
	return nil
}

func jobJSON(s *Server, j *store.CronJob) map[string]any {
	out := map[string]any{
		"id": j.ID, "project_id": j.ProjectID, "name": j.Name,
		"schedule": j.Schedule, "command": j.Command,
		"timeout_secs": j.TimeoutSecs, "enabled": j.Enabled,
		"created_at": j.CreatedAt,
	}
	if runs, err := s.store.Runs(j.ID, 1); err == nil && len(runs) == 1 {
		r := runs[0]
		out["last_run"] = map[string]any{
			"id": r.ID, "status": r.Status, "exit_code": r.ExitCode,
			"started_at": r.StartedAt,
		}
	} else {
		out["last_run"] = nil
	}
	return out
}

func (s *Server) handleCronList(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	jobs, err := s.store.Jobs(p.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	out := []map[string]any{}
	for i := range jobs {
		out = append(out, jobJSON(s, &jobs[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

type cronBody struct {
	Name        string `json:"name"`
	Schedule    string `json:"schedule"`
	Command     string `json:"command"`
	TimeoutSecs *int   `json:"timeout_secs"`
	Enabled     *bool  `json:"enabled"`
}

func (s *Server) handleCronCreate(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	var b cronBody
	if !decodeBody(w, r, &b) {
		return
	}
	if b.Name == "" {
		b.Name = "job"
	}
	if _, err := cron.Parse(b.Schedule); err != nil {
		writeErr(w, http.StatusBadRequest, "bad schedule: "+err.Error())
		return
	}
	if b.Command == "" {
		writeErr(w, http.StatusBadRequest, "command is required")
		return
	}
	timeout := 300
	if b.TimeoutSecs != nil {
		timeout = *b.TimeoutSecs
	}
	if timeout < 1 || timeout > 86400 {
		writeErr(w, http.StatusBadRequest, "timeout_secs must be 1..86400")
		return
	}
	enabled := true
	if b.Enabled != nil {
		enabled = *b.Enabled
	}
	j, err := s.store.CreateJob(p.ID, b.Name, b.Schedule, b.Command, timeout, enabled)
	if err != nil {
		writeErr(w, http.StatusConflict, "job already exists")
		return
	}
	w.Header().Set("Location", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/cron/"+strconv.FormatInt(j.ID, 10))
	writeJSON(w, http.StatusCreated, jobJSON(s, j))
}

func (s *Server) handleCronGet(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if j := s.jobFor(w, r, p); j != nil {
		writeJSON(w, http.StatusOK, jobJSON(s, j))
	}
}

func (s *Server) handleCronUpdate(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	j := s.jobFor(w, r, p)
	if j == nil {
		return
	}
	var b cronBody
	if !decodeBody(w, r, &b) {
		return
	}
	name, schedule, command := j.Name, j.Schedule, j.Command
	timeout, enabled := j.TimeoutSecs, j.Enabled
	if b.Name != "" {
		name = b.Name
	}
	if b.Schedule != "" {
		if _, err := cron.Parse(b.Schedule); err != nil {
			writeErr(w, http.StatusBadRequest, "bad schedule: "+err.Error())
			return
		}
		schedule = b.Schedule
	}
	if b.Command != "" {
		command = b.Command
	}
	if b.TimeoutSecs != nil {
		if *b.TimeoutSecs < 1 || *b.TimeoutSecs > 86400 {
			writeErr(w, http.StatusBadRequest, "timeout_secs must be 1..86400")
			return
		}
		timeout = *b.TimeoutSecs
	}
	if b.Enabled != nil {
		enabled = *b.Enabled
	}
	if err := s.store.UpdateJob(j.ID, name, schedule, command, timeout, enabled); err != nil {
		writeErr(w, http.StatusConflict, "job already exists")
		return
	}
	updated, _ := s.store.JobByID(j.ID)
	writeJSON(w, http.StatusOK, jobJSON(s, updated))
}

func (s *Server) handleCronDelete(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	j := s.jobFor(w, r, p)
	if j == nil {
		return
	}
	if err := s.store.DeleteJob(j.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleCronRuns(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	j := s.jobFor(w, r, p)
	if j == nil {
		return
	}
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, http.StatusBadRequest, "bad limit value")
			return
		}
		limit = n
	}
	runs, err := s.store.Runs(j.ID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if runs == nil {
		runs = []store.CronRun{}
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) handleCronTrigger(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	j := s.jobFor(w, r, p)
	if j == nil {
		return
	}
	if s.scheduler == nil {
		writeErr(w, http.StatusServiceUnavailable, "scheduler is not running on this server")
		return
	}
	runID, err := s.scheduler.Trigger(j.ID)
	if err != nil {
		if errors.Is(err, cron.ErrRunning) {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, sql.ErrNoRows) {
			writeErr(w, http.StatusNotFound, "job not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": runID, "status": store.RunRunning})
}
