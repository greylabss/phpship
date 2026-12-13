package runtime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"phpship/internal/store"
)

// fakeDocker records calls and pretends every operation succeeds.
type fakeDocker struct {
	mu       sync.Mutex
	built    []string
	running  map[string]int // name -> port
	envFiles map[string]string
	images   map[string]string
	commands map[string][]string
	runOpts  map[string]RunOptions
	networks []string
	volumes  []string
	execs    map[string][][]string
	removedC []string
	removedI []string
	runErr   error
	execErr  error
	execOut  string
	// execBlock makes Exec wait for ctx cancellation (timeout tests).
	execBlock bool
}

func newFake() *fakeDocker {
	return &fakeDocker{running: map[string]int{}, images: map[string]string{}, commands: map[string][]string{}}
}

func (f *fakeDocker) Build(_ context.Context, _, tag string, log LogWriter) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.built = append(f.built, tag)
	if log != nil {
		_, _ = log.Write([]byte("fake build ok\n"))
	}
	return nil
}

func (f *fakeDocker) Run(_ context.Context, name, image string, opts RunOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runErr != nil {
		return f.runErr
	}
	f.running[name] = opts.Port
	f.images[name] = image
	f.commands[name] = opts.Command
	if f.runOpts == nil {
		f.runOpts = map[string]RunOptions{}
	}
	f.runOpts[name] = opts
	if opts.EnvFile != "" {
		data, err := os.ReadFile(opts.EnvFile)
		if err != nil {
			return err
		}
		if f.envFiles == nil {
			f.envFiles = map[string]string{}
		}
		f.envFiles[name] = string(data)
	}
	return nil
}

func (f *fakeDocker) Wait(_ context.Context, _ string) (int, error) { return 0, nil }

func (f *fakeDocker) RemoveContainer(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedC = append(f.removedC, name)
	delete(f.running, name)
	return nil
}

func (f *fakeDocker) RemoveImage(_ context.Context, tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedI = append(f.removedI, tag)
	return nil
}

func (f *fakeDocker) ImageExists(_ context.Context, tag string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.removedI {
		if r == tag {
			return false
		}
	}
	for _, b := range f.built {
		if b == tag {
			return true
		}
	}
	return false
}

func (f *fakeDocker) EnsureNetwork(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networks = append(f.networks, name)
	return nil
}

func (f *fakeDocker) EnsureVolume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.volumes = append(f.volumes, name)
	return nil
}

func (f *fakeDocker) RemoveVolume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedI = append(f.removedI, "vol:"+name)
	return nil
}

func (f *fakeDocker) Exec(ctx context.Context, name string, opts ExecOptions) (string, error) {
	f.mu.Lock()
	if f.execs == nil {
		f.execs = map[string][][]string{}
	}
	f.execs[name] = append(f.execs[name], opts.Cmd)
	block := f.execBlock
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return "", ctx.Err()
	}
	if opts.Stdout != nil && f.execErr == nil {
		_, _ = io.WriteString(opts.Stdout, f.execOut)
		return "", nil
	}
	return f.execOut, f.execErr
}

func (f *fakeDocker) Port(_ context.Context, name string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running[name], nil
}

func (f *fakeDocker) Logs(_ context.Context, name string, _ int) (string, error) {
	return "fake logs for " + name, nil
}

// fixtureRepo creates a committable PHP repo and returns its path.
func fixtureRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.php"), []byte("<?php echo 'hi';"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "master"}, {"add", "."}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

// fixtureLaravelRepo creates a committable Laravel-shaped repo.
func fixtureLaravelRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"artisan", "public/index.php", "storage/app/.gitkeep", "bootstrap/cache/.gitkeep"} {
		full := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-b", "master"}, {"add", "."}, {"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	return dir
}

func okGet(status int) func(string) (*http.Response, error) {
	return func(string) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	}
}

func errGet(err error) func(string) (*http.Response, error) {
	return func(string) (*http.Response, error) { return nil, err }
}

func testDeployer(t *testing.T, fd *fakeDocker, get func(string) (*http.Response, error)) (*Deployer, *store.Store, *store.Project) {
	t.Helper()
	return testDeployerWithRepo(t, fd, get, fixtureRepo(t))
}

func testDeployerWithRepo(t *testing.T, fd *fakeDocker, get func(string) (*http.Response, error), repo string) (*Deployer, *store.Store, *store.Project) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p, err := s.CreateProject("demo", "demo", repo, "master")
	if err != nil {
		t.Fatal(err)
	}
	d := &Deployer{Store: s, Docker: fd, LogDir: t.TempDir(), HealthTimeout: 5 * time.Second, HealthInterval: 10 * time.Millisecond, Get: get}
	return d, s, p
}

