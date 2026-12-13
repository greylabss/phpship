package store

import (
	"database/sql"
	"fmt"
	"regexp"
	"time"
)

const secretsSchema = `
CREATE TABLE IF NOT EXISTS env_vars (
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (project_id, name)
);
CREATE TABLE IF NOT EXISTS secret_groups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS group_vars (
	group_id INTEGER NOT NULL REFERENCES secret_groups(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (group_id, name)
);
CREATE TABLE IF NOT EXISTS group_attachments (
	group_id INTEGER NOT NULL REFERENCES secret_groups(id) ON DELETE CASCADE,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	PRIMARY KEY (group_id, project_id)
);
CREATE TABLE IF NOT EXISTS audit_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at TEXT NOT NULL,
	user_id INTEGER NOT NULL DEFAULT 0,
	email TEXT NOT NULL DEFAULT '',
	action TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT ''
);
`

var (
	envNameRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	groupNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

// EnvVar is one project variable. Values stay ciphertext in the store and
// are never returned by name listings.
type EnvVar struct {
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SecretGroup is a named set of variables shared across projects.
type SecretGroup struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
}

// AuditEntry records one security-relevant change.
type AuditEntry struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	UserID    int64     `json:"user_id"`
	Email     string    `json:"email"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
}

func scanTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// EnvNames lists a project's variable names (never values).
func (s *Store) EnvNames(projectID int64) ([]EnvVar, error) {
	rows, err := s.db.Query(`SELECT name, updated_at FROM env_vars WHERE project_id = ? ORDER BY name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EnvVar
	for rows.Next() {
		var v EnvVar
		var updated string
		if err := rows.Scan(&v.Name, &updated); err != nil {
			return nil, err
		}
		v.UpdatedAt = scanTime(updated)
		out = append(out, v)
	}
	return out, rows.Err()
}

