// Package redis provisions one ACL user per project on a shared Redis
// server. Each tenant is limited to its own key prefix. The platform
// owns the server container and starts it lazily: the first provision
// creates the network, volume and container.
package redis

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"phpship/internal/engine"
)

const (
	// Engine is the services API name for Redis.
	Engine        = "redis"
	ContainerName = "phpship-redis"
	VolumeName    = "phpship-redis-data"
	Image         = "redis:7"
	// Host is the DNS name app containers use on the private network.
	Host = "phpship-redis"
	Port = 6379
)

// Prefix derives the tenant's key prefix: p<id>_<slug>.
func Prefix(projectID int64, slug string) string {
	return "p" + strconv.FormatInt(projectID, 10) + "_" + engine.Truncate(engine.Sanitize(slug), 40)
}

// ACLUser derives the tenant's ACL user name: u<id>_<slug>.
func ACLUser(projectID int64, slug string) string {
	return "u" + strconv.FormatInt(projectID, 10) + "_" + engine.Truncate(engine.Sanitize(slug), 40)
}

// aclRules builds the tenant's ACL SETUSER arguments: full data commands
// on its own key prefix only, no server commands, no scripting control
// commands. Scripts themselves stay allowed (queue clients use Lua) and
// run under the same key restriction.
func aclRules(user, password, prefix string) []string {
	return []string{"ACL", "SETUSER", user,
		"on", ">" + password,
		"~" + prefix + ":*",
		"-@all", "+@connection", "+@read", "+@write", "+@transaction", "+@scripting",
		"-@dangerous", "-script", "-client",
	}
}

// Client is a minimal synchronous RESP client: just enough for ACL
// management, readiness probes, and key dump/restore.
type Client struct {
	conn net.Conn
	r    *bufio.Reader
}

// Dial connects and authenticates (user "" = default user).
func Dial(ctx context.Context, addr, user, password string) (*Client, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: conn, r: bufio.NewReader(conn)}
	args := []string{"AUTH", password}
	if user != "" {
		args = []string{"AUTH", user, password}
	}
	if _, err := c.Do(ctx, args...); err != nil {
		conn.Close()
		return nil, fmt.Errorf("auth: %v", err)
	}
	return c, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Do sends one command and returns its reply: string, int64, []byte,
// nil, or []any of those.
func (c *Client) Do(ctx context.Context, args ...string) (any, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(deadline)
	} else {
		_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&sb, "$%d\r\n%s\r\n", len(a), a)
	}
	if _, err := c.conn.Write([]byte(sb.String())); err != nil {
		return nil, err
	}
	return c.readReply()
}

func (c *Client) readReply() (any, error) {
	line, err := c.r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 3 {
		return nil, fmt.Errorf("short reply %q", line)
	}
	kind, body := line[0], strings.TrimSuffix(line[1:], "\r\n")
	switch kind {
	case '+':
		return body, nil
	case '-':
		return nil, fmt.Errorf("redis: %s", body)
	case ':':
		return strconv.ParseInt(body, 10, 64)
	case '$':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, fmt.Errorf("bad bulk length %q", body)
		}
		if n < 0 {
			return nil, nil
		}
		buf := make([]byte, n+2)
		for i := 0; i < len(buf); {
			k, err := c.r.Read(buf[i:])
			if err != nil {
				return nil, err
			}
			i += k
		}
		return buf[:n], nil
	case '*':
		n, err := strconv.Atoi(body)
		if err != nil {
			return nil, fmt.Errorf("bad array length %q", body)
		}
		if n < 0 {
			return nil, nil
		}
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			v, err := c.readReply()
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unknown reply kind %q", kind)
	}
}

// str coerces a reply to a string.
func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(t)
	}
}