func strptr(s string) *string { return &s }

func TestDeployLaravelMountsStorageVolume(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployerWithRepo(t, fd, okGet(200), fixtureLaravelRepo(t))
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	vol := StorageVolumeName("demo")
	if len(fd.volumes) != 1 || fd.volumes[0] != vol {
		t.Fatalf("volumes ensured: %v", fd.volumes)
	}
	want := vol + ":/var/www/html/storage"
	opts := fd.runOpts[dep.Container]
	if len(opts.Volumes) != 1 || opts.Volumes[0] != want {
		t.Fatalf("web volumes: %v, want [%s]", opts.Volumes, want)
	}
	got, _ := s.ProjectByID(p.ID)
	if got.StoragePath != "/var/www/html/storage" {
		t.Fatalf("storage_path=%q", got.StoragePath)
	}
}

func TestDeployPlainPHPHasNoVolumeOrMigrations(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if len(fd.volumes) != 0 {
		t.Fatalf("volumes ensured: %v", fd.volumes)
	}
	if len(fd.runOpts[dep.Container].Volumes) != 0 {
		t.Fatalf("web volumes: %v", fd.runOpts[dep.Container].Volumes)
	}
	if len(fd.execs) != 0 {
		t.Fatalf("execs ran: %v", fd.execs)
	}
	got, _ := s.ProjectByID(p.ID)
	if got.StoragePath != "" {
		t.Fatalf("storage_path=%q", got.StoragePath)
	}
}

func TestDeployMigrations(t *testing.T) {
	fd := newFake()
	fd.execOut = "migrated 3 tables\n"
	d, _, p := testDeployer(t, fd, okGet(200))
	if _, err := d.Store.UpdateProjectSettings(p.ID, store.ProjectSettings{MigrateCommand: strptr("php artisan migrate --force")}); err != nil {
		t.Fatal(err)
	}
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	execs := fd.execs[dep.Container]
	if len(execs) != 1 || len(execs[0]) != 3 || execs[0][2] != "php artisan migrate --force" {
		t.Fatalf("execs: %v", fd.execs)
	}
	data, _ := os.ReadFile(filepath.Join(d.LogDir, fmt.Sprintf("deploy-%d.log", dep.ID)))
	if !bytes.Contains(data, []byte("migrated 3 tables")) {
		t.Fatalf("migration output missing from log: %q", data)
	}
}

func TestDeployMigrationsFailureKeepsOldProduction(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	first, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProjectSettings(p.ID, store.ProjectSettings{MigrateCommand: strptr("php artisan migrate --force")}); err != nil {
		t.Fatal(err)
	}
	fd.execErr = fmt.Errorf("exit status 1")
	broken, err := d.Deploy(context.Background(), p.ID, Options{})
	if err == nil || !strings.Contains(err.Error(), "migrations:") {
		t.Fatalf("err=%v status=%s", err, broken.Status)
	}
	if broken.Status != store.StatusFailed {
		t.Fatalf("status=%q", broken.Status)
	}
	live, _ := s.ProductionDeployment(p.ID)
	if live.ID != first.ID {
		t.Fatalf("production flipped to %d", live.ID)
	}
	tag := ImageTag("demo", broken.ID)
	found := false
	for _, r := range fd.removedI {
		if r == tag {
			found = true
		}
	}
	if !found {
		t.Fatalf("broken image %s not removed: %v", tag, fd.removedI)
	}
}

func TestDeployMigrationsTimeout(t *testing.T) {
	fd := newFake()
	fd.execBlock = true
	d, _, p := testDeployer(t, fd, okGet(200))
	d.MigrateTimeout = 50 * time.Millisecond
	if _, err := d.Store.UpdateProjectSettings(p.ID, store.ProjectSettings{MigrateCommand: strptr("sleep 60")}); err != nil {
		t.Fatal(err)
	}
	_, err := d.Deploy(context.Background(), p.ID, Options{})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v", err)
	}
}

func TestDeployResourceLimits(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	if _, err := s.UpdateProjectSettings(p.ID, store.ProjectSettings{CPULimit: strptr("1.5"), MemoryLimit: strptr("512m")}); err != nil {
		t.Fatal(err)
	}
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	opts := fd.runOpts[dep.Container]
	if opts.CPUs != "1.5" || opts.Memory != "512m" {
		t.Fatalf("project limits lost: %+v", opts)
	}
	// Empty project limits fall back to the deployer defaults.
	if _, err := s.UpdateProjectSettings(p.ID, store.ProjectSettings{CPULimit: strptr(""), MemoryLimit: strptr("")}); err != nil {
		t.Fatal(err)
	}
	d.DefaultCPU, d.DefaultMemory = "0.5", "256m"
	dep2, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	opts2 := fd.runOpts[dep2.Container]
	if opts2.CPUs != "0.5" || opts2.Memory != "256m" {
		t.Fatalf("default limits lost: %+v", opts2)
	}
}

