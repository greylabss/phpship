package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
)

// pollInterval paces deploy and log-follow polling. Tests shorten it.
var pollInterval = 2 * time.Second

type context struct {
	io     *IO
	opts   *Options
	json   bool
	client *Client
}

func (x *context) Client() (*Client, error) {
	if x.client != nil {
		return x.client, nil
	}
	host, err := x.opts.resolveHost()
	if err != nil {
		return nil, err
	}
	token, err := x.opts.resolveToken()
	if err != nil {
		return nil, err
	}
	x.client = &Client{Host: host, Token: token}
	return x.client, nil
}

// progress prints status lines: stdout normally, stderr in --json mode so
// stdout holds only the final JSON value.
func (x *context) progress(format string, args ...any) {
	w := x.io.Out
	if x.json {
		w = x.io.Err
	}
	fmt.Fprintf(w, format+"\n", args...)
}

func (x *context) printJSON(v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Fprintln(x.io.Out, string(data))
	return nil
}

func (x *context) fail(err error) int {
	if e, ok := err.(*APIError); ok {
		fmt.Fprintln(x.io.Err, "error:", e.MessageOr())
	} else {
		fmt.Fprintln(x.io.Err, "error:", err)
	}
	return 1
}

func (e *APIError) MessageOr() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("server error %d", e.Status)
}

func newFlagSet(name string, x *context) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(x.io.Err)
	return fs
}

// parse runs the flag set after moving flags before positional args, because
// encoding/flag stops at the first positional and users write flags last.
// bools names the boolean flags, which take no value.
func parse(fs *flag.FlagSet, args []string, bools ...string) {
	_ = fs.Parse(reorder(args, bools))
}

func reorder(args []string, bools []string) []string {
	isBool := map[string]bool{}
	for _, b := range bools {
		isBool["--"+b] = true
	}
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			name, _, _ := strings.Cut(a, "=")
			flags = append(flags, a)
			if !isBool[name] && !strings.Contains(a, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

// optString is a string flag that records whether it was given, so an
// explicitly empty value (which clears a setting) is not confused with
// an absent flag.
type optString struct {
	val string
	set bool
}

func (o *optString) String() string   { return o.val }
func (o *optString) Set(v string) error { o.val, o.set = v, true; return nil }

// resolveProject finds a project by numeric id or slug.
func (x *context) resolveProject(c *Client, ref string) (*Project, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		var p Project
		if derr := c.do("GET", "/api/projects/"+strconv.FormatInt(id, 10), nil, &p); derr == nil {
			return &p, nil
		} else if ae, ok := derr.(*APIError); !ok || ae.Status != 404 {
			return nil, derr
		}
		// Numeric but no such id: fall through to slug match.
	}
	var all []Project
	if err := c.do("GET", "/api/projects", nil, &all); err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Slug == ref {
			return &all[i], nil
		}
	}
	return nil, fmt.Errorf("project %q not found", ref)
}

// linkedProject returns the --project override or the directory's link.
func (x *context) linkedProject(c *Client, override string) (*Project, error) {
	if override != "" {
		return x.resolveProject(c, override)
	}
	path, err := x.opts.linkPath()
	if err != nil {
		return nil, err
	}
	l, err := loadLink(path)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, fmt.Errorf("no linked project (run: phpship link <project>, or pass --project)")
	}
	var p Project
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(l.ProjectID, 10), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// appURLs builds the production and preview URLs for a deployment.
func (x *context) appURLs(c *Client, slug string, depID int64) (prod, preview string, err error) {
	var meta struct {
		AppsDomain string `json:"apps_domain"`
	}
	if err := c.do("GET", "/api/meta", nil, &meta); err != nil {
		return "", "", err
	}
	if meta.AppsDomain == "" {
		return "", "", fmt.Errorf("server has no apps domain configured")
	}
	scheme := "https"
	for _, local := range []string{"localhost", "127.", ".local", ".test"} {
		if strings.Contains(strings.ToLower(meta.AppsDomain), local) {
			scheme = "http"
			break
		}
	}
	prod = fmt.Sprintf("%s://%s.%s", scheme, slug, meta.AppsDomain)
	preview = fmt.Sprintf("%s://%s--%d.%s", scheme, slug, depID, meta.AppsDomain)
	return prod, preview, nil
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	if sha == "" {
		return "-"
	}
	return sha
}

func humanAge(createdAt string) string {
	t, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return createdAt
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func readLine(x *context, prompt string) (string, error) {
	fmt.Fprint(x.io.Err, prompt)
	var line string
	if _, err := fmt.Fscanln(x.io.In, &line); err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func cmdLogin(x *context, args []string) int {
	fs := newFlagSet("login", x)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship login <url>")
		return 2
	}
	host := normalizeHost(fs.Arg(0))
	email, err := readLine(x, "Email: ")
	if err != nil {
		return x.fail(fmt.Errorf("cannot read email: %v", err))
	}
	var password string
	if x.io.Password != nil {
		password, err = x.io.Password("Password: ")
		fmt.Fprintln(x.io.Err)
	} else {
		password, err = readLine(x, "Password: ")
	}
	if err != nil {
		return x.fail(fmt.Errorf("cannot read password: %v", err))
	}
	c := &Client{Host: host}
	token, loginEmail, role, err := c.Login(email, password)
	if err != nil {
		return x.fail(err)
	}
	path, err := x.opts.configPath()
	if err != nil {
		return x.fail(err)
	}
	if err := saveConfig(path, &Config{Host: host, Token: token}); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]string{"host": host, "email": loginEmail, "role": role})
	}
	fmt.Fprintf(x.io.Out, "Logged in to %s as %s (%s)\n", host, loginEmail, role)
	return 0
}

func (x *context) jsonOrFail(v any) int {
	if err := x.printJSON(v); err != nil {
		return x.fail(err)
	}
	return 0
}

