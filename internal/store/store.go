// Package store persists platform state in SQLite behind an interface so a
// future Postgres implementation is a new type, not a rewrite.
package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL UNIQUE,
	pass_hash TEXT NOT NULL,
	role TEXT NOT NULL DEFAULT 'member',
	all_projects INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS user_grants (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	PRIMARY KEY (user_id, project_id)
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash BLOB NOT NULL PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	csrf_token TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS api_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash BLOB NOT NULL UNIQUE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	slug TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL,
	repo_url TEXT NOT NULL,
	branch TEXT NOT NULL DEFAULT 'main',
	prod_sha TEXT NOT NULL DEFAULT '',
	webhook_secret TEXT NOT NULL DEFAULT '',
	migrate_command TEXT NOT NULL DEFAULT '',
	cpu_limit TEXT NOT NULL DEFAULT '',
	memory_limit TEXT NOT NULL DEFAULT '',
	storage_path TEXT NOT NULL DEFAULT '',
	backup_enabled INTEGER NOT NULL DEFAULT 1,
	backup_schedule TEXT NOT NULL DEFAULT '0 2 * * *',
	backup_keep_daily INTEGER NOT NULL DEFAULT 7,
	backup_keep_weekly INTEGER NOT NULL DEFAULT 4,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS deployments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	sha TEXT NOT NULL,
	branch TEXT NOT NULL,
	status TEXT NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	production INTEGER NOT NULL DEFAULT 0,
	container TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_deployments_project ON deployments(project_id);
`

type User struct {
	ID          int64
	Email       string
	PassHash    string
	Role        string // admin | member
	AllProjects bool
}

type Project struct {
	ID            int64     `json:"id"`
	Slug          string    `json:"slug"`
	Name          string    `json:"name"`
	RepoURL       string    `json:"repo_url"`
	Branch        string    `json:"branch"`
	ProdSHA       string    `json:"prod_sha"`
	CreatedAt     time.Time `json:"created_at"`
	NeedsRedeploy bool      `json:"needs_redeploy"`
	// MigrateCommand runs in the new container before the route flips.
	// Empty disables the migrations step.
	MigrateCommand string `json:"migrate_command"`
	// CPULimit and MemoryLimit are docker --cpus/--memory values for app
	// containers. Empty means the server default.
	CPULimit    string `json:"cpu_limit"`
	MemoryLimit string `json:"memory_limit"`
	// StoragePath is the container path for the project's persistent
	// volume (Laravel storage/). Empty means no volume.
	StoragePath string `json:"storage_path"`
	// Backup schedule and retention (GFS-lite: keep_daily daily
	// copies plus keep_weekly weekly ones).
	BackupEnabled    bool   `json:"backup_enabled"`
	BackupSchedule   string `json:"backup_schedule"`
	BackupKeepDaily  int    `json:"backup_keep_daily"`
	BackupKeepWeekly int    `json:"backup_keep_weekly"`
	// WebhookSecret signs GitHub deliveries. Never serialized; shown once at creation.
	WebhookSecret string `json:"-"`
}

type Deployment struct {
	ID         int64     `json:"id"`
	ProjectID  int64     `json:"project_id"`
	SHA        string    `json:"sha"`
	Branch     string    `json:"branch"`
	Status     string    `json:"status"`
	DurationMs int64     `json:"duration_ms"`
	Error      string    `json:"error"`
	Production bool      `json:"production"`
	Container  string    `json:"container"`
	Port       int       `json:"port"`
	CreatedAt  time.Time `json:"created_at"`
}

type Session struct {
	UserID    int64
	CSRFToken string
	ExpiresAt time.Time
}

type APIToken struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"-"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Statuses for deployments.
const (
	StatusQueued     = "queued"
	StatusBuilding   = "building"
	StatusDeploying  = "deploying"
	StatusReady      = "ready"
	StatusFailed     = "failed"
	StatusSuperseded = "superseded"
	StatusStopped    = "stopped"
)

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(secretsSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(servicesSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(cronSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(settingsSchema); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(backupsSchema); err != nil {
		db.Close()
		return nil, err
	}
	// Best-effort migrations for databases created before these columns existed.
	for _, col := range []string{
		`ALTER TABLE deployments ADD COLUMN container TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE deployments ADD COLUMN port INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE projects ADD COLUMN webhook_secret TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN needs_redeploy INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE projects ADD COLUMN migrate_command TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN cpu_limit TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN memory_limit TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN storage_path TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE projects ADD COLUMN backup_enabled INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE projects ADD COLUMN backup_schedule TEXT NOT NULL DEFAULT '0 2 * * *'`,
		`ALTER TABLE projects ADD COLUMN backup_keep_daily INTEGER NOT NULL DEFAULT 7`,
		`ALTER TABLE projects ADD COLUMN backup_keep_weekly INTEGER NOT NULL DEFAULT 4`,
	} {
		_, _ = db.Exec(col) // fails if the column already exists; that is fine
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Snapshot writes a transactionally-consistent copy of the database to
// path (SQLite VACUUM INTO). State backups snapshot the live database
// without stopping the server.
func (s *Store) Snapshot(path string) error {
	_, err := s.db.Exec(`VACUUM INTO '` + strings.ReplaceAll(path, `'`, `''`) + `'`)
	return err
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (s *Store) UserCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(email, passHash, role string, allProjects bool, projectIDs []int64) (*User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO users(email, pass_hash, role, all_projects, created_at) VALUES(?,?,?,?,?)`,
		email, passHash, role, boolInt(allProjects), now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	for _, pid := range projectIDs {
		if _, err := tx.Exec(`INSERT INTO user_grants(user_id, project_id) VALUES(?,?)`, id, pid); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &User{ID: id, Email: email, PassHash: passHash, Role: role, AllProjects: allProjects}, nil
}

func (s *Store) UserByEmail(email string) (*User, error) {
	u := &User{}
	var all int
	err := s.db.QueryRow(`SELECT id, email, pass_hash, role, all_projects FROM users WHERE email = ?`, email).
		Scan(&u.ID, &u.Email, &u.PassHash, &u.Role, &all)
	if err != nil {
		return nil, err
	}
	u.AllProjects = all != 0
	return u, nil
}

func (s *Store) UserByID(id int64) (*User, error) {
	u := &User{}
	var all int
	err := s.db.QueryRow(`SELECT id, email, pass_hash, role, all_projects FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Email, &u.PassHash, &u.Role, &all)
	if err != nil {
		return nil, err
	}
	u.AllProjects = all != 0
	return u, nil
}

