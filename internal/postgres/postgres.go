// Package postgres provisions one isolated database + role per project on
// a shared Postgres server. The platform owns the server container and
// starts it lazily: the first provision creates the network, volume and
// container.
package postgres

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"phpship/internal/engine"
	"phpship/internal/secret"
	"phpship/internal/store"
)

const (
	// Engine is the services API name for Postgres.
	Engine        = "postgres"
	ContainerName = "phpship-postgres"
	VolumeName    = "phpship-postgres-data"
	Image         = "postgres:17"
	// Host is the DNS name app containers use on the private network.
	Host = "phpship-postgres"
	Port = 5432
)

// Manager runs the shared server container and issues SQL against it.
type Manager struct {
	Store        *store.Store
	Box          *secret.Box
	RootPassword string
	// Docker is the docker binary, default "docker".
	Docker string
	// ReadyTimeout caps the wait for a (re)started server. Default 120s.
	ReadyTimeout time.Duration
	// ReadyInterval paces readiness probes. Default 1s.
	ReadyInterval time.Duration
}

func (m *Manager) bin() string {
	if m.Docker != "" {
		return m.Docker
	}
	return "docker"
}

func (m *Manager) timeout() time.Duration {
	if m.ReadyTimeout > 0 {
		return m.ReadyTimeout
	}
	return 120 * time.Second
}

func (m *Manager) interval() time.Duration {
	if m.ReadyInterval > 0 {
		return m.ReadyInterval
	}
	return time.Second
}