func cmdLogout(x *context, args []string) int {
	fs := newFlagSet("logout", x)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship logout")
		return 2
	}
	path, err := x.opts.configPath()
	if err != nil {
		return x.fail(err)
	}
	c, err := loadConfig(path)
	if err != nil {
		return x.fail(err)
	}
	c.Token = ""
	if err := saveConfig(path, c); err != nil {
		return x.fail(err)
	}
	fmt.Fprintln(x.io.Out, "Logged out")
	return 0
}

func cmdWhoami(x *context, args []string) int {
	fs := newFlagSet("whoami", x)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship whoami")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var me struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := c.do("GET", "/api/me", nil, &me); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(me)
	}
	fmt.Fprintf(x.io.Out, "%s (%s)\n", me.Email, me.Role)
	return 0
}

func cmdLink(x *context, args []string) int {
	fs := newFlagSet("link", x)
	parse(fs, args)
	if fs.NArg() > 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship link [project]")
		return 2
	}
	path, err := x.opts.linkPath()
	if err != nil {
		return x.fail(err)
	}
	if fs.NArg() == 0 {
		l, err := loadLink(path)
		if err != nil {
			return x.fail(err)
		}
		if l == nil {
			fmt.Fprintln(x.io.Out, "Not linked to any project")
			return 0
		}
		if x.json {
			return x.jsonOrFail(l)
		}
		fmt.Fprintf(x.io.Out, "Linked to %s (#%d)\n", l.Slug, l.ProjectID)
		return 0
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.resolveProject(c, fs.Arg(0))
	if err != nil {
		return x.fail(err)
	}
	data, _ := json.MarshalIndent(&Link{ProjectID: p.ID, Slug: p.Slug}, "", "  ")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(&Link{ProjectID: p.ID, Slug: p.Slug})
	}
	fmt.Fprintf(x.io.Out, "Linked to %s (#%d)\n", p.Slug, p.ID)
	return 0
}

func cmdProjects(x *context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship projects <ls|add|update|rm> ...")
		return 2
	}
	switch args[0] {
	case "ls":
		return cmdProjectsLs(x, args[1:])
	case "add":
		return cmdProjectsAdd(x, args[1:])
	case "update":
		return cmdProjectsUpdate(x, args[1:])
	case "rm":
		return cmdProjectsRm(x, args[1:])
	default:
		fmt.Fprintln(x.io.Err, "usage: phpship projects <ls|add|update|rm> ...")
		return 2
	}
}

