package runtime

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"phpship/internal/build"
	"phpship/internal/store"
)

// Options tunes one deployment.
type Options struct {
	// Branch overrides the project's production branch (preview deploys).
	Branch string
	// SHA deploys an exact commit instead of the branch tip.
	SHA string
	// Env adds extra environment variables to the container.
	Env map[string]string
	// DeploymentID reuses a pre-created deployment row (status must be queued).
	DeploymentID int64
}

// Deployer runs the build → run → health-check → flip pipeline.
// At most one deploy per project runs at a time.
type Deployer struct {
	Store  *store.Store
	Docker Docker
	LogDir string
	// Network joins every app container to this Docker network (for data
	// services). Empty means the default bridge.
	Network string

	// HealthTimeout caps the whole health wait. Default 90s.
	HealthTimeout time.Duration
	// HealthInterval is the delay between health probes. Default 1s.
	HealthInterval time.Duration
	// Get performs the health request. Default http.Get.
	Get func(url string) (*http.Response, error)
	// MigrateTimeout caps the migrations step. Default 5 minutes.
	MigrateTimeout time.Duration
	// DefaultCPU and DefaultMemory are the --cpus/--memory values for
	// app containers whose project sets no limits. Empty = unlimited.
	DefaultCPU    string
	DefaultMemory string

	mu       sync.Mutex
	inflight map[int64]bool
}

// ErrConflict reports a second concurrent deploy for one project.
type ErrConflict struct{ ProjectID int64 }

func (e ErrConflict) Error() string {
	return fmt.Sprintf("project %d already has a deployment in progress", e.ProjectID)
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// ContainerName derives a safe docker name from project slug and deploy id.
func ContainerName(slug string, id int64) string {
	safe := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(slug), "-"), "-")
	if safe == "" {
		safe = "app"
	}
	return fmt.Sprintf("phpship-%s-d%d", safe, id)
}

// ImageTag derives the image tag for one deployment.
func ImageTag(slug string, id int64) string {
	safe := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(slug), "-"), "-")
	if safe == "" {
		safe = "app"
	}
	return fmt.Sprintf("phpship-%s:d%d", safe, id)
}

func (d *Deployer) get() func(string) (*http.Response, error) {
	if d.Get != nil {
		return d.Get
	}
	return http.Get
}

func (d *Deployer) timeout() time.Duration {
	if d.HealthTimeout > 0 {
		return d.HealthTimeout
	}
	return 90 * time.Second
}

func (d *Deployer) interval() time.Duration {
	if d.HealthInterval > 0 {
		return d.HealthInterval
	}
	return time.Second
}

func (d *Deployer) migrateTimeout() time.Duration {
	if d.MigrateTimeout > 0 {
		return d.MigrateTimeout
	}
	return 5 * time.Minute
}

// runOptions builds the container options for one of the project's app
// containers (web, worker), mounting its persistent volume and resolving
// its resource limits.
func (d *Deployer) runOptions(ctx context.Context, p *store.Project, storagePath string) (RunOptions, error) {
	cpu, mem := ResolveLimits(p.CPULimit, p.MemoryLimit, d.DefaultCPU, d.DefaultMemory)
	opts := RunOptions{CPUs: cpu, Memory: mem}
	if storagePath != "" {
		if err := d.Docker.EnsureVolume(ctx, StorageVolumeName(p.Slug)); err != nil {
			return opts, err
		}
		opts.Volumes = []string{StorageVolumeName(p.Slug) + ":" + storagePath}
	}
	return opts, nil
}

// lock takes the single-flight slot for a project.
func (d *Deployer) lock(projectID int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inflight == nil {
		d.inflight = map[int64]bool{}
	}
	if d.inflight[projectID] {
		return false
	}
	d.inflight[projectID] = true
	return true
}

func (d *Deployer) unlock(projectID int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.inflight, projectID)
}

