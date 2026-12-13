package mysql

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
// holds tables only (no CREATE DATABASE), so it restores into any
// database name; tables are dropped first on restore.
func (m *Manager) Backup(ctx context.Context, svc *store.Service, w io.Writer) error {
	db, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	db.Close()
	cmd := exec.CommandContext(ctx, m.bin(), "exec",
		"-e", "MYSQL_PWD="+m.RootPassword,
		ContainerName, "mysqldump",
		"-uroot", "--single-transaction", "--add-drop-table",
		"--set-gtid-purged=OFF", "--skip-comments", svc.DBName)
	var stderr strings.Builder
	cmd.Stdout = w
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mysqldump %s: %v: %s", svc.DBName, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

var dbNameRe = regexp.MustCompile(`^[A-Za-z0-9_$]+$`)

// Restore loads a dump (as produced by Backup) into dbName. An empty
// dbName means the tenant's own database; a different name is created
// and granted to the tenant user (for scratch restores), and the grant
// stays afterwards.
func (m *Manager) Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error {
	if dbName == "" {
		dbName = svc.DBName
	}
	if !dbNameRe.MatchString(dbName) {
		return fmt.Errorf("bad database name %q", dbName)
	}
	db, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	if dbName != svc.DBName {
		if _, err := db.ExecContext(ctx, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", dbName)); err != nil {
			return fmt.Errorf("restore: create %s: %v", dbName, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("GRANT ALL ON `%s`.* TO `%s`@`%%`", dbName, svc.DBUser)); err != nil {
			return fmt.Errorf("restore: grant %s: %v", dbName, err)
		}
	}
	cmd := exec.CommandContext(ctx, m.bin(), "exec", "-i",
		"-e", "MYSQL_PWD="+m.RootPassword,
		ContainerName, "mysql", "-uroot", dbName)
	var stderr strings.Builder
	cmd.Stdin = r
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("mysql restore %s: %v: %s", dbName, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
