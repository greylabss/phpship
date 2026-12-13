// Package runtime deploys project images to Docker containers, checks their
// health, and flips the live route only when the new container answers HTTP.
// It wraps the Docker CLI so the platform binary needs no Docker SDK.
package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// Docker is the subset of Docker operations the deploy pipeline needs.
// CLI is the production implementation; tests use a fake.
type Docker interface {
	Build(ctx context.Context, dir, tag string, log LogWriter) error
	Run(ctx context.Context, name, image string, opts RunOptions) error
	Wait(ctx context.Context, name string) (int, error)
	RemoveContainer(ctx context.Context, name string) error
	RemoveImage(ctx context.Context, tag string) error
	ImageExists(ctx context.Context, tag string) bool
	EnsureNetwork(ctx context.Context, name string) error
	EnsureVolume(ctx context.Context, name string) error
	RemoveVolume(ctx context.Context, name string) error
	Exec(ctx context.Context, name string, opts ExecOptions) (string, error)
	Port(ctx context.Context, name string) (int, error)
	Logs(ctx context.Context, name string, tail int) (string, error)
}

// RunOptions tunes one container start.
type RunOptions struct {
	// Port publishes the container's port 80 on 127.0.0.1. Zero publishes nothing.
	Port int
	// EnvFile passes environment via --env-file so secrets stay out of ps.
	EnvFile string
	// Command overrides the image command.
	Command []string
	// NoRestart drops the unless-stopped policy for one-shot containers
	// (cron runs). Without it Docker restarts the exited container and
	// the command runs again, repeating its side effects.
	NoRestart bool
	// Volumes mounts named volumes as "name:/container/path" (-v each).
	Volumes []string
	// CPUs and Memory cap the container (--cpus/--memory). Empty means
	// unlimited (the project's value or server default fills these in).
	CPUs   string
	Memory string
}

// ResolveLimits picks per-project limits, falling back to server defaults
// (empty still means unlimited).
func ResolveLimits(cpu, mem, defCPU, defMem string) (string, string) {
	if cpu == "" {
		cpu = defCPU
	}
	if mem == "" {
		mem = defMem
	}
	return cpu, mem
}

// LogWriter receives streamed build/deploy output.
type LogWriter interface {
	Write(p []byte) (int, error)
}

// CLI implements Docker by shelling out to the docker command.
type CLI struct {
	// Path is the docker binary, default "docker".
	Path string
	// Network joins every container to this Docker network when set.
	Network string
	// Runtime selects the OCI runtime for every container (--runtime).
	// Set it to "runsc" to kernel-isolate app code with gVisor. Empty
	// means the daemon default (usually runc, i.e. no extra isolation).
	Runtime string
}

func (c CLI) bin() string {
	if c.Path != "" {
		return c.Path
	}
	return "docker"
}

func (c CLI) Build(ctx context.Context, dir, tag string, log LogWriter) error {
	cmd := exec.CommandContext(ctx, c.bin(), "build", "-t", tag, ".")
	cmd.Dir = dir
	if log != nil {
		cmd.Stdout = log
		cmd.Stderr = log
	}
	return cmd.Run()
}

