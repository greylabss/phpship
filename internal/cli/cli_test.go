package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAPI is a scripted phpship server for CLI tests.
type fakeAPI struct {
	mu        sync.Mutex
	token     string
	projects  []Project
	nextDepID int64
	deploys   map[int64]*fakeDeploy
	logText   map[int64][]string // dep id -> log lines grown per fetch
	deleted   []int64
	failNext  bool
	env       map[int64]map[string]string
	groups    map[string]*fakeGroup
	services  map[int64]map[string]bool
	jobs      map[int64]map[string]*fakeJob
	workers   map[int64]*fakeWorker
	backups   map[int64][]map[string]any

	nextGroupID  int64
	nextJobID    int64
	nextBackupID int64
}

type fakeGroup struct {
	id       int64
	name     string
	desc     string
	vars     map[string]string
	projects []int64
}

type fakeJob struct {
	id       int64
	name     string
	schedule string
	command  string
	enabled  bool
	runs     []map[string]any
}

type fakeWorker struct {
	command   string
	enabled   bool
	container string
}

type fakeDeploy struct {
	id        int64
	projectID int64
	polls     int
	final     string // ready or failed
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		token:       "phpship_testtoken",
		deploys:     map[int64]*fakeDeploy{},
		logText:     map[int64][]string{},
		nextDepID:   100,
		env:         map[int64]map[string]string{},
		groups:      map[string]*fakeGroup{},
		services:    map[int64]map[string]bool{},
		jobs:        map[int64]map[string]*fakeJob{},
		workers:     map[int64]*fakeWorker{},
		backups:     map[int64][]map[string]any{},
		nextGroupID: 10,
		nextJobID:   20,
		projects: []Project{
			{ID: 1, Slug: "acme", Name: "acme", RepoURL: "https://x/acme", Branch: "main"},
			{ID: 2, Slug: "shop", Name: "shop", RepoURL: "https://x/shop", Branch: "main", ProdSHA: "abcdef123456"},
		},
	}
}

func (f *fakeAPI) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAPI) authed(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+f.token
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/login" && r.Method == "POST":
		var b struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Password != "secret" {
			f.writeJSON(w, 401, map[string]string{"error": "invalid email or password"})
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "phpship_session", Value: "sess"})
		f.writeJSON(w, 200, map[string]any{"email": b.Email, "role": "admin", "csrf": "csrf-token"})
	case r.URL.Path == "/api/tokens" && r.Method == "POST":
		if r.Header.Get("X-CSRF-Token") != "csrf-token" {
			f.writeJSON(w, 403, map[string]string{"error": "bad CSRF token"})
			return
		}
		if _, err := r.Cookie("phpship_session"); err != nil {
			f.writeJSON(w, 401, map[string]string{"error": "no session"})
			return
		}
		f.writeJSON(w, 201, map[string]any{"id": 1, "name": "cli", "token": f.token})
	case r.URL.Path == "/api/meta":
		f.writeJSON(w, 200, map[string]string{"apps_domain": "apps.test"})
	case r.URL.Path == "/api/me":
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		f.writeJSON(w, 200, map[string]any{"id": 1, "email": "admin@example.com", "role": "admin"})
	case r.URL.Path == "/api/projects" && r.Method == "GET":
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		f.writeJSON(w, 200, f.projects)
	case r.URL.Path == "/api/projects" && r.Method == "POST":
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		var b struct {
			Name    string `json:"name"`
			RepoURL string `json:"repo_url"`
			Branch  string `json:"branch"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		p := Project{ID: int64(len(f.projects) + 1), Slug: b.Name, Name: b.Name, RepoURL: b.RepoURL, Branch: b.Branch}
		if p.Branch == "" {
			p.Branch = "main"
		}
		f.projects = append(f.projects, p)
		p.WebhookSecret = "hook-secret"
		f.writeJSON(w, 201, p)
	case strings.HasPrefix(r.URL.Path, "/api/projects/"):
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		f.serveProject(w, r, strings.TrimPrefix(r.URL.Path, "/api/projects/"))
	case r.URL.Path == "/api/backups/config" && r.Method == "PUT":
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		f.writeJSON(w, 200, map[string]any{"ok": true, "tested": true})
	case strings.HasPrefix(r.URL.Path, "/api/backups/") && strings.HasSuffix(r.URL.Path, "/restore") && r.Method == "POST":
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		var b struct {
			Database string `json:"database"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		target := b.Database
		if target == "" {
			target = "db1"
		}
		f.writeJSON(w, 200, map[string]any{"kind": "mysql", "target": target, "bytes": 42})
	case strings.HasPrefix(r.URL.Path, "/api/groups"):
		if !f.authed(r) {
			f.writeJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		f.serveGroups(w, r, strings.TrimPrefix(r.URL.Path, "/api/groups"))
	default:
		f.writeJSON(w, 404, map[string]string{"error": "not found"})
	}
}

