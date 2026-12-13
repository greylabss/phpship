package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/s3"
	"phpship/internal/secret"
	"phpship/internal/store"
)

// fakeS3 stores objects in memory; signing is exercised but not verified
// (the s3 package tests the header shape; MinIO proves crypto live).
type fakeS3 struct {
	mu      sync.Mutex
	buckets map[string]bool
	objects map[string][]byte
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.buckets == nil {
		f.buckets = map[string]bool{}
		f.objects = map[string][]byte{}
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	bucket, key, _ := strings.Cut(rest, "/")
	switch {
	case r.Method == http.MethodPut && key == "":
		if f.buckets[bucket] {
			http.Error(w, "exists", http.StatusConflict)
			return
		}
		f.buckets[bucket] = true
	case r.Method == http.MethodPut:
		if !f.buckets[bucket] {
			http.Error(w, "NoSuchBucket", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.objects[bucket+"/"+key] = body
	case r.Method == http.MethodGet:
		body, ok := f.objects[bucket+"/"+key]
		if !ok {
			http.Error(w, "NoSuchKey", http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	case r.Method == http.MethodDelete:
		delete(f.objects, bucket+"/"+key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "nope", http.StatusNotImplemented)
	}
}

func (f *fakeS3) get(bucket, key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[bucket+"/"+key]
	return b, ok
}

func (f *fakeS3) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

type fakeEngine struct {
	mu       sync.Mutex
	dump     string
	restores []string // dbName + "\n" + content
}

func (f *fakeEngine) Backup(_ context.Context, _ *store.Service, w io.Writer) error {
	_, err := io.WriteString(w, f.dump)
	return err
}

func (f *fakeEngine) Restore(_ context.Context, _ *store.Service, dbName string, r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restores = append(f.restores, dbName+"\n"+string(b))
	return nil
}

type fakeDocker struct {
	mu      sync.Mutex
	execOut string
	cmds    [][]string
	stdins  [][]byte
}

func (f *fakeDocker) Build(context.Context, string, string, runtime.LogWriter) error { return nil }
func (f *fakeDocker) Run(context.Context, string, string, runtime.RunOptions) error  { return nil }
func (f *fakeDocker) Wait(context.Context, string) (int, error)                      { return 0, nil }
func (f *fakeDocker) RemoveContainer(context.Context, string) error                 { return nil }
func (f *fakeDocker) RemoveImage(context.Context, string) error                     { return nil }
func (f *fakeDocker) ImageExists(context.Context, string) bool                      { return true }
func (f *fakeDocker) EnsureNetwork(context.Context, string) error                   { return nil }
func (f *fakeDocker) EnsureVolume(context.Context, string) error                    { return nil }
func (f *fakeDocker) RemoveVolume(context.Context, string) error                    { return nil }
func (f *fakeDocker) Port(context.Context, string) (int, error)                     { return 0, nil }
func (f *fakeDocker) Logs(context.Context, string, int) (string, error)             { return "", nil }

func (f *fakeDocker) Exec(_ context.Context, _ string, opts runtime.ExecOptions) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, opts.Cmd)
	if opts.Stdin != nil {
		b, _ := io.ReadAll(opts.Stdin)
		f.stdins = append(f.stdins, b)
	}
	if opts.Stdout != nil {
		_, _ = io.WriteString(opts.Stdout, f.execOut)
		return "", nil
	}
	return "", nil
}

func testBox(t *testing.T) *secret.Box {
	t.Helper()
	b, err := secret.FromHex("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testRunner(t *testing.T) (*Runner, *store.Store, *fakeS3, *fakeEngine, *fakeDocker) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	fs3 := &fakeS3{buckets: map[string]bool{"bkt": true}, objects: map[string][]byte{}}
	srv := httptest.NewServer(fs3)
	t.Cleanup(srv.Close)
	box := testBox(t)
	cfg := Config{Endpoint: srv.URL, Bucket: "bkt", Region: "us-east-1", AccessKey: "ak", SecretKey: "sk"}
	if err := SaveConfig(st, box, cfg); err != nil {
		t.Fatal(err)
	}
	eng := &fakeEngine{dump: "-- dump\nCREATE TABLE t (a INT);\n"}
	dock := &fakeDocker{execOut: "fake-tar-bytes"}
	r := &Runner{Store: st, Box: box, Docker: dock, Engines: map[string]Engine{"mysql": eng}, WorkDir: t.TempDir()}
	return r, st, fs3, eng, dock
}

// openBlob fetches, checksum-verifies, decrypts and gunzips a stored row.
func openBlob(t *testing.T, fs3 *fakeS3, box *secret.Box, b store.Backup) []byte {
	t.Helper()
	sealed, ok := fs3.get("bkt", b.ObjectKey)
	if !ok {
		t.Fatalf("object %q missing", b.ObjectKey)
	}
	sum := sha256.Sum256(sealed)
	if hex.EncodeToString(sum[:]) != b.Checksum {
		t.Fatal("checksum mismatch")
	}
	plain, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestConfigRoundtrip(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	box := testBox(t)
	if _, ok, _ := LoadConfig(st, box); ok {
		t.Fatal("unconfigured store reports configured")
	}
	if err := SaveConfig(st, box, Config{Endpoint: "e"}); err == nil {
		t.Fatal("partial config accepted")
	}
	cfg := Config{Endpoint: "https://x", Bucket: "b", AccessKey: "a", SecretKey: "s3cr3t"}
	if err := SaveConfig(st, box, cfg); err != nil {
		t.Fatal(err)
	}
	raw, _ := st.GetSetting(KeySecret)
	if raw == "s3cr3t" || raw == "" {
		t.Fatalf("secret stored raw: %q", raw)
	}
	got, ok, err := LoadConfig(st, box)
	if err != nil || !ok {
		t.Fatalf("load: %v %v", ok, err)
	}
	if got.SecretKey != "s3cr3t" || got.Region != "auto" || got.Bucket != "b" {
		t.Fatalf("config: %+v", got)
	}
}

func TestStoreRoundtrip(t *testing.T) {
	fs3 := &fakeS3{}
	srv := httptest.NewServer(fs3)
	t.Cleanup(srv.Close)
	c := &s3.Client{Endpoint: srv.URL, Bucket: "bkt", Region: "us-east-1",
		AccessKey: "ak", SecretKey: "sk", HTTP: srv.Client()}
	if err := TestStore(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if fs3.count() != 0 {
		t.Fatal("test object left behind")
	}
}

func TestRunProjectEngine(t *testing.T) {
	r, st, fs3, eng, _ := testRunner(t)
	p, _ := st.CreateProject("acme", "acme", "https://x/acme", "")
	if _, err := st.CreateService(p.ID, "mysql", "db1", "u1", "ct", "h"); err != nil {
		t.Fatal(err)
	}
	if err := r.RunProject(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.ProjectBackups(p.ID, "", 10)
	if len(rows) != 1 {
		t.Fatalf("rows: %d", len(rows))
	}
	b := rows[0]
	if b.Status != store.BackupSuccess || b.Kind != store.BackupMySQL || b.SizeBytes == 0 || b.Checksum == "" {
		t.Fatalf("row: %+v", b)
	}
	if b.ObjectKey == "" || !strings.HasPrefix(b.ObjectKey, "phpship/p/acme/mysql/") {
		t.Fatalf("key: %q", b.ObjectKey)
	}
	raw := openBlob(t, fs3, r.Box, b)
	if string(raw) != eng.dump {
		t.Fatalf("blob: %q", raw)
	}
}

func TestRunProjectVolume(t *testing.T) {
	r, st, fs3, _, dock := testRunner(t)
	p, _ := st.CreateProject("acme", "acme", "https://x/acme", "")
	sp := "/var/www/html/storage"
	if _, err := st.UpdateProjectSettings(p.ID, store.ProjectSettings{StoragePath: &sp}); err != nil {
		t.Fatal(err)
	}
	// No live deployment: volume slot skipped silently.
	if err := r.RunProject(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	if rows, _ := st.ProjectBackups(p.ID, "", 10); len(rows) != 0 {
		t.Fatalf("rows without live dep: %d", len(rows))
	}
	dep, _ := st.CreateDeployment(p.ID, "aaa", "main", store.StatusReady)
	_ = st.SetDeploymentRuntime(dep.ID, "c1", 1234)
	_ = st.MarkProduction(p.ID, dep.ID)
	if err := r.RunProject(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.ProjectBackups(p.ID, store.BackupVolume, 10)
	if len(rows) != 1 || rows[0].Status != store.BackupSuccess {
		t.Fatalf("rows: %+v", rows)
	}
	raw := openBlob(t, fs3, r.Box, rows[0])
	if string(raw) != "fake-tar-bytes" {
		t.Fatalf("blob: %q", raw)
	}
	dock.mu.Lock()
	defer dock.mu.Unlock()
	if len(dock.cmds) != 1 || !strings.Contains(strings.Join(dock.cmds[0], " "), "tar cz") {
		t.Fatalf("cmds: %v", dock.cmds)
	}
}

func TestRunProjectUnconfigured(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &Runner{Store: st, Box: testBox(t), WorkDir: t.TempDir()}
	p, _ := st.CreateProject("acme", "acme", "https://x/acme", "")
	if err := r.RunProject(context.Background(), p.ID); err == nil ||
		!strings.Contains(err.Error(), "not configured") {
		t.Fatalf("err=%v", err)
	}
	if rows, _ := st.ProjectBackups(p.ID, "", 10); len(rows) != 0 {
		t.Fatalf("rows: %d", len(rows))
	}
}

func TestRetention(t *testing.T) {
	r, st, fs3, _, _ := testRunner(t)
	p, _ := st.CreateProject("acme", "acme", "https://x/acme", "")
	if _, err := st.CreateService(p.ID, "mysql", "db1", "u1", "ct", "h"); err != nil {
		t.Fatal(err)
	}
	// Seed 6 weeklies (Apr 22..May 27, distinct weeks, older than the
	// dailies) plus 10 daily successes (Jun 1..10), oldest first so row
	// order matches date order.
	base := time.Date(2026, 6, 10, 2, 0, 0, 0, time.UTC) // a Wednesday
	seed := func(at time.Time) {
		b, _ := st.CreateBackup(&p.ID, store.BackupMySQL)
		key := "phpship/seed/" + at.Format("20060102T150405Z")
		_ = st.FinishBackup(b.ID, store.BackupSuccess, key, 10, "c", 1, "")
		_ = st.SetBackupCreatedAt(b.ID, at)
		fs3.mu.Lock()
		fs3.objects["bkt/"+key] = []byte("x")
		fs3.mu.Unlock()
	}
	for i := 6; i >= 1; i-- {
		seed(base.AddDate(0, 0, -7*i-7)) // Apr 22..May 27 Wednesdays
	}
	for i := 9; i >= 0; i-- {
		seed(base.AddDate(0, 0, -i)) // Jun 1..10
	}
	// A fresh backup triggers retention for the slot.
	if err := r.RunProject(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.ProjectBackups(p.ID, store.BackupMySQL, 0)
	// keep_daily=7 distinct days (today + Jun 5..10) plus keep_weekly=4
	// distinct older weeks.
	if len(rows) != 7+4 {
		t.Fatalf("rows=%d, want 11", len(rows))
	}
	// Stored objects match surviving rows exactly.
	want := map[string]bool{}
	for _, b := range rows {
		want["bkt/"+b.ObjectKey] = true
	}
	fs3.mu.Lock()
	defer fs3.mu.Unlock()
	if len(fs3.objects) != len(want) {
		t.Fatalf("objects=%d, want %d", len(fs3.objects), len(want))
	}
	for k := range fs3.objects {
		if !want[k] {
			t.Fatalf("orphan object %q", k)
		}
	}
}

func TestRestoreEngine(t *testing.T) {
	r, st, _, eng, _ := testRunner(t)
	p, _ := st.CreateProject("acme", "acme", "https://x/acme", "")
	if _, err := st.CreateService(p.ID, "mysql", "db1", "u1", "ct", "h"); err != nil {
		t.Fatal(err)
	}
	if err := r.RunProject(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.ProjectBackups(p.ID, store.BackupMySQL, 1)
	got, err := r.Restore(context.Background(), rows[0].ID, "scratch1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != store.BackupMySQL || got.Target != "scratch1" || got.Bytes == 0 {
		t.Fatalf("restored: %+v", got)
	}
	eng.mu.Lock()
	n := len(eng.restores)
	var first string
	if n > 0 {
		first = eng.restores[0]
	}
	eng.mu.Unlock()
	if n != 1 || !strings.HasPrefix(first, "scratch1\n-- dump\n") {
		t.Fatalf("restores: %q", first)
	}
	// Default target is the tenant database.
	if _, err := r.Restore(context.Background(), rows[0].ID, ""); err != nil {
		t.Fatal(err)
	}
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if len(eng.restores) != 2 || !strings.HasPrefix(eng.restores[1], "db1\n") {
		t.Fatalf("restores: %q", eng.restores)
	}
}

func TestRestoreVolume(t *testing.T) {
	r, st, _, _, dock := testRunner(t)
	p, _ := st.CreateProject("acme", "acme", "https://x/acme", "")
	sp := "/data"
	if _, err := st.UpdateProjectSettings(p.ID, store.ProjectSettings{StoragePath: &sp}); err != nil {
		t.Fatal(err)
	}
	dep, _ := st.CreateDeployment(p.ID, "aaa", "main", store.StatusReady)
	_ = st.SetDeploymentRuntime(dep.ID, "c1", 1234)
	_ = st.MarkProduction(p.ID, dep.ID)
	if err := r.RunProject(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	rows, _ := st.ProjectBackups(p.ID, store.BackupVolume, 1)
	dock.mu.Lock()
	dock.cmds = nil
	dock.stdins = nil
	dock.mu.Unlock()
	got, err := r.Restore(context.Background(), rows[0].ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != store.BackupVolume || got.Target != "/data" {
		t.Fatalf("restored: %+v", got)
	}
	dock.mu.Lock()
	defer dock.mu.Unlock()
	if len(dock.cmds) != 2 {
		t.Fatalf("cmds: %v", dock.cmds)
	}
	joined := strings.Join(dock.cmds[0], " ") + "\n" + strings.Join(dock.cmds[1], " ")
	if !strings.Contains(joined, "find /data -mindepth 1 -delete") || !strings.Contains(joined, "tar xz -C /data") {
		t.Fatalf("cmds: %v", dock.cmds)
	}
	if len(dock.stdins) != 1 || string(dock.stdins[0]) != "fake-tar-bytes" {
		t.Fatalf("stdins: %q", dock.stdins)
	}
}

func TestStateBackup(t *testing.T) {
	r, st, fs3, _, _ := testRunner(t)
	if _, err := st.CreateProject("acme", "acme", "https://x/acme", ""); err != nil {
		t.Fatal(err)
	}
	if err := r.RunState(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, err := st.StateBackups(10)
	if err != nil || len(rows) != 1 || rows[0].Status != store.BackupSuccess {
		t.Fatalf("rows: %+v %v", rows, err)
	}
	raw := openBlob(t, fs3, r.Box, rows[0])
	if !bytes.HasPrefix(raw, []byte("SQLite format 3\x00")) {
		t.Fatalf("not a sqlite file: %q", raw[:32])
	}
	// State restores refuse the live path.
	if _, err := r.Restore(context.Background(), rows[0].ID, ""); err == nil ||
		!strings.Contains(err.Error(), "state-restore") {
		t.Fatalf("err=%v", err)
	}
}