// SetEnvVar creates or replaces a project variable (value already encrypted).
func (s *Store) SetEnvVar(projectID int64, name, ciphertext string) error {
	if !envNameRe.MatchString(name) {
		return fmt.Errorf("bad variable name %q", name)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO env_vars(project_id, name, value, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(project_id, name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		projectID, name, ciphertext, now()); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteEnvVar removes a project variable, or returns sql.ErrNoRows.
func (s *Store) DeleteEnvVar(projectID int64, name string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM env_vars WHERE project_id = ? AND name = ?`, projectID, name)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID); err != nil {
		return err
	}
	return tx.Commit()
}

// ProjectEnvRaw returns a project's variables as name->ciphertext.
func (s *Store) ProjectEnvRaw(projectID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT name, value FROM env_vars WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, rows.Err()
}

// CreateGroup creates a secret group. Names are unique.
func (s *Store) CreateGroup(name, description string) (*SecretGroup, error) {
	if !groupNameRe.MatchString(name) {
		return nil, fmt.Errorf("bad group name %q", name)
	}
	res, err := s.db.Exec(`INSERT INTO secret_groups(name, description, created_at) VALUES(?,?,?)`,
		name, description, now())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &SecretGroup{ID: id, Name: name, Description: description, CreatedAt: time.Now().UTC()}, nil
}

func scanGroup(row interface {
	Scan(dest ...any) error
}, g *SecretGroup) error {
	var created string
	if err := row.Scan(&g.ID, &g.Name, &g.Description, &created); err != nil {
		return err
	}
	g.CreatedAt = scanTime(created)
	return nil
}

// Groups lists all secret groups.
func (s *Store) Groups() ([]SecretGroup, error) {
	rows, err := s.db.Query(`SELECT id, name, description, created_at FROM secret_groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecretGroup
	for rows.Next() {
		var g SecretGroup
		if err := scanGroup(rows, &g); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GroupByID fetches one group or sql.ErrNoRows.
func (s *Store) GroupByID(id int64) (*SecretGroup, error) {
	g := &SecretGroup{}
	err := scanGroup(s.db.QueryRow(`SELECT id, name, description, created_at FROM secret_groups WHERE id = ?`, id), g)
	if err != nil {
		return nil, err
	}
	return g, nil
}

// GroupByName fetches one group by name or sql.ErrNoRows.
func (s *Store) GroupByName(name string) (*SecretGroup, error) {
	g := &SecretGroup{}
	err := scanGroup(s.db.QueryRow(`SELECT id, name, description, created_at FROM secret_groups WHERE name = ?`, name), g)
	if err != nil {
		return nil, err
	}
	return g, nil
}

// DeleteGroup removes a group, its variables and attachments, and marks
// every attached project as needing a redeploy.
func (s *Store) DeleteGroup(id int64) error {
	attached, err := s.GroupProjects(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM group_vars WHERE group_id = ?`,
		`DELETE FROM group_attachments WHERE group_id = ?`,
		`DELETE FROM secret_groups WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, id); err != nil {
			return err
		}
	}
	for _, pid := range attached {
		if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, pid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetGroupVar creates or replaces a group variable and marks every attached
// project as needing a redeploy.
func (s *Store) SetGroupVar(groupID int64, name, ciphertext string) error {
	if !envNameRe.MatchString(name) {
		return fmt.Errorf("bad variable name %q", name)
	}
	attached, err := s.GroupProjects(groupID)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO group_vars(group_id, name, value, updated_at) VALUES(?,?,?,?)
		ON CONFLICT(group_id, name) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		groupID, name, ciphertext, now()); err != nil {
		return err
	}
	for _, pid := range attached {
		if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, pid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteGroupVar removes a group variable (sql.ErrNoRows when missing) and
// marks every attached project as needing a redeploy.
func (s *Store) DeleteGroupVar(groupID int64, name string) error {
	attached, err := s.GroupProjects(groupID)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM group_vars WHERE group_id = ? AND name = ?`, groupID, name)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	for _, pid := range attached {
		if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, pid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GroupVarNames lists a group's variable names (never values).
func (s *Store) GroupVarNames(groupID int64) ([]EnvVar, error) {
	rows, err := s.db.Query(`SELECT name, updated_at FROM group_vars WHERE group_id = ? ORDER BY name`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EnvVar
	for rows.Next() {
		var v EnvVar
		var updated string
		if err := rows.Scan(&v.Name, &updated); err != nil {
			return nil, err
		}
		v.UpdatedAt = scanTime(updated)
		out = append(out, v)
	}
	return out, rows.Err()
}

// GroupVarsRaw returns a group's variables as name->ciphertext.
func (s *Store) GroupVarsRaw(groupID int64) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT name, value FROM group_vars WHERE group_id = ?`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, rows.Err()
}

// AttachGroup attaches a group to a project. It reports whether the
// attachment is new; re-attaching is a no-op that changes nothing.
func (s *Store) AttachGroup(groupID, projectID int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT OR IGNORE INTO group_attachments(group_id, project_id, created_at) VALUES(?,?,?)`,
		groupID, projectID, now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, tx.Commit()
	}
	if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// DetachGroup removes an attachment (sql.ErrNoRows when absent) and marks
// the project as needing a redeploy.
func (s *Store) DetachGroup(groupID, projectID int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM group_attachments WHERE group_id = ? AND project_id = ?`, groupID, projectID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID); err != nil {
		return err
	}
	return tx.Commit()
}

// GroupProjects lists the projects a group is attached to.
func (s *Store) GroupProjects(groupID int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT project_id FROM group_attachments WHERE group_id = ? ORDER BY project_id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ProjectGroups lists a project's groups in attach order: a later attach
// wins when two groups set the same variable.
func (s *Store) ProjectGroups(projectID int64) ([]SecretGroup, error) {
	rows, err := s.db.Query(`SELECT g.id, g.name, g.description, g.created_at
		FROM secret_groups g JOIN group_attachments a ON a.group_id = g.id
		WHERE a.project_id = ? ORDER BY a.rowid`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecretGroup
	for rows.Next() {
		var g SecretGroup
		if err := scanGroup(rows, &g); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// MarkNeedsRedeploy flags a project whose effective env changed.
func (s *Store) MarkNeedsRedeploy(projectID int64) error {
	_, err := s.db.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID)
	return err
}

// Audit records a security-relevant change.
func (s *Store) Audit(userID int64, email, action, detail string) error {
	_, err := s.db.Exec(`INSERT INTO audit_log(created_at, user_id, email, action, detail) VALUES(?,?,?,?,?)`,
		now(), userID, email, action, detail)
	return err
}

// AuditList returns the newest entries first.
func (s *Store) AuditList(limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, created_at, user_id, email, action, detail FROM audit_log ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var created string
		if err := rows.Scan(&e.ID, &created, &e.UserID, &e.Email, &e.Action, &e.Detail); err != nil {
			return nil, err
		}
		e.CreatedAt = scanTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}