func cmdProjectsLs(x *context, args []string) int {
	fs := newFlagSet("projects ls", x)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship projects ls")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var all []Project
	if err := c.do("GET", "/api/projects", nil, &all); err != nil {
		return x.fail(err)
	}
	if x.json {
		if all == nil {
			all = []Project{}
		}
		return x.jsonOrFail(all)
	}
	if len(all) == 0 {
		fmt.Fprintln(x.io.Out, "No projects")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSLUG\tBRANCH\tPROD SHA\tSTALE")
	for _, p := range all {
		stale := ""
		if p.NeedsRedeploy {
			stale = "*"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", p.ID, p.Slug, p.Branch, shortSHA(p.ProdSHA), stale)
	}
	_ = tw.Flush()
	return 0
}

func cmdProjectsAdd(x *context, args []string) int {
	fs := newFlagSet("projects add", x)
	repo := fs.String("repo", "", "git repository URL")
	branch := fs.String("branch", "", "production branch (default main)")
	parse(fs, args)
	if fs.NArg() != 1 || *repo == "" {
		fmt.Fprintln(x.io.Err, "usage: phpship projects add <slug> --repo <url> [--branch <name>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var p Project
	body := map[string]string{"name": fs.Arg(0), "repo_url": *repo, "branch": *branch}
	if err := c.do("POST", "/api/projects", body, &p); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(p)
	}
	fmt.Fprintf(x.io.Out, "Created project %s (#%d)\n", p.Slug, p.ID)
	if p.WebhookSecret != "" {
		fmt.Fprintf(x.io.Out, "Webhook: %s/webhooks/github/%d\n", c.Host, p.ID)
		fmt.Fprintf(x.io.Out, "Secret: %s (save it; shown once)\n", p.WebhookSecret)
	}
	return 0
}

func cmdProjectsUpdate(x *context, args []string) int {
	fs := newFlagSet("projects update", x)
	var migrate, cpu, mem, sp optString
	fs.Var(&migrate, "migrate-cmd", "migrations command run before each flip (empty clears)")
	fs.Var(&cpu, "cpu", "cpu limit, e.g. 1.5 (empty clears)")
	fs.Var(&mem, "memory", "memory limit, e.g. 512m (empty clears)")
	fs.Var(&sp, "storage-path", "persistent volume mount path (empty clears)")
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship projects update <project> [--migrate-cmd <cmd>] [--cpu <v>] [--memory <v>] [--storage-path <p>]")
		return 2
	}
	if !migrate.set && !cpu.set && !mem.set && !sp.set {
		fmt.Fprintln(x.io.Err, "nothing to update: pass at least one of --migrate-cmd, --cpu, --memory, --storage-path")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.resolveProject(c, fs.Arg(0))
	if err != nil {
		return x.fail(err)
	}
	body := map[string]string{}
	if migrate.set {
		body["migrate_command"] = migrate.val
	}
	if cpu.set {
		body["cpu_limit"] = cpu.val
	}
	if mem.set {
		body["memory_limit"] = mem.val
	}
	if sp.set {
		body["storage_path"] = sp.val
	}
	var updated Project
	if err := c.do("PUT", "/api/projects/"+strconv.FormatInt(p.ID, 10), body, &updated); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(updated)
	}
	fmt.Fprintf(x.io.Out, "Updated project %s (#%d)\n", updated.Slug, updated.ID)
	fmt.Fprintf(x.io.Out, "migrate_command: %s\n", orUnset(updated.MigrateCommand))
	fmt.Fprintf(x.io.Out, "cpu_limit: %s\n", orUnset(updated.CPULimit))
	fmt.Fprintf(x.io.Out, "memory_limit: %s\n", orUnset(updated.MemoryLimit))
	fmt.Fprintf(x.io.Out, "storage_path: %s\n", orUnset(updated.StoragePath))
	return 0
}

func orUnset(s string) string {
	if s == "" {
		return "(unset)"
	}
	return s
}

func cmdProjectsRm(x *context, args []string) int {
	fs := newFlagSet("projects rm", x)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship projects rm <project> [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.resolveProject(c, fs.Arg(0))
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, fmt.Sprintf("Delete project %s and ALL its deployments? [y/N] ", p.Slug))
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", "/api/projects/"+strconv.FormatInt(p.ID, 10), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Deleted project %s\n", p.Slug)
	return 0
}

func projectFlag(fs *flag.FlagSet) *string {
	return fs.String("project", "", "project id or slug (default: linked project)")
}

func cmdDeploy(x *context, args []string) int {
	fs := newFlagSet("deploy", x)
	project := projectFlag(fs)
	branch := fs.String("branch", "", "branch to deploy (default: project's branch)")
	sha := fs.String("sha", "", "exact commit to deploy")
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship deploy [--project <p>] [--branch <b>] [--sha <s>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var accepted struct {
		ID int64 `json:"id"`
	}
	body := map[string]string{}
	if *branch != "" {
		body["branch"] = *branch
	}
	if *sha != "" {
		body["sha"] = *sha
	}
	if err := c.do("POST", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/deploy", body, &accepted); err != nil {
		return x.fail(err)
	}
	x.progress("deployment #%d queued", accepted.ID)
	var dep Deployment
	last := ""
	for {
		time.Sleep(pollInterval)
		if err := c.do("GET", fmt.Sprintf("/api/projects/%d/deployments/%d", p.ID, accepted.ID), nil, &dep); err != nil {
			return x.fail(err)
		}
		if dep.Status != last {
			x.progress("%s", dep.Status)
			last = dep.Status
		}
		if Terminal(dep.Status) {
			break
		}
	}
	if dep.Status != "ready" {
		fmt.Fprintf(x.io.Err, "deploy failed: %s\n", dep.Error)
		if x.json {
			_ = x.printJSON(dep)
		}
		return 1
	}
	prod, preview, err := x.appURLs(c, p.Slug, dep.ID)
	if err != nil {
		x.progress("ready (no apps domain to build URLs)")
	} else {
		x.progress("preview: %s", preview)
		x.progress("production: %s", prod)
	}
	if x.json {
		return x.jsonOrFail(dep)
	}
	return 0
}

func cmdLs(x *context, args []string) int {
	fs := newFlagSet("ls", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship ls [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var all []Deployment
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/deployments", nil, &all); err != nil {
		return x.fail(err)
	}
	if x.json {
		if all == nil {
			all = []Deployment{}
		}
		return x.jsonOrFail(all)
	}
	if len(all) == 0 {
		fmt.Fprintln(x.io.Out, "No deployments")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSHA\tBRANCH\tSTATUS\tPROD\tAGE")
	for _, d := range all {
		prod := ""
		if d.Production {
			prod = "*"
		}
		fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%s\t%s\n", d.ID, shortSHA(d.SHA), d.Branch, d.Status, prod, humanAge(d.CreatedAt))
	}
	_ = tw.Flush()
	return 0
}

func cmdLogs(x *context, args []string) int {
	fs := newFlagSet("logs", x)
	project := projectFlag(fs)
	logType := fs.String("type", "build", "build or runtime")
	tail := fs.Int("tail", 200, "last N lines")
	follow := fs.Bool("follow", false, "stream new output until the deploy finishes (build) or interrupted (runtime)")
	parse(fs, args, "follow")
	if fs.NArg() > 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship logs [deployment-id] [--project <p>] [--type build|runtime] [--tail N] [--follow]")
		return 2
	}
	if *logType != "build" && *logType != "runtime" {
		fmt.Fprintln(x.io.Err, "error: --type must be build or runtime")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	depID, err := x.resolveDepID(c, p.ID, fs.NArg() == 1, fs.Arg(0))
	if err != nil {
		return x.fail(err)
	}
	fetch := func() (Deployment, string, error) {
		var dep Deployment
		if err := c.do("GET", fmt.Sprintf("/api/projects/%d/deployments/%d", p.ID, depID), nil, &dep); err != nil {
			return dep, "", err
		}
		text, err := c.getText(fmt.Sprintf("/api/projects/%d/deployments/%d/logs?type=%s&tail=%d", p.ID, depID, *logType, *tail))
		return dep, text, err
	}
	if !*follow {
		_, text, err := fetch()
		if err != nil {
			return x.fail(err)
		}
		if x.json {
			return x.jsonOrFail(map[string]any{"deployment_id": depID, "type": *logType, "logs": text})
		}
		printText(x.io.Out, text)
		return 0
	}
	var prev []string
	first := true
	for {
		dep, text, err := fetch()
		if err != nil {
			// Build logs appear once the deploy starts; retry into existence.
			if !first {
				return x.fail(err)
			}
			time.Sleep(pollInterval)
			continue
		}
		first = false
		cur := splitLines(text)
		for _, line := range newLines(prev, cur) {
			fmt.Fprintln(x.io.Out, line)
		}
		prev = cur
		if *logType == "build" && Terminal(dep.Status) {
			return 0
		}
		time.Sleep(pollInterval)
	}
}

// resolveDepID picks an explicit id or the latest deployment.
func (x *context) resolveDepID(c *Client, projectID int64, explicit bool, ref string) (int64, error) {
	if explicit {
		id, err := strconv.ParseInt(strings.TrimPrefix(ref, "#"), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("bad deployment id %q", ref)
		}
		return id, nil
	}
	var all []Deployment
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(projectID, 10)+"/deployments", nil, &all); err != nil {
		return 0, err
	}
	if len(all) == 0 {
		return 0, fmt.Errorf("no deployments yet")
	}
	return all[0].ID, nil
}

func printText(w io.Writer, text string) {
	if text == "" {
		return
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	_, _ = io.WriteString(w, text)
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// newLines returns the lines in cur that were not in prev, matching the
// longest suffix/prefix overlap so shifting windows don't repeat or skip.
func newLines(prev, cur []string) []string {
	limit := len(prev)
	if len(cur) < limit {
		limit = len(cur)
	}
	if limit > 500 {
		limit = 500
	}
	for n := limit; n > 0; n-- {
		match := true
		for i := 0; i < n; i++ {
			if prev[len(prev)-n+i] != cur[i] {
				match = false
				break
			}
		}
		if match {
			return cur[n:]
		}
	}
	return cur
}

func cmdOpen(x *context, args []string) int {
	fs := newFlagSet("open", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship open [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var all []Deployment
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/deployments", nil, &all); err != nil {
		return x.fail(err)
	}
	live := false
	for _, d := range all {
		if d.Production {
			live = true
			break
		}
	}
	if !live {
		return x.fail(fmt.Errorf("project %s has no live deployment", p.Slug))
	}
	prod, _, err := x.appURLs(c, p.Slug, 0)
	if err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]string{"url": prod})
	}
	fmt.Fprintln(x.io.Out, prod)
	openBrowserFn(prod)
	return 0
}

// openBrowserFn launches a browser; tests stub it out.
var openBrowserFn = openBrowser

func cmdEnv(x *context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship env <ls|add|rm> ...")
		return 2
	}
	switch args[0] {
	case "ls":
		return cmdEnvLs(x, args[1:])
	case "add":
		return cmdEnvAdd(x, args[1:])
	case "rm":
		return cmdEnvRm(x, args[1:])
	default:
		fmt.Fprintln(x.io.Err, "usage: phpship env <ls|add|rm> ...")
		return 2
	}
}

type envName struct {
	Name      string `json:"name"`
	UpdatedAt string `json:"updated_at"`
}

func cmdEnvLs(x *context, args []string) int {
	fs := newFlagSet("env ls", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship env ls [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var all []envName
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/env", nil, &all); err != nil {
		return x.fail(err)
	}
	if x.json {
		if all == nil {
			all = []envName{}
		}
		return x.jsonOrFail(all)
	}
	if len(all) == 0 {
		fmt.Fprintln(x.io.Out, "No variables")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tUPDATED")
	for _, v := range all {
		fmt.Fprintf(tw, "%s\t%s ago\n", v.Name, humanAge(v.UpdatedAt))
	}
	_ = tw.Flush()
	return 0
}

// valueFromArg returns the value, reading stdin when arg is "-".
func valueFromArg(x *context, arg string) (string, error) {
	if arg != "-" {
		return arg, nil
	}
	data, err := io.ReadAll(io.LimitReader(x.io.In, 1<<20))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func cmdEnvAdd(x *context, args []string) int {
	fs := newFlagSet("env add", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 2 {
		fmt.Fprintln(x.io.Err, "usage: phpship env add <name> <value|-> [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	value, err := valueFromArg(x, fs.Arg(1))
	if err != nil {
		return x.fail(err)
	}
	body := map[string]string{"name": fs.Arg(0), "value": value}
	var out map[string]string
	if err := c.do("PUT", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/env", body, &out); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(out)
	}
	fmt.Fprintf(x.io.Out, "Set %s on %s (takes effect on next deploy)\n", fs.Arg(0), p.Slug)
	return 0
}

func cmdEnvRm(x *context, args []string) int {
	fs := newFlagSet("env rm", x)
	project := projectFlag(fs)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship env rm <name> [--project <p>] [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, fmt.Sprintf("Remove %s from %s? [y/N] ", fs.Arg(0), p.Slug))
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/env/"+fs.Arg(0), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Removed %s from %s\n", fs.Arg(0), p.Slug)
	return 0
}

func cmdSecrets(x *context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets <ls|add|rm|vars|set|unset|attach|detach|redeploy> ...")
		return 2
	}
	switch args[0] {
	case "ls":
		return cmdSecretsLs(x, args[1:])
	case "add":
		return cmdSecretsAdd(x, args[1:])
	case "rm":
		return cmdSecretsRm(x, args[1:])
	case "vars":
		return cmdSecretsVars(x, args[1:])
	case "set":
		return cmdSecretsSet(x, args[1:])
	case "unset":
		return cmdSecretsUnset(x, args[1:])
	case "attach":
		return cmdSecretsAttach(x, args[1:], true)
	case "detach":
		return cmdSecretsAttach(x, args[1:], false)
	case "redeploy":
		return cmdSecretsRedeploy(x, args[1:])
	default:
		fmt.Fprintln(x.io.Err, "usage: phpship secrets <ls|add|rm|vars|set|unset|attach|detach|redeploy> ...")
		return 2
	}
}

type secretGroup struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func cmdSecretsLs(x *context, args []string) int {
	fs := newFlagSet("secrets ls", x)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets ls")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var all []secretGroup
	if err := c.do("GET", "/api/groups", nil, &all); err != nil {
		return x.fail(err)
	}
	if x.json {
		if all == nil {
			all = []secretGroup{}
		}
		return x.jsonOrFail(all)
	}
	if len(all) == 0 {
		fmt.Fprintln(x.io.Out, "No secret groups")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tDESCRIPTION")
	for _, g := range all {
		fmt.Fprintf(tw, "%d\t%s\t%s\n", g.ID, g.Name, g.Description)
	}
	_ = tw.Flush()
	return 0
}

func cmdSecretsAdd(x *context, args []string) int {
	fs := newFlagSet("secrets add", x)
	desc := fs.String("description", "", "what this group holds")
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets add <name> [--description <d>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var g secretGroup
	body := map[string]string{"name": fs.Arg(0), "description": *desc}
	if err := c.do("POST", "/api/groups", body, &g); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(g)
	}
	fmt.Fprintf(x.io.Out, "Created secret group %s (#%d)\n", g.Name, g.ID)
	return 0
}

func cmdSecretsRm(x *context, args []string) int {
	fs := newFlagSet("secrets rm", x)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets rm <name> [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, fmt.Sprintf("Delete secret group %s? [y/N] ", fs.Arg(0)))
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", "/api/groups/"+fs.Arg(0), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Deleted secret group %s\n", fs.Arg(0))
	return 0
}

func cmdSecretsVars(x *context, args []string) int {
	fs := newFlagSet("secrets vars", x)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets vars <name>")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var g struct {
		Name     string    `json:"name"`
		Vars     []envName `json:"vars"`
		Projects []int64   `json:"projects"`
	}
	if err := c.do("GET", "/api/groups/"+fs.Arg(0), nil, &g); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(g)
	}
	if len(g.Vars) == 0 {
		fmt.Fprintf(x.io.Out, "%s has no variables\n", g.Name)
	} else {
		tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tUPDATED")
		for _, v := range g.Vars {
			fmt.Fprintf(tw, "%s\t%s ago\n", v.Name, humanAge(v.UpdatedAt))
		}
		_ = tw.Flush()
	}
	if len(g.Projects) > 0 {
		fmt.Fprintf(x.io.Out, "attached to projects: %v\n", g.Projects)
	}
	return 0
}

func cmdSecretsSet(x *context, args []string) int {
	fs := newFlagSet("secrets set", x)
	parse(fs, args)
	if fs.NArg() != 3 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets set <group> <name> <value|->")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	value, err := valueFromArg(x, fs.Arg(2))
	if err != nil {
		return x.fail(err)
	}
	body := map[string]string{"name": fs.Arg(1), "value": value}
	var out map[string]string
	if err := c.do("PUT", "/api/groups/"+fs.Arg(0)+"/vars", body, &out); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(out)
	}
	fmt.Fprintf(x.io.Out, "Set %s in %s (attached projects need a redeploy)\n", fs.Arg(1), fs.Arg(0))
	return 0
}

func cmdSecretsUnset(x *context, args []string) int {
	fs := newFlagSet("secrets unset", x)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 2 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets unset <group> <name> [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, fmt.Sprintf("Remove %s from %s? [y/N] ", fs.Arg(1), fs.Arg(0)))
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", "/api/groups/"+fs.Arg(0)+"/vars/"+fs.Arg(1), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Removed %s from %s\n", fs.Arg(1), fs.Arg(0))
	return 0
}

func cmdSecretsAttach(x *context, args []string, attach bool) int {
	verb := "attach"
	if !attach {
		verb = "detach"
	}
	fs := newFlagSet("secrets "+verb, x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintf(x.io.Err, "usage: phpship secrets %s <group> --project <p>\n", verb)
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	body := map[string]int64{"project_id": p.ID}
	var out map[string]any
	if err := c.do("POST", "/api/groups/"+fs.Arg(0)+"/"+verb, body, &out); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(out)
	}
	if attach {
		fmt.Fprintf(x.io.Out, "Attached %s to %s\n", fs.Arg(0), p.Slug)
	} else {
		fmt.Fprintf(x.io.Out, "Detached %s from %s\n", fs.Arg(0), p.Slug)
	}
	return 0
}

func cmdSecretsRedeploy(x *context, args []string) int {
	fs := newFlagSet("secrets redeploy", x)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship secrets redeploy <group>")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	var out struct {
		Started []int64 `json:"started"`
		Skipped []struct {
			ProjectID int64  `json:"project_id"`
			Reason    string `json:"reason"`
		} `json:"skipped"`
	}
	if err := c.do("POST", "/api/groups/"+fs.Arg(0)+"/redeploy", map[string]string{}, &out); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(out)
	}
	fmt.Fprintf(x.io.Out, "Redeploying %d project(s)", len(out.Started))
	if len(out.Skipped) > 0 {
		fmt.Fprintf(x.io.Out, ", %d skipped", len(out.Skipped))
		for _, sk := range out.Skipped {
			fmt.Fprintf(x.io.Out, "\n  #%d: %s", sk.ProjectID, sk.Reason)
		}
	}
	fmt.Fprintln(x.io.Out)
	return 0
}