func (f *fakeAPI) serveProject(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	var id int64
	_, _ = fmt.Sscanf(parts[0], "%d", &id)
	var proj *Project
	for i := range f.projects {
		if f.projects[i].ID == id {
			proj = &f.projects[i]
		}
	}
	if proj == nil {
		f.writeJSON(w, 404, map[string]string{"error": "project not found"})
		return
	}
	switch {
	case len(parts) == 1 && r.Method == "GET":
		f.writeJSON(w, 200, proj)
	case len(parts) == 1 && r.Method == "PUT":
		var b map[string]string
		_ = json.NewDecoder(r.Body).Decode(&b)
		if v, ok := b["migrate_command"]; ok {
			proj.MigrateCommand = v
		}
		if v, ok := b["cpu_limit"]; ok {
			proj.CPULimit = v
		}
		if v, ok := b["memory_limit"]; ok {
			proj.MemoryLimit = v
		}
		if v, ok := b["storage_path"]; ok {
			proj.StoragePath = v
		}
		f.writeJSON(w, 200, proj)
	case len(parts) == 1 && r.Method == "DELETE":
		f.deleted = append(f.deleted, id)
		kept := f.projects[:0]
		for _, p := range f.projects {
			if p.ID != id {
				kept = append(kept, p)
			}
		}
		f.projects = kept
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 2 && parts[1] == "deploy" && r.Method == "POST":
		f.nextDepID++
		d := &fakeDeploy{id: f.nextDepID, projectID: id, final: "ready"}
		if f.failNext {
			d.final = "failed"
			f.failNext = false
		}
		f.deploys[d.id] = d
		f.logText[d.id] = []string{"cloning..."}
		f.writeJSON(w, 202, map[string]any{"id": d.id, "status": "queued"})
	case len(parts) == 2 && parts[1] == "env" && r.Method == "GET":
		var out []map[string]string
		for name := range f.env[id] {
			out = append(out, map[string]string{"name": name, "updated_at": "2026-01-01T00:00:00Z"})
		}
		if out == nil {
			out = []map[string]string{}
		}
		f.writeJSON(w, 200, out)
	case len(parts) == 2 && parts[1] == "env" && r.Method == "PUT":
		var b struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if f.env[id] == nil {
			f.env[id] = map[string]string{}
		}
		f.env[id][b.Name] = b.Value
		f.writeJSON(w, 200, map[string]string{"name": b.Name})
	case len(parts) == 3 && parts[1] == "env" && r.Method == "DELETE":
		if _, ok := f.env[id][parts[2]]; !ok {
			f.writeJSON(w, 404, map[string]string{"error": "variable not found"})
			return
		}
		delete(f.env[id], parts[2])
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 2 && parts[1] == "services" && r.Method == "GET":
		var out []map[string]string
		for engine := range f.services[id] {
			out = append(out, map[string]string{"engine": engine, "db_name": "p1_x",
				"db_user": "u1_x", "host": "phpship-mysql"})
		}
		if out == nil {
			out = []map[string]string{}
		}
		f.writeJSON(w, 200, out)
	case len(parts) == 2 && parts[1] == "services" && r.Method == "POST":
		var b struct {
			Engine string `json:"engine"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Engine != "mysql" {
			f.writeJSON(w, 400, map[string]string{"error": "unknown engine"})
			return
		}
		if f.services[id] == nil {
			f.services[id] = map[string]bool{}
		}
		f.services[id][b.Engine] = true
		f.writeJSON(w, 201, map[string]string{"engine": b.Engine, "db_name": "p1_x",
			"db_user": "u1_x", "host": "phpship-mysql"})
	case len(parts) == 3 && parts[1] == "services" && r.Method == "DELETE":
		if !f.services[id][parts[2]] {
			f.writeJSON(w, 404, map[string]string{"error": "service not found"})
			return
		}
		delete(f.services[id], parts[2])
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 4 && parts[1] == "services" && parts[3] == "rotate" && r.Method == "POST":
		if !f.services[id][parts[2]] {
			f.writeJSON(w, 404, map[string]string{"error": "service not found"})
			return
		}
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 2 && parts[1] == "cron" && r.Method == "GET":
		var out []map[string]any
		for _, j := range f.jobs[id] {
			out = append(out, map[string]any{"id": j.id, "name": j.name, "schedule": j.schedule,
				"command": j.command, "enabled": j.enabled, "last_run": nil})
		}
		if out == nil {
			out = []map[string]any{}
		}
		f.writeJSON(w, 200, out)
	case len(parts) == 2 && parts[1] == "cron" && r.Method == "POST":
		var b struct {
			Name     string `json:"name"`
			Schedule string `json:"schedule"`
			Command  string `json:"command"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if f.jobs[id] == nil {
			f.jobs[id] = map[string]*fakeJob{}
		}
		if _, dup := f.jobs[id][b.Name]; dup {
			f.writeJSON(w, 409, map[string]string{"error": "job already exists"})
			return
		}
		f.nextJobID++
		f.jobs[id][b.Name] = &fakeJob{id: f.nextJobID, name: b.Name, schedule: b.Schedule, command: b.Command, enabled: true}
		f.writeJSON(w, 201, map[string]any{"id": f.nextJobID, "name": b.Name})
	case len(parts) == 3 && parts[1] == "cron" && r.Method == "DELETE":
		if _, ok := f.jobs[id][parts[2]]; !ok {
			f.writeJSON(w, 404, map[string]string{"error": "job not found"})
			return
		}
		delete(f.jobs[id], parts[2])
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 4 && parts[1] == "cron" && parts[3] == "runs" && r.Method == "GET":
		j, ok := f.jobs[id][parts[2]]
		if !ok {
			f.writeJSON(w, 404, map[string]string{"error": "job not found"})
			return
		}
		out := j.runs
		if out == nil {
			out = []map[string]any{}
		}
		f.writeJSON(w, 200, out)
	case len(parts) == 4 && parts[1] == "cron" && parts[3] == "run" && r.Method == "POST":
		j, ok := f.jobs[id][parts[2]]
		if !ok {
			f.writeJSON(w, 404, map[string]string{"error": "job not found"})
			return
		}
		j.runs = append([]map[string]any{{
			"id": 1, "status": "success", "exit_code": 0, "duration_ms": 5,
			"output": "fake run ok\n", "started_at": "2026-01-01T00:00:00Z",
		}}, j.runs...)
		f.writeJSON(w, 202, map[string]any{"run_id": 1, "status": "running"})
	case len(parts) == 2 && parts[1] == "worker" && r.Method == "GET":
		wk, ok := f.workers[id]
		if !ok {
			f.writeJSON(w, 404, map[string]string{"error": "no worker configured"})
			return
		}
		f.writeJSON(w, 200, map[string]any{"command": wk.command, "enabled": wk.enabled, "container": wk.container})
	case len(parts) == 2 && parts[1] == "worker" && r.Method == "PUT":
		var b struct {
			Command string `json:"command"`
			Enabled *bool  `json:"enabled"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		wk := f.workers[id]
		if wk == nil {
			wk = &fakeWorker{}
			f.workers[id] = wk
		}
		if b.Command != "" {
			wk.command = b.Command
		}
		if b.Enabled != nil {
			wk.enabled = *b.Enabled
			if !wk.enabled {
				wk.container = ""
			} else if wk.container == "" {
				wk.container = "phpship-acme-worker"
			}
		}
		f.writeJSON(w, 200, map[string]any{"command": wk.command, "enabled": wk.enabled, "container": wk.container})
	case len(parts) == 2 && parts[1] == "worker" && r.Method == "DELETE":
		delete(f.workers, id)
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 3 && parts[1] == "worker" && parts[2] == "logs" && r.Method == "GET":
		w.WriteHeader(200)
		_, _ = w.Write([]byte("worker log line\n"))
	case len(parts) == 2 && parts[1] == "backups" && r.Method == "GET":
		out := f.backups[id]
		if out == nil {
			out = []map[string]any{}
		}
		f.writeJSON(w, 200, out)
	case len(parts) == 3 && parts[1] == "backups" && parts[2] == "run" && r.Method == "POST":
		f.nextBackupID++
		f.backups[id] = append([]map[string]any{{
			"id": f.nextBackupID, "project_id": id, "kind": "mysql",
			"status": "success", "size_bytes": 1234, "checksum": "abc",
			"object_key": "k", "created_at": "2026-01-01T00:00:00Z",
		}}, f.backups[id]...)
		f.writeJSON(w, 202, map[string]any{"status": "running"})
	case len(parts) == 2 && parts[1] == "deployments" && r.Method == "GET":
		var out []Deployment
		for _, d := range f.deploys {
			if d.projectID == id {
				out = append(out, f.deploymentJSON(d))
			}
		}
		if out == nil {
			out = []Deployment{}
		}
		f.writeJSON(w, 200, out)
	case len(parts) == 3 && parts[1] == "deployments" && r.Method == "GET":
		var depID int64
		_, _ = fmt.Sscanf(parts[2], "%d", &depID)
		d, ok := f.deploys[depID]
		if !ok {
			f.writeJSON(w, 404, map[string]string{"error": "deployment not found"})
			return
		}
		d.polls++
		f.writeJSON(w, 200, f.deploymentJSON(d))
	case len(parts) == 4 && parts[1] == "deployments" && parts[3] == "logs" && r.Method == "GET":
		var depID int64
		_, _ = fmt.Sscanf(parts[2], "%d", &depID)
		lines, ok := f.logText[depID]
		if !ok {
			f.writeJSON(w, 404, map[string]string{"error": "no build log"})
			return
		}
		// Grow the log on every fetch until the deploy finishes.
		if d := f.deploys[depID]; d != nil && d.polls < 3 {
			lines = append(lines, fmt.Sprintf("step %d done", len(lines)))
			f.logText[depID] = lines
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
	default:
		f.writeJSON(w, 404, map[string]string{"error": "not found"})
	}
}

func (f *fakeAPI) serveGroups(w http.ResponseWriter, r *http.Request, rest string) {
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		switch r.Method {
		case "GET":
			var out []map[string]any
			for _, g := range f.groups {
				out = append(out, map[string]any{"id": g.id, "name": g.name, "description": g.desc})
			}
			if out == nil {
				out = []map[string]any{}
			}
			f.writeJSON(w, 200, out)
		case "POST":
			var b struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.nextGroupID++
			g := &fakeGroup{id: f.nextGroupID, name: b.Name, desc: b.Description, vars: map[string]string{}}
			f.groups[b.Name] = g
			f.writeJSON(w, 201, map[string]any{"id": g.id, "name": g.name, "description": g.desc})
		default:
			f.writeJSON(w, 404, map[string]string{"error": "not found"})
		}
		return
	}
	parts := strings.Split(rest, "/")
	g, ok := f.groups[parts[0]]
	if !ok {
		f.writeJSON(w, 404, map[string]string{"error": "group not found"})
		return
	}
	switch {
	case len(parts) == 1 && r.Method == "GET":
		var vars []map[string]string
		for name := range g.vars {
			vars = append(vars, map[string]string{"name": name, "updated_at": "2026-01-01T00:00:00Z"})
		}
		if vars == nil {
			vars = []map[string]string{}
		}
		projs := g.projects
		if projs == nil {
			projs = []int64{}
		}
		f.writeJSON(w, 200, map[string]any{"name": g.name, "vars": vars, "projects": projs})
	case len(parts) == 1 && r.Method == "DELETE":
		delete(f.groups, g.name)
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 2 && parts[1] == "vars" && r.Method == "PUT":
		var b struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		g.vars[b.Name] = b.Value
		f.writeJSON(w, 200, map[string]string{"name": b.Name})
	case len(parts) == 3 && parts[1] == "vars" && r.Method == "DELETE":
		if _, ok := g.vars[parts[2]]; !ok {
			f.writeJSON(w, 404, map[string]string{"error": "variable not found"})
			return
		}
		delete(g.vars, parts[2])
		f.writeJSON(w, 200, map[string]bool{"ok": true})
	case len(parts) == 2 && (parts[1] == "attach" || parts[1] == "detach") && r.Method == "POST":
		var b struct {
			ProjectID int64 `json:"project_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if parts[1] == "attach" {
			g.projects = append(g.projects, b.ProjectID)
		} else {
			kept := g.projects[:0]
			for _, pid := range g.projects {
				if pid != b.ProjectID {
					kept = append(kept, pid)
				}
			}
			g.projects = kept
		}
		f.writeJSON(w, 200, map[string]any{"ok": true})
	case len(parts) == 2 && parts[1] == "redeploy" && r.Method == "POST":
		f.writeJSON(w, 202, map[string]any{"started": []int64{101}, "skipped": []any{}})
	default:
		f.writeJSON(w, 404, map[string]string{"error": "not found"})
	}
}

func (f *fakeAPI) deploymentJSON(d *fakeDeploy) Deployment {
	status := "building"
	prod := false
	errMsg := ""
	switch {
	case d.polls >= 3:
		status = d.final
		prod = d.final == "ready"
		if d.final == "failed" {
			errMsg = "health check: got status 500"
		}
	case d.polls >= 2:
		status = "deploying"
	}
	return Deployment{ID: d.id, ProjectID: d.projectID, SHA: "abcdef1234567890",
		Branch: "main", Status: status, Error: errMsg, Production: prod,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
}

type harness struct {
	server *httptest.Server
	api    *fakeAPI
	dir    string
	out    *bytes.Buffer
	errOut *bytes.Buffer
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	api := newFakeAPI()
	h := &harness{
		api:    api,
		server: httptest.NewServer(api),
		dir:    t.TempDir(),
		out:    &bytes.Buffer{},
		errOut: &bytes.Buffer{},
	}
	t.Cleanup(h.server.Close)
	return h
}

func (h *harness) opts() Options {
	return Options{
		ConfigDir: filepath.Join(h.dir, "cfg"),
		WorkDir:   filepath.Join(h.dir, "work"),
		LookupEnv: func(string) (string, bool) { return "", false },
	}
}

func (h *harness) run(t *testing.T, stdin, password string, args ...string) int {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(h.dir, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.out.Reset()
	h.errOut.Reset()
	io := &IO{In: strings.NewReader(stdin), Out: h.out, Err: h.errOut}
	if password != "" {
		io.Password = func(string) (string, error) { return password, nil }
	}
	return Run(args, io, h.opts())
}

func (h *harness) seedLogin(t *testing.T) {
	t.Helper()
	path := filepath.Join(h.dir, "cfg", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(&Config{Host: h.server.URL, Token: h.api.token})
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoginLogoutWhoami(t *testing.T) {
	h := newHarness(t)
	if code := h.run(t, "admin@example.com\n", "secret", "login", h.server.URL); code != 0 {
		t.Fatalf("login exit=%d err=%q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "admin@example.com") {
		t.Fatalf("login output: %q", h.out.String())
	}
	cfgPath := filepath.Join(h.dir, "cfg", "config.json")
	st, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("config perms=%o, want 600", st.Mode().Perm())
	}
	data, _ := os.ReadFile(cfgPath)
	var c Config
	_ = json.Unmarshal(data, &c)
	if c.Host != h.server.URL || c.Token != h.api.token {
		t.Fatalf("bad config: %+v", c)
	}
	if code := h.run(t, "", "", "whoami"); code != 0 {
		t.Fatalf("whoami exit=%d", code)
	}
	if code := h.run(t, "", "", "logout"); code != 0 {
		t.Fatalf("logout exit=%d", code)
	}
	data, _ = os.ReadFile(cfgPath)
	_ = json.Unmarshal(data, &c)
	if c.Token != "" {
		t.Fatal("token not cleared")
	}
	if code := h.run(t, "", "", "whoami"); code == 0 {
		t.Fatal("whoami works after logout")
	}
}

func TestLoginBadPassword(t *testing.T) {
	h := newHarness(t)
	if code := h.run(t, "admin@example.com\n", "wrong", "login", h.server.URL); code == 0 {
		t.Fatal("bad login succeeded")
	}
	if !strings.Contains(h.errOut.String(), "invalid email or password") {
		t.Fatalf("stderr: %q", h.errOut.String())
	}
}

func TestLinkAndProjects(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	if code := h.run(t, "", "", "link"); code != 0 {
		t.Fatalf("link show: %d", code)
	}
	if !strings.Contains(h.out.String(), "Not linked") {
		t.Fatalf("link show: %q", h.out.String())
	}
	if code := h.run(t, "", "", "link", "acme"); code != 0 {
		t.Fatalf("link: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "projects", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "acme") || !strings.Contains(h.out.String(), "shop") {
		t.Fatalf("ls output: %q", h.out.String())
	}
	if code := h.run(t, "", "", "projects", "add", "blog", "--repo", "https://x/blog"); code != 0 {
		t.Fatalf("add: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "/webhooks/github/3") || !strings.Contains(h.out.String(), "hook-secret") {
		t.Fatalf("add hides webhook info: %q", h.out.String())
	}
	if code := h.run(t, "n\n", "", "projects", "rm", "blog"); code != 0 {
		t.Fatalf("rm abort: %d", code)
	}
	if !strings.Contains(h.out.String(), "Aborted") {
		t.Fatalf("rm abort: %q", h.out.String())
	}
	if code := h.run(t, "", "", "projects", "rm", "blog", "--yes"); code != 0 {
		t.Fatalf("rm: %d %q", code, h.errOut.String())
	}
	h.api.mu.Lock()
	defer h.api.mu.Unlock()
	if len(h.api.deleted) != 1 {
		t.Fatalf("deleted=%v", h.api.deleted)
	}
}

func TestDeployToReady(t *testing.T) {
	old := pollInterval
	pollInterval = 5 * time.Millisecond
	defer func() { pollInterval = old }()
	h := newHarness(t)
	h.seedLogin(t)
	if code := h.run(t, "", "", "link", "acme"); code != 0 {
		t.Fatal(code)
	}
	if code := h.run(t, "", "", "deploy"); code != 0 {
		t.Fatalf("deploy exit=%d err=%q", code, h.errOut.String())
	}
	out := h.out.String()
	for _, want := range []string{"queued", "building", "deploying", "ready",
		"http://acme--101.apps.test", "http://acme.apps.test"} {
		if !strings.Contains(out, want) {
			t.Fatalf("deploy output missing %q:\n%s", want, out)
		}
	}
}

func TestDeployFailure(t *testing.T) {
	old := pollInterval
	pollInterval = 5 * time.Millisecond
	defer func() { pollInterval = old }()
	h := newHarness(t)
	h.seedLogin(t)
	if code := h.run(t, "", "", "link", "shop"); code != 0 {
		t.Fatal(code)
	}
	h.api.mu.Lock()
	h.api.failNext = true
	h.api.mu.Unlock()
	if code := h.run(t, "", "", "deploy"); code == 0 {
		t.Fatal("failing deploy exited 0")
	}
	if !strings.Contains(h.errOut.String(), "health check: got status 500") {
		t.Fatalf("stderr: %q", h.errOut.String())
	}
}

func TestLogsAndFollow(t *testing.T) {
	old := pollInterval
	pollInterval = 5 * time.Millisecond
	defer func() { pollInterval = old }()
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	h.run(t, "", "", "deploy") // creates deploy 101 with a growing log
	if code := h.run(t, "", "", "logs"); code != 0 {
		t.Fatalf("logs exit=%d err=%q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "cloning") {
		t.Fatalf("logs: %q", h.out.String())
	}
	// Follow a fresh deploy from the start: every line printed exactly once.
	h.api.mu.Lock()
	h.api.nextDepID = 300
	h.api.mu.Unlock()
	if code := h.run(t, "", "", "deploy"); code != 0 {
		t.Fatalf("second deploy: %d", code)
	}
	// Reset the deploy's polls so follow watches it grow.
	h.api.mu.Lock()
	d := h.api.deploys[301]
	d.polls = 0
	h.api.logText[301] = []string{"line1"}
	h.api.mu.Unlock()
	if code := h.run(t, "", "", "logs", "301", "--follow"); code != 0 {
		t.Fatalf("follow exit=%d err=%q", code, h.errOut.String())
	}
	if got := strings.Count(h.out.String(), "line1"); got != 1 {
		t.Fatalf("line1 printed %d times:\n%s", got, h.out.String())
	}
	if !strings.Contains(h.out.String(), "step 1 done") {
		t.Fatalf("follow missed grown lines:\n%s", h.out.String())
	}
}

func TestLsAndOpen(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	h.api.mu.Lock()
	h.api.deploys[50] = &fakeDeploy{id: 50, projectID: 1, polls: 9, final: "ready"}
	h.api.mu.Unlock()
	if code := h.run(t, "", "", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "#50") || !strings.Contains(h.out.String(), "*") {
		t.Fatalf("ls: %q", h.out.String())
	}
	opened := ""
	old := openBrowserFn
	openBrowserFn = func(url string) { opened = url }
	defer func() { openBrowserFn = old }()
	if code := h.run(t, "", "", "open"); code != 0 {
		t.Fatalf("open: %d %q", code, h.errOut.String())
	}
	if opened != "http://acme.apps.test" {
		t.Fatalf("opened %q", opened)
	}
}

func TestJSONOutputs(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	if code := h.run(t, "", "", "--json", "whoami"); code != 0 {
		t.Fatalf("whoami: %d", code)
	}
	var me struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(h.out.Bytes(), &me); err != nil || me.Email != "admin@example.com" {
		t.Fatalf("whoami json: %q %v", h.out.String(), err)
	}
	if code := h.run(t, "", "", "projects", "ls", "--json"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	var all []Project
	if err := json.Unmarshal(h.out.Bytes(), &all); err != nil || len(all) != 2 {
		t.Fatalf("ls json: %q %v", h.out.String(), err)
	}
}

func TestTokenEnvAndHostFlag(t *testing.T) {
	h := newHarness(t)
	// No config file at all: env token + --host flag still work.
	opts := h.opts()
	opts.LookupEnv = func(k string) (string, bool) {
		if k == "PHPSHIP_TOKEN" {
			return h.api.token, true
		}
		return "", false
	}
	io := &IO{In: strings.NewReader(""), Out: h.out, Err: h.errOut}
	if code := Run([]string{"--host", h.server.URL, "whoami"}, io, opts); code != 0 {
		t.Fatalf("env token: %d %q", code, h.errOut.String())
	}
	if code := Run([]string{"whoami"}, io, h.opts()); code == 0 {
		t.Fatal("unauthenticated whoami succeeded")
	}
	if !strings.Contains(h.errOut.String(), "not logged in") {
		t.Fatalf("stderr: %q", h.errOut.String())
	}
}

func TestEnvCommands(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	if code := h.run(t, "", "", "env", "add", "FOO", "bar"); code != 0 {
		t.Fatalf("add: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "from-stdin\n", "", "env", "add", "FROMIN", "-"); code != 0 {
		t.Fatalf("add stdin: %d %q", code, h.errOut.String())
	}
	h.api.mu.Lock()
	if h.api.env[1]["FROMIN"] != "from-stdin" {
		h.api.mu.Unlock()
		t.Fatalf("stdin value: %v", h.api.env[1])
	}
	h.api.mu.Unlock()
	if code := h.run(t, "", "", "env", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "FOO") || strings.Contains(h.out.String(), "bar") {
		t.Fatalf("ls leaks or hides: %q", h.out.String())
	}
	if code := h.run(t, "", "", "env", "rm", "FOO", "--yes"); code != 0 {
		t.Fatalf("rm: %d", code)
	}
	if code := h.run(t, "", "", "env", "rm", "GHOST", "--yes"); code == 0 {
		t.Fatal("rm ghost succeeded")
	}
}

func TestSecretsCommands(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	run := func(stdin string, args ...string) int {
		t.Helper()
		return h.run(t, stdin, "", args...)
	}
	if code := run("", "secrets", "add", "stripe", "--description", "pay"); code != 0 {
		t.Fatalf("add: %d %q", code, h.errOut.String())
	}
	if code := run("", "secrets", "set", "stripe", "KEY", "sk-x"); code != 0 {
		t.Fatalf("set: %d %q", code, h.errOut.String())
	}
	if code := run("", "secrets", "vars", "stripe"); code != 0 {
		t.Fatalf("vars: %d", code)
	}
	if !strings.Contains(h.out.String(), "KEY") || strings.Contains(h.out.String(), "sk-x") {
		t.Fatalf("vars leaks or hides: %q", h.out.String())
	}
	if code := run("", "secrets", "attach", "stripe", "--project", "acme"); code != 0 {
		t.Fatalf("attach: %d %q", code, h.errOut.String())
	}
	if code := run("", "secrets", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "stripe") {
		t.Fatalf("ls: %q", h.out.String())
	}
	if code := run("", "secrets", "redeploy", "stripe"); code != 0 {
		t.Fatalf("redeploy: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "Redeploying 1 project(s)") {
		t.Fatalf("redeploy: %q", h.out.String())
	}
	if code := run("", "secrets", "detach", "stripe", "--project", "acme"); code != 0 {
		t.Fatalf("detach: %d %q", code, h.errOut.String())
	}
	if code := run("", "secrets", "unset", "stripe", "KEY", "--yes"); code != 0 {
		t.Fatalf("unset: %d %q", code, h.errOut.String())
	}
	if code := run("", "secrets", "rm", "stripe", "--yes"); code != 0 {
		t.Fatalf("rm: %d %q", code, h.errOut.String())
	}
	h.api.mu.Lock()
	defer h.api.mu.Unlock()
	if len(h.api.groups) != 0 {
		t.Fatalf("groups left: %v", h.api.groups)
	}
}

func TestServicesCommands(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	if code := h.run(t, "", "", "services", "add", "mysql"); code != 0 {
		t.Fatalf("add: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "Provisioned mysql") {
		t.Fatalf("add: %q", h.out.String())
	}
	if code := h.run(t, "", "", "services", "add", "redis"); code == 0 {
		t.Fatal("unknown engine accepted")
	}
	if code := h.run(t, "", "", "services", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "mysql") {
		t.Fatalf("ls: %q", h.out.String())
	}
	if code := h.run(t, "", "", "services", "rotate", "mysql"); code != 0 {
		t.Fatalf("rotate: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "n\n", "", "services", "rm", "mysql"); code != 0 {
		t.Fatalf("rm abort: %d", code)
	}
	if !strings.Contains(h.out.String(), "Aborted") {
		t.Fatalf("rm abort: %q", h.out.String())
	}
	if code := h.run(t, "", "", "services", "rm", "mysql", "--yes"); code != 0 {
		t.Fatalf("rm: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "services", "rm", "mysql", "--yes"); code == 0 {
		t.Fatal("second rm succeeded")
	}
}

func TestReorder(t *testing.T) {
	cases := []struct {
		in    []string
		bools []string
		want  []string
	}{
		{[]string{"blog", "--repo", "https://x"}, nil, []string{"--repo", "https://x", "blog"}},
		{[]string{"--yes", "mysql", "--project", "acme"}, []string{"yes"},
			[]string{"--yes", "--project", "acme", "mysql"}},
		{[]string{"mysql", "--yes"}, []string{"yes"}, []string{"--yes", "mysql"}},
		{[]string{"--tail=5", "1"}, nil, []string{"--tail=5", "1"}},
		{[]string{"a", "--", "--yes"}, nil, []string{"a", "--yes"}},
		{[]string{"301", "--follow"}, []string{"follow"}, []string{"--follow", "301"}},
	}
	for _, tc := range cases {
		if got := reorder(tc.in, tc.bools); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Fatalf("reorder(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestCronCommands(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	if code := h.run(t, "", "", "cron", "add", "nightly", "0 2 * * *", "php artisan backup"); code != 0 {
		t.Fatalf("add: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "cron", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "nightly") || !strings.Contains(h.out.String(), "0 2 * * *") {
		t.Fatalf("ls: %q", h.out.String())
	}
	if code := h.run(t, "", "", "cron", "run", "nightly"); code != 0 {
		t.Fatalf("run: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "cron", "runs", "nightly"); code != 0 {
		t.Fatalf("runs: %d", code)
	}
	if !strings.Contains(h.out.String(), "success") {
		t.Fatalf("runs: %q", h.out.String())
	}
	if code := h.run(t, "", "", "cron", "logs", "nightly"); code != 0 {
		t.Fatalf("logs: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "fake run ok") {
		t.Fatalf("logs: %q", h.out.String())
	}
	if code := h.run(t, "", "", "cron", "rm", "nightly", "--yes"); code != 0 {
		t.Fatalf("rm: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "cron", "run", "nightly"); code == 0 {
		t.Fatal("run after rm succeeded")
	}
}

func TestWorkerCommands(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	if code := h.run(t, "", "", "worker"); code != 0 {
		t.Fatalf("show: %d", code)
	}
	if !strings.Contains(h.out.String(), "No worker configured") {
		t.Fatalf("show: %q", h.out.String())
	}
	if code := h.run(t, "", "", "worker", "set", "php artisan queue:work"); code != 0 {
		t.Fatalf("set: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "worker"); code != 0 {
		t.Fatalf("show: %d", code)
	}
	if !strings.Contains(h.out.String(), "queue:work") || !strings.Contains(h.out.String(), "running as") {
		t.Fatalf("show: %q", h.out.String())
	}
	if code := h.run(t, "", "", "worker", "logs"); code != 0 {
		t.Fatalf("logs: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "worker log line") {
		t.Fatalf("logs: %q", h.out.String())
	}
	if code := h.run(t, "", "", "worker", "disable"); code != 0 {
		t.Fatalf("disable: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "worker", "rm", "--yes"); code != 0 {
		t.Fatalf("rm: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "worker"); code != 0 || !strings.Contains(h.out.String(), "No worker configured") {
		t.Fatalf("show after rm: %d %q", code, h.out.String())
	}
}

func TestProjectsUpdate(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	if code := h.run(t, "", "", "projects", "update", "acme",
		"--migrate-cmd", "php artisan migrate --force", "--cpu", "1.5",
		"--memory", "512m", "--storage-path", "/data"); code != 0 {
		t.Fatalf("update: %d %q", code, h.errOut.String())
	}
	for _, want := range []string{
		"Updated project acme", "migrate_command: php artisan migrate --force",
		"cpu_limit: 1.5", "memory_limit: 512m", "storage_path: /data",
	} {
		if !strings.Contains(h.out.String(), want) {
			t.Fatalf("missing %q in %q", want, h.out.String())
		}
	}
	// Empty values clear; absent flags are left alone.
	if code := h.run(t, "", "", "projects", "update", "acme", "--cpu", ""); code != 0 {
		t.Fatalf("clear: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "cpu_limit: (unset)") {
		t.Fatalf("cpu not cleared: %q", h.out.String())
	}
	if !strings.Contains(h.out.String(), "memory_limit: 512m") {
		t.Fatalf("memory clobbered: %q", h.out.String())
	}
	// No flags is a usage error.
	if code := h.run(t, "", "", "projects", "update", "acme"); code != 2 {
		t.Fatalf("bare update: %d, want 2", code)
	}
}

func TestBackupsCommands(t *testing.T) {
	h := newHarness(t)
	h.seedLogin(t)
	h.run(t, "", "", "link", "acme")
	if code := h.run(t, "", "", "backups", "config", "--endpoint", "https://x",
		"--bucket", "b", "--access-key", "a", "--secret-key", "s"); code != 0 {
		t.Fatalf("config: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "configured and tested") {
		t.Fatalf("config: %q", h.out.String())
	}
	// Secret prompts when the flag is absent.
	if code := h.run(t, "", "prompted-secret", "backups", "config", "--endpoint", "https://x",
		"--bucket", "b", "--access-key", "a"); code != 0 {
		t.Fatalf("config prompt: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "backups", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "No backups yet") {
		t.Fatalf("ls: %q", h.out.String())
	}
	if code := h.run(t, "", "", "backups", "run"); code != 0 {
		t.Fatalf("run: %d %q", code, h.errOut.String())
	}
	if code := h.run(t, "", "", "backups", "ls"); code != 0 {
		t.Fatalf("ls: %d", code)
	}
	if !strings.Contains(h.out.String(), "mysql") || !strings.Contains(h.out.String(), "success") {
		t.Fatalf("ls: %q", h.out.String())
	}
	if code := h.run(t, "", "", "backups", "restore", "1", "--database", "scratch"); code != 0 {
		t.Fatalf("restore: %d %q", code, h.errOut.String())
	}
	if !strings.Contains(h.out.String(), "into scratch") {
		t.Fatalf("restore: %q", h.out.String())
	}
	if code := h.run(t, "", "", "backups", "restore", "nope"); code != 2 {
		t.Fatalf("bad id: %d, want 2", code)
	}
}

func TestNewLines(t *testing.T) {
	full := []string{"a", "b", "c"}
	if got := newLines(nil, full); len(got) != 3 {
		t.Fatalf("first fetch: %v", got)
	}
	if got := newLines(full, []string{"a", "b", "c", "d"}); len(got) != 1 || got[0] != "d" {
		t.Fatalf("append: %v", got)
	}
	// Shifted window: overlap "c","d" prints only "e".
	if got := newLines([]string{"a", "b", "c", "d"}, []string{"c", "d", "e"}); len(got) != 1 || got[0] != "e" {
		t.Fatalf("shift: %v", got)
	}
	if got := newLines(full, full); len(got) != 0 {
		t.Fatalf("no change: %v", got)
	}
}
