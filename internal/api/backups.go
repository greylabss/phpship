package api

import (
	"context"
	"net/http"
	"strconv"

	"phpship/internal/backup"
	"phpship/internal/cron"
	"phpship/internal/store"
)

func (s *Server) registerBackupRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/backups/config", s.withUser(s.requireAdmin(s.handleBackupConfigGet)))
	m.HandleFunc("PUT /api/backups/config", s.withUser(s.requireAdmin(s.handleBackupConfigSet)))
	m.HandleFunc("GET /api/backups", s.withUser(s.requireAdmin(s.handleBackupAdminList)))
	m.HandleFunc("POST /api/backups/state/run", s.withUser(s.requireAdmin(s.handleBackupStateRun)))
	m.HandleFunc("GET /api/projects/{id}/backups", s.withUser(s.handleBackupList))
	m.HandleFunc("POST /api/projects/{id}/backups/run", s.withUser(s.handleBackupRun))
	m.HandleFunc("POST /api/backups/{bid}/restore", s.withUser(s.handleBackupRestore))
}

// SetBackupRunner enables backup triggers and restores.
func (s *Server) SetBackupRunner(r *backup.Runner) { s.backups = r }

// handleBackupConfigGet shows the backup store config. The secret is
// never shown back (configured only says whether one is stored).
func (s *Server) handleBackupConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg, ok, err := backup.LoadConfig(s.store, s.secrets)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": ok, "endpoint": cfg.Endpoint, "bucket": cfg.Bucket,
		"region": cfg.Region, "access_key": cfg.AccessKey,
	})
}

type backupConfigBody struct {
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

// handleBackupConfigSet saves the backup store and proves it with a
// write/read/delete round-trip, so a typo fails here and not at 3 a.m.
func (s *Server) handleBackupConfigSet(w http.ResponseWriter, r *http.Request) {
	var b backupConfigBody
	if !decodeBody(w, r, &b) {
		return
	}
	if s.secrets == nil {
		writeErr(w, http.StatusServiceUnavailable, "secrets are not enabled on this server")
		return
	}
	cfg := backup.Config{Endpoint: b.Endpoint, Bucket: b.Bucket, Region: b.Region,
		AccessKey: b.AccessKey, SecretKey: b.SecretKey}
	if cfg.SecretKey == "" {
		// Empty keeps the stored secret; the dashboard never shows it back.
		prev, ok, err := backup.LoadConfig(s.store, s.secrets)
		if err != nil || !ok {
			writeErr(w, http.StatusBadRequest, "endpoint, bucket, access key and secret key are all required")
			return
		}
		cfg.SecretKey = prev.SecretKey
	}
	if err := backup.SaveConfig(s.store, s.secrets, cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	loaded, _, err := backup.LoadConfig(s.store, s.secrets)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := backup.TestStore(r.Context(), loaded.Client()); err != nil {
		writeErr(w, http.StatusBadGateway, "storage test failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tested": true})
}

// handleBackupAdminList lists every backup, newest first (state backups
// have a null project_id). Optional ?project_id= filters to one project.
func (s *Server) handleBackupAdminList(w http.ResponseWriter, r *http.Request) {
	if pid := r.URL.Query().Get("project_id"); pid != "" {
		id, err := strconv.ParseInt(pid, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "bad project_id")
			return
		}
		rows, err := s.store.ProjectBackups(id, "", 100)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "store error")
			return
		}
		writeJSON(w, http.StatusOK, rowsOrEmpty(rows))
		return
	}
	states, err := s.store.StateBackups(100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, rowsOrEmpty(states))
}

func rowsOrEmpty[V any](rows []V) []V {
	if rows == nil {
		return []V{}
	}
	return rows
}

