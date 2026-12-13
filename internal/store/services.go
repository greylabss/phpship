package store

import (
	"database/sql"
	"time"
)

const servicesSchema = `
CREATE TABLE IF NOT EXISTS project_services (
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	engine TEXT NOT NULL,
	db_name TEXT NOT NULL,
	db_user TEXT NOT NULL,
	db_password TEXT NOT NULL,
	host TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (project_id, engine)
);
`

// Service is one provisioned data service (a MySQL database + user today,
// one row per engine per project tomorrow).
type Service struct {
	ProjectID  int64     `json:"project_id"`
	Engine     string    `json:"engine"`
	DBName     string    `json:"db_name"`
	DBUser     string    `json:"db_user"`
	DBPassword string    `json:"-"`
	Host       string    `json:"host"`
	CreatedAt  time.Time `json:"created_at"`
}

func scanService(row interface {
	Scan(dest ...any) error
}, s *Service) error {
	var created string
	if err := row.Scan(&s.ProjectID, &s.Engine, &s.DBName, &s.DBUser, &s.DBPassword, &s.Host, &created); err != nil {
		return err
	}
	s.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return nil
}

// CreateService records a provisioned service and flags a redeploy.
func (s *Store) CreateService(projectID int64, engine, dbName, dbUser, ctPassword, host string) (*Service, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO project_services(project_id, engine, db_name, db_user, db_password, host, created_at)
		VALUES(?,?,?,?,?,?,?)`, projectID, engine, dbName, dbUser, ctPassword, host, now()); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Service{ProjectID: projectID, Engine: engine, DBName: dbName, DBUser: dbUser,
		DBPassword: ctPassword, Host: host, CreatedAt: time.Now().UTC()}, nil
}

// Service fetches one service or sql.ErrNoRows.
func (s *Store) Service(projectID int64, engine string) (*Service, error) {
	svc := &Service{}
	err := scanService(s.db.QueryRow(`SELECT project_id, engine, db_name, db_user, db_password, host, created_at
		FROM project_services WHERE project_id = ? AND engine = ?`, projectID, engine), svc)
	if err != nil {
		return nil, err
	}
	return svc, nil
}

// Services lists a project's provisioned services.
func (s *Store) Services(projectID int64) ([]Service, error) {
	rows, err := s.db.Query(`SELECT project_id, engine, db_name, db_user, db_password, host, created_at
		FROM project_services WHERE project_id = ? ORDER BY engine`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Service
	for rows.Next() {
		var svc Service
		if err := scanService(rows, &svc); err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, rows.Err()
}

// ServicesByEngine lists every project's services for one engine.
func (s *Store) ServicesByEngine(engine string) ([]Service, error) {
	rows, err := s.db.Query(`SELECT project_id, engine, db_name, db_user, db_password, host, created_at
		FROM project_services WHERE engine = ? ORDER BY project_id`, engine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Service
	for rows.Next() {
		var svc Service
		if err := scanService(rows, &svc); err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, rows.Err()
}

// SetServicePassword replaces a service password (already encrypted) and
// flags a redeploy. Returns sql.ErrNoRows when the service is missing.
func (s *Store) SetServicePassword(projectID int64, engine, ctPassword string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE project_services SET db_password = ? WHERE project_id = ? AND engine = ?`,
		ctPassword, projectID, engine)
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

// DeleteService removes a service row and flags a redeploy. Missing rows are
// a no-op so drops stay idempotent.
func (s *Store) DeleteService(projectID int64, engine string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM project_services WHERE project_id = ? AND engine = ?`, projectID, engine); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE projects SET needs_redeploy = 1 WHERE id = ?`, projectID); err != nil {
		return err
	}
	return tx.Commit()
}