func TestDeploySuccess(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if dep.Status != store.StatusReady || !dep.Production {
		t.Fatalf("status=%q production=%v", dep.Status, dep.Production)
	}
	if dep.Container == "" || dep.Port == 0 {
		t.Fatalf("missing runtime: %+v", dep)
	}
	if dep.SHA == "" {
		t.Fatal("sha not recorded")
	}
	live, err := s.ProductionDeployment(p.ID)
	if err != nil {
		t.Fatalf("production: %v", err)
	}
	if live.ID != dep.ID || live.Port != dep.Port {
		t.Fatalf("live mismatch: %+v", live)
	}
	// Build log file exists and holds output.
	logPath := filepath.Join(d.LogDir, fmt.Sprintf("deploy-%d.log", dep.ID))
	data, err := os.ReadFile(logPath)
	if err != nil || !bytes.Contains(data, []byte("fake build ok")) {
		t.Fatalf("log file: %v %q", err, data)
	}
}

func TestDeployUnhealthyKeepsOldProduction(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	first, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	d.Get = okGet(500)
	second, err := d.Deploy(context.Background(), p.ID, Options{})
	if err == nil {
		t.Fatal("expected health failure")
	}
	if second.Status != store.StatusFailed {
		t.Fatalf("status=%q", second.Status)
	}
	live, err := s.ProductionDeployment(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if live.ID != first.ID {
		t.Fatalf("production flipped to failed deploy: %d", live.ID)
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if _, ok := fd.running[second.Container]; ok {
		t.Fatal("failed container still running")
	}
	if _, ok := fd.running[first.Container]; !ok {
		t.Fatal("old production container was removed")
	}
}

func TestDeployTimeout(t *testing.T) {
	fd := newFake()
	d, _, p := testDeployer(t, fd, errGet(fmt.Errorf("connection refused")))
	d.HealthTimeout = 50 * time.Millisecond
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout, got %v", err)
	}
	if dep.Status != store.StatusFailed {
		t.Fatalf("status=%q", dep.Status)
	}
}

func TestDeployConflict(t *testing.T) {
	fd := newFake()
	block := make(chan struct{})
	d, _, p := testDeployer(t, fd, func(string) (*http.Response, error) {
		<-block
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}, nil
	})
	d.HealthInterval = 5 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := d.Deploy(context.Background(), p.ID, Options{})
		done <- err
	}()
	time.Sleep(200 * time.Millisecond) // let the first deploy take the slot
	if _, err := d.Deploy(context.Background(), p.ID, Options{}); err == nil {
		t.Fatal("expected conflict")
	} else if _, ok := err.(ErrConflict); !ok {
		t.Fatalf("expected ErrConflict, got %T", err)
	}
	close(block)
	if err := <-done; err != nil {
		t.Fatalf("first deploy: %v", err)
	}
}