// Deploy builds branch (or opts overrides) and flips production to it once it
// answers HTTP. The old container keeps serving until the flip; on any failure
// the route never changes.
func (d *Deployer) Deploy(ctx context.Context, projectID int64, opts Options) (*store.Deployment, error) {
	if !d.lock(projectID) {
		return nil, ErrConflict{ProjectID: projectID}
	}
	defer d.unlock(projectID)

	start := time.Now()
	p, err := d.Store.ProjectByID(projectID)
	if err != nil {
		return nil, err
	}
	branch := p.Branch
	if opts.Branch != "" {
		branch = opts.Branch
	}
	var dep *store.Deployment
	if opts.DeploymentID != 0 {
		dep, err = d.Store.DeploymentByID(opts.DeploymentID)
		if err != nil {
			return nil, err
		}
		if dep.ProjectID != projectID {
			return nil, fmt.Errorf("deployment %d belongs to another project", dep.ID)
		}
		branch = dep.Branch
		if err := d.Store.SetDeploymentStatus(dep.ID, store.StatusBuilding, "", 0); err != nil {
			return nil, err
		}
		dep.Status = store.StatusBuilding
	} else {
		dep, err = d.Store.CreateDeployment(projectID, opts.SHA, branch, store.StatusBuilding)
		if err != nil {
			return nil, err
		}
	}
	fail := func(format string, args ...any) (*store.Deployment, error) {
		msg := fmt.Sprintf(format, args...)
		_ = d.Store.SetDeploymentStatus(dep.ID, store.StatusFailed, msg, time.Since(start).Milliseconds())
		dep.Status = store.StatusFailed
		dep.Error = msg
		return dep, fmt.Errorf("%s", msg)
	}

	logPath := ""
	if d.LogDir != "" {
		logPath = filepath.Join(d.LogDir, fmt.Sprintf("deploy-%d.log", dep.ID))
	}
	var logBuf bytes.Buffer
	logWriters := []interface{ Write([]byte) (int, error) }{&logBuf}
	if logPath != "" {
		if err := os.MkdirAll(d.LogDir, 0o755); err == nil {
			if f, err := os.Create(logPath); err == nil {
				defer f.Close()
				logWriters = append(logWriters, f)
			}
		}
	}
	logf := func(format string, args ...any) {
		line := fmt.Sprintf(format+"\n", args...)
		for _, w := range logWriters {
			_, _ = w.Write([]byte(line))
		}
	}

	// 1. Clone.
	workDir, err := os.MkdirTemp("", fmt.Sprintf("phpship-build-%d-", dep.ID))
	if err != nil {
		return fail("create work dir: %v", err)
	}
	defer os.RemoveAll(workDir)
	sha := opts.SHA
	if sha == "" {
		sha, err = cloneBranch(ctx, p.RepoURL, branch, workDir, logf)
	} else {
		err = cloneSHA(ctx, p.RepoURL, sha, workDir, logf)
	}
	if err != nil {
		return fail("%v", err)
	}
	dep.SHA = sha
	_ = d.Store.SetDeploymentSHA(dep.ID, sha)

	// 2. Detect and write the Dockerfile when the repo has none.
	det, err := build.Detect(workDir)
	if err != nil {
		return fail("detect: %v", err)
	}
	logf("detected %s app, php %s, root %s", det.Type, det.PHP, det.WebRoot)
	storagePath := p.StoragePath
	if sp := det.StoragePath(); sp != "" {
		storagePath = sp
		// Recomputed every deploy, so a transient write failure self-heals.
		_ = d.Store.SetStoragePath(p.ID, sp)
	}
	if !det.OwnDockerfile {
		if err := os.WriteFile(filepath.Join(workDir, "Dockerfile"), []byte(build.Dockerfile(det)), 0o644); err != nil {
			return fail("write Dockerfile: %v", err)
		}
	}

	// 3. Build.
	tag := ImageTag(p.Slug, dep.ID)
	logf("building image %s", tag)
	multi := multiWriter(logWriters)
	if err := d.Docker.Build(ctx, workDir, tag, multi); err != nil {
		return fail("build: %v", err)
	}

	// 4. Run on a free loopback port.
	if err := d.Store.SetDeploymentStatus(dep.ID, store.StatusDeploying, "", 0); err != nil {
		return fail("store: %v", err)
	}
	dep.Status = store.StatusDeploying
	name := ContainerName(p.Slug, dep.ID)
	if d.Network != "" {
		if err := d.Docker.EnsureNetwork(ctx, d.Network); err != nil {
			return fail("network: %v", err)
		}
	}
	port, err := freePort()
	if err != nil {
		return fail("allocate port: %v", err)
	}
	envFile := ""
	if len(opts.Env) > 0 {
		envFile = filepath.Join(workDir, "phpship.env")
		if err := os.WriteFile(envFile, []byte(EnvFileContent(opts.Env)), 0o600); err != nil {
			return fail("write env file: %v", err)
		}
	}
	logf("starting container %s on 127.0.0.1:%d", name, port)
	runOpts, err := d.runOptions(ctx, p, storagePath)
	if err != nil {
		_ = d.Docker.RemoveImage(ctx, tag)
		return fail("storage: %v", err)
	}
	runOpts.Port, runOpts.EnvFile = port, envFile
	if err := d.Docker.Run(ctx, name, tag, runOpts); err != nil {
		_ = d.Docker.RemoveImage(ctx, tag)
		return fail("run: %v", err)
	}
	if err := d.Store.SetDeploymentRuntime(dep.ID, name, port); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return fail("store: %v", err)
	}
	dep.Container, dep.Port = name, port

	// 5. Health-gate. A 5xx or a timeout fails the deploy; the route stays.
	logf("health-checking http://127.0.0.1:%d/", port)
	if err := d.waitHealthy(ctx, port); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		_ = d.Docker.RemoveImage(ctx, tag)
		return fail("health check: %v", err)
	}

	// 5b. Migrations run in the new container before the route flips. A
	// failure fails the deploy; the old version keeps serving.
	if cmd := strings.TrimSpace(p.MigrateCommand); cmd != "" {
		logf("running migrations: %s", cmd)
		mctx, cancel := context.WithTimeout(ctx, d.migrateTimeout())
		out, merr := d.Docker.Exec(mctx, name, ExecOptions{Cmd: []string{"sh", "-c", cmd}})
		cancel()
		if trimmed := strings.TrimRight(out, "\n"); trimmed != "" {
			logf("migrations output:\n%s", trimmed)
		}
		if merr != nil {
			_ = d.Docker.RemoveContainer(ctx, name)
			_ = d.Docker.RemoveImage(ctx, tag)
			if mctx.Err() == context.DeadlineExceeded {
				return fail("migrations: timed out after %s", d.migrateTimeout())
			}
			return fail("migrations: %v", merr)
		}
	}

	// 6. Replace the worker (if any) so it runs the new image, then flip
	// production and retire the old container. Its image stays for rollback.
	if err := d.syncWorker(ctx, p, tag, opts.Env, logf); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return fail("worker: %v", err)
	}
	old, _ := d.Store.ProductionDeployment(projectID)
	if err := d.Store.MarkProduction(projectID, dep.ID); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return fail("flip production: %v", err)
	}
	// Release the slot at the flip: everything below is row-local
	// bookkeeping, and waiters must not see a conflict once the new
	// production row is already readable. (The deferred unlock stays as
	// the safety net for every path.)
	d.unlock(projectID)
	_ = d.Store.SetDeploymentStatus(dep.ID, store.StatusReady, "", time.Since(start).Milliseconds())
	dep.Status, dep.Production = store.StatusReady, true
	if old != nil && old.ID != dep.ID && old.Container != "" {
		_ = d.Docker.RemoveContainer(ctx, old.Container)
	}
	logf("live as production in %s", time.Since(start).Round(time.Second))
	return dep, nil
}

