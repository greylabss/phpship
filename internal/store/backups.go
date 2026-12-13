package store

import (
	"database/sql"
	"time"
)

// Backup kinds: one row per backed-up item.
const (
	BackupMySQL    = "mysql"
	BackupPostgres = "postgres"
	BackupRedis    = "redis"
	BackupVolume   = "volume"
	BackupState    = "state"
)

// Backup statuses.
const (
	BackupRunning = "running"
	BackupSuccess = "success"
	BackupFailed  = "failed"
)

const backupsSchema = `
CREATE TABLE IF NOT EXISTS backups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NULL REFERENCES projects(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	object_key TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	checksum TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_backups_project_kind ON backups(project_id, kind);
`

// Backup records one backed-up item. ProjectID is nil for platform-wide
// state backups.
type Backup struct {
	ID        int64  `json:"id"`
	ProjectID *int64 `json:"project_id"`
	Kind      string `json:"kind"`
	ObjectKey string `json:"object_key"`
	SizeBytes int64  `json:"size_bytes"`
	Checksum  string `json:"checksum"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	DurationMs int64     `json:"duration_ms"`
	CreatedAt time.Time `json:"created_at"`
}

func scanBackup(row interface{ Scan(dest ...any) error }, b *Backup) error {
	var pid sql.NullInt64
	var created string
	if err := row.Scan(&b.ID, &pid, &b.Kind, &b.ObjectKey, &b.SizeBytes,
		&b.Checksum, &b.Status, &b.DurationMs, &b.Error, &created); err != nil {
		return err
	}
	if pid.Valid {
		v := pid.Int64
		b.ProjectID = &v
	}
	b.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return nil
}

// CreateBackup starts a backup row with status running.
func (s *Store) CreateBackup(projectID *int64, kind string) (*Backup, error) {
	var pid any
	if projectID != nil {
		pid = *projectID
	}
	res, err := s.db.Exec(`INSERT INTO backups(project_id, kind, status, created_at) VALUES(?,?,?,?)`,
		pid, kind, BackupRunning, now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.BackupByID(id)
}

// FinishBackup records a backup outcome. objectKey/size/checksum describe
// the stored blob (empty when nothing was stored).
func (s *Store) FinishBackup(id int64, status, objectKey string, size int64, checksum string, durationMs int64, errMsg string) error {
	_, err := s.db.Exec(`UPDATE backups SET status = ?, object_key = ?, size_bytes = ?,
		checksum = ?, duration_ms = ?, error = ? WHERE id = ?`,
		status, objectKey, size, checksum, durationMs, errMsg, id)
	return err
}

// FailStaleRunning marks running rows started before cutoff as failed
// (a crash mid-backup must not wedge the schedule). It returns the count.
func (s *Store) FailStaleRunning(cutoff time.Time) (int64, error) {
	res, err := s.db.Exec(`UPDATE backups SET status = ?, error = ? WHERE status = ? AND created_at < ?`,
		BackupFailed, "interrupted (platform restarted mid-backup)", BackupRunning, cutoff.Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) BackupByID(id int64) (*Backup, error) {
	b := &Backup{}
	err := scanBackup(s.db.QueryRow(`SELECT id, project_id, kind, object_key, size_bytes,
		checksum, status, duration_ms, error, created_at FROM backups WHERE id = ?`, id), b)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// ProjectBackups lists one project's backups, newest first. kind "" lists
// every kind. limit <= 0 means all rows.
func (s *Store) ProjectBackups(projectID int64, kind string, limit int) ([]Backup, error) {
	q := `SELECT id, project_id, kind, object_key, size_bytes,
		checksum, status, duration_ms, error, created_at FROM backups WHERE project_id = ?`
	args := []any{projectID}
	if kind != "" {
		q += ` AND kind = ?`
		args = append(args, kind)
	}
	q += ` ORDER BY id DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return s.queryBackups(q, args...)
}

// StateBackups lists platform-wide backups, newest first.
func (s *Store) StateBackups(limit int) ([]Backup, error) {
	q := `SELECT id, project_id, kind, object_key, size_bytes,
		checksum, status, duration_ms, error, created_at FROM backups
		WHERE project_id IS NULL ORDER BY id DESC`
	if limit > 0 {
		q += ` LIMIT ?`
		return s.queryBackups(q, limit)
	}
	return s.queryBackups(q)
}

// LatestBackup returns the newest non-running backup for one slot, or
// sql.ErrNoRows when the slot never finished. projectID nil = state slot.
func (s *Store) LatestBackup(projectID *int64, kind string) (*Backup, error) {
	q := `SELECT id, project_id, kind, object_key, size_bytes,
		checksum, status, duration_ms, error, created_at FROM backups
		WHERE kind = ? AND status != ?`
	args := []any{kind, BackupRunning}
	if projectID == nil {
		q += ` AND project_id IS NULL`
	} else {
		q += ` AND project_id = ?`
		args = append(args, *projectID)
	}
	q += ` ORDER BY id DESC LIMIT 1`
	b := &Backup{}
	if err := scanBackup(s.db.QueryRow(q, args...), b); err != nil {
		return nil, err
	}
	return b, nil
}

// DeleteBackup removes one backup row. The caller deletes the stored
// object first; rows without objects (failed runs) just vanish.
func (s *Store) DeleteBackup(id int64) error {
	_, err := s.db.Exec(`DELETE FROM backups WHERE id = ?`, id)
	return err
}

// SetBackupCreatedAt rewrites a row's timestamp. Tests use it to age rows
// for retention; operators could use it to re-date an imported backup.
func (s *Store) SetBackupCreatedAt(id int64, t time.Time) error {
	_, err := s.db.Exec(`UPDATE backups SET created_at = ? WHERE id = ?`, t.Format(time.RFC3339Nano), id)
	return err
}

func (s *Store) queryBackups(q string, args ...any) ([]Backup, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Backup
	for rows.Next() {
		var b Backup
		if err := scanBackup(rows, &b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
