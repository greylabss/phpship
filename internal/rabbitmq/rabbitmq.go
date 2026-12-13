// Package rabbitmq provisions one virtual host + user per project on a
// shared RabbitMQ server. The platform owns the server container and
// starts it lazily: the first provision creates the network, volume and
// container.
package rabbitmq

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"phpship/internal/engine"
	"phpship/internal/secret"
	"phpship/internal/store"
)

const (
	// Engine is the services API name for RabbitMQ.
	Engine        = "rabbitmq"
	ContainerName = "phpship-rabbitmq"
	VolumeName    = "phpship-rabbitmq-data"
	Image         = "rabbitmq:4-management"
	// Host is the DNS name app containers use on the private network.
	Host = "phpship-rabbitmq"
	Port = 5672
	// MgmtPort is the management HTTP API port (loopback only).
	MgmtPort = 15672
	// AdminUser is the server-level management user.
	AdminUser = "phpship"
)

// Manager runs the shared server container and issues rabbitmqctl
// commands against it.
type Manager struct {
	Store        *store.Store
	Box          *secret.Box
	RootPassword string
	// Docker is the docker binary, default "docker".
	Docker string
	// ReadyTimeout caps the wait for a (re)started server. Default 180s
	// (RabbitMQ boots slower than the other engines).
	ReadyTimeout time.Duration
	// ReadyInterval paces readiness probes. Default 2s.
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
	return 180 * time.Second
}

func (m *Manager) interval() time.Duration {
	if m.ReadyInterval > 0 {
		return m.ReadyInterval
	}
	return 2 * time.Second
}

// Provision creates an isolated virtual host + user for a project. The
// user gets full permissions inside its own vhost only.
func (m *Manager) Provision(ctx context.Context, projectID int64, slug string) (*store.Service, error) {
	if _, err := m.Store.Service(projectID, Engine); err == nil {
		return nil, engine.ErrExists
	}
	if err := m.ensure(ctx); err != nil {
		return nil, err
	}
	vhost, user := VHost(projectID, slug), AMQPUser(projectID, slug)
	pw, err := engine.RandomPassword(24)
	if err != nil {
		return nil, err
	}
	if err := m.ctl(ctx, "add_vhost", vhost); err != nil {
		return nil, fmt.Errorf("provision: %v", err)
	}
	if err := m.ctl(ctx, "add_user", user, pw); err != nil {
		_, _ = m.ctlOut(ctx, "delete_vhost", vhost)
		return nil, fmt.Errorf("provision: %v", err)
	}
	if err := m.ctl(ctx, "set_permissions", "-p", vhost, user, ".*", ".*", ".*"); err != nil {
		_, _ = m.ctlOut(ctx, "delete_user", user)
		_, _ = m.ctlOut(ctx, "delete_vhost", vhost)
		return nil, fmt.Errorf("provision: %v", err)
	}
	// The administrator tag alone grants no vhost rights: backups and
	// restores run as the admin user, so it needs rights too.
	if err := m.ctl(ctx, "set_permissions", "-p", vhost, AdminUser, ".*", ".*", ".*"); err != nil {
		_, _ = m.ctlOut(ctx, "delete_user", user)
		_, _ = m.ctlOut(ctx, "delete_vhost", vhost)
		return nil, fmt.Errorf("provision: %v", err)
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return nil, err
	}
	return m.Store.CreateService(projectID, Engine, vhost, user, ct, Host)
}

// Drop removes a tenant's virtual host and user, then its row. Missing
// objects are ignored so drops stay idempotent.
func (m *Manager) Drop(ctx context.Context, svc *store.Service) error {
	if err := m.ensure(ctx); err != nil {
		return err
	}
	_, _ = m.ctlOut(ctx, "delete_vhost", svc.DBName)
	_, _ = m.ctlOut(ctx, "delete_user", svc.DBUser)
	return m.Store.DeleteService(svc.ProjectID, svc.Engine)
}

