// Package mysql provisions one isolated database + user per project on a
// shared MySQL server. The platform owns the server container and starts it
// lazily: the first provision creates the network, volume and container.
package mysql

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	gomysql "github.com/go-sql-driver/mysql"

	"phpship/internal/secret"
	"phpship/internal/store"
)

const (
	// Engine is the services API name for MySQL.
	Engine        = "mysql"
	NetworkName   = "phpship"
	ContainerName = "phpship-mysql"
	VolumeName    = "phpship-mysql-data"
	Image         = "mysql:8.4"
	// Host is the DNS name app containers use on the private network.
	Host = "phpship-mysql"
	Port = 3306
)

// Provisioner manages per-project database tenants: create, drop, rotate,
// and logical backup/restore. Manager is the production implementation;
// API tests use a fake.
type Provisioner interface {
	Provision(ctx context.Context, projectID int64, slug string) (*store.Service, error)
	Drop(ctx context.Context, svc *store.Service) error
	Rotate(ctx context.Context, svc *store.Service) error
	// Backup streams a logical dump of the tenant database.
	Backup(ctx context.Context, svc *store.Service, w io.Writer) error
	// Restore loads a dump into dbName ("" = tenant database),
	// creating the database first when it is new.
	Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error
}

// ErrExists reports a second provision for the same project and engine.
var ErrExists = fmt.Errorf("service already provisioned")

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

// Provision creates an isolated database + user for a project.
func (m *Manager) Provision(ctx context.Context, projectID int64, slug string) (*store.Service, error) {
	if _, err := m.Store.Service(projectID, Engine); err == nil {
		return nil, ErrExists
	}
	db, err := m.ensure(ctx)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	name, user := DBName(projectID, slug), DBUser(projectID, slug)
	pw, err := randomPassword(24)
	if err != nil {
		return nil, err
	}
	for _, stmt := range []string{
		fmt.Sprintf("CREATE DATABASE `%s`", name),
		fmt.Sprintf("CREATE USER `%s`@`%%` IDENTIFIED BY '%s' WITH MAX_USER_CONNECTIONS 20", user, pw),
		fmt.Sprintf("GRANT ALL ON `%s`.* TO `%s`@`%%`", name, user),
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			// Best-effort rollback of the partial tenant.
			_, _ = db.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", name))
			_, _ = db.ExecContext(ctx, fmt.Sprintf("DROP USER IF EXISTS `%s`@`%%`", user))
			return nil, fmt.Errorf("provision: %v", err)
		}
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return nil, err
	}
	return m.Store.CreateService(projectID, Engine, name, user, ct, Host)
}

// Drop removes a tenant's database and user, then its row. Missing database
// objects are ignored so drops stay idempotent.
func (m *Manager) Drop(ctx context.Context, svc *store.Service) error {
	db, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	_, _ = db.ExecContext(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", svc.DBName))
	_, _ = db.ExecContext(ctx, fmt.Sprintf("DROP USER IF EXISTS `%s`@`%%`", svc.DBUser))
	return m.Store.DeleteService(svc.ProjectID, svc.Engine)
}

// Rotate replaces a tenant's password.
func (m *Manager) Rotate(ctx context.Context, svc *store.Service) error {
	db, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	pw, err := randomPassword(24)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf("ALTER USER `%s`@`%%` IDENTIFIED BY '%s'", svc.DBUser, pw)); err != nil {
		return fmt.Errorf("rotate: %v", err)
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return err
	}
	return m.Store.SetServicePassword(svc.ProjectID, svc.Engine, ct)
}

// ensure starts the server container when needed and returns a root handle.
func (m *Manager) ensure(ctx context.Context) (*sql.DB, error) {
	if err := m.ensureNetwork(ctx); err != nil {
		return nil, err
	}
	running, err := m.containerState(ctx)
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
	port, err := m.hostPort(ctx)
	if err != nil {
		return nil, err
	}
	cfg := gomysql.Config{
		User:   "root",
		Passwd: m.RootPassword,
		Net:    "tcp",
		Addr:   fmt.Sprintf("127.0.0.1:%d", port),
		Params: map[string]string{"timeout": "5s"},
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(m.timeout())
	for {
		if err := db.PingContext(ctx); err == nil {
			return db, nil
		} else if time.Now().After(deadline) || ctx.Err() != nil {
			db.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("mysql not ready after %s", m.timeout())
		}
		select {
		case <-ctx.Done():
			db.Close()
			return nil, ctx.Err()
		case <-time.After(m.interval()):
		}
	}
}

func (m *Manager) ensureNetwork(ctx context.Context) error {
	if err := exec.CommandContext(ctx, m.bin(), "network", "inspect", NetworkName).Run(); err == nil {
		return nil
	}
	if out, err := exec.CommandContext(ctx, m.bin(), "network", "create", NetworkName).CombinedOutput(); err != nil {
		return fmt.Errorf("create network %s: %v: %s", NetworkName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// containerState returns "true", "false" or "missing".
func (m *Manager) containerState(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, m.bin(), "inspect", "-f", "{{.State.Running}}", ContainerName).CombinedOutput()
	if err != nil {
		if bytes.Contains(out, []byte("No such object")) || bytes.Contains(out, []byte("no such object")) {
			return "missing", nil
		}
		// Older/newer daemons word it differently; treat any inspect
		// failure naming the container as missing.
		if strings.Contains(string(out), ContainerName) || len(bytes.TrimSpace(out)) == 0 {
			return "missing", nil
		}
		return "", fmt.Errorf("inspect %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func (m *Manager) runServer(ctx context.Context) error {
	f, err := os.CreateTemp("", "phpship-mysql-env-*")
	if err != nil {
		return err
	}
	envFile := f.Name()
	defer os.Remove(envFile)
	if _, err := fmt.Fprintf(f, "MYSQL_ROOT_PASSWORD=%s\n", m.RootPassword); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	args := []string{"run", "-d",
		"--name", ContainerName,
		"--network", NetworkName,
		"--restart", "unless-stopped",
		"-v", VolumeName + ":/var/lib/mysql",
		"-p", "127.0.0.1::3306",
		"--env-file", envFile,
		Image,
	}
	if out, err := exec.CommandContext(ctx, m.bin(), args...).CombinedOutput(); err != nil {
		return fmt.Errorf("run %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// hostPort returns the loopback port published to the server's 3306.
func (m *Manager) hostPort(ctx context.Context) (int, error) {
	out, err := exec.CommandContext(ctx, m.bin(), "port", ContainerName, "3306").CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("docker port %s: %v", ContainerName, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if i := strings.LastIndex(line, ":"); i >= 0 {
			if p, perr := strconv.Atoi(strings.TrimSpace(line[i+1:])); perr == nil {
				return p, nil
			}
		}
	}
	return 0, fmt.Errorf("no published port for %s", ContainerName)
}

// DBName derives a unique database name: p<id>_<slug>, MySQL-safe.
func DBName(projectID int64, slug string) string {
	return "p" + strconv.FormatInt(projectID, 10) + "_" + truncate(sanitize(slug), 50)
}

// DBUser derives a unique user name within MySQL's 32-char limit.
func DBUser(projectID int64, slug string) string {
	return "u" + strconv.FormatInt(projectID, 10) + "_" + truncate(sanitize(slug), 20)
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		out = "app"
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

const passwordAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// randomPassword returns n alphanumeric chars (URL- and SQL-quote-safe).
func randomPassword(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = passwordAlphabet[int(b[i])%len(passwordAlphabet)]
	}
	return string(b), nil
}
