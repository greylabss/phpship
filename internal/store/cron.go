package store

import (
	"database/sql"
	"time"
)

const cronSchema = `
CREATE TABLE IF NOT EXISTS cron_jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	schedule TEXT NOT NULL,
	command TEXT NOT NULL,
	timeout_secs INTEGER NOT NULL DEFAULT 300,
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	UNIQUE (project_id, name)
);
CREATE TABLE IF NOT EXISTS cron_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	job_id INTEGER NOT NULL REFERENCES cron_jobs(id) ON DELETE CASCADE,
	status TEXT NOT NULL,
	exit_code INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	output TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_cron_runs_job ON cron_runs(job_id);
CREATE TABLE IF NOT EXISTS workers (
	project_id INTEGER NOT NULL PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
	command TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	container TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL
);
`

// Run statuses for cron runs.
const (
	RunRunning = "running"
	RunSuccess = "success"
	RunFailed  = "failed"
	RunTimeout = "timeout"
)

// CronJob is a scheduled command on a project.
type CronJob struct {
	ID          int64     `json:"id"`
	ProjectID   int64     `json:"project_id"`
	Name        string    `json:"name"`
	Schedule    string    `json:"schedule"`
	Command     string    `json:"command"`
	TimeoutSecs int       `json:"timeout_secs"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
}

// CronRun is one execution of a job.
type CronRun struct {
	ID         int64     `json:"id"`
	JobID      int64     `json:"job_id"`
	Status     string    `json:"status"`
	ExitCode   int       `json:"exit_code"`
	DurationMs int64     `json:"duration_ms"`
	Output     string    `json:"output"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

// Worker is a project's long-running process type. One per project.
type Worker struct {
	ProjectID int64     `json:"project_id"`
	Command   string    `json:"command"`
	Enabled   bool      `json:"enabled"`
	Container string    `json:"container"`
	UpdatedAt time.Time `json:"updated_at"`
}

func scanJob(row interface {
	Scan(dest ...any) error
}, j *CronJob) error {
	var created string
	var enabled int
	if err := row.Scan(&j.ID, &j.ProjectID, &j.Name, &j.Schedule, &j.Command, &j.TimeoutSecs, &enabled, &created); err != nil {
		return err
	}
	j.Enabled = enabled != 0
	j.CreatedAt = scanTime(created)
	return nil
}

func scanRun(row interface {
	Scan(dest ...any) error
}, r *CronRun) error {
	var started, finished string
	if err := row.Scan(&r.ID, &r.JobID, &r.Status, &r.ExitCode, &r.DurationMs, &r.Output, &started, &finished); err != nil {
		return err
	}
	r.StartedAt = scanTime(started)
	r.FinishedAt = scanTime(finished)
	return nil
}

// CreateJob adds a cron job. Names are unique per project.
func (s *Store) CreateJob(projectID int64, name, schedule, command string, timeoutSecs int, enabled bool) (*CronJob, error) {
	res, err := s.db.Exec(`INSERT INTO cron_jobs(project_id, name, schedule, command, timeout_secs, enabled, created_at)
		VALUES(?,?,?,?,?,?,?)`, projectID, name, schedule, command, timeoutSecs, boolInt(enabled), now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &CronJob{ID: id, ProjectID: projectID, Name: name, Schedule: schedule,
		Command: command, TimeoutSecs: timeoutSecs, Enabled: enabled, CreatedAt: time.Now().UTC()}, nil
}

// Jobs lists a project's cron jobs.
func (s *Store) Jobs(projectID int64) ([]CronJob, error) {
	rows, err := s.db.Query(`SELECT id, project_id, name, schedule, command, timeout_secs, enabled, created_at
		FROM cron_jobs WHERE project_id = ? ORDER BY name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CronJob
	for rows.Next() {
		var j CronJob
		if err := scanJob(rows, &j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// JobByID fetches one job or sql.ErrNoRows.
func (s *Store) JobByID(id int64) (*CronJob, error) {
	j := &CronJob{}
	err := scanJob(s.db.QueryRow(`SELECT id, project_id, name, schedule, command, timeout_secs, enabled, created_at
		FROM cron_jobs WHERE id = ?`, id), j)
	if err != nil {
		return nil, err
	}
	return j, nil
}

// JobByName fetches one job by project + name or sql.ErrNoRows.
func (s *Store) JobByName(projectID int64, name string) (*CronJob, error) {
	j := &CronJob{}
	err := scanJob(s.db.QueryRow(`SELECT id, project_id, name, schedule, command, timeout_secs, enabled, created_at
		FROM cron_jobs WHERE project_id = ? AND name = ?`, projectID, name), j)
	if err != nil {
		return nil, err
	}
	return j, nil
}

// UpdateJob replaces a job's mutable fields.
func (s *Store) UpdateJob(id int64, name, schedule, command string, timeoutSecs int, enabled bool) error {
	_, err := s.db.Exec(`UPDATE cron_jobs SET name = ?, schedule = ?, command = ?, timeout_secs = ?, enabled = ? WHERE id = ?`,
		name, schedule, command, timeoutSecs, boolInt(enabled), id)
	return err
}

// DeleteJob removes a job and its runs.
func (s *Store) DeleteJob(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM cron_runs WHERE job_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM cron_jobs WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ClaimRun starts a run unless the job already has one running. It reports
// the new run id and whether the claim succeeded, and prunes old runs.
func (s *Store) ClaimRun(jobID int64, keep int) (int64, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM cron_runs WHERE job_id = ? AND status = ?`, jobID, RunRunning).Scan(&n); err != nil {
		return 0, false, err
	}
	if n > 0 {
		return 0, false, tx.Commit()
	}
	res, err := tx.Exec(`INSERT INTO cron_runs(job_id, status, started_at) VALUES(?,?,?)`, jobID, RunRunning, now())
	if err != nil {
		return 0, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, false, err
	}
	if keep > 0 {
		_, err = tx.Exec(`DELETE FROM cron_runs WHERE job_id = ? AND id NOT IN
			(SELECT id FROM cron_runs WHERE job_id = ? ORDER BY id DESC LIMIT ?)`, jobID, jobID, keep)
		if err != nil {
			return 0, false, err
		}
	}
	return id, true, tx.Commit()
}

// FinishRun records a run's outcome.
func (s *Store) FinishRun(runID int64, status string, exitCode int, durationMs int64, output string) error {
	_, err := s.db.Exec(`UPDATE cron_runs SET status = ?, exit_code = ?, duration_ms = ?, output = ?, finished_at = ? WHERE id = ?`,
		status, exitCode, durationMs, output, now(), runID)
	return err
}

// Runs lists a job's runs, newest first.
func (s *Store) Runs(jobID int64, limit int) ([]CronRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT id, job_id, status, exit_code, duration_ms, output, started_at, finished_at
		FROM cron_runs WHERE job_id = ? ORDER BY id DESC LIMIT ?`, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CronRun
	for rows.Next() {
		var r CronRun
		if err := scanRun(rows, &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LastRunStarted returns when a job last started, for scheduler watermarks.
func (s *Store) LastRunStarted(jobID int64) (time.Time, bool) {
	var started string
	err := s.db.QueryRow(`SELECT started_at FROM cron_runs WHERE job_id = ? ORDER BY id DESC LIMIT 1`, jobID).Scan(&started)
	if err != nil {
		return time.Time{}, false
	}
	return scanTime(started), true
}

// EnabledJobs lists every enabled job across projects, for the scheduler.
func (s *Store) EnabledJobs() ([]CronJob, error) {
	rows, err := s.db.Query(`SELECT id, project_id, name, schedule, command, timeout_secs, enabled, created_at
		FROM cron_jobs WHERE enabled = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CronJob
	for rows.Next() {
		var j CronJob
		if err := scanJob(rows, &j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// GetWorker returns a project's worker, or (nil, nil) when none is set.
func (s *Store) GetWorker(projectID int64) (*Worker, error) {
	w := &Worker{ProjectID: projectID}
	var updated string
	var enabled int
	err := s.db.QueryRow(`SELECT command, enabled, container, updated_at FROM workers WHERE project_id = ?`, projectID).
		Scan(&w.Command, &enabled, &w.Container, &updated)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	w.Enabled = enabled != 0
	w.UpdatedAt = scanTime(updated)
	return w, nil
}

// SetWorker creates or replaces a project's worker.
func (s *Store) SetWorker(projectID int64, command string, enabled bool) error {
	_, err := s.db.Exec(`INSERT INTO workers(project_id, command, enabled, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(project_id) DO UPDATE SET command = excluded.command, enabled = excluded.enabled,
		container = CASE WHEN excluded.enabled = 1 THEN container ELSE '' END, updated_at = excluded.updated_at`,
		projectID, command, boolInt(enabled), now())
	return err
}

// SetWorkerContainer records the running worker container.
func (s *Store) SetWorkerContainer(projectID int64, container string) error {
	_, err := s.db.Exec(`UPDATE workers SET container = ?, updated_at = ? WHERE project_id = ?`, container, now(), projectID)
	return err
}

// DeleteWorker removes a project's worker row.
func (s *Store) DeleteWorker(projectID int64) error {
	_, err := s.db.Exec(`DELETE FROM workers WHERE project_id = ?`, projectID)
	return err
}