func (s *Store) SetPassword(userID int64, passHash string) error {
	_, err := s.db.Exec(`UPDATE users SET pass_hash = ? WHERE id = ?`, passHash, userID)
	return err
}

func (s *Store) DeleteUser(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, userID)
	return err
}

func (s *Store) AdminCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n)
	return n, err
}

func (s *Store) Grants(userID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT project_id FROM user_grants WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var pid int64
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

// CanAccess reports whether the user may act on the project.
func (s *Store) CanAccess(u *User, projectID int64) (bool, error) {
	if u.Role == "admin" || u.AllProjects {
		return true, nil
	}
	grants, err := s.Grants(u.ID)
	if err != nil {
		return false, err
	}
	for _, g := range grants {
		if g == projectID {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) CreateSession(tokenHash []byte, userID int64, csrf string, expires time.Time) error {
	_, err := s.db.Exec(`INSERT INTO sessions(token_hash, user_id, csrf_token, expires_at, created_at) VALUES(?,?,?,?,?)`,
		tokenHash, userID, csrf, expires.UTC().Format(time.RFC3339Nano), now())
	return err
}

func (s *Store) SessionByToken(tokenHash []byte) (*Session, error) {
	sess := &Session{}
	var exp string
	err := s.db.QueryRow(`SELECT user_id, csrf_token, expires_at FROM sessions WHERE token_hash = ?`, tokenHash).
		Scan(&sess.UserID, &sess.CSRFToken, &exp)
	if err != nil {
		return nil, err
	}
	sess.ExpiresAt, err = time.Parse(time.RFC3339Nano, exp)
	if err != nil {
		return nil, err
	}
	if time.Now().After(sess.ExpiresAt) {
		s.DeleteSession(tokenHash)
		return nil, sql.ErrNoRows
	}
	return sess, nil
}

func (s *Store) DeleteSession(tokenHash []byte) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *Store) DeleteUserSessions(userID int64) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (s *Store) CreateAPIToken(tokenHash []byte, userID int64, name string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO api_tokens(token_hash, user_id, name, created_at) VALUES(?,?,?,?)`,
		tokenHash, userID, name, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) APITokenUser(tokenHash []byte) (int64, error) {
	var uid int64
	err := s.db.QueryRow(`SELECT user_id FROM api_tokens WHERE token_hash = ?`, tokenHash).Scan(&uid)
	return uid, err
}

func (s *Store) DeleteAPIToken(id, userID int64) error {
	_, err := s.db.Exec(`DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// APITokens lists a user's tokens (hashes stay in the database).
func (s *Store) APITokens(userID int64) ([]APIToken, error) {
	rows, err := s.db.Query(`SELECT id, user_id, name, created_at FROM api_tokens
		WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		var created string
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &created); err != nil {
			return nil, err
		}
		t.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CreateProject(slug, name, repoURL, branch string) (*Project, error) {
	if branch == "" {
		branch = "main"
	}
	secret, err := randomSecret(32)
	if err != nil {
		return nil, err
	}
	res, err := s.db.Exec(`INSERT INTO projects(slug, name, repo_url, branch, webhook_secret, created_at) VALUES(?,?,?,?,?,?)`,
		slug, name, repoURL, branch, secret, now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	// Re-read so column defaults (backup schedule, retention, ...) are set.
	return s.ProjectByID(id)
}

// randomSecret returns n random bytes as hex.
func randomSecret(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// DeleteProject removes a project and all its deployments and grants.
// Container and image cleanup is the caller's job; FK cascades are not
// relied on because SQLite leaves them off unless every connection opts in.
func (s *Store) DeleteProject(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM deployments WHERE project_id = ?`,
		`DELETE FROM user_grants WHERE project_id = ?`,
		`DELETE FROM env_vars WHERE project_id = ?`,
		`DELETE FROM group_attachments WHERE project_id = ?`,
		`DELETE FROM project_services WHERE project_id = ?`,
		`DELETE FROM cron_runs WHERE job_id IN (SELECT id FROM cron_jobs WHERE project_id = ?)`,
		`DELETE FROM cron_jobs WHERE project_id = ?`,
		`DELETE FROM workers WHERE project_id = ?`,
		`DELETE FROM projects WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scanProject(rows interface {
	Scan(dest ...any) error
}, p *Project) error {
	var created string
	var needs, benabled int
	if err := rows.Scan(&p.ID, &p.Slug, &p.Name, &p.RepoURL, &p.Branch, &p.ProdSHA, &p.WebhookSecret, &needs,
		&p.MigrateCommand, &p.CPULimit, &p.MemoryLimit, &p.StoragePath,
		&benabled, &p.BackupSchedule, &p.BackupKeepDaily, &p.BackupKeepWeekly, &created); err != nil {
		return err
	}
	p.NeedsRedeploy = needs != 0
	p.BackupEnabled = benabled != 0
	p.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return nil
}

func (s *Store) Projects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT id, slug, name, repo_url, branch, prod_sha, webhook_secret, needs_redeploy, migrate_command, cpu_limit, memory_limit, storage_path, backup_enabled, backup_schedule, backup_keep_daily, backup_keep_weekly, created_at FROM projects ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		if err := scanProject(rows, &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) ProjectByID(id int64) (*Project, error) {
	p := &Project{}
	err := scanProject(s.db.QueryRow(`SELECT id, slug, name, repo_url, branch, prod_sha, webhook_secret, needs_redeploy, migrate_command, cpu_limit, memory_limit, storage_path, backup_enabled, backup_schedule, backup_keep_daily, backup_keep_weekly, created_at FROM projects WHERE id = ?`, id), p)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) ProjectBySlug(slug string) (*Project, error) {
	p := &Project{}
	err := scanProject(s.db.QueryRow(`SELECT id, slug, name, repo_url, branch, prod_sha, webhook_secret, needs_redeploy, migrate_command, cpu_limit, memory_limit, storage_path, backup_enabled, backup_schedule, backup_keep_daily, backup_keep_weekly, created_at FROM projects WHERE slug = ?`, slug), p)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) SetProdSHA(projectID int64, sha string) error {
	_, err := s.db.Exec(`UPDATE projects SET prod_sha = ? WHERE id = ?`, sha, projectID)
	return err
}

// ProjectSettings carries optional project updates: nil leaves a field
// untouched, a pointer (even to "") replaces it.
type ProjectSettings struct {
	MigrateCommand   *string
	CPULimit         *string
	MemoryLimit      *string
	StoragePath      *string
	BackupEnabled    *bool
	BackupSchedule   *string
	BackupKeepDaily  *int
	BackupKeepWeekly *int
}

// UpdateProjectSettings applies the set fields and returns the project.
func (s *Store) UpdateProjectSettings(id int64, st ProjectSettings) (*Project, error) {
	var sets []string
	var args []any
	if st.MigrateCommand != nil {
		sets, args = append(sets, "migrate_command = ?"), append(args, *st.MigrateCommand)
	}
	if st.CPULimit != nil {
		sets, args = append(sets, "cpu_limit = ?"), append(args, *st.CPULimit)
	}
	if st.MemoryLimit != nil {
		sets, args = append(sets, "memory_limit = ?"), append(args, *st.MemoryLimit)
	}
	if st.StoragePath != nil {
		sets, args = append(sets, "storage_path = ?"), append(args, *st.StoragePath)
	}
	if st.BackupEnabled != nil {
		v := 0
		if *st.BackupEnabled {
			v = 1
		}
		sets, args = append(sets, "backup_enabled = ?"), append(args, v)
	}
	if st.BackupSchedule != nil {
		sets, args = append(sets, "backup_schedule = ?"), append(args, *st.BackupSchedule)
	}
	if st.BackupKeepDaily != nil {
		sets, args = append(sets, "backup_keep_daily = ?"), append(args, *st.BackupKeepDaily)
	}
	if st.BackupKeepWeekly != nil {
		sets, args = append(sets, "backup_keep_weekly = ?"), append(args, *st.BackupKeepWeekly)
	}
	if len(sets) == 0 {
		return s.ProjectByID(id)
	}
	args = append(args, id)
	if _, err := s.db.Exec(`UPDATE projects SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...); err != nil {
		return nil, err
	}
	return s.ProjectByID(id)
}

// SetStoragePath records the container path for the project's persistent
// volume. The deploy pipeline calls it when it detects a layout it knows.
func (s *Store) SetStoragePath(id int64, path string) error {
	_, err := s.db.Exec(`UPDATE projects SET storage_path = ? WHERE id = ?`, path, id)
	return err
}

func (s *Store) CreateDeployment(projectID int64, sha, branch, status string) (*Deployment, error) {
	res, err := s.db.Exec(`INSERT INTO deployments(project_id, sha, branch, status, created_at) VALUES(?,?,?,?,?)`,
		projectID, sha, branch, status, now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &Deployment{ID: id, ProjectID: projectID, SHA: sha, Branch: branch, Status: status}, nil
}

func (s *Store) Deployments(projectID int64, limit int) ([]Deployment, error) {
	rows, err := s.db.Query(`SELECT id, sha, branch, status, duration_ms, error, production, container, port, created_at
		FROM deployments WHERE project_id = ? ORDER BY id DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Deployment
	for rows.Next() {
		var d Deployment
		var created string
		var prod int
		d.ProjectID = projectID
		if err := rows.Scan(&d.ID, &d.SHA, &d.Branch, &d.Status, &d.DurationMs, &d.Error, &prod, &d.Container, &d.Port, &created); err != nil {
			return nil, err
		}
		d.Production = prod != 0
		d.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SetDeploymentStatus(id int64, status, errMsg string, durationMs int64) error {
	_, err := s.db.Exec(`UPDATE deployments SET status = ?, error = ?, duration_ms = ? WHERE id = ?`,
		status, errMsg, durationMs, id)
	return err
}

func (s *Store) DeploymentByID(id int64) (*Deployment, error) {
	d := &Deployment{}
	var created string
	var prod int
	err := s.db.QueryRow(`SELECT id, project_id, sha, branch, status, duration_ms, error, production, container, port, created_at
		FROM deployments WHERE id = ?`, id).
		Scan(&d.ID, &d.ProjectID, &d.SHA, &d.Branch, &d.Status, &d.DurationMs, &d.Error, &prod, &d.Container, &d.Port, &created)
	if err != nil {
		return nil, err
	}
	d.Production = prod != 0
	d.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return d, nil
}

func (s *Store) SetDeploymentRuntime(id int64, container string, port int) error {
	_, err := s.db.Exec(`UPDATE deployments SET container = ?, port = ? WHERE id = ?`, container, port, id)
	return err
}

// ProductionDeployment returns the current production deployment for a project,
// or sql.ErrNoRows when the project has no live deployment.
func (s *Store) ProductionDeployment(projectID int64) (*Deployment, error) {
	d := &Deployment{ProjectID: projectID}
	var created string
	var prod int
	err := s.db.QueryRow(`SELECT id, sha, branch, status, duration_ms, error, production, container, port, created_at
		FROM deployments WHERE project_id = ? AND production = 1`, projectID).
		Scan(&d.ID, &d.SHA, &d.Branch, &d.Status, &d.DurationMs, &d.Error, &prod, &d.Container, &d.Port, &created)
	if err != nil {
		return nil, err
	}
	d.Production = prod != 0
	d.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return d, nil
}

func (s *Store) MarkProduction(projectID, deploymentID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE deployments SET production = 0 WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	var sha string
	if err := tx.QueryRow(`SELECT sha FROM deployments WHERE id = ? AND project_id = ?`, deploymentID, projectID).Scan(&sha); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE deployments SET production = 1, status = ? WHERE id = ?`, StatusReady, deploymentID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE projects SET prod_sha = ?, needs_redeploy = 0 WHERE id = ?`, sha, projectID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetDeploymentSHA records the resolved commit after cloning.
func (s *Store) SetDeploymentSHA(id int64, sha string) error {
	_, err := s.db.Exec(`UPDATE deployments SET sha = ? WHERE id = ?`, sha, id)
	return err
}

// StopDeployment marks a deployment stopped and clears its live slot.
func (s *Store) StopDeployment(id int64) error {
	_, err := s.db.Exec(`UPDATE deployments SET status = ?, production = 0, container = '', port = 0 WHERE id = ?`,
		StatusStopped, id)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