func (c CLI) Run(ctx context.Context, name, image string, opts RunOptions) error {
	args := []string{"run", "-d", "--name", name}
	if !opts.NoRestart {
		args = append(args, "--restart", "unless-stopped")
	}
	if c.Runtime != "" {
		args = append(args, "--runtime", c.Runtime)
	}
	if c.Network != "" {
		args = append(args, "--network", c.Network)
	}
	if opts.Port > 0 {
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:80", opts.Port))
	}
	if opts.EnvFile != "" {
		args = append(args, "--env-file", opts.EnvFile)
	}
	for _, v := range opts.Volumes {
		args = append(args, "-v", v)
	}
	if opts.CPUs != "" {
		args = append(args, "--cpus", opts.CPUs)
	}
	if opts.Memory != "" {
		args = append(args, "--memory", opts.Memory)
	}
	args = append(args, image)
	args = append(args, opts.Command...)
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker run %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// Wait blocks until a container exits and returns its exit code. Cancelling
// the context abandons the wait; the container keeps running.
func (c CLI) Wait(ctx context.Context, name string) (int, error) {
	out, err := exec.CommandContext(ctx, c.bin(), "wait", name).Output()
	if err != nil {
		return 0, fmt.Errorf("docker wait %s: %v", name, err)
	}
	code, perr := strconv.Atoi(strings.TrimSpace(string(out)))
	if perr != nil {
		return 0, fmt.Errorf("docker wait %s: bad exit code %q", name, out)
	}
	return code, nil
}

func (c CLI) RemoveContainer(ctx context.Context, name string) error {
	cmd := exec.CommandContext(ctx, c.bin(), "rm", "-f", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker rm %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (c CLI) RemoveImage(ctx context.Context, tag string) error {
	cmd := exec.CommandContext(ctx, c.bin(), "rmi", tag)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker rmi %s: %v: %s", tag, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// HasRuntime reports whether the Docker daemon knows an OCI runtime by
// name (e.g. "runsc"). The server checks this at boot and refuses to
// start when its configured app runtime is missing, so a typo or a
// failed gVisor install can never silently run apps unisolated.
func (c CLI) HasRuntime(ctx context.Context, name string) (bool, error) {
	cmd := exec.CommandContext(ctx, c.bin(), "info", "--format", "{{json .Runtimes}}")
	out, err := cmd.Output()
	if err != nil {
		return false, fmt.Errorf("docker info: %v", err)
	}
	var runtimes map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out), &runtimes); err != nil {
		return false, fmt.Errorf("docker info: bad runtimes %q", strings.TrimSpace(string(out)))
	}
	_, ok := runtimes[name]
	return ok, nil
}

// ImageExists reports whether tag is present in the local image store.
func (c CLI) ImageExists(ctx context.Context, tag string) bool {
	cmd := exec.CommandContext(ctx, c.bin(), "image", "inspect", tag)
	return cmd.Run() == nil
}

// EnsureNetwork creates a Docker network unless it already exists.
func (c CLI) EnsureNetwork(ctx context.Context, name string) error {
	if err := exec.CommandContext(ctx, c.bin(), "network", "inspect", name).Run(); err == nil {
		return nil
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.bin(), "network", "create", name)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("create network %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// EnsureVolume creates a named Docker volume unless it already exists.
func (c CLI) EnsureVolume(ctx context.Context, name string) error {
	if err := exec.CommandContext(ctx, c.bin(), "volume", "inspect", name).Run(); err == nil {
		return nil
	}
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.bin(), "volume", "create", name)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("create volume %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// RemoveVolume deletes a named Docker volume.
func (c CLI) RemoveVolume(ctx context.Context, name string) error {
	cmd := exec.CommandContext(ctx, c.bin(), "volume", "rm", name)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker volume rm %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// ExecOptions tunes one docker exec.
type ExecOptions struct {
	// Cmd is the command (no shell unless sh -c is included).
	Cmd []string
	// Env adds -e KEY=VALUE pairs, keeping secrets out of ps.
	Env []string
	// Stdin feeds the command (adds -i). Nil closes stdin.
	Stdin io.Reader
	// Stdout captures output (for dumps). Nil buffers and returns it.
	Stdout io.Writer
}

// Exec runs a command in a running container. Without Stdout it returns
// the combined output; with Stdout the output streams there and the
// return is "". A nonzero exit is an error carrying the tail output.
func (c CLI) Exec(ctx context.Context, name string, opts ExecOptions) (string, error) {
	args := []string{"exec"}
	if opts.Stdin != nil {
		args = append(args, "-i")
	}
	for _, e := range opts.Env {
		args = append(args, "-e", e)
	}
	args = append(args, name)
	args = append(args, opts.Cmd...)
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	cmd.Stdin = opts.Stdin
	if opts.Stdout != nil {
		var stderr bytes.Buffer
		cmd.Stdout = opts.Stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("docker exec %s: %v: %s", name, err, strings.TrimSpace(stderr.String()))
		}
		return "", nil
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker exec %s: %v: %s", name, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// Port returns the host port mapped to the container's port 80, or 0 when
// the container publishes nothing.
func (c CLI) Port(ctx context.Context, name string) (int, error) {
	cmd := exec.CommandContext(ctx, c.bin(), "port", name, "80")
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("docker port %s: %v", name, err)
	}
	// Output looks like "127.0.0.1:49153\n" (possibly multiple lines).
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if i := strings.LastIndex(line, ":"); i >= 0 {
			if p, perr := strconv.Atoi(strings.TrimSpace(line[i+1:])); perr == nil {
				return p, nil
			}
		}
	}
	return 0, nil
}

func (c CLI) Logs(ctx context.Context, name string, tail int) (string, error) {
	args := []string{"logs"}
	if tail > 0 {
		args = append(args, "--tail", strconv.Itoa(tail))
	}
	args = append(args, name)
	cmd := exec.CommandContext(ctx, c.bin(), args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker logs %s: %v", name, err)
	}
	return string(out), nil
}