func cmdServices(x *context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship services <ls|add|rm|rotate> ...")
		return 2
	}
	switch args[0] {
	case "ls":
		return cmdServicesLs(x, args[1:])
	case "add":
		return cmdServicesAdd(x, args[1:])
	case "rm":
		return cmdServicesRm(x, args[1:])
	case "rotate":
		return cmdServicesRotate(x, args[1:])
	default:
		fmt.Fprintln(x.io.Err, "usage: phpship services <ls|add|rm|rotate> ...")
		return 2
	}
}

type service struct {
	Engine string `json:"engine"`
	DBName string `json:"db_name"`
	DBUser string `json:"db_user"`
	Host   string `json:"host"`
}

func cmdServicesLs(x *context, args []string) int {
	fs := newFlagSet("services ls", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship services ls [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var all []service
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/services", nil, &all); err != nil {
		return x.fail(err)
	}
	if x.json {
		if all == nil {
			all = []service{}
		}
		return x.jsonOrFail(all)
	}
	if len(all) == 0 {
		fmt.Fprintln(x.io.Out, "No data services")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ENGINE\tDATABASE\tUSER\tHOST")
	for _, s := range all {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", s.Engine, s.DBName, s.DBUser, s.Host)
	}
	_ = tw.Flush()
	return 0
}

func cmdServicesAdd(x *context, args []string) int {
	fs := newFlagSet("services add", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship services add <engine> [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var s service
	body := map[string]string{"engine": fs.Arg(0)}
	if err := c.do("POST", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/services", body, &s); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(s)
	}
	fmt.Fprintf(x.io.Out, "Provisioned %s for %s (database %s, takes effect on next deploy)\n",
		s.Engine, p.Slug, s.DBName)
	return 0
}

func cmdServicesRm(x *context, args []string) int {
	fs := newFlagSet("services rm", x)
	project := projectFlag(fs)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship services rm <engine> [--project <p>] [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, fmt.Sprintf("Drop the %s database of %s? ALL ITS DATA IS LOST. [y/N] ", fs.Arg(0), p.Slug))
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/services/"+fs.Arg(0), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Dropped %s for %s\n", fs.Arg(0), p.Slug)
	return 0
}

func cmdServicesRotate(x *context, args []string) int {
	fs := newFlagSet("services rotate", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship services rotate <engine> [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	if err := c.do("POST", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/services/"+fs.Arg(0)+"/rotate", map[string]string{}, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Rotated the %s password for %s (redeploy to apply)\n", fs.Arg(0), p.Slug)
	return 0
}

func cmdCron(x *context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron <ls|add|rm|runs|run|logs> ...")
		return 2
	}
	switch args[0] {
	case "ls":
		return cmdCronLs(x, args[1:])
	case "add":
		return cmdCronAdd(x, args[1:])
	case "rm":
		return cmdCronRm(x, args[1:])
	case "runs":
		return cmdCronRuns(x, args[1:])
	case "run":
		return cmdCronRun(x, args[1:])
	case "logs":
		return cmdCronLogs(x, args[1:])
	default:
		fmt.Fprintln(x.io.Err, "usage: phpship cron <ls|add|rm|runs|run|logs> ...")
		return 2
	}
}

type cronJob struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Schedule  string `json:"schedule"`
	Command   string `json:"command"`
	Enabled   bool   `json:"enabled"`
	LastRun   *struct {
		Status    string `json:"status"`
		StartedAt string `json:"started_at"`
	} `json:"last_run"`
}

type cronRun struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	DurationMs int64  `json:"duration_ms"`
	Output     string `json:"output"`
	StartedAt  string `json:"started_at"`
}

func cmdCronLs(x *context, args []string) int {
	fs := newFlagSet("cron ls", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron ls [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var all []cronJob
	if err := c.do("GET", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/cron", nil, &all); err != nil {
		return x.fail(err)
	}
	if x.json {
		if all == nil {
			all = []cronJob{}
		}
		return x.jsonOrFail(all)
	}
	if len(all) == 0 {
		fmt.Fprintln(x.io.Out, "No cron jobs")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tSCHEDULE\tCOMMAND\tON\tLAST")
	for _, j := range all {
		on, last := "", "-"
		if j.Enabled {
			on = "*"
		}
		if j.LastRun != nil {
			last = j.LastRun.Status + " " + humanAge(j.LastRun.StartedAt) + " ago"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", j.ID, j.Name, j.Schedule, j.Command, on, last)
	}
	_ = tw.Flush()
	return 0
}

func cmdCronAdd(x *context, args []string) int {
	fs := newFlagSet("cron add", x)
	project := projectFlag(fs)
	timeout := fs.Int("timeout", 300, "run timeout in seconds")
	parse(fs, args)
	if fs.NArg() != 3 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron add <name> <schedule> <command> [--project <p>] [--timeout N]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var j cronJob
	body := map[string]any{"name": fs.Arg(0), "schedule": fs.Arg(1), "command": fs.Arg(2), "timeout_secs": *timeout}
	if err := c.do("POST", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/cron", body, &j); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(j)
	}
	fmt.Fprintf(x.io.Out, "Created cron job %s (#%d)\n", j.Name, j.ID)
	return 0
}

func cmdCronRm(x *context, args []string) int {
	fs := newFlagSet("cron rm", x)
	project := projectFlag(fs)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron rm <name> [--project <p>] [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, fmt.Sprintf("Delete cron job %s? [y/N] ", fs.Arg(0)))
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/cron/"+fs.Arg(0), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintf(x.io.Out, "Deleted cron job %s\n", fs.Arg(0))
	return 0
}

func cmdCronRuns(x *context, args []string) int {
	fs := newFlagSet("cron runs", x)
	project := projectFlag(fs)
	limit := fs.Int("limit", 20, "number of runs")
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron runs <name> [--project <p>] [--limit N]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var runs []cronRun
	path := "/api/projects/" + strconv.FormatInt(p.ID, 10) + "/cron/" + fs.Arg(0) + "/runs?limit=" + strconv.Itoa(*limit)
	if err := c.do("GET", path, nil, &runs); err != nil {
		return x.fail(err)
	}
	if x.json {
		if runs == nil {
			runs = []cronRun{}
		}
		return x.jsonOrFail(runs)
	}
	if len(runs) == 0 {
		fmt.Fprintln(x.io.Out, "No runs yet")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tEXIT\tDURATION\tAGE")
	for _, r := range runs {
		fmt.Fprintf(tw, "%d\t%s\t%d\t%dms\t%s ago\n", r.ID, r.Status, r.ExitCode, r.DurationMs, humanAge(r.StartedAt))
	}
	_ = tw.Flush()
	return 0
}

func cmdCronRun(x *context, args []string) int {
	fs := newFlagSet("cron run", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron run <name> [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var out struct {
		RunID int64 `json:"run_id"`
	}
	if err := c.do("POST", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/cron/"+fs.Arg(0)+"/run",
		map[string]string{}, &out); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(out)
	}
	fmt.Fprintf(x.io.Out, "Triggered %s (run #%d)\n", fs.Arg(0), out.RunID)
	return 0
}

func cmdCronLogs(x *context, args []string) int {
	fs := newFlagSet("cron logs", x)
	project := projectFlag(fs)
	runID := fs.Int64("run", 0, "run id (default: latest)")
	tail := fs.Int("tail", 0, "last N lines (default: all)")
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship cron logs <name> [--project <p>] [--run <id>] [--tail N]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var runs []cronRun
	path := "/api/projects/" + strconv.FormatInt(p.ID, 10) + "/cron/" + fs.Arg(0) + "/runs?limit=50"
	if err := c.do("GET", path, nil, &runs); err != nil {
		return x.fail(err)
	}
	if len(runs) == 0 {
		return x.fail(fmt.Errorf("no runs yet for %s", fs.Arg(0)))
	}
	pick := runs[0]
	if *runID != 0 {
		found := false
		for _, r := range runs {
			if r.ID == *runID {
				pick, found = r, true
				break
			}
		}
		if !found {
			return x.fail(fmt.Errorf("run #%d not found", *runID))
		}
	}
	text := pick.Output
	if *tail > 0 {
		lines := splitLines(text)
		if len(lines) > *tail {
			lines = lines[len(lines)-*tail:]
		}
		text = strings.Join(lines, "\n")
		if text != "" {
			text += "\n"
		}
	}
	if x.json {
		return x.jsonOrFail(map[string]any{"run_id": pick.ID, "status": pick.Status, "logs": text})
	}
	printText(x.io.Out, text)
	return 0
}

func cmdWorker(x *context, args []string) int {
	// Bare "worker" shows status; otherwise a subcommand follows.
	if len(args) == 0 || args[0] == "" {
		return cmdWorkerShow(x, args)
	}
	switch args[0] {
	case "set":
		return cmdWorkerSet(x, args[1:])
	case "disable":
		return cmdWorkerDisable(x, args[1:])
	case "rm":
		return cmdWorkerRm(x, args[1:])
	case "logs":
		return cmdWorkerLogs(x, args[1:])
	default:
		// Tolerate flags before any subcommand word: "worker --project p".
		if strings.HasPrefix(args[0], "-") {
			return cmdWorkerShow(x, args)
		}
		fmt.Fprintln(x.io.Err, "usage: phpship worker [set|disable|rm|logs] ...")
		return 2
	}
}

type workerInfo struct {
	Command   string `json:"command"`
	Enabled   bool   `json:"enabled"`
	Container string `json:"container"`
}

func workerPath(p *Project) string {
	return "/api/projects/" + strconv.FormatInt(p.ID, 10) + "/worker"
}

func cmdWorkerShow(x *context, args []string) int {
	fs := newFlagSet("worker", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship worker [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var w workerInfo
	if err := c.do("GET", workerPath(p), nil, &w); err != nil {
		if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusNotFound {
			fmt.Fprintln(x.io.Out, "No worker configured")
			return 0
		}
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(w)
	}
	state := "disabled"
	if w.Enabled {
		state = "enabled"
		if w.Container != "" {
			state += ", running as " + w.Container
		} else {
			state += ", starts on next deploy"
		}
	}
	fmt.Fprintf(x.io.Out, "command: %s\nstate: %s\n", w.Command, state)
	return 0
}

func cmdWorkerSet(x *context, args []string) int {
	fs := newFlagSet("worker set", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship worker set <command> [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var w workerInfo
	body := map[string]any{"command": fs.Arg(0), "enabled": true}
	if err := c.do("PUT", workerPath(p), body, &w); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(w)
	}
	if w.Container != "" {
		fmt.Fprintf(x.io.Out, "Worker running: %s\n", w.Command)
	} else {
		fmt.Fprintf(x.io.Out, "Worker set (starts on next deploy): %s\n", w.Command)
	}
	return 0
}

func cmdWorkerDisable(x *context, args []string) int {
	fs := newFlagSet("worker disable", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship worker disable [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var w workerInfo
	if err := c.do("PUT", workerPath(p), map[string]any{"enabled": false}, &w); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(w)
	}
	fmt.Fprintln(x.io.Out, "Worker disabled")
	return 0
}

func cmdWorkerRm(x *context, args []string) int {
	fs := newFlagSet("worker rm", x)
	project := projectFlag(fs)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	parse(fs, args, "yes")
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship worker rm [--project <p>] [--yes]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	if !*yes {
		ans, err := readLine(x, "Remove the worker? [y/N] ")
		if err != nil || (ans != "y" && ans != "Y" && ans != "yes") {
			fmt.Fprintln(x.io.Out, "Aborted")
			return 0
		}
	}
	if err := c.do("DELETE", workerPath(p), nil, nil); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]bool{"ok": true})
	}
	fmt.Fprintln(x.io.Out, "Worker removed")
	return 0
}

func cmdWorkerLogs(x *context, args []string) int {
	fs := newFlagSet("worker logs", x)
	project := projectFlag(fs)
	tail := fs.Int("tail", 200, "last N lines")
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship worker logs [--project <p>] [--tail N]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	text, err := c.getText(workerPath(p) + "/logs?tail=" + strconv.Itoa(*tail))
	if err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(map[string]string{"logs": text})
	}
	printText(x.io.Out, text)
	return 0
}

func cmdBackups(x *context, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship backups <config|ls|run|restore> ...")
		return 2
	}
	switch args[0] {
	case "config":
		return cmdBackupsConfig(x, args[1:])
	case "ls":
		return cmdBackupsLs(x, args[1:])
	case "run":
		return cmdBackupsRun(x, args[1:])
	case "restore":
		return cmdBackupsRestore(x, args[1:])
	default:
		fmt.Fprintln(x.io.Err, "usage: phpship backups <config|ls|run|restore> ...")
		return 2
	}
}

func cmdBackupsConfig(x *context, args []string) int {
	fs := newFlagSet("backups config", x)
	endpoint := fs.String("endpoint", "", "S3 endpoint, e.g. https://<account>.r2.cloudflarestorage.com")
	bucket := fs.String("bucket", "", "bucket name")
	region := fs.String("region", "auto", "region (auto for R2)")
	accessKey := fs.String("access-key", "", "access key id")
	secretKey := fs.String("secret-key", "", "secret access key (prompted when empty)")
	parse(fs, args)
	if fs.NArg() != 0 || *endpoint == "" || *bucket == "" || *accessKey == "" {
		fmt.Fprintln(x.io.Err, "usage: phpship backups config --endpoint <url> --bucket <name> --access-key <id> [--secret-key <s>] [--region <r>]")
		return 2
	}
	secret := *secretKey
	if secret == "" {
		var err error
		if x.io.Password != nil {
			secret, err = x.io.Password("Secret key: ")
			fmt.Fprintln(x.io.Err)
		} else {
			secret, err = readLine(x, "Secret key: ")
		}
		if err != nil {
			return x.fail(fmt.Errorf("cannot read secret key: %v", err))
		}
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	body := map[string]string{"endpoint": *endpoint, "bucket": *bucket,
		"region": *region, "access_key": *accessKey, "secret_key": secret}
	var res map[string]any
	if err := c.do("PUT", "/api/backups/config", body, &res); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(res)
	}
	fmt.Fprintln(x.io.Out, "Backup storage configured and tested.")
	return 0
}

type backupRow struct {
	ID        int64   `json:"id"`
	ProjectID *int64  `json:"project_id"`
	Kind      string  `json:"kind"`
	SizeBytes int64   `json:"size_bytes"`
	Checksum  string  `json:"checksum"`
	Status    string  `json:"status"`
	Error     string  `json:"error"`
	CreatedAt string  `json:"created_at"`
}

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fK", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1fM", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1fG", float64(n)/(1024*1024*1024))
	}
}

func cmdBackupsLs(x *context, args []string) int {
	fs := newFlagSet("backups ls", x)
	project := projectFlag(fs)
	kind := fs.String("kind", "", "filter by kind (mysql, volume, ...)")
	limit := fs.Int("limit", 20, "number of rows")
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship backups ls [--project <p>] [--kind <k>] [--limit N]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	path := "/api/projects/" + strconv.FormatInt(p.ID, 10) + "/backups?limit=" + strconv.Itoa(*limit)
	if *kind != "" {
		path += "&kind=" + *kind
	}
	var rows []backupRow
	if err := c.do("GET", path, nil, &rows); err != nil {
		return x.fail(err)
	}
	if x.json {
		if rows == nil {
			rows = []backupRow{}
		}
		return x.jsonOrFail(rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(x.io.Out, "No backups yet")
		return 0
	}
	tw := tabwriter.NewWriter(x.io.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tSTATUS\tSIZE\tAGE")
	for _, b := range rows {
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s ago\n", b.ID, b.Kind, b.Status, humanSize(b.SizeBytes), humanAge(b.CreatedAt))
	}
	_ = tw.Flush()
	return 0
}

func cmdBackupsRun(x *context, args []string) int {
	fs := newFlagSet("backups run", x)
	project := projectFlag(fs)
	parse(fs, args)
	if fs.NArg() != 0 {
		fmt.Fprintln(x.io.Err, "usage: phpship backups run [--project <p>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	p, err := x.linkedProject(c, *project)
	if err != nil {
		return x.fail(err)
	}
	var res map[string]any
	if err := c.do("POST", "/api/projects/"+strconv.FormatInt(p.ID, 10)+"/backups/run", map[string]string{}, &res); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(res)
	}
	fmt.Fprintf(x.io.Out, "Backup of %s started.\n", p.Slug)
	return 0
}

func cmdBackupsRestore(x *context, args []string) int {
	fs := newFlagSet("backups restore", x)
	database := fs.String("database", "", "restore into this database instead of the original")
	parse(fs, args)
	if fs.NArg() != 1 {
		fmt.Fprintln(x.io.Err, "usage: phpship backups restore <id> [--database <name>]")
		return 2
	}
	if _, err := strconv.ParseInt(fs.Arg(0), 10, 64); err != nil {
		fmt.Fprintln(x.io.Err, "usage: phpship backups restore <id> [--database <name>]")
		return 2
	}
	c, err := x.Client()
	if err != nil {
		return x.fail(err)
	}
	body := map[string]string{}
	if *database != "" {
		body["database"] = *database
	}
	var done map[string]any
	if err := c.do("POST", "/api/backups/"+fs.Arg(0)+"/restore", body, &done); err != nil {
		return x.fail(err)
	}
	if x.json {
		return x.jsonOrFail(done)
	}
	fmt.Fprintf(x.io.Out, "Restored %s backup into %s (%s).\n", done["kind"], done["target"], humanSize(int64(toFloat(done["bytes"]))))
	return 0
}

func toFloat(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

// openBrowser tries to launch the URL and never fails the command.
func openBrowser(url string) {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "open"
		args = []string{url}
	case "windows":
		name = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	default:
		name = "xdg-open"
		args = []string{url}
	}
	if path, err := exec.LookPath(name); err == nil {
		_ = exec.Command(path, args...).Start()
	}
}
