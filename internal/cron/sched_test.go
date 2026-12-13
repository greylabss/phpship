package cron

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/store"
)

// scriptDocker is a programmable runtime.Docker.
type scriptDocker struct {
	mu        sync.Mutex
	runs      []scriptRun
	logText   string
	waitCode  int
	waitBlock chan struct{} // when non-nil, Wait blocks until closed or ctx ends
	removed   []string
}

type scriptRun struct {
	name    string
	image   string
	opts    runtime.RunOptions
	envFile string // captured content
}

func (d *scriptDocker) Build(context.Context, string, string, runtime.LogWriter) error {
	return nil
}

func (d *scriptDocker) Run(_ context.Context, name, image string, opts runtime.RunOptions) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := scriptRun{name: name, image: image, opts: opts}
	if opts.EnvFile != "" {
		data, err := os.ReadFile(opts.EnvFile)
		if err != nil {
			return err
		}
		r.envFile = string(data)
	}
	d.runs = append(d.runs, r)
	return nil
}

func (d *scriptDocker) Wait(ctx context.Context, _ string) (int, error) {
	if d.waitBlock != nil {
		select {
		case <-d.waitBlock:
			return d.waitCode, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return d.waitCode, nil
}

func (d *scriptDocker) RemoveContainer(_ context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.removed = append(d.removed, name)
	return nil
}

func (d *scriptDocker) RemoveImage(context.Context, string) error { return nil }
func (d *scriptDocker) ImageExists(context.Context, string) bool  { return true }
func (d *scriptDocker) EnsureNetwork(context.Context, string) error { return nil }
func (d *scriptDocker) EnsureVolume(context.Context, string) error  { return nil }
func (d *scriptDocker) RemoveVolume(context.Context, string) error  { return nil }
func (d *scriptDocker) Exec(context.Context, string, runtime.ExecOptions) (string, error) {
	return "", nil
}
func (d *scriptDocker) Port(context.Context, string) (int, error) { return 0, nil }
func (d *scriptDocker) Logs(_ context.Context, _ string, _ int) (string, error) {
	return d.logText, nil
}

func testScheduler(t *testing.T) (*Scheduler, *store.Store, *scriptDocker, *store.CronJob) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p, err := s.CreateProject("acme", "acme", "https://x/acme", "main")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := s.CreateDeployment(p.ID, "abc", "main", store.StatusDeploying)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkProduction(p.ID, dep.ID); err != nil {
		t.Fatal(err)
	}
	j, err := s.CreateJob(p.ID, "nightly", "0 2 * * *", "php artisan backup", 300, true)
	if err != nil {
		t.Fatal(err)
	}
	d := &scriptDocker{logText: "backup done\n"}
	sched := &Scheduler{
		Store:      s,
		Docker:     d,
		ResolveEnv: func(int64) (map[string]string, error) { return map[string]string{"FOO": "bar"}, nil },
	}
	return sched, s, d, j
}

// waitRun polls until the job has a finished run or the test times out.
func waitRun(t *testing.T, s *store.Store, jobID int64) store.CronRun {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		runs, err := s.Runs(jobID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status != store.RunRunning {
			return runs[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("run never finished: %+v", runs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTriggerSuccess(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	runID, err := sched.Trigger(j.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, s, j.ID)
	if run.ID != runID || run.Status != store.RunSuccess || run.ExitCode != 0 {
		t.Fatalf("run: %+v", run)
	}
	if run.Output != "backup done\n" {
		t.Fatalf("output: %q", run.Output)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.runs) != 1 {
		t.Fatalf("%d runs", len(d.runs))
	}
	r := d.runs[0]
	if r.image != "phpship-acme:d1" {
		t.Fatalf("image: %q", r.image)
	}
	if len(r.opts.Command) != 3 || r.opts.Command[2] != "php artisan backup" {
		t.Fatalf("command: %v", r.opts.Command)
	}
	if r.opts.Port != 0 {
		t.Fatalf("cron run publishes a port: %+v", r.opts)
	}
	if !strings.Contains(r.envFile, "FOO=bar\n") {
		t.Fatalf("env: %q", r.envFile)
	}
	if len(d.removed) != 1 || d.removed[0] != r.name {
		t.Fatalf("removed: %v", d.removed)
	}
}

func TestTriggerNoOverlap(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	d.waitBlock = make(chan struct{})
	if _, err := sched.Trigger(j.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // let the first claim land
	if _, err := sched.Trigger(j.ID); !errors.Is(err, ErrRunning) {
		t.Fatalf("second trigger: %v", err)
	}
	close(d.waitBlock)
	run := waitRun(t, s, j.ID)
	if run.Status != store.RunSuccess {
		t.Fatalf("run: %+v", run)
	}
	if _, err := sched.Trigger(j.ID); err != nil {
		t.Fatalf("trigger after finish: %v", err)
	}
	waitRun(t, s, j.ID)
}

func TestTriggerTimeout(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	d.waitBlock = make(chan struct{})
	defer close(d.waitBlock)
	if err := s.UpdateJob(j.ID, j.Name, j.Schedule, j.Command, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := sched.Trigger(j.ID); err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, s, j.ID)
	if run.Status != store.RunTimeout {
		t.Fatalf("run: %+v", run)
	}
	if !strings.Contains(run.Output, "timed out") {
		t.Fatalf("output: %q", run.Output)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.removed) != 1 {
		t.Fatal("timed-out container not removed")
	}
}

func TestTriggerExitCode(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	d.waitCode = 3
	if _, err := sched.Trigger(j.ID); err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, s, j.ID)
	if run.Status != store.RunFailed || run.ExitCode != 3 {
		t.Fatalf("run: %+v", run)
	}
}

func TestTriggerNoLiveDeployment(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	p2, _ := s.CreateProject("empty", "empty", "https://x/empty", "main")
	j2, _ := s.CreateJob(p2.ID, "j", "* * * * *", "echo", 60, true)
	if _, err := sched.Trigger(j2.ID); err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, s, j2.ID)
	if run.Status != store.RunFailed || !strings.Contains(run.Output, "no live deployment") {
		t.Fatalf("run: %+v", run)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.runs) != 0 {
		t.Fatal("container started without a live deployment")
	}
	_ = j
}

func TestTickFiresDueJob(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	// Pretend it is two minutes from now so the "* * * * *" would be due;
	// give this job an every-minute schedule first.
	if err := s.UpdateJob(j.ID, j.Name, "* * * * *", j.Command, j.TimeoutSecs, true); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Minute)
	sched.Now = func() time.Time { return future }
	sched.TickInterval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sched.Start(ctx)
	waitRun(t, s, j.ID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.runs) == 0 {
		t.Fatal("tick never fired the due job")
	}
}

func TestRunVolumeAndLimits(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	str := func(v string) *string { return &v }
	if _, err := s.UpdateProjectSettings(j.ProjectID, store.ProjectSettings{
		StoragePath: str("/var/www/html/storage"), CPULimit: str("2"), MemoryLimit: str("1g"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sched.Trigger(j.ID); err != nil {
		t.Fatal(err)
	}
	waitRun(t, s, j.ID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.runs) != 1 {
		t.Fatalf("runs=%d", len(d.runs))
	}
	opts := d.runs[0].opts
	if len(opts.Volumes) != 1 || opts.Volumes[0] != "phpship-acme-storage:/var/www/html/storage" {
		t.Fatalf("volumes: %v", opts.Volumes)
	}
	if opts.CPUs != "2" || opts.Memory != "1g" {
		t.Fatalf("limits: %+v", opts)
	}
	if !opts.NoRestart {
		t.Fatal("run container lost NoRestart")
	}
}

func TestRunDefaultLimits(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	sched.DefaultCPU, sched.DefaultMemory = "0.5", "256m"
	if _, err := sched.Trigger(j.ID); err != nil {
		t.Fatal(err)
	}
	waitRun(t, s, j.ID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.runs) != 1 {
		t.Fatalf("runs=%d", len(d.runs))
	}
	opts := d.runs[0].opts
	if opts.CPUs != "0.5" || opts.Memory != "256m" {
		t.Fatalf("default limits lost: %+v", opts)
	}
	if len(opts.Volumes) != 0 {
		t.Fatalf("volumes without storage path: %v", opts.Volumes)
	}
}

func TestTickSkipsDisabledAndFuture(t *testing.T) {
	sched, s, d, j := testScheduler(t)
	if err := s.UpdateJob(j.ID, j.Name, j.Schedule, j.Command, j.TimeoutSecs, false); err != nil {
		t.Fatal(err)
	}
	sched.TickInterval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sched.Start(ctx)
	time.Sleep(100 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.runs) != 0 {
		t.Fatalf("disabled job ran: %+v", d.runs)
	}
}
