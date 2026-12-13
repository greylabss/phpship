package redis

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"phpship/internal/engine"
	"phpship/internal/secret"
	"phpship/internal/store"
)

// Manager runs the shared server container and issues ACL commands.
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

// Provision creates an ACL user limited to the tenant's key prefix.
func (m *Manager) Provision(ctx context.Context, projectID int64, slug string) (*store.Service, error) {
	if _, err := m.Store.Service(projectID, Engine); err == nil {
		return nil, engine.ErrExists
	}
	c, err := m.ensure(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	prefix, user := Prefix(projectID, slug), ACLUser(projectID, slug)
	pw, err := engine.RandomPassword(24)
	if err != nil {
		return nil, err
	}
	if _, err := c.Do(ctx, aclRules(user, pw, prefix)...); err != nil {
		_, _ = c.Do(ctx, "ACL", "DELUSER", user)
		return nil, fmt.Errorf("provision: %v", err)
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return nil, err
	}
	return m.Store.CreateService(projectID, Engine, prefix, user, ct, Host)
}

// Drop removes the tenant's ACL user and keys, then its row. Missing
// objects are ignored so drops stay idempotent.
func (m *Manager) Drop(ctx context.Context, svc *store.Service) error {
	c, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = deletePrefix(ctx, c, svc.DBName)
	_, _ = c.Do(ctx, "ACL", "DELUSER", svc.DBUser)
	return m.Store.DeleteService(svc.ProjectID, svc.Engine)
}

// Rotate replaces a tenant's password.
func (m *Manager) Rotate(ctx context.Context, svc *store.Service) error {
	c, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	pw, err := engine.RandomPassword(24)
	if err != nil {
		return err
	}
	if _, err := c.Do(ctx, "ACL", "SETUSER", svc.DBUser, ">"+pw); err != nil {
		return fmt.Errorf("rotate: %v", err)
	}
	ct, err := m.Box.Encrypt(pw)
	if err != nil {
		return err
	}
	return m.Store.SetServicePassword(svc.ProjectID, svc.Engine, ct)
}

// ensure starts the server container when needed and returns an
// authenticated default-user client. The store is the source of truth
// for ACL users: every ensure re-applies all tenants and drops users
// with no row, so restarts and partial failures converge.
func (m *Manager) ensure(ctx context.Context) (*Client, error) {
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
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(m.timeout())
	for {
		c, err := Dial(ctx, addr, "", m.RootPassword)
		if err == nil {
			if _, perr := c.Do(ctx, "PING"); perr == nil {
				if cerr := m.convergeUsers(ctx, c); cerr == nil {
					return c, nil
				} else {
					c.Close()
					return nil, cerr
				}
			}
			c.Close()
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("redis not ready after %s", m.timeout())
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(m.interval()):
		}
	}
}

func (m *Manager) runServer(ctx context.Context) error {
	// The password travels as a command argument: anyone who can read it
	// via docker inspect already holds the Docker socket, which is the
	// platform's trust boundary.
	args := []string{"run", "-d",
		"--name", ContainerName,
		"--network", engine.NetworkName,
		"--restart", "unless-stopped",
		"-v", VolumeName + ":/data",
		"-p", "127.0.0.1::6379",
		Image,
		"redis-server", "--appendonly", "yes", "--requirepass", m.RootPassword,
	}
	if out, err := exec.CommandContext(ctx, m.bin(), args...).CombinedOutput(); err != nil {
		return fmt.Errorf("run %s: %v: %s", ContainerName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// ConvergeInterval paces the background re-converge. Default 60s.
var ConvergeInterval = time.Minute

// Start re-converges ACL users on a ticker until ctx ends. It never
// starts a missing container (lazy start stays lazy); it only heals a
// running server whose in-memory users were lost to a restart. Tick
// errors are best-effort: the next tick retries.
func (m *Manager) Start(ctx context.Context) {
	t := time.NewTicker(ConvergeInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = m.convergeIfRunning(ctx)
		}
	}
}

// convergeIfRunning converges users when the server is up, and does
// nothing when the container is missing or stopped.
func (m *Manager) convergeIfRunning(ctx context.Context) error {
	state, err := engine.ContainerState(ctx, m.bin(), ContainerName)
	if err != nil || state != "true" {
		return err
	}
	port, err := engine.HostPort(ctx, m.bin(), ContainerName, Port)
	if err != nil {
		return err
	}
	c, err := Dial(ctx, fmt.Sprintf("127.0.0.1:%d", port), "", m.RootPassword)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, err := c.Do(ctx, "PING"); err != nil {
		return err
	}
	return m.convergeUsers(ctx, c)
}

// convergeUsers re-applies every stored tenant and drops live users
// with no row. Rows that fail to decrypt are skipped so one bad row
// cannot break the other tenants.
func (m *Manager) convergeUsers(ctx context.Context, c *Client) error {
	svcs, err := m.Store.ServicesByEngine(Engine)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for i := range svcs {
		pw, err := m.Box.Decrypt(svcs[i].DBPassword)
		if err != nil {
			continue
		}
		want[svcs[i].DBUser] = true
		if _, err := c.Do(ctx, aclRules(svcs[i].DBUser, pw, svcs[i].DBName)...); err != nil {
			return fmt.Errorf("converge %s: %v", svcs[i].DBUser, err)
		}
	}
	v, err := c.Do(ctx, "ACL", "LIST")
	if err != nil {
		return fmt.Errorf("acl list: %v", err)
	}
	list, _ := v.([]any)
	for _, item := range list {
		fields := strings.Fields(str(item))
		if len(fields) < 2 || fields[0] != "user" {
			continue
		}
		if name := fields[1]; name != "default" && !want[name] {
			if _, err := c.Do(ctx, "ACL", "DELUSER", name); err != nil {
				return fmt.Errorf("converge drop %s: %v", name, err)
			}
		}
	}
	return nil
}

// deletePrefix removes every key under prefix (best effort).
func deletePrefix(ctx context.Context, c *Client, prefix string) error {
	cursor := "0"
	for {
		v, err := c.Do(ctx, "SCAN", cursor, "MATCH", prefix+":*", "COUNT", "500")
		if err != nil {
			return err
		}
		items, _ := v.([]any)
		if len(items) != 2 {
			return fmt.Errorf("bad SCAN reply")
		}
		keys, _ := items[1].([]any)
		if len(keys) > 0 {
			args := []string{"DEL"}
			for _, k := range keys {
				args = append(args, str(k))
			}
			if _, err := c.Do(ctx, args...); err != nil {
				return err
			}
		}
		cursor = str(items[0])
		if cursor == "0" {
			return nil
		}
	}
}
