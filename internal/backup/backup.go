// Package backup takes encrypted project and platform backups to S3
// storage (Cloudflare R2), on schedule and on demand, with retention.
// Every item flows: produce -> gzip -> seal -> upload; the store never
// holds readable data.
package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"phpship/internal/cron"
	"phpship/internal/runtime"
	"phpship/internal/s3"
	"phpship/internal/secret"
	"phpship/internal/store"
)

// Engine dumps and restores one data-service engine (mysql, postgres,
// redis). Managers implement it structurally; the runner never imports
// engine packages.
type Engine interface {
	Backup(ctx context.Context, svc *store.Service, w io.Writer) error
	Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error
}

// Settings keys for the backup store.
const (
	KeyEndpoint  = "s3.endpoint"
	KeyBucket    = "s3.bucket"
	KeyRegion    = "s3.region"
	KeyAccessKey = "s3.access_key"
	KeySecret    = "s3.secret" // encrypted with the platform key
)

// StateSchedule backs up platform state nightly; state retention is fixed.
const (
	StateSchedule  = "0 3 * * *"
	StateKeepDaily = 7
	StateKeepWeek  = 4
	// FailedRowsKept caps failed-run history per slot.
	FailedRowsKept = 20
)

// ErrActive reports a backup trigger for a slot that is already running.
var ErrActive = errors.New("backup already running")

// Config describes the backup store.
type Config struct {
	Endpoint  string
	Bucket    string
	Region    string
	AccessKey string
	SecretKey string // plaintext
}

// LoadConfig reads the backup store config. Configured is false when the
// owner never saved one.
func LoadConfig(st *store.Store, box *secret.Box) (cfg Config, configured bool, err error) {
	get := func(k string) string {
		v, _ := st.GetSetting(k)
		return v
	}
	cfg = Config{
		Endpoint:  get(KeyEndpoint),
		Bucket:    get(KeyBucket),
		Region:    get(KeyRegion),
		AccessKey: get(KeyAccessKey),
	}
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" {
		return Config{}, false, nil
	}
	ct := get(KeySecret)
	if ct == "" {
		return Config{}, false, nil
	}
	if box == nil {
		return Config{}, false, fmt.Errorf("master key is required to read backup storage")
	}
	sk, err := box.Decrypt(ct)
	if err != nil {
		return Config{}, false, fmt.Errorf("backup secret: %v", err)
	}
	cfg.SecretKey = sk
	if cfg.Region == "" {
		cfg.Region = "auto"
	}
	return cfg, true, nil
}

// SaveConfig validates and stores the backup store config, secret
// encrypted. Callers round-trip TestStore to prove the bucket works.
func SaveConfig(st *store.Store, box *secret.Box, cfg Config) error {
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return fmt.Errorf("endpoint, bucket, access key and secret key are all required")
	}
	if cfg.Region == "" {
		cfg.Region = "auto"
	}
	ct, err := box.Encrypt(cfg.SecretKey)
	if err != nil {
		return err
	}
	for k, v := range map[string]string{
		KeyEndpoint: cfg.Endpoint, KeyBucket: cfg.Bucket, KeyRegion: cfg.Region,
		KeyAccessKey: cfg.AccessKey, KeySecret: ct,
	} {
		if err := st.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (c Config) Client() *s3.Client {
	return &s3.Client{Endpoint: c.Endpoint, Bucket: c.Bucket, Region: c.Region,
		AccessKey: c.AccessKey, SecretKey: c.SecretKey}
}

// TestStore proves a bucket works end to end: ensure, put, get, compare,
// delete. A typo surfaces now, not at 3 a.m.
func TestStore(ctx context.Context, c *s3.Client) error {
	if err := c.EnsureBucket(ctx); err != nil {
		return fmt.Errorf("bucket: %v", err)
	}
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	key := "phpship-write-test-" + hex.EncodeToString(nonce)
	want := []byte("phpship backup store test " + hex.EncodeToString(nonce))
	if err := c.PutBytes(ctx, key, want); err != nil {
		return fmt.Errorf("put: %v", err)
	}
	var got bytes.Buffer
	if err := c.Get(ctx, key, &got); err != nil {
		return fmt.Errorf("get: %v", err)
	}
	if got.String() != string(want) {
		_ = c.Delete(ctx, key)
		return fmt.Errorf("roundtrip mismatch")
	}
	if err := c.Delete(ctx, key); err != nil {
		return fmt.Errorf("delete: %v", err)
	}
	return nil
}

// Runner takes scheduled and manual backups.
type Runner struct {
	Store   *store.Store
	Box     *secret.Box
	Docker  runtime.Docker
	Engines map[string]Engine
	// WorkDir stages backup files; default os.TempDir().
	WorkDir string
	// TickInterval paces due checks. Default 1 minute.
	TickInterval time.Duration
	// Now is the clock, for tests.
	Now func() time.Time

	mu     sync.Mutex
	active map[string]bool
}

func (r *Runner) tick() time.Duration {
	if r.TickInterval > 0 {
		return r.TickInterval
	}
	return time.Minute
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) claim(slot string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		r.active = map[string]bool{}
	}
	if r.active[slot] {
		return false
	}
	r.active[slot] = true
	return true
}

