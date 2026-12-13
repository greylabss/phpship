package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"phpship/internal/store"
)

func (s *Server) registerProjectRoutes(m *http.ServeMux) {
	m.HandleFunc("PUT /api/projects/{id}", s.withUser(s.handleUpdateProject))
}

// updateProjectBody sets project settings; nil leaves a field untouched,
// a pointer (even to "") replaces it.
type updateProjectBody struct {
	MigrateCommand   *string `json:"migrate_command"`
	CPULimit         *string `json:"cpu_limit"`
	MemoryLimit      *string `json:"memory_limit"`
	StoragePath      *string `json:"storage_path"`
	BackupEnabled    *bool   `json:"backup_enabled"`
	BackupSchedule   *string `json:"backup_schedule"`
	BackupKeepDaily  *int    `json:"backup_keep_daily"`
	BackupKeepWeekly *int    `json:"backup_keep_weekly"`
}

// handleUpdateProject changes a project's migrations command, resource
// limits and storage mount. Members with access may edit their projects,
// like env vars and cron jobs.
func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	p := s.projectFor(w, r)
	if p == nil {
		return
	}
	var b updateProjectBody
	if !decodeBody(w, r, &b) {
		return
	}
	st := store.ProjectSettings{}
	if b.MigrateCommand != nil {
		cmd := strings.TrimSpace(*b.MigrateCommand)
		if len(cmd) > 2048 {
			writeErr(w, http.StatusBadRequest, "migrate_command too long (max 2048 chars)")
			return
		}
		st.MigrateCommand = &cmd
	}
	if b.CPULimit != nil {
		v := strings.TrimSpace(*b.CPULimit)
		if v != "" && !validCPUs(v) {
			writeErr(w, http.StatusBadRequest, `cpu_limit must be a positive number like "1.5"`)
			return
		}
		st.CPULimit = &v
	}
	if b.MemoryLimit != nil {
		v := strings.TrimSpace(*b.MemoryLimit)
		if v != "" && !validMemory(v) {
			writeErr(w, http.StatusBadRequest, `memory_limit must be bytes or a b/k/m/g value like "512m"`)
			return
		}
		st.MemoryLimit = &v
	}
	if b.StoragePath != nil {
		v := strings.TrimSpace(*b.StoragePath)
		if v != "" && !validStoragePath(v) {
			writeErr(w, http.StatusBadRequest, "storage_path must be an absolute path without ':' (and not /)")
			return
		}
		st.StoragePath = &v
	}
	if msg := validateBackupSettings(&b, &st); msg != nil {
		writeErr(w, http.StatusBadRequest, *msg)
		return
	}
	updated, err := s.store.UpdateProjectSettings(p.ID, st)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

var (
	memRe = regexp.MustCompile(`^[0-9]+[bBkKmMgG]?$`)
	cpuRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

// validCPUs accepts docker --cpus values: a positive decimal number.
func validCPUs(v string) bool {
	if !cpuRe.MatchString(v) {
		return false
	}
	f, _ := strconv.ParseFloat(v, 64)
	return f > 0
}

// validMemory accepts docker --memory values: a positive byte count with
// an optional single b/k/m/g suffix.
func validMemory(v string) bool {
	if !memRe.MatchString(v) {
		return false
	}
	n, _ := strconv.ParseInt(strings.TrimRight(v, "bBkKmMgG"), 10, 64)
	return n > 0
}

// validStoragePath accepts absolute container paths that survive the
// volume "name:path" syntax. "/" itself would shadow the whole image.
func validStoragePath(v string) bool {
	return strings.HasPrefix(v, "/") && v != "/" && !strings.Contains(v, ":")
}
