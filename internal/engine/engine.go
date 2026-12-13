// Package engine holds what every data-service engine shares: the
// provisioner interface, the private Docker network, and small docker
// helpers for the lazily started server containers. Each engine's
// Manager implements Provisioner (and backup.Engine) structurally.
package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"phpship/internal/store"
)

// NetworkName is the private Docker network all engine servers and all
// app containers share.
const NetworkName = "phpship"

// Provisioner manages per-project tenants on one shared server:
// create, drop, rotate password, and logical backup/restore.
type Provisioner interface {
	Provision(ctx context.Context, projectID int64, slug string) (*store.Service, error)
	Drop(ctx context.Context, svc *store.Service) error
	Rotate(ctx context.Context, svc *store.Service) error
	// Backup streams a logical dump of the tenant to w.
	Backup(ctx context.Context, svc *store.Service, w io.Writer) error
	// Restore loads a dump into dbName ("" = the tenant's own name),
	// creating the target first when it is new.
	Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error
}

// ErrExists reports a second provision for the same project and engine.
var ErrExists = fmt.Errorf("service already provisioned")

// EnsureNetwork creates the private network unless it exists.
func EnsureNetwork(ctx context.Context, bin, network string) error {
	if err := exec.CommandContext(ctx, bin, "network", "inspect", network).Run(); err == nil {
		return nil
	}
	if out, err := exec.CommandContext(ctx, bin, "network", "create", network).CombinedOutput(); err != nil {
		return fmt.Errorf("create network %s: %v: %s", network, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ContainerState returns "true", "false" or "missing" for a container.
func ContainerState(ctx context.Context, bin, name string) (string, error) {
	out, err := exec.CommandContext(ctx, bin, "inspect", "-f", "{{.State.Running}}", name).CombinedOutput()
	if err != nil {
		if bytes.Contains(out, []byte("No such object")) || bytes.Contains(out, []byte("no such object")) {
			return "missing", nil
		}
		if strings.Contains(string(out), name) || len(bytes.TrimSpace(out)) == 0 {
			return "missing", nil
		}
		return "", fmt.Errorf("inspect %s: %v: %s", name, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// HostPort returns the loopback port published to a container port.
func HostPort(ctx context.Context, bin, name string, containerPort int) (int, error) {
	out, err := exec.CommandContext(ctx, bin, "port", name, strconv.Itoa(containerPort)).CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("docker port %s: %v", name, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if i := strings.LastIndex(line, ":"); i >= 0 {
			if p, perr := strconv.Atoi(strings.TrimSpace(line[i+1:])); perr == nil {
				return p, nil
			}
		}
	}
	return 0, fmt.Errorf("no published port for %s", name)
}

const passwordAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// RandomPassword returns n alphanumeric chars (URL- and SQL-quote-safe).
func RandomPassword(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = passwordAlphabet[int(b[i])%len(passwordAlphabet)]
	}
	return string(b), nil
}

// Sanitize lowercases s to [a-z0-9_], collapsing the rest to _.
func Sanitize(s string) string {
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

// Truncate cuts s to n bytes.
func Truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