// Provision creates an isolated database + role for a project. The role
// owns its database, which covers all rights inside it.
func (m *Manager) Provision(ctx context.Context, projectID int64, slug string) (*store.Service, error) {
	if _, err := m.Store.Service(projectID, Engine); err == nil {
		return nil, engine.ErrExists
	}
	conn, err := m.ensure(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())
	name, role := DBName(projectID, slug), DBRole(projectID, slug)
	pw, err := engine.RandomPassword(24)
	if err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE ROLE "%s" LOGIN PASSWORD '%s'`, role, pw),
		fmt.Sprintf(`CREATE DATABASE "%s" OWNER "%s"`, name, role),
		// New databases grant CONNECT to PUBLIC; lock this one to
		// its owner (the explicit grant is needed: the owner's
		// default CONNECT comes via PUBLIC too).
		fmt.Sprintf(`REVOKE CONNECT ON DATABASE "%s" FROM PUBLIC`, name),
		fmt.Sprintf(`GRANT CONNECT ON DATABASE "%s" TO "%s"`, name, role),
	} {
		if _, err := conn.Exec(ctx, stmt); err != nil {
			// Best-effort rollback of the partial tenant.
			_, _ = conn.Exec(ctx, fmt.Sprintf(`DROP DATABASE IF EXISTS "%s"`, name))
			_, _ = conn.Exec(ctx, fmt.Sprintf(`DROP ROLE IF EXISTS "%s"`, role))
			return nil, fmt.Errorf("provision: %v", err)
		}
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return nil, err
	}
	return m.Store.CreateService(projectID, Engine, name, role, ct, Host)
}

// Drop removes a tenant's database and role, then its row. Missing
// database objects are ignored so drops stay idempotent. Scratch
// restores create databases owned by the tenant role, and a role that
// owns anything cannot go away, so every database the role owns is
// dropped first (connections to each are terminated).
func (m *Manager) Drop(ctx context.Context, svc *store.Service) error {
	conn, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	owned := []string{svc.DBName}
	rows, err := conn.Query(ctx,
		`SELECT datname FROM pg_database WHERE pg_get_userbyid(datdba) = $1`, svc.DBUser)
	if err == nil {
		owned = nil
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err == nil && d != "postgres" &&
				!strings.HasPrefix(d, "template") {
				owned = append(owned, d)
			}
		}
		rows.Close()
		if len(owned) == 0 {
			owned = []string{svc.DBName}
		}
	}
	for _, d := range owned {
		_, _ = conn.Exec(ctx,
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, d)
		_, _ = conn.Exec(ctx,
			fmt.Sprintf(`DROP DATABASE IF EXISTS %s`, pgx.Identifier{d}.Sanitize()))
	}
	_, _ = conn.Exec(ctx, fmt.Sprintf(`DROP ROLE IF EXISTS %s`,
		pgx.Identifier{svc.DBUser}.Sanitize()))
	return m.Store.DeleteService(svc.ProjectID, svc.Engine)
}

// Rotate replaces a tenant's password.
func (m *Manager) Rotate(ctx context.Context, svc *store.Service) error {
	conn, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	pw, err := engine.RandomPassword(24)
	if err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, fmt.Sprintf(`ALTER ROLE "%s" PASSWORD '%s'`, svc.DBUser, pw)); err != nil {
		return fmt.Errorf("rotate: %v", err)
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return err
	}
	return m.Store.SetServicePassword(svc.ProjectID, svc.Engine, ct)
}

// ensure starts the server container when needed and returns a
// superuser connection.
func (m *Manager) ensure(ctx context.Context) (*pgx.Conn, error) {
	if err := engine.EnsureNetwork(ctx, m.bin(), engine.NetworkName); err != nil {
		return nil, err
	}
	running, err := engine.ContainerState(ctx, m.bin(), ContainerName)
	if err != nil {
		return nil, err
	}
	switch running {
	case "missing":
		if err := m.runServer(ctx); err != nil {
			return nil, err
		}
	case "false":
		if out, err := exec.CommandContext(ctx, m.bin(), "start", ContainerName).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("start %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
		}
	}
	port, err := engine.HostPort(ctx, m.bin(), ContainerName, Port)
	if err != nil {
		return nil, err
	}
	dsn := fmt.Sprintf("postgres://postgres:%s@127.0.0.1:%d/postgres?connect_timeout=5",
		m.RootPassword, port)
	deadline := time.Now().Add(m.timeout())
	for {
		conn, err := pgx.Connect(ctx, dsn)
		if err == nil {
			if perr := conn.Ping(ctx); perr == nil {
				// Converge shared databases to tenant-proof:
				// tenants connect only to their own database.
				for _, db := range []string{"postgres", "template1"} {
					if _, err := conn.Exec(ctx,
						fmt.Sprintf(`REVOKE CONNECT ON DATABASE "%s" FROM PUBLIC`, db)); err != nil {
						conn.Close(context.Background())
						return nil, fmt.Errorf("lock down %s: %v", db, err)
					}
				}
				return conn, nil
			}
			conn.Close(context.Background())
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("postgres not ready after %s", m.timeout())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(m.interval()):
		}
	}
}

func (m *Manager) runServer(ctx context.Context) error {
	f, err := os.CreateTemp("", "phpship-postgres-env-*")
	if err != nil {
		return err
	}
	envFile := f.Name()
	defer os.Remove(envFile)
	if _, err := fmt.Fprintf(f, "POSTGRES_PASSWORD=%s\n", m.RootPassword); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	args := []string{"run", "-d",
		"--name", ContainerName,
		"--network", engine.NetworkName,
		"--restart", "unless-stopped",
		"-v", VolumeName + ":/var/lib/postgresql/data",
		"-p", "127.0.0.1::5432",
		"--env-file", envFile,
		Image,
	}
	if out, err := exec.CommandContext(ctx, m.bin(), args...).CombinedOutput(); err != nil {
		return fmt.Errorf("run %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// DBName derives a unique database name within Postgres's 63-byte limit.
func DBName(projectID int64, slug string) string {
	prefix := "p" + strconv.FormatInt(projectID, 10) + "_"
	return prefix + engine.Truncate(engine.Sanitize(slug), 63-len(prefix))
}

// DBRole derives a unique role name within Postgres's 63-byte limit.
func DBRole(projectID int64, slug string) string {
	prefix := "u" + strconv.FormatInt(projectID, 10) + "_"
	return prefix + engine.Truncate(engine.Sanitize(slug), 63-len(prefix))
}