func (r *Runner) release(slot string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, slot)
}

func (r *Runner) stage() (string, error) {
	base := r.WorkDir
	if base == "" {
		base = os.TempDir()
	}
	return os.MkdirTemp(base, "phpship-backup-*")
}

// Start sweeps interrupted rows and launches the due-check loop; it stops
// with ctx.
func (r *Runner) Start(ctx context.Context) {
	_, _ = r.Store.FailStaleRunning(r.now())
	go func() {
		ticker := time.NewTicker(r.tick())
		defer ticker.Stop()
		r.once(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.once(ctx)
			}
		}
	}()
}

// once backs up every due slot: each enabled project's engine and volume
// items plus platform state.
func (r *Runner) once(ctx context.Context) {
	cfg, ok, err := LoadConfig(r.Store, r.Box)
	if err != nil || !ok {
		return // unconfigured: nothing to do (trigger endpoints 503)
	}
	now := r.now()
	for _, p := range r.projects() {
		if !p.BackupEnabled {
			continue
		}
		sched, err := cron.Parse(p.BackupSchedule)
		if err != nil {
			continue // validated at write time; skip the corrupt
		}
		pid := p.ID
		for _, kind := range r.slotKinds(p.ID, p.StoragePath != "") {
			mark := p.CreatedAt
			if last, err := r.Store.LatestBackup(&pid, kind); err == nil {
				mark = last.CreatedAt
			}
			next, err := sched.Next(mark)
			if err != nil || next.After(now) {
				continue
			}
			r.backupItem(ctx, cfg, &p, kind)
		}
	}
	r.backupStateIfDue(ctx, cfg, now)
}

// slotKinds lists the backup slots for a project: one per attached engine
// plus the storage volume when the project has one.
func (r *Runner) slotKinds(projectID int64, hasVolume bool) []string {
	var kinds []string
	if svcs, err := r.Store.Services(projectID); err == nil {
		for _, s := range svcs {
			if _, ok := r.Engines[s.Engine]; ok {
				kinds = append(kinds, s.Engine)
			}
		}
	}
	if hasVolume {
		kinds = append(kinds, store.BackupVolume)
	}
	return kinds
}

func (r *Runner) projects() []store.Project {
	ps, err := r.Store.Projects()
	if err != nil {
		return nil
	}
	return ps
}

// RunProject backs up every slot of one project now (manual trigger).
// Slots already running fail fast with ErrActive wrapped per slot; the
// returned error joins per-slot failures.
func (r *Runner) RunProject(ctx context.Context, projectID int64) error {
	cfg, ok, err := LoadConfig(r.Store, r.Box)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("backup storage is not configured")
	}
	p, err := r.Store.ProjectByID(projectID)
	if err != nil {
		return err
	}
	var fails []error
	for _, kind := range r.slotKinds(p.ID, p.StoragePath != "") {
		if err := r.backupItem(ctx, cfg, p, kind); err != nil {
			fails = append(fails, fmt.Errorf("%s: %v", kind, err))
		}
	}
	return errors.Join(fails...)
}

// RunState backs up platform state now.
func (r *Runner) RunState(ctx context.Context) error {
	cfg, ok, err := LoadConfig(r.Store, r.Box)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("backup storage is not configured")
	}
	return r.backupState(ctx, cfg)
}

func (r *Runner) backupStateIfDue(ctx context.Context, cfg Config, now time.Time) {
	sched, err := cron.Parse(StateSchedule)
	if err != nil {
		return
	}
	mark := time.Time{}
	if last, err := r.Store.LatestBackup(nil, store.BackupState); err == nil {
		mark = last.CreatedAt
	}
	next, err := sched.Next(mark)
	if err != nil || next.After(now) {
		return
	}
	_ = r.backupState(ctx, cfg)
}

