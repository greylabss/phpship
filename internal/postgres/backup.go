package postgres

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"

	"phpship/internal/store"
)

// Backup streams a logical dump of the tenant database to w. The dump
// holds objects only (no CREATE DATABASE), so it restores into any
// database name; objects are dropped first on restore.
func (m *Manager) Backup(ctx context.Context, svc *store.Service, w io.Writer) error {
	conn, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	conn.Close(context.Background())
	cmd := exec.CommandContext(ctx, m.bin(), "exec",
		"-e", "PGPASSWORD="+m.RootPassword,
		ContainerName, "pg_dump",
		"-U", "postgres", "--no-owner", "--clean", "--if-exists", svc.DBName)
	var stderr strings.Builder
	cmd.Stdout = w
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pg_dump %s: %v: %s", svc.DBName, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

var dbNameRe = regexp.MustCompile(`^[A-Za-z0-9_$]+$`)

// Restore loads a dump (as produced by Backup) into dbName. An empty
// dbName means the tenant's own database; a different name is created
// owned by the tenant role (for scratch restores).
func (m *Manager) Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error {
	if dbName == "" {
		dbName = svc.DBName
	}
	if !dbNameRe.MatchString(dbName) {
		return fmt.Errorf("bad database name %q", dbName)
	}
	conn, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if dbName != svc.DBName {
		for _, stmt := range []string{
			fmt.Sprintf(`CREATE DATABASE "%s" OWNER "%s"`, dbName, svc.DBUser),
			fmt.Sprintf(`REVOKE CONNECT ON DATABASE "%s" FROM PUBLIC`, dbName),
			fmt.Sprintf(`GRANT CONNECT ON DATABASE "%s" TO "%s"`, dbName, svc.DBUser),
		} {
			if _, err := conn.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("restore: %s: %v", dbName, err)
			}
		}
	}
	cmd := exec.CommandContext(ctx, m.bin(), "exec", "-i",
		"-e", "PGPASSWORD="+m.RootPassword,
		ContainerName, "psql",
		"-U", "postgres", "-d", dbName, "-v", "ON_ERROR_STOP=1")
	var stderr strings.Builder
	cmd.Stdin = r
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("psql restore %s: %v: %s", dbName, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
