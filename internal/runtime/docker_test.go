package runtime

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRuntimeFlag(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args.txt")
	stub := filepath.Join(dir, "docker")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+record+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if err := (CLI{Path: stub, Runtime: "runsc"}).Run(ctx, "web", "img", RunOptions{}); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(record)
	if !strings.Contains(string(args), "--runtime\nrunsc\n") {
		t.Fatalf("run lost --runtime runsc: %q", args)
	}

	if err := (CLI{Path: stub}).Run(ctx, "web", "img", RunOptions{}); err != nil {
		t.Fatal(err)
	}
	args, _ = os.ReadFile(record)
	if strings.Contains(string(args), "--runtime") {
		t.Fatalf("default run gained --runtime: %q", args)
	}
}

func TestRunVolumesAndLimits(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args.txt")
	stub := filepath.Join(dir, "docker")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+record+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	err := (CLI{Path: stub}).Run(ctx, "web", "img", RunOptions{
		Volumes: []string{"phpship-acme-storage:/var/www/html/storage"},
		CPUs:    "1.5",
		Memory:  "512m",
	})
	if err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(record)
	for _, want := range []string{
		"-v\nphpship-acme-storage:/var/www/html/storage\n",
		"--cpus\n1.5\n",
		"--memory\n512m\n",
	} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("run lost %q in %q", want, args)
		}
	}

	if err := (CLI{Path: stub}).Run(ctx, "web", "img", RunOptions{}); err != nil {
		t.Fatal(err)
	}
	args, _ = os.ReadFile(record)
	for _, want := range []string{"-v\n", "--cpus", "--memory"} {
		if strings.Contains(string(args), want) {
			t.Fatalf("unlimited run gained %q: %q", want, args)
		}
	}
}

func TestExecAndVolumes(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args.txt")
	stub := filepath.Join(dir, "docker")
	// Records every invocation; "volume inspect" fails unless STUB_VOL_EXISTS=1.
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + record + "\n" +
		"if [ \"$1\" = volume ] && [ \"$2\" = inspect ]; then [ \"$STUB_VOL_EXISTS\" = 1 ]; exit $?; fi\n" +
		"if [ \"$1\" = exec ]; then echo 'exec-output'; fi\nexit 0\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := CLI{Path: stub}

	out, err := c.Exec(ctx, "web", ExecOptions{Cmd: []string{"sh", "-c", "migrate"}})
	if err != nil || strings.TrimSpace(out) != "exec-output" {
		t.Fatalf("exec: out=%q err=%v", out, err)
	}

	t.Setenv("STUB_VOL_EXISTS", "0")
	if err := c.EnsureVolume(ctx, "vol1"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_VOL_EXISTS", "1")
	if err := c.EnsureVolume(ctx, "vol1"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveVolume(ctx, "vol1"); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(record)
	if strings.Count(string(args), "volume\ncreate\n") != 1 {
		t.Fatalf("volume create must run once (missing case only): %q", args)
	}
	if !strings.Contains(string(args), "exec\nweb\nsh\n-c\nmigrate\n") {
		t.Fatalf("exec args wrong: %q", args)
	}
	if !strings.Contains(string(args), "volume\nrm\nvol1\n") {
		t.Fatalf("volume rm missing: %q", args)
	}
}

func TestExecStream(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args.txt")
	stub := filepath.Join(dir, "docker")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+record+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ret, err := (CLI{Path: stub}).Exec(context.Background(), "web", ExecOptions{
		Cmd: []string{"cat"}, Env: []string{"MYSQL_PWD=secret"},
		Stdin: strings.NewReader("hello-stdin"), Stdout: &out,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ret != "" {
		t.Fatalf("streaming exec returned %q", ret)
	}
	if out.String() != "hello-stdin" {
		t.Fatalf("stdin did not flow: %q", out.String())
	}
	args, _ := os.ReadFile(record)
	for _, want := range []string{"-i\n", "-e\nMYSQL_PWD=secret\n", "web\ncat\n"} {
		if !strings.Contains(string(args), want) {
			t.Fatalf("missing %q in %q", want, args)
		}
	}
}

func TestResolveLimits(t *testing.T) {
	for _, tc := range []struct {
		cpu, mem, defCPU, defMem, wantCPU, wantMem string
	}{
		{"2", "1g", "1", "512m", "2", "1g"},
		{"", "", "1", "512m", "1", "512m"},
		{"2", "", "1", "512m", "2", "512m"},
		{"", "", "", "", "", ""},
	} {
		if cpu, mem := ResolveLimits(tc.cpu, tc.mem, tc.defCPU, tc.defMem); cpu != tc.wantCPU || mem != tc.wantMem {
			t.Errorf("ResolveLimits(%q,%q,%q,%q)=(%q,%q)", tc.cpu, tc.mem, tc.defCPU, tc.defMem, cpu, mem)
		}
	}
}

func TestHasRuntime(t *testing.T) {
	dir := t.TempDir()
	stub := filepath.Join(dir, "docker")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = info ]; then printf '%s' \"$STUB_INFO_JSON\"; exit \"$STUB_INFO_CODE\"; fi\n" +
		"exit 1\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	t.Setenv("STUB_INFO_CODE", "0")
	t.Setenv("STUB_INFO_JSON", `{"runc":{"path":"runc"},"runsc":{"path":"/usr/local/bin/runsc"}}`)
	ok, err := (CLI{Path: stub}).HasRuntime(ctx, "runsc")
	if err != nil || !ok {
		t.Fatalf("present runtime: ok=%v err=%v", ok, err)
	}
	ok, err = (CLI{Path: stub}).HasRuntime(ctx, "kata")
	if err != nil || ok {
		t.Fatalf("absent runtime: ok=%v err=%v", ok, err)
	}

	t.Setenv("STUB_INFO_JSON", `not json`)
	if _, err := (CLI{Path: stub}).HasRuntime(ctx, "runsc"); err == nil {
		t.Fatal("bad JSON accepted")
	}

	t.Setenv("STUB_INFO_CODE", "1")
	if _, err := (CLI{Path: stub}).HasRuntime(ctx, "runsc"); err == nil {
		t.Fatal("failed docker info accepted")
	}
}

// TestRunRestartPolicy pins the docker run restart flags: long-lived
// containers get unless-stopped, one-shot runs (cron) get no policy so
// Docker never reruns their command.
func TestRunRestartPolicy(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args.txt")
	stub := filepath.Join(dir, "docker")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + "\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c := CLI{Path: stub}
	ctx := context.Background()

	if err := c.Run(ctx, "web", "img", RunOptions{}); err != nil {
		t.Fatal(err)
	}
	args, _ := os.ReadFile(record)
	if !strings.Contains(string(args), "--restart\nunless-stopped\n") {
		t.Fatalf("default run lost unless-stopped: %q", args)
	}

	if err := c.Run(ctx, "cron", "img", RunOptions{NoRestart: true}); err != nil {
		t.Fatal(err)
	}
	args, _ = os.ReadFile(record)
	if strings.Contains(string(args), "--restart") {
		t.Fatalf("one-shot run kept a restart policy: %q", args)
	}
}