func (r *Runner) backupState(ctx context.Context, cfg Config) error {
	slot := "state"
	if !r.claim(slot) {
		return ErrActive
	}
	defer r.release(slot)
	row, err := r.Store.CreateBackup(nil, store.BackupState)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("phpship/state/%s-%d.bin", r.now().UTC().Format("20060102T150405Z"), row.ID)
	err = r.storeBlob(ctx, cfg, row.ID, key, func(dir string) (string, error) {
		raw := filepath.Join(dir, "state.db")
		if err := r.Store.Snapshot(raw); err != nil {
			return "", err
		}
		return raw, nil
	})
	r.retain(nil, store.BackupState, StateKeepDaily, StateKeepWeek, cfg)
	return err
}

// backupItem backs up one project slot. A missing live deployment skips
// the volume slot silently: there is no container to read from yet.
func (r *Runner) backupItem(ctx context.Context, cfg Config, p *store.Project, kind string) error {
	slot := fmt.Sprintf("p%d/%s", p.ID, kind)
	if !r.claim(slot) {
		return ErrActive
	}
	defer r.release(slot)
	pid := p.ID
	var produce func(dir string) (string, error)
	switch kind {
	case store.BackupVolume:
		live, err := r.Store.ProductionDeployment(p.ID)
		if err != nil || live.Container == "" {
			return nil // nothing live: nothing to read
		}
		produce = func(dir string) (string, error) {
			return r.dumpVolume(ctx, live.Container, p.StoragePath, dir)
		}
	default:
		eng, ok := r.Engines[kind]
		if !ok {
			return fmt.Errorf("engine %q is not running on this server", kind)
		}
		svc, err := r.Store.Service(p.ID, kind)
		if err != nil {
			return err
		}
		produce = func(dir string) (string, error) {
			return r.dumpEngine(ctx, eng, svc, dir)
		}
	}
	row, err := r.Store.CreateBackup(&pid, kind)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("phpship/p/%s/%s/%s-%d.bin", p.Slug, kind,
		r.now().UTC().Format("20060102T150405Z"), row.ID)
	err = r.storeBlob(ctx, cfg, row.ID, key, produce)
	r.retain(&pid, kind, p.BackupKeepDaily, p.BackupKeepWeekly, cfg)
	return err
}

// dumpVolume tars a live container's storage path into dir, returning the
// archive path.
func (r *Runner) dumpVolume(ctx context.Context, container, storagePath, dir string) (string, error) {
	raw := filepath.Join(dir, "volume.tar")
	f, err := os.Create(raw)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = r.Docker.Exec(ctx, container, runtime.ExecOptions{
		Cmd: []string{"sh", "-c", "tar cz -C " + storagePath + " ."}, Stdout: f,
	})
	if err != nil {
		return "", fmt.Errorf("volume dump (needs tar+sh in the image): %v", err)
	}
	return raw, nil
}

func (r *Runner) dumpEngine(ctx context.Context, eng Engine, svc *store.Service, dir string) (string, error) {
	raw := filepath.Join(dir, "dump.sql")
	f, err := os.Create(raw)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := eng.Backup(ctx, svc, f); err != nil {
		return "", err
	}
	return raw, nil
}

