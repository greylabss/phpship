package cli

import (
	"fmt"
	"strings"
)

// Run executes one CLI invocation and returns the process exit code.
func Run(args []string, stdout *IO, opts Options) int {
	x := &context{io: stdout, opts: &opts}
	rest, jsonMode, host, ok := splitGlobal(args)
	if !ok {
		return 2
	}
	x.json = jsonMode
	if host != "" {
		x.opts.Host = host
	}
	if len(rest) == 0 {
		usage(x)
		return 2
	}
	switch rest[0] {
	case "login":
		return cmdLogin(x, rest[1:])
	case "logout":
		return cmdLogout(x, rest[1:])
	case "whoami":
		return cmdWhoami(x, rest[1:])
	case "link":
		return cmdLink(x, rest[1:])
	case "projects":
		return cmdProjects(x, rest[1:])
	case "deploy":
		return cmdDeploy(x, rest[1:])
	case "ls":
		return cmdLs(x, rest[1:])
	case "logs":
		return cmdLogs(x, rest[1:])
	case "open":
		return cmdOpen(x, rest[1:])
	case "env":
		return cmdEnv(x, rest[1:])
	case "secrets":
		return cmdSecrets(x, rest[1:])
	case "services":
		return cmdServices(x, rest[1:])
	case "cron":
		return cmdCron(x, rest[1:])
	case "worker":
		return cmdWorker(x, rest[1:])
	case "backups":
		return cmdBackups(x, rest[1:])
	case "help", "-h", "--help":
		usage(x)
		return 0
	default:
		fmt.Fprintf(x.io.Err, "unknown command %q\n\n", rest[0])
		usage(x)
		return 2
	}
}

// splitGlobal strips --json and --host <url> wherever they appear so every
// command accepts them in any position.
func splitGlobal(args []string) (rest []string, jsonMode bool, host string, ok bool) {
	rest = []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			jsonMode = true
		case a == "--host":
			if i+1 >= len(args) {
				return nil, false, "", false
			}
			i++
			host = args[i]
		case strings.HasPrefix(a, "--host="):
			host = strings.TrimPrefix(a, "--host=")
		default:
			rest = append(rest, a)
		}
	}
	return rest, jsonMode, host, true
}

func usage(x *context) {
	fmt.Fprint(x.io.Err, `usage: phpship [--json] [--host <url>] <command> [args]

Account:
  login <url>     log in and save an API token
  logout          forget the saved token
  whoami          show the logged-in user

Projects:
  link [project]  tie this directory to a project (or show the link)
  projects ls     list projects
  projects add <slug> --repo <url> [--branch <name>]
  projects update <project> [--migrate-cmd <cmd>] [--cpu <v>] [--memory <v>] [--storage-path <p>]
  projects rm <project> [--yes]
  open            print (and open) the production URL

Deploying:
  deploy [--project <p>] [--branch <b>] [--sha <s>]
  ls [--project <p>]
                  list deployments (* marks production)
  logs [id] [--project <p>] [--type build|runtime] [--tail N] [--follow]

Config:
  env ls [--project <p>]
  env add <name> <value|-> [--project <p>]
  env rm <name> [--project <p>] [--yes]
  secrets ls
  secrets add <name> [--description <d>]
  secrets rm <name> [--yes]
  secrets vars <name>
  secrets set <group> <name> <value|->
  secrets unset <group> <name> [--yes]
  secrets attach <group> --project <p>
  secrets detach <group> --project <p>
  secrets redeploy <group>

Data:
  services ls [--project <p>]
  services add <engine> [--project <p>]
  services rm <engine> [--project <p>] [--yes]
  services rotate <engine> [--project <p>]

Jobs:
  cron ls [--project <p>]
  cron add <name> <schedule> <command> [--timeout N]
  cron rm <name> [--project <p>] [--yes]
  cron runs <name> [--project <p>] [--limit N]
  cron run <name> [--project <p>]
  cron logs <name> [--project <p>] [--run <id>] [--tail N]
  worker [--project <p>]
  worker set <command> [--project <p>]
  worker disable [--project <p>]
  worker rm [--project <p>] [--yes]
  worker logs [--project <p>] [--tail N]

Backups:
  backups config --endpoint <url> --bucket <name> --access-key <id> [--secret-key <s>] [--region <r>]
  backups ls [--project <p>] [--kind <k>] [--limit N]
  backups run [--project <p>]
  backups restore <id> [--database <name>]

Values show as names only and must be single-line; "-" reads the value
from stdin. In CI, PHPSHIP_TOKEN replaces login.
`)
}