// handleBackupStateRun triggers a platform state backup now.
func (s *Server) handleBackupStateRun(w http.ResponseWriter, r *http.Request) {
	if s.backups == nil {
		writeErr(w, http.StatusServiceUnavailable, "backups are not enabled on this server")
		return
	}
	// Detached context: the request is long gone while the backup runs.
	go func() { _ = s.backups.RunState(context.Background()) }()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "running"})
}

// handleBackupList lists one project's backups, newest first.
// Optional ?kind= and ?limit= narrow it down.
func (s *Server) handleBackupList(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "bad limit")
			return
		}
		limit = n
	}
	kind := r.URL.Query().Get("kind")
	switch kind {
	case "", store.BackupMySQL, store.BackupPostgres, store.BackupRedis, store.BackupVolume:
	default:
		writeErr(w, http.StatusBadRequest, "bad kind")
		return
	}
	rows, err := s.store.ProjectBackups(p.ID, kind, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, rowsOrEmpty(rows))
}

// handleBackupRun triggers a backup of every slot of one project now.
func (s *Server) handleBackupRun(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	if s.backups == nil {
		writeErr(w, http.StatusServiceUnavailable, "backups are not enabled on this server")
		return
	}
	if _, ok, err := backup.LoadConfig(s.store, s.secrets); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	} else if !ok {
		writeErr(w, http.StatusServiceUnavailable, "backup storage is not configured")
		return
	}
	// Detached context: the request is long gone while the backup runs.
	go func() { _ = s.backups.RunProject(context.Background(), p.ID) }()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "running"})
}

type restoreBody struct {
	// Database names the restore target for engine backups (""
	// restores into the tenant database). Ignored for volumes.
	Database string `json:"database"`
}

// handleBackupRestore loads one backup. Project backups need access to
// that project; state backups restore only via the stopped-server
// command, never the API.
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	if s.backups == nil {
		writeErr(w, http.StatusServiceUnavailable, "backups are not enabled on this server")
		return
	}
	bid, err := strconv.ParseInt(r.PathValue("bid"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad backup id")
		return
	}
	b, err := s.store.BackupByID(bid)
	if err != nil {
		writeErr(w, http.StatusNotFound, "backup not found")
		return
	}
	if b.ProjectID == nil {
		writeErr(w, http.StatusBadRequest, "state backups restore only via: phpship state-restore (server stopped)")
		return
	}
	u := userFrom(r)
	ok, err := s.store.CanAccess(u, *b.ProjectID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	if !ok {
		writeErr(w, http.StatusForbidden, "no access to this project")
		return
	}
	var body restoreBody
	if r.ContentLength != 0 && !decodeBody(w, r, &body) {
		return
	}
	// Synchronous: restores are rare and operator-driven, and the caller
	// needs the outcome (a 202 would leave them polling a row that never
	// changes: restores write no backup rows).
	done, err := s.backups.Restore(r.Context(), bid, body.Database)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, done)
}

// validateBackupSettings checks the backup half of a project update.
func validateBackupSettings(b *updateProjectBody, st *store.ProjectSettings) *string {
	if b.BackupSchedule != nil {
		if _, err := cron.Parse(*b.BackupSchedule); err != nil {
			msg := "bad backup_schedule: " + err.Error()
			return &msg
		}
		st.BackupSchedule = b.BackupSchedule
	}
	if b.BackupKeepDaily != nil {
		if *b.BackupKeepDaily < 0 || *b.BackupKeepDaily > 366 {
			msg := "backup_keep_daily must be 0..366"
			return &msg
		}
		st.BackupKeepDaily = b.BackupKeepDaily
	}
	if b.BackupKeepWeekly != nil {
		if *b.BackupKeepWeekly < 0 || *b.BackupKeepWeekly > 520 {
			msg := "backup_keep_weekly must be 0..520"
			return &msg
		}
		st.BackupKeepWeekly = b.BackupKeepWeekly
	}
	if b.BackupEnabled != nil {
		st.BackupEnabled = b.BackupEnabled
	}
	return nil
}