// storeBlob gzips, seals and uploads one produced file, finishing the row.
// The sealed bytes never touch the database; only their checksum does.
func (r *Runner) storeBlob(ctx context.Context, cfg Config, rowID int64, key string, produce func(dir string) (string, error)) error {
	start := r.now()
	finish := func(status string, size int64, checksum, key string, format string, args ...any) error {
		msg := ""
		if format != "" {
			msg = fmt.Sprintf(format, args...)
		}
		ferr := r.Store.FinishBackup(rowID, status, key, size, checksum, r.now().Sub(start).Milliseconds(), msg)
		if msg != "" {
			return errors.New(msg)
		}
		return ferr
	}
	dir, err := r.stage()
	if err != nil {
		return finish(store.BackupFailed, 0, "", "", "stage: %v", err)
	}
	defer os.RemoveAll(dir)
	raw, err := produce(dir)
	if err != nil {
		return finish(store.BackupFailed, 0, "", "", "%v", err)
	}
	gz := filepath.Join(dir, "blob.gz")
	if err := gzipFile(raw, gz); err != nil {
		return finish(store.BackupFailed, 0, "", "", "gzip: %v", err)
	}
	plain, err := os.ReadFile(gz)
	if err != nil {
		return finish(store.BackupFailed, 0, "", "", "read: %v", err)
	}
	// Whole-blob seal: dumps at this scale fit memory easily; a future
	// chunked seal can lift that ceiling without changing the format.
	sealed, err := r.Box.Seal(plain)
	if err != nil {
		return finish(store.BackupFailed, 0, "", "", "seal: %v", err)
	}
	enc := filepath.Join(dir, "blob.enc")
	if err := os.WriteFile(enc, sealed, 0o600); err != nil {
		return finish(store.BackupFailed, 0, "", "", "stage: %v", err)
	}
	sum := sha256.Sum256(sealed)
	checksum := hex.EncodeToString(sum[:])
	size, err := cfg.Client().PutFile(ctx, key, enc)
	if err != nil {
		return finish(store.BackupFailed, 0, "", "", "upload: %v", err)
	}
	return finish(store.BackupSuccess, size, checksum, key, "")
}

func gzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	w := gzip.NewWriter(out)
	if _, err := io.Copy(w, in); err != nil {
		w.Close()
		out.Close()
		return err
	}
	if err := w.Close(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// retain enforces GFS-lite retention for one slot: the newest success per
// day for keepDaily days plus the newest per ISO week for keepWeekly
// weeks; older successes lose their object and row. Failed rows keep the
// newest FailedRowsKept as history.
func (r *Runner) retain(pid *int64, kind string, keepDaily, keepWeekly int, cfg Config) {
	var rows []store.Backup
	var err error
	if pid == nil {
		rows, err = r.Store.StateBackups(0)
	} else {
		rows, err = r.Store.ProjectBackups(*pid, kind, 0)
	}
	if err != nil {
		return
	}
	keep := map[int64]bool{}
	seenDay := map[string]bool{}
	coveredWeek := map[string]bool{}
	keptWeeks := 0
	failed := 0
	// Rows arrive newest first.
	for _, b := range rows {
		if b.Status != store.BackupSuccess {
			failed++
			if failed <= FailedRowsKept {
				keep[b.ID] = true
			}
			continue
		}
		day := b.CreatedAt.UTC().Format("2006-01-02")
		yr, wk := b.CreatedAt.UTC().ISOWeek()
		week := fmt.Sprintf("%d-W%02d", yr, wk)
		if !seenDay[day] && len(seenDay) < keepDaily {
			seenDay[day] = true
			coveredWeek[week] = true // a daily covers its week too
			keep[b.ID] = true
			continue
		}
		// Weekly keeps skip covered weeks but never consume daily quota
		// (and dailies never consume the weekly count).
		if !coveredWeek[week] && keptWeeks < keepWeekly {
			coveredWeek[week] = true
			keptWeeks++
			keep[b.ID] = true
		}
	}
	for _, b := range rows {
		if keep[b.ID] {
			continue
		}
		if b.ObjectKey != "" {
			_ = cfg.Client().Delete(context.Background(), b.ObjectKey)
		}
		_ = r.Store.DeleteBackup(b.ID)
	}
}

// Restored describes a completed restore.
type Restored struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
	Bytes  int64  `json:"bytes"`
}

// Restore downloads, verifies (checksum), decrypts and loads one backup.
// database names the restore target for engine kinds ("" = original);
// volume restores need a live deployment to exec into. State backups
// restore only via the stopped-server command.
func (r *Runner) Restore(ctx context.Context, backupID int64, database string) (*Restored, error) {
	cfg, ok, err := LoadConfig(r.Store, r.Box)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("backup storage is not configured")
	}
	b, err := r.Store.BackupByID(backupID)
	if err != nil {
		return nil, err
	}
	if b.Status != store.BackupSuccess {
		return nil, fmt.Errorf("only successful backups restore (this one is %s)", b.Status)
	}
	if b.Kind == store.BackupState {
		return nil, fmt.Errorf("state backups restore only via: phpship state-restore (server stopped)")
	}
	if b.ProjectID == nil {
		return nil, fmt.Errorf("backup has no project")
	}
	dir, err := r.stage()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	enc := filepath.Join(dir, "blob.enc")
	f, err := os.Create(enc)
	if err != nil {
		return nil, err
	}
	if err := cfg.Client().Get(ctx, b.ObjectKey, f); err != nil {
		f.Close()
		return nil, fmt.Errorf("download: %v", err)
	}
	f.Close()
	sealed, err := os.ReadFile(enc)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(sealed)
	if hex.EncodeToString(sum[:]) != b.Checksum {
		return nil, fmt.Errorf("checksum mismatch: stored object differs from the recorded backup")
	}
	plain, err := r.Box.Open(sealed)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return nil, fmt.Errorf("gunzip: %v", err)
	}
	raw := filepath.Join(dir, "raw")
	out, err := os.Create(raw)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(out, gz)
	_ = gz.Close()
	_ = out.Close()
	if err != nil {
		return nil, fmt.Errorf("gunzip: %v", err)
	}
	switch b.Kind {
	case store.BackupVolume:
		return r.restoreVolume(ctx, *b.ProjectID, raw, n)
	default:
		return r.restoreEngine(ctx, b, database, raw, n)
	}
}