// waitHealthy polls / until it answers with a non-5xx status. Transport
// errors mean "not up yet" and are retried until the timeout.
func (d *Deployer) waitHealthy(ctx context.Context, port int) error {
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	deadline := time.Now().Add(d.timeout())
	tick := time.NewTicker(d.interval())
	defer tick.Stop()
	for {
		resp, err := d.get()(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
			return fmt.Errorf("got status %d", resp.StatusCode)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out after %s: last error: %v", d.timeout(), err)
			}
		}
	}
}

// EnvFileContent renders KEY=value lines for docker --env-file.
func EnvFileContent(env map[string]string) string {
	var b strings.Builder
	for k, v := range env {
		fmt.Fprintf(&b, "%s=%s\n", k, v)
	}
	return b.String()
}

// WorkerContainerName derives the worker container name for a project.
func WorkerContainerName(slug string) string {
	safe := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(slug), "-"), "-")
	if safe == "" {
		safe = "app"
	}
	return fmt.Sprintf("phpship-%s-worker", safe)
}

// CronContainerName derives a unique container name for one cron run.
func CronContainerName(slug string, jobID, runID int64) string {
	safe := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(slug), "-"), "-")
	if safe == "" {
		safe = "app"
	}
	return fmt.Sprintf("phpship-%s-cron-%d-%d", safe, jobID, runID)
}

