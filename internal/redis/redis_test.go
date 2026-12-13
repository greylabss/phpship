package redis

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"phpship/internal/secret"
	"phpship/internal/store"
)

func TestNames(t *testing.T) {
	if got := Prefix(7, "shop"); got != "p7_shop" {
		t.Fatalf("prefix: %q", got)
	}
	if got := ACLUser(7, "shop"); got != "u7_shop" {
		t.Fatalf("user: %q", got)
	}
	if got := Prefix(1, "My-App!"); got != "p1_my_app" {
		t.Fatalf("sanitize: %q", got)
	}
	long := strings.Repeat("a", 100)
	if got := Prefix(1, long); len(got) > 50 {
		t.Fatalf("prefix too long: %d", len(got))
	}
	if got := ACLUser(12345, long); len(got) > 50 {
		t.Fatalf("user too long: %d", len(got))
	}
	if Prefix(1, "x") == Prefix(2, "x") || ACLUser(1, "x") == ACLUser(2, "x") {
		t.Fatal("ids do not separate tenants")
	}
}

func TestACLRules(t *testing.T) {
	rules := aclRules("u1_shop", "pw", "p1_shop")
	joined := strings.Join(rules, " ")
	for _, want := range []string{
		"ACL SETUSER u1_shop", "on", ">pw", "~p1_shop:*",
		"-@all", "+@read", "+@write", "+@scripting",
		"-@dangerous", "-script", "-client",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("rules %q miss %q", joined, want)
		}
	}
}

func TestPrefixValidation(t *testing.T) {
	for _, ok := range []string{"p1_shop", "a", "A0_$"} {
		if !prefixRe.MatchString(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "a:b", "a b", "a;b", "p1_*", "../x"} {
		if prefixRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// fakeRedis is a scripted RESP server: each Do gets the next reply, and
// every command is recorded for assertions.
type fakeRedis struct {
	t       *testing.T
	ln      net.Listener
	replies []string
	got     [][]string
	done    chan struct{}
}

func startFake(t *testing.T, replies ...string) (*fakeRedis, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRedis{t: t, ln: ln, replies: replies, done: make(chan struct{})}
	go f.serve()
	return f, ln.Addr().String()
}

func (f *fakeRedis) serve() {
	defer close(f.done)
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	for i := 0; ; i++ {
		cmd, err := readCommand(r)
		if err != nil {
			return
		}
		f.got = append(f.got, cmd)
		if i >= len(f.replies) {
			return
		}
		if _, err := conn.Write([]byte(f.replies[i])); err != nil {
			return
		}
	}
}

func readCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	if len(line) < 2 || line[0] != '*' {
		return nil, fmt.Errorf("bad command header %q", line)
	}
	n, err := strconv.Atoi(strings.TrimSuffix(line[1:], "\r\n"))
	if err != nil {
		return nil, err
	}
	var cmd []string
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		l, err := strconv.Atoi(strings.TrimSuffix(hdr[1:], "\r\n"))
		if err != nil {
			return nil, err
		}
		arg := make([]byte, l+2)
		for j := 0; j < len(arg); {
			k, err := r.Read(arg[j:])
			if err != nil {
				return nil, err
			}
			j += k
		}
		cmd = append(cmd, string(arg[:l]))
	}
	return cmd, nil
}

func (f *fakeRedis) close() {
	f.ln.Close()
	<-f.done
}

func TestClientDo(t *testing.T) {
	f, addr := startFake(t,
		"+OK\r\n",                        // AUTH
		"+PONG\r\n",                      // PING
		":42\r\n",                        // INCR
		"$-1\r\n",                        // GET missing
		"*2\r\n$3\r\nfoo\r\n$3\r\nbar\r\n", // array
		"-ERR boom\r\n",                  // error
	)
	defer f.close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, addr, "", "rootpw")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if v, _ := c.Do(ctx, "PING"); v != "PONG" {
		t.Fatalf("ping: %#v", v)
	}
	if v, _ := c.Do(ctx, "INCR", "n"); v != int64(42) {
		t.Fatalf("int: %#v", v)
	}
	if v, _ := c.Do(ctx, "GET", "missing"); v != nil {
		t.Fatalf("nil: %#v", v)
	}
	if v, _ := c.Do(ctx, "KEYS"); len(v.([]any)) != 2 {
		t.Fatalf("array: %#v", v)
	}
	if _, err := c.Do(ctx, "FAIL"); err == nil {
		t.Fatal("error reply accepted")
	}
	if got := f.got[0]; strings.Join(got, " ") != "AUTH rootpw" {
		t.Fatalf("auth: %q", got)
	}
}