func (r *Runner) restoreEngine(ctx context.Context, b *store.Backup, database, raw string, n int64) (*Restored, error) {
	eng, ok := r.Engines[b.Kind]
	if !ok {
		return nil, fmt.Errorf("engine %q is not running on this server", b.Kind)
	}
	svc, err := r.Store.Service(*b.ProjectID, b.Kind)
	if err != nil {
		return nil, fmt.Errorf("no %s service on this project", b.Kind)
	}
	f, err := os.Open(raw)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	target := database
	if target == "" {
		target = svc.DBName
	}
	if err := eng.Restore(ctx, svc, target, f); err != nil {
		return nil, err
	}
	return &Restored{Kind: b.Kind, Target: target, Bytes: n}, nil
}

func (r *Runner) restoreVolume(ctx context.Context, projectID int64, raw string, n int64) (*Restored, error) {
	p, err := r.Store.ProjectByID(projectID)
	if err != nil {
		return nil, err
	}
	if p.StoragePath == "" {
		return nil, fmt.Errorf("project has no storage volume")
	}
	live, err := r.Store.ProductionDeployment(projectID)
	if err != nil || live.Container == "" {
		return nil, fmt.Errorf("volume restore needs a live deployment")
	}
	// Clear first so the restore reproduces the backup exactly.
	if _, err := r.Docker.Exec(ctx, live.Container, runtime.ExecOptions{
		Cmd: []string{"sh", "-c", "find " + p.StoragePath + " -mindepth 1 -delete"},
	}); err != nil {
		return nil, fmt.Errorf("clear volume: %v", err)
	}
	f, err := os.Open(raw)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := r.Docker.Exec(ctx, live.Container, runtime.ExecOptions{
		Cmd:   []string{"sh", "-c", "tar xz -C " + p.StoragePath},
		Stdin: f,
	}); err != nil {
		return nil, fmt.Errorf("load volume: %v", err)
	}
	return &Restored{Kind: store.BackupVolume, Target: p.StoragePath, Bytes: n}, nil
}

// RestoreStateFile downloads one state backup into destPath (a full
// database file). The server must be stopped; the caller swaps the file
// into place. An empty checksum skips the checksum check (the disaster
// path, where the recorded checksum is gone with the database); the
// sealed blob still fails to decrypt if tampered with.
func RestoreStateFile(ctx context.Context, cfg Config, objectKey, checksum, destPath string, box *secret.Box) error {
	dir := filepath.Dir(destPath)
	enc := filepath.Join(dir, "state-restore.enc")
	f, err := os.Create(enc)
	if err != nil {
		return err
	}
	if err := cfg.Client().Get(ctx, objectKey, f); err != nil {
		f.Close()
		return fmt.Errorf("download: %v", err)
	}
	f.Close()
	defer os.Remove(enc)
	sealed, err := os.ReadFile(enc)
	if err != nil {
		return err
	}
	if checksum != "" {
		sum := sha256.Sum256(sealed)
		if hex.EncodeToString(sum[:]) != checksum {
			return fmt.Errorf("checksum mismatch: stored object differs from the recorded backup")
		}
	}
	plain, err := box.Open(sealed)
	if err != nil {
		return fmt.Errorf("decrypt: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(plain))
	if err != nil {
		return fmt.Errorf("gunzip: %v", err)
	}
	defer gz.Close()
	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, gz); err != nil {
		out.Close()
		return fmt.Errorf("gunzip: %v", err)
	}
	return out.Close()
}