func TestStop(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Stop(context.Background(), dep.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.DeploymentByID(dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.StatusStopped || got.Production || got.Container != "" || got.Port != 0 {
		t.Fatalf("not stopped: %+v", got)
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if _, ok := fd.running[dep.Container]; ok {
		t.Fatal("container still running")
	}
}

func TestRollback(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	first, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// The first deploy's container was retired on the flip.
	fd.mu.Lock()
	_, firstRunning := fd.running[first.Container]
	_, secondRunning := fd.running[second.Container]
	fd.mu.Unlock()
	if firstRunning || !secondRunning {
		t.Fatalf("first=%v second=%v", firstRunning, secondRunning)
	}
	back, err := d.Rollback(context.Background(), p.ID, first.ID, nil)
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if back.ID != first.ID || !back.Production || back.Status != store.StatusReady {
		t.Fatalf("rolled back to %+v", back)
	}
	live, _ := s.ProductionDeployment(p.ID)
	if live.ID != first.ID {
		t.Fatalf("live=%d", live.ID)
	}
	fd.mu.Lock()
	_, secondStillRunning := fd.running[second.Container]
	_, firstRunningAgain := fd.running[first.Container]
	fd.mu.Unlock()
	if secondStillRunning || !firstRunningAgain {
		t.Fatalf("second=%v first=%v", secondStillRunning, firstRunningAgain)
	}
	// Rolling back to the current production is a no-op.
	if _, err := d.Rollback(context.Background(), p.ID, first.ID, nil); err != nil {
		t.Fatalf("noop rollback: %v", err)
	}
}

func TestRollbackFailedDeploy(t *testing.T) {
	fd := newFake()
	d, _, p := testDeployer(t, fd, okGet(200))
	if _, err := d.Deploy(context.Background(), p.ID, Options{}); err != nil {
		t.Fatal(err)
	}
	d.Get = okGet(500)
	bad, err := d.Deploy(context.Background(), p.ID, Options{})
	if err == nil {
		t.Fatal("expected failure")
	}
	if _, err := d.Rollback(context.Background(), p.ID, bad.ID, nil); err == nil {
		t.Fatal("expected rollback to fail: image was cleaned up")
	}
}

func TestEnvReachesContainers(t *testing.T) {
	fd := newFake()
	d, _, p := testDeployer(t, fd, okGet(200))
	env := map[string]string{"FOO": "bar", "EMPTY": ""}
	dep, err := d.Deploy(context.Background(), p.ID, Options{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	fd.mu.Lock()
	content := fd.envFiles[dep.Container]
	fd.mu.Unlock()
	if !strings.Contains(content, "FOO=bar\n") || !strings.Contains(content, "EMPTY=\n") {
		t.Fatalf("deploy env file: %q", content)
	}
	if _, err := d.Deploy(context.Background(), p.ID, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Rollback(context.Background(), p.ID, dep.ID, env); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	fd.mu.Lock()
	rollContent := fd.envFiles[dep.Container]
	fd.mu.Unlock()
	if !strings.Contains(rollContent, "FOO=bar\n") {
		t.Fatalf("rollback env file: %q", rollContent)
	}
}

func TestWorkerReplacedOnDeploy(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	if err := s.SetWorker(p.ID, "php artisan queue:work", true); err != nil {
		t.Fatal(err)
	}
	first, err := d.Deploy(context.Background(), p.ID, Options{Env: map[string]string{"Q": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	wname := WorkerContainerName(p.Slug)
	fd.mu.Lock()
	img1, ok1 := fd.images[wname]
	cmd := fd.commands[wname]
	wenv := fd.envFiles[wname]
	fd.mu.Unlock()
	if !ok1 || img1 != ImageTag(p.Slug, first.ID) {
		t.Fatalf("worker image: %q", img1)
	}
	if len(cmd) != 3 || cmd[2] != "php artisan queue:work" {
		t.Fatalf("worker command: %v", cmd)
	}
	if !strings.Contains(wenv, "Q=1\n") {
		t.Fatalf("worker env: %q", wenv)
	}
	w, _ := s.GetWorker(p.ID)
	if w.Container != wname {
		t.Fatalf("worker row: %+v", w)
	}
	second, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	fd.mu.Lock()
	img2 := fd.images[wname]
	fd.mu.Unlock()
	if img2 != ImageTag(p.Slug, second.ID) {
		t.Fatalf("worker not replaced: %q", img2)
	}
	// Disabled workers are left alone.
	if err := s.SetWorker(p.ID, "php artisan queue:work", false); err != nil {
		t.Fatal(err)
	}
	fd.mu.Lock()
	delete(fd.images, wname)
	fd.mu.Unlock()
	if _, err := d.Deploy(context.Background(), p.ID, Options{}); err != nil {
		t.Fatal(err)
	}
	fd.mu.Lock()
	_, restarted := fd.images[wname]
	fd.mu.Unlock()
	if restarted {
		t.Fatal("disabled worker was started")
	}
}

func TestNetworkEnsured(t *testing.T) {
	fd := newFake()
	d, _, p := testDeployer(t, fd, okGet(200))
	d.Network = "phpship"
	dep, err := d.Deploy(context.Background(), p.ID, Options{})
	if err != nil {
		t.Fatal(err)
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if len(fd.networks) != 1 || fd.networks[0] != "phpship" {
		t.Fatalf("networks=%v", fd.networks)
	}
	_ = dep
}

func TestDeployReusesPrecreatedRow(t *testing.T) {
	fd := newFake()
	d, s, p := testDeployer(t, fd, okGet(200))
	row, err := s.CreateDeployment(p.ID, "", "master", store.StatusQueued)
	if err != nil {
		t.Fatal(err)
	}
	dep, err := d.Deploy(context.Background(), p.ID, Options{DeploymentID: row.ID})
	if err != nil {
		t.Fatal(err)
	}
	if dep.ID != row.ID {
		t.Fatalf("new row %d, expected %d", dep.ID, row.ID)
	}
	rows, _ := s.Deployments(p.ID, 10)
	if len(rows) != 1 {
		t.Fatalf("%d rows", len(rows))
	}
}

func TestNames(t *testing.T) {
	if got := ContainerName("My App!", 3); got != "phpship-my-app-d3" {
		t.Fatalf("container: %q", got)
	}
	if got := ImageTag("My App!", 3); got != "phpship-my-app:d3" {
		t.Fatalf("image: %q", got)
	}
}
