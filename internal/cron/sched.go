package cron

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"phpship/internal/runtime"
	"phpship/internal/store"
)

// Defaults for scheduled runs.
const (
	DefaultTick     = 20 * time.Second
	DefaultKeepRuns = 50
	// MaxOutput caps captured run output.
	MaxOutput = 16 << 10
)

// ErrRunning reports a trigger for a job that already has a run in flight.
var ErrRunning = errors.New("job already running")

// Scheduler fires due cron jobs as short-lived containers from each
// project's production image.
type Scheduler struct {
	Store  *store.Store
	Docker runtime.Docker
	// Network joins run containers when set (for data services).
	Network string
	// ResolveEnv returns a project's effective plaintext environment.
	ResolveEnv func(projectID int64) (map[string]string, error)
	// TickInterval paces due checks. Default 20s.
	TickInterval time.Duration
	// KeepRuns caps stored runs per job. Default 50.
	KeepRuns int
	// Now is the clock, for tests.
	Now func() time.Time
	// DefaultCPU and DefaultMemory are the --cpus/--memory values for
	// run containers whose project sets no limits. Empty = unlimited.
	DefaultCPU    string
	DefaultMemory string
}

func (s *Scheduler) tick() time.Duration {
	if s.TickInterval > 0 {
		return s.TickInterval
	}
	return DefaultTick
}

func (s *Scheduler) keep() int {
	if s.KeepRuns > 0 {
		return s.KeepRuns
	}
	return DefaultKeepRuns
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Start launches the due-check loop; it stops with ctx.
func (s *Scheduler) Start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(s.tick())
		defer ticker.Stop()
		s.once(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.once(ctx)
			}
		}
	}()
}

// once fires every job whose next run after its watermark is due.
func (s *Scheduler) once(ctx context.Context) {
	jobs, err := s.Store.EnabledJobs()
	if err != nil {
		return
	}
	now := s.now()
	for _, job := range jobs {
		job := job
		sched, err := Parse(job.Schedule)
		if err != nil {
			continue // validated at write time; skip the corrupt
		}
		mark := job.CreatedAt
		if last, ok := s.Store.LastRunStarted(job.ID); ok {
			mark = last
		}
		next, err := sched.Next(mark)
		if err != nil || next.After(now) {
			continue
		}
		go func() {
			_, _ = s.fire(ctx, &job)
		}()
	}
}

// Trigger runs a job immediately, outside its schedule. It claims the run
// synchronously (so callers learn about overlap) and executes async.
func (s *Scheduler) Trigger(jobID int64) (int64, error) {
	job, err := s.Store.JobByID(jobID)
	if err != nil {
		return 0, err
	}
	runID, claimed, err := s.Store.ClaimRun(job.ID, s.keep())
	if err != nil {
		return 0, err
	}
	if !claimed {
		return 0, ErrRunning
	}
	go func() {
		s.execute(context.Background(), job, runID)
	}()
	return runID, nil
}

// fire claims and executes a due job synchronously; the tick loop calls it
// in a goroutine per job.
func (s *Scheduler) fire(ctx context.Context, job *store.CronJob) (int64, error) {
	runID, claimed, err := s.Store.ClaimRun(job.ID, s.keep())
	if err != nil || !claimed {
		if err == nil {
			err = ErrRunning
		}
		return 0, err
	}
	s.execute(ctx, job, runID)
	return runID, nil
}

// execute runs one claimed run to completion and records the outcome.
func (s *Scheduler) execute(ctx context.Context, job *store.CronJob, runID int64) {
	start := s.now()
	finish := func(status string, exit int, format string, args ...any) {
		output := ""
		if format != "" {
			output = fmt.Sprintf(format, args...)
		}
		_ = s.Store.FinishRun(runID, status, exit, s.now().Sub(start).Milliseconds(), truncate(output))
	}

	p, err := s.Store.ProjectByID(job.ProjectID)
	if err != nil {
		finish(store.RunFailed, -1, "project gone: %v", err)
		return
	}
	live, err := s.Store.ProductionDeployment(job.ProjectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			finish(store.RunFailed, -1, "no live deployment")
		} else {
			finish(store.RunFailed, -1, "store: %v", err)
		}
		return
	}
	var env map[string]string
	if s.ResolveEnv != nil {
		env, err = s.ResolveEnv(job.ProjectID)
		if err != nil {
			finish(store.RunFailed, -1, "env: %v", err)
			return
		}
	}
	if s.Network != "" {
		if err := s.Docker.EnsureNetwork(ctx, s.Network); err != nil {
			finish(store.RunFailed, -1, "network: %v", err)
			return
		}
	}
	envFile := ""
	if len(env) > 0 {
		f, ferr := os.CreateTemp("", "phpship-cron-env-*")
		if ferr != nil {
			finish(store.RunFailed, -1, "env file: %v", ferr)
			return
		}
		envFile = f.Name()
		defer os.Remove(envFile)
		if _, ferr := f.WriteString(runtime.EnvFileContent(env)); ferr != nil {
			f.Close()
			finish(store.RunFailed, -1, "env file: %v", ferr)
			return
		}
		_ = f.Close()
	}
	name := runtime.CronContainerName(p.Slug, job.ID, runID)
	tag := runtime.ImageTag(p.Slug, live.ID)
	cpu, mem := runtime.ResolveLimits(p.CPULimit, p.MemoryLimit, s.DefaultCPU, s.DefaultMemory)
	runOpts := runtime.RunOptions{
		EnvFile: envFile, Command: []string{"sh", "-c", job.Command},
		NoRestart: true, // one-shot: a restart would rerun the command
		CPUs: cpu, Memory: mem,
	}
	if p.StoragePath != "" {
		if err := s.Docker.EnsureVolume(ctx, runtime.StorageVolumeName(p.Slug)); err != nil {
			finish(store.RunFailed, -1, "storage: %v", err)
			return
		}
		runOpts.Volumes = []string{runtime.StorageVolumeName(p.Slug) + ":" + p.StoragePath}
	}
	if err := s.Docker.Run(ctx, name, tag, runOpts); err != nil {
		finish(store.RunFailed, -1, "run: %v", err)
		return
	}
	timeout := time.Duration(job.TimeoutSecs) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	code, err := s.Docker.Wait(waitCtx, name)
	cancel()
	output, _ := s.Docker.Logs(context.Background(), name, 0)
	_ = s.Docker.RemoveContainer(context.Background(), name)
	if err != nil {
		finish(store.RunTimeout, -1, "timed out after %s\n%s", timeout, output)
		return
	}
	status := store.RunSuccess
	if code != 0 {
		status = store.RunFailed
	}
	_ = s.Store.FinishRun(runID, status, code, s.now().Sub(start).Milliseconds(), truncate(output))
}

func truncate(s string) string {
	if len(s) > MaxOutput {
		return s[:MaxOutput] + "\n…[truncated]"
	}
	return s
}