// StorageVolumeName derives the persistent volume name for a project.
func StorageVolumeName(slug string) string {
	safe := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(slug), "-"), "-")
	if safe == "" {
		safe = "app"
	}
	return fmt.Sprintf("phpship-%s-storage", safe)
}

// Rollback re-runs a previous deployment's image with env and flips
// production back to it once it answers HTTP. Images of past production
// deployments are kept, so no rebuild is needed; the route never changes
// on failure.
func (d *Deployer) Rollback(ctx context.Context, projectID, deploymentID int64, env map[string]string) (*store.Deployment, error) {
	if !d.lock(projectID) {
		return nil, ErrConflict{ProjectID: projectID}
	}
	defer d.unlock(projectID)

	p, err := d.Store.ProjectByID(projectID)
	if err != nil {
		return nil, err
	}
	target, err := d.Store.DeploymentByID(deploymentID)
	if err != nil {
		return nil, err
	}
	if target.ProjectID != projectID {
		return nil, fmt.Errorf("deployment %d belongs to another project", deploymentID)
	}
	current, _ := d.Store.ProductionDeployment(projectID)
	if current != nil && current.ID == target.ID {
		return target, nil // already production
	}
	tag := ImageTag(p.Slug, target.ID)
	if !d.Docker.ImageExists(ctx, tag) {
		return nil, fmt.Errorf("image %s is gone; redeploy instead", tag)
	}
	name := ContainerName(p.Slug, target.ID)
	_ = d.Docker.RemoveContainer(ctx, name) // clear a stale same-named container
	if d.Network != "" {
		if err := d.Docker.EnsureNetwork(ctx, d.Network); err != nil {
			return nil, err
		}
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	envFile := ""
	if len(env) > 0 {
		f, ferr := os.CreateTemp("", "phpship-env-*")
		if ferr != nil {
			return nil, ferr
		}
		envFile = f.Name()
		defer os.Remove(envFile)
		if _, ferr := f.WriteString(EnvFileContent(env)); ferr != nil {
			f.Close()
			return nil, ferr
		}
		if ferr := f.Close(); ferr != nil {
			return nil, ferr
		}
	}
	runOpts, err := d.runOptions(ctx, p, p.StoragePath)
	if err != nil {
		return nil, err
	}
	runOpts.Port, runOpts.EnvFile = port, envFile
	if err := d.Docker.Run(ctx, name, tag, runOpts); err != nil {
		return nil, err
	}
	if err := d.Store.SetDeploymentRuntime(target.ID, name, port); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return nil, err
	}
	if err := d.waitHealthy(ctx, port); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return nil, fmt.Errorf("health check: %v", err)
	}
	if err := d.syncWorker(ctx, p, tag, env, nil); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return nil, err
	}
	if err := d.Store.MarkProduction(projectID, target.ID); err != nil {
		_ = d.Docker.RemoveContainer(ctx, name)
		return nil, err
	}
	target.Container, target.Port = name, port
	target.Status, target.Production = store.StatusReady, true
	if current != nil && current.Container != "" {
		_ = d.Docker.RemoveContainer(ctx, current.Container)
	}
	return target, nil
}