// Rotate replaces a tenant's password.
func (m *Manager) Rotate(ctx context.Context, svc *store.Service) error {
	if err := m.ensure(ctx); err != nil {
		return err
	}
	pw, err := engine.RandomPassword(24)
	if err != nil {
		return err
	}
	if err := m.ctl(ctx, "change_password", svc.DBUser, pw); err != nil {
		return fmt.Errorf("rotate: %v", err)
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return err
	}
	return m.Store.SetServicePassword(svc.ProjectID, svc.Engine, ct)
}

// ctl runs rabbitmqctl and reports stderr on failure.
func (m *Manager) ctl(ctx context.Context, args ...string) error {
	_, err := m.ctlOut(ctx, args...)
	return err
}

func (m *Manager) ctlOut(ctx context.Context, args ...string) (string, error) {
	full := append([]string{"exec", ContainerName, "rabbitmqctl"}, args...)
	out, err := exec.CommandContext(ctx, m.bin(), full...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("rabbitmqctl %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// ensure starts the server container when needed and waits for it to
// answer management commands.
func (m *Manager) ensure(ctx context.Context) error {
	if err := engine.EnsureNetwork(ctx, m.bin(), engine.NetworkName); err != nil {
		return err
	}
	running, err := engine.ContainerState(ctx, m.bin(), ContainerName)
	if err != nil {
		return err
	}
	switch running {
	case "missing":
		if err := m.runServer(ctx); err != nil {
			return err
		}
	case "false":
		if out, err := exec.CommandContext(ctx, m.bin(), "start", ContainerName).CombinedOutput(); err != nil {
			return fmt.Errorf("start %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
		}
	}
	deadline := time.Now().Add(m.timeout())
	for {
		// check_running waits for the rabbit app itself; a bare ping
		// answers while the app is still booting.
		cmd := exec.CommandContext(ctx, m.bin(), "exec", ContainerName, "rabbitmq-diagnostics", "-q", "check_running")
		if err := cmd.Run(); err == nil {
			break
		} else if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("rabbitmq not ready after %s", m.timeout())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.interval()):
		}
	}
	// Backups talk to the management API; wait for it too.
	base, err := m.mgmtAddr(ctx)
	if err != nil {
		return err
	}
	for {
		if _, gerr := mgmtGet(ctx, base, AdminUser, m.RootPassword, "/api/overview"); gerr == nil {
			return nil
		} else if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("rabbitmq management api not ready after %s", m.timeout())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(m.interval()):
		}
	}
}

// mgmtAddr returns the loopback address of the management HTTP API.
func (m *Manager) mgmtAddr(ctx context.Context) (string, error) {
	port, err := engine.HostPort(ctx, m.bin(), ContainerName, MgmtPort)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), nil
}

func (m *Manager) runServer(ctx context.Context) error {
	f, err := os.CreateTemp("", "phpship-rabbitmq-env-*")
	if err != nil {
		return err
	}
	envFile := f.Name()
	defer os.Remove(envFile)
	if _, err := fmt.Fprintf(f, "RABBITMQ_DEFAULT_USER=%s\nRABBITMQ_DEFAULT_PASS=%s\n",
		AdminUser, m.RootPassword); err != nil {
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
		"-v", VolumeName + ":/var/lib/rabbitmq",
		"-p", "127.0.0.1::5672",
		"-p", "127.0.0.1::15672",
		"--env-file", envFile,
		Image,
	}
	if out, err := exec.CommandContext(ctx, m.bin(), args...).CombinedOutput(); err != nil {
		return fmt.Errorf("run %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// VHost derives the tenant's virtual host name: p<id>_<slug>.
func VHost(projectID int64, slug string) string {
	return "p" + strconv.FormatInt(projectID, 10) + "_" + engine.Truncate(engine.Sanitize(slug), 200)
}

// AMQPUser derives the tenant's user name: u<id>_<slug>.
func AMQPUser(projectID int64, slug string) string {
	return "u" + strconv.FormatInt(projectID, 10) + "_" + engine.Truncate(engine.Sanitize(slug), 200)
}