func TestBackupRestoreFraming(t *testing.T) {
	// Drive backupKeys against a fake, then restoreKeys into a scratch
	// prefix, and check the server saw remapped RESTOREs.
	f, addr := startFake(t,
		"+OK\r\n", // AUTH
		"*2\r\n$1\r\n0\r\n*2\r\n$7\r\np1_a:k1\r\n$7\r\np1_a:k2\r\n", // SCAN
		"$3\r\nv-1\r\n",   // DUMP k1
		":60000\r\n",      // PTTL k1
		"$3\r\nv-2\r\n",   // DUMP k2
		":-1\r\n",         // PTTL k2
		"+OK\r\n", "+OK\r\n", // RESTORE x2
	)
	defer f.close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, addr, "", "pw")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var buf bytes.Buffer
	if err := backupKeys(ctx, c, "p1_a", &buf); err != nil {
		t.Fatal(err)
	}
	if buf.Len() == 0 {
		t.Fatal("empty dump")
	}
	br := bufio.NewReader(&buf)
	n, err := binary.ReadUvarint(br)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreKeys(ctx, c, "p1_a", "scratch9", br, n); err != nil {
		t.Fatal(err)
	}
	var restores [][]string
	for _, cmd := range f.got {
		if len(cmd) > 0 && cmd[0] == "RESTORE" {
			restores = append(restores, cmd)
		}
	}
	if len(restores) != 2 {
		t.Fatalf("restores: %v", f.got)
	}
	if restores[0][1] != "scratch9:k1" || restores[0][2] != "60000" || restores[0][3] != "v-1" {
		t.Fatalf("restore0: %q", restores[0])
	}
	if restores[1][1] != "scratch9:k2" || restores[1][2] != "0" {
		t.Fatalf("restore1: %q", restores[1])
	}
}

func TestConvergeIfRunningSkipsMissing(t *testing.T) {
	// "false" exits 1 with no output, so the container reads as missing
	// and convergence does nothing (a nil store would panic otherwise).
	m := &Manager{Docker: "false"}
	if err := m.convergeIfRunning(context.Background()); err != nil {
		t.Fatalf("missing: %v", err)
	}
}

func TestStartStopsWithContext(t *testing.T) {
	old := ConvergeInterval
	ConvergeInterval = 5 * time.Millisecond
	defer func() { ConvergeInterval = old }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { (&Manager{Docker: "false"}).Start(ctx); close(done) }()
	time.Sleep(25 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Start did not stop")
	}
}

func TestConvergeUsers(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "conv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, _ := secret.FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	ct, _ := box.Encrypt("tenant-pw")
	if _, err := st.CreateProject("a", "a", "https://x/a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateService(1, Engine, "p1_a", "u1_a", ct, Host); err != nil {
		t.Fatal(err)
	}
	f, addr := startFake(t,
		"+OK\r\n", // AUTH
		"+OK\r\n", // SETUSER u1_a
		"*3\r\n$28\r\nuser default on nopass +@all\r\n$18\r\nuser u1_a on +@all\r\n$19\r\nuser ghost on +@all\r\n", // ACL LIST
		":1\r\n", // DELUSER ghost
	)
	defer f.close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, addr, "", "rootpw")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	m := &Manager{Store: st, Box: box}
	if err := m.convergeUsers(ctx, c); err != nil {
		t.Fatal(err)
	}
	var sets, dels []string
	for _, cmd := range f.got {
		switch {
		case len(cmd) > 2 && cmd[0] == "ACL" && cmd[1] == "SETUSER":
			sets = append(sets, cmd[2])
		case len(cmd) > 2 && cmd[0] == "ACL" && cmd[1] == "DELUSER":
			dels = append(dels, cmd[2])
		}
	}
	if strings.Join(sets, ",") != "u1_a" {
		t.Fatalf("sets: %v", f.got)
	}
	if strings.Join(dels, ",") != "ghost" {
		t.Fatalf("dels: %v", f.got)
	}
}