// syncWorker replaces the project's worker container with one from the new
// image, carrying the same environment as the web container. No worker
// configured, or a disabled one, means nothing happens.
func (d *Deployer) syncWorker(ctx context.Context, p *store.Project, tag string, env map[string]string, logf func(string, ...any)) error {
	w, err := d.Store.GetWorker(p.ID)
	if err != nil {
		return err
	}
	if w == nil || !w.Enabled || strings.TrimSpace(w.Command) == "" {
		return nil
	}
	name := WorkerContainerName(p.Slug)
	_ = d.Docker.RemoveContainer(ctx, name)
	envFile := ""
	if len(env) > 0 {
		f, ferr := os.CreateTemp("", "phpship-worker-env-*")
		if ferr != nil {
			return ferr
		}
		envFile = f.Name()
		defer os.Remove(envFile)
		if _, ferr := f.WriteString(EnvFileContent(env)); ferr != nil {
			f.Close()
			return ferr
		}
		if ferr := f.Close(); ferr != nil {
			return ferr
		}
	}
	runOpts, err := d.runOptions(ctx, p, p.StoragePath)
	if err != nil {
		return err
	}
	runOpts.EnvFile, runOpts.Command = envFile, []string{"sh", "-c", w.Command}
	if err := d.Docker.Run(ctx, name, tag, runOpts); err != nil {
		return err
	}
	if logf != nil {
		logf("worker %s running from %s", name, tag)
	}
	return d.Store.SetWorkerContainer(p.ID, name)
}

// Stop removes a deployment's container and marks it stopped.
func (d *Deployer) Stop(ctx context.Context, deploymentID int64) error {
	dep, err := d.Store.DeploymentByID(deploymentID)
	if err != nil {
		return err
	}
	if dep.Container != "" {
		_ = d.Docker.RemoveContainer(ctx, dep.Container)
	}
	return d.Store.StopDeployment(deploymentID)
}

// freePort returns an unused loopback TCP port.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// cloneBranch shallow-clones branch and returns the resolved SHA.
func cloneBranch(ctx context.Context, repoURL, branch, dir string, logf func(string, ...any)) (string, error) {
	logf("cloning %s (branch %s)", repoURL, branch)
	args := []string{"clone", "--depth", "1"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	// Clone into a subdir: dir already exists from MkdirTemp.
	target := filepath.Join(dir, "src")
	args = append(args, repoURL, target)
	if out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("git clone: %v: %s", err, strings.TrimSpace(string(out)))
	}
	out, err := exec.CommandContext(ctx, "git", "-C", target, "rev-parse", "HEAD").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %v", err)
	}
	sha := strings.TrimSpace(string(out))
	// Move the checkout up one level so the work dir is the repo root.
	if err := moveDirContents(target, dir); err != nil {
		return "", err
	}
	return sha, nil
}

// cloneSHA clones the repo and checks out an exact commit.
func cloneSHA(ctx context.Context, repoURL, sha, dir string, logf func(string, ...any)) error {
	logf("cloning %s (sha %s)", repoURL, sha)
	target := filepath.Join(dir, "src")
	if out, err := exec.CommandContext(ctx, "git", "clone", repoURL, target).CombinedOutput(); err != nil {
		return fmt.Errorf("git clone: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.CommandContext(ctx, "git", "-C", target, "checkout", sha).CombinedOutput(); err != nil {
		return fmt.Errorf("git checkout %s: %v: %s", sha, err, strings.TrimSpace(string(out)))
	}
	return moveDirContents(target, dir)
}

func moveDirContents(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return fmt.Errorf("move checkout: %v", err)
		}
	}
	return os.Remove(src)
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func multiWriter(ws []interface{ Write([]byte) (int, error) }) LogWriter {
	return writerFunc(func(p []byte) (int, error) {
		for _, w := range ws {
			_, _ = w.Write(p)
		}
		return len(p), nil
	})
}
