# PHP Deployment Platform: MVP Plan

Dec 11, 2026 · @Excel

## Overview

The MVP is a self-hosted, Vercel-style platform for PHP and Laravel: connect a GitHub repo, push to a branch, and the app is built, health-checked and live at its own subdomain, with a MySQL database provisioned on demand.

Why build it. Many teams still build and maintain full-stack applications in PHP, and today they pay a hosted platform to deploy them. This project lets them run their own instead and get everything out of the box: git deploys, databases, queues, cron jobs, shared secrets and backups, on a server they control and with no per-app or per-seat fees from us.

## Decisions made

- Self-hosted: anyone installs it on their own single VPS with Docker, using one command. Released as open source under the MIT license.
- Control plane written in Go.
- Deploys are triggered by GitHub webhook on git push.
- Supports both Laravel and plain PHP.
- Provisions MySQL, Postgres, Redis and message queues per project, with backups to Cloudflare R2, cron jobs and shared secrets.
- Scale (number of apps and users) is not a concern for the MVP.

## Non-goals for the MVP

- Multi-server clustering or autoscaling.
- Billing, and permissions finer than admin and member.
- Strong isolation of untrusted code (see Risks).
- Languages other than PHP.

## Architecture and deploy flow

A push becomes a container only after it builds and answers HTTP; until then the old version keeps serving.

1. GitHub sends a push event to `/webhooks/github/{project}`; the platform verifies the HMAC signature and queues a deployment.
2. A worker clones the branch and detects the app type (`composer.json`, `public/`, `artisan`).
3. It generates a Dockerfile (or uses the repo's own) and runs `docker build`.
4. The container starts on a random `127.0.0.1` port with the project's env vars and its MySQL credentials.
5. A health check requests `/`. A 5xx or a timeout fails the deploy and the route never changes.
6. On success the proxy route flips to the new container and the old one is removed. Its image is kept for rollback.
7. A Go reverse proxy routes by Host header: `app.domain` goes to production, `app--<id>.domain` to one specific deployment. Caddy in front terminates wildcard TLS (DNS-01 challenge).

## Components

One Go binary runs everything except Caddy, MySQL and the app containers.

| Component | Responsibility |
|---|---|
| API | REST API with session and API-token auth: projects, deployments, env vars, logs, rollback, databases |
| Webhook handler | Verifies the GitHub HMAC, maps repo and branch to a project, queues a deployment |
| Build worker | Clones the repo, runs detection, generates the Dockerfile, runs `docker build`, streams logs to a file |
| Runtime | Wraps the Docker CLI: run, port lookup, remove; env passed by `--env-file` so secrets stay out of `ps` |
| Router | Reverse proxy by Host header to `127.0.0.1:<port>`; returns 503 when a project has no live deployment |
| Store | Projects, deployments, env vars, database records; start with SQLite, move to Postgres if needed |
| Data service provisioners | Creates and drops each project's database, user or queue for every engine (see Data services) |

## Data model

- Project: name (becomes the subdomain), repo URL, production branch, git token, webhook secret, env vars, current production deployment.
- Deployment: project, branch, commit SHA, status (queued, building, deploying, ready, failed, superseded, stopped), image, container, host port, error.
- Database: project, name, user, encrypted password, host.
- User: email, password hash, role, an all-projects flag and a list of granted projects.

## PHP and Laravel support

The platform generates the Dockerfile from what it finds in the repo, so most projects need no config file.

| Setting | How it is chosen |
|---|---|
| App type | Laravel if `artisan` exists; otherwise plain PHP when `composer.json`, `index.php` or `public/index.php` exists |
| PHP version | `phpship.json`, else the `php` constraint in `composer.json`, mapped to 8.1 to 8.4; default 8.3 |
| Web root | `public/` if it holds `index.php`, else the repo root; overridable |
| Extensions | Base set (`pdo_mysql`, `mysqli`, `zip`, `gd`, `intl`, `bcmath`, `opcache`, `exif`) plus every `ext-*` in `composer.json` |
| Dependencies | `composer install --no-dev`, split into a cached layer, then an optimized autoloader after the code is copied |
| Own Dockerfile | Used as is; port taken from `EXPOSE` or `phpship.json` |

The generated image uses `php:<version>-apache` with `mod_rewrite` on and `AllowOverride All`, so Laravel's `.htaccess` routing works unchanged. An optional `phpship.json` can set `php`, `extensions`, `root`, `post_build` commands and a `health_path`.

### Laravel specifics

- `APP_KEY`, `APP_ENV=production` and `APP_URL` are set as env vars by the platform or the user.
- `storage/` and `bootstrap/cache` must be writable and persistent: mount a volume for `storage/`.
- Migrations run as an optional post-deploy step before the route flips.
- Queue workers run as a worker process type and the scheduler as a cron job (see Cron jobs and workers).

## Data services

The MVP uses one shared MySQL server with an isolated database and user per project. A container per project is heavier and can come later.

1. MySQL runs as a container on a private Docker network, with its data on a named volume. It is not published to the internet.
2. App containers join the same network and reach the server by hostname.
3. `POST /api/projects/{id}/database` connects with root credentials held only by the control plane and runs `CREATE DATABASE`, `CREATE USER` with a random password, and `GRANT ALL` on that one database.
4. The credentials are stored encrypted and injected into every new deployment as `DB_HOST`, `DB_PORT`, `DB_DATABASE`, `DB_USERNAME`, `DB_PASSWORD` and `DATABASE_URL`. These match Laravel's defaults, so a Laravel app connects with no code change.
5. Deleting the project, or `DELETE /api/projects/{id}/database`, drops the database and user.

### Safeguards

- Each user is granted only its own database and has a connection limit.
- Password rotation is an API call followed by a redeploy.
- Nightly backups of every database go to Cloudflare R2 (see Backups).
- The root password and the encryption key live in the platform's environment, never in the repo or the API.

### Other engines

Every engine follows the MySQL pattern: one shared server on the private network, one isolated tenant per project, credentials injected as env vars.

| Engine | Tenant per project | Env vars injected |
|---|---|---|
| MySQL | database + user | `DB_*`, `DATABASE_URL` |
| Postgres | database + role | `DB_*`, `DATABASE_URL` |
| Redis | ACL user limited to the key prefix `<project>:*` | `REDIS_HOST`, `REDIS_PORT`, `REDIS_PASSWORD`, `REDIS_URL`, `REDIS_PREFIX` |
| Message queue (RabbitMQ) | virtual host + user | `RABBITMQ_URL` |

- Laravel queues run on Redis by default, so Redis covers most apps; RabbitMQ is for apps that need AMQP.
- Each engine implements one provisioner interface: create, drop, rotate password, back up, restore. Adding an engine means adding one implementation.
- Engine containers start only when the first project asks for them, which saves RAM on a small VPS.
- A project can hold one of each engine; the API is `POST /api/projects/{id}/services` with the engine name.

## Backups

The owner connects a Cloudflare R2 bucket once, and the platform sends encrypted backups there on a schedule. Any S3-compatible store works the same way.

### Setup

- Settings take the R2 endpoint (`https://<account>.r2.cloudflarestorage.com`), bucket name, access key ID and secret. The secret is stored encrypted.
- A test upload and download runs when the settings are saved, so a typo shows up immediately and not at 3 a.m.

### What is backed up

| Item | Method |
|---|---|
| MySQL databases | `mysqldump` |
| Postgres databases | `pg_dump` |
| Redis | RDB snapshot of the project's keys |
| App volumes (for example Laravel `storage/`) | tar archive |
| Platform state | the store, env vars and secret groups, exported already encrypted |

### Behaviour

- Each backup is compressed, encrypted on the server with the platform key, then uploaded. The bucket never holds readable data.
- Default schedule is nightly per project, adjustable per project. Default retention is 7 daily and 4 weekly backups, adjustable.
- Every run is recorded with size, checksum, status and duration. A failed run raises an alert.
- Restore is a command: `phpship backups restore <backup-id>` into the original database or a new one. A restore into a scratch database is how backups get tested.
- Backups never leave the owner's own R2 account; the platform keeps no copies elsewhere.

## Cron jobs and workers

Scheduled commands and long-running workers use the same deployed image as the web app, so they always run the code that is live.

### Cron jobs

- A job is a schedule plus a command, defined in `phpship.json` or through the API, for example `php artisan schedule:run` every minute.
- The platform's scheduler starts each run as a short-lived container from the production image, with the same env vars, secrets and network. It does not run inside the web container, so it cannot starve it of memory.
- Runs have a timeout, and a job that is still running is not started a second time.
- Every run keeps its exit code, duration and output for a fixed number of runs. A new Laravel project is offered the `schedule:run` job by default.

### Workers

- A second process type, `worker`, runs the same image with another command, for example `php artisan queue:work`. It restarts when it crashes and is replaced on every deploy, like the web process.
- The platform's own jobs (backups, retention cleanup) run on the same scheduler.

## Shared secrets

A secret group is a named set of variables, such as `stripe-keys` or `mail-smtp`, that several projects can attach instead of each copying the same values.

- Create a group once, attach it to any number of projects, and every attached project receives its variables on its next deploy.
- When the same name appears more than once, the project's own variable wins over a group's, a group attached later wins over an earlier one, and a variable injected by a data service comes last.
- Values are encrypted at rest with the platform key. The API shows names only; a value can be written or replaced but is never read back.
- Changing a group marks every attached project as needing a redeploy, and one action redeploys them all.
- Every create, change, attach and detach is written to an audit log with the time and the user that did it.
- Groups are included in the encrypted platform backup, so a restore brings them back.

## Users and access

The first person to set up the platform becomes its admin, and the admin adds everyone else and decides which projects each person can reach.

### First run

- On a fresh install there are no users. The setup page (or `phpship setup`) asks for an email and a password and creates the first user as admin.
- The setup endpoint works only while the user count is zero, so it cannot be used to take over a running install.

### Roles

| Role | Can do |
|---|---|
| Admin | Everything: all projects, add and remove users, grant access, platform settings (domain, R2 backups), shared secret groups |
| Member | See and work on the projects they were granted: deploy, roll back, read logs, edit that project's env vars, manage its data services and cron jobs |

Members cannot create projects, change platform settings or manage users or shared secret groups in the MVP. These limits are my default and are easy to relax later.

### Adding users and granting access

- The admin enters an email and an initial password, picks a role, and then either ticks specific projects or selects all projects.
- "All projects" is a flag on the user, so it also covers projects created later. Specific grants are a list of project IDs the admin can edit at any time.
- No email service is required: the admin gives the new user the initial password directly. SMTP invites can be added later.
- The platform refuses to delete or demote the last remaining admin.

### Passwords and sessions

- Passwords are stored as `argon2id` hashes. Failed logins are rate-limited per account and per IP.
- The dashboard uses an HTTP-only session cookie. The CLI and scripts use personal API tokens, created per user and limited to what that user can access. These replace the single admin token.
- Changing or resetting a password ends that user's other sessions.

### Password reset on the server

- There is no "forgot password" email. Whoever has shell access to the VPS runs `phpship reset-password <email>` (inside the platform container for the compose install).
- The command sets a new random password and prints it once, or prompts for one. It works for admins too, so a locked-out admin recovers without touching the database by hand.
- Shell access to the server is already the trust boundary for the whole platform, so this adds no new weakness.

GitHub webhooks are not affected: they stay authenticated by their per-project HMAC secret.

## CLI

The `phpship` CLI is the main way developers use the platform from a terminal, in the style of the Vercel CLI. It is the same Go binary as the server, and it talks to the same REST API as the dashboard, so the two never drift apart.

### Basics

- `phpship login <url>` asks for email and password, then stores a personal API token in the user's config directory with owner-only permissions. In CI, the `PHPSHIP_TOKEN` environment variable replaces login.
- `phpship link` ties the current directory to a project, so later commands need no project name.
- Commands respect the user's access: a member only sees and affects the projects they were granted.
- Output is readable text by default and `--json` on every command for scripts. Exit codes are non-zero on failure, so CI can rely on them.

### Commands

| Group | Commands |
|---|---|
| Account | `login`, `logout`, `whoami` |
| Projects | `link`, `projects ls`, `projects add`, `projects rm`, `open` |
| Deploying | `deploy`, `deploy --prod`, `ls`, `logs [--follow]`, `promote`, `rollback`, `stop` |
| Config | `env ls`, `env add`, `env rm`, `secrets` (shared groups, admin) |
| Data | `services add`, `services ls`, `services rm` (MySQL, Postgres, Redis, queues) |
| Operations | `cron ls`, `cron run`, `cron logs`, `backups ls`, `backups run`, `backups restore` |

### Deploying from the CLI

- `phpship deploy` triggers a build of the linked project's branch from Git, the same pipeline a webhook starts, and streams the build log to the terminal. It prints the preview URL when the deployment is ready.
- `phpship deploy --prod` makes that deployment the production one once it is healthy.
- `phpship deploy --local` packs the working directory (respecting `.gitignore` and `.dockerignore`), uploads it, and builds it as a preview deployment. This needs one extra API endpoint that accepts an archive; it is my proposal, not yet in the API design.

### Server-only commands

`phpship server`, `phpship setup` and `phpship reset-password` run on the VPS itself, against local state, not over the API. They are separate from the everyday commands above.

## Self-hosting

The platform ships as an open-source bundle that one person can install on a fresh VPS in minutes and run without any hosted service from us.

### Packaging

- A `docker compose` stack with three services: the Go platform, Caddy and MySQL. Apps run as sibling containers on the same Docker network.
- The platform reaches Docker through the mounted socket and reaches apps by container name, so the random loopback ports in the deploy flow are not needed in this mode.
- An install script checks that Docker is present, asks for the domain, then generates the MySQL root password and encryption key into a `.env` file and starts the stack.
- All state sits in one data volume (store, build logs) plus the MySQL volume.

### Domain and TLS

- The owner points a wildcard DNS record (`*.apps.example.com`) at the server.
- Default TLS is Caddy on-demand certificates, issued per subdomain over HTTP-01. The platform answers Caddy's "is this hostname known?" check, so no DNS provider API is needed.
- Wildcard certificates via DNS-01 are an optional upgrade for owners whose DNS provider Caddy supports.

### Operations

- Upgrade: pull the new image and restart. Running apps are separate containers and keep serving; the platform reconciles its state on boot.
- Backup: one command archives the data volume and dumps every database.
- Access: the first user becomes admin on first run and adds everyone else (see Users and access). No public sign-ups, no telemetry.

### Trade-off

Mounting the Docker socket gives the platform root-equivalent control of the host. That is acceptable for a single-owner install on a dedicated server; it should be stated in the README.

## Milestones

Four phases, each ending in something that can be demonstrated. No dates yet; they depend on who builds it and how much time they have.

| Phase | Scope | Done when |
|---|---|---|
| 1. Core deploy | Project API, first-user setup and login, manual deploy, clone, detect, build, run, subdomain routing | A sample Laravel app and a plain PHP app each load at their own subdomain |
| 2. Git-driven deploys | GitHub webhook, build queue, health-checked cutover, rollback, live build logs, CLI (login, link, deploy, logs, env vars) | A push to the production branch goes live with no downtime; a broken build never replaces the running one; the same flow works from the CLI |
| 3. Config and data | Env vars, shared secrets, resource limits, MySQL provisioning, storage/ volume, optional migrations step | A Laravel app with a database runs and survives a redeploy with its data and uploads intact |
| 4. Polish | Dashboard, wildcard TLS with Caddy, custom domains, per-branch preview URLs | A new user can sign in, connect a repo and deploy without touching the server |

Phase 5: data stack and operations. Postgres, Redis and RabbitMQ provisioners; R2 backups with restore; cron jobs and worker processes. Done when a Laravel app with a Redis queue, a worker and a scheduled job runs, its nightly backup lands in R2, and a restore into a scratch database succeeds. Backups and cron jobs can move ahead of phase 4 if they matter more than the dashboard.

## Risks and open questions

### Risks

- Isolation: app containers (web, worker, cron) run under a configurable OCI runtime (`phpship server --app-runtime`, or `PHPSHIP_APP_RUNTIME`). Set it to `runsc` for gVisor kernel isolation; the installer offers to install runsc on Linux and the server refuses to boot when the configured runtime is missing, so apps can never silently run unisolated. The default (empty) keeps the daemon's runc runtime. Builds still run under the default runtime: `docker build` takes no `--runtime` flag, so Dockerfile `RUN` steps and composer scripts remain less isolated than the app itself.
- Build abuse: builds run arbitrary code. Apply CPU, memory and time limits to builds, and cap concurrent builds.
- Persistence: containers are replaced on every deploy. Uploads, SQLite files and Laravel storage/ need volumes or object storage.
- Frontend assets: Vite or npm builds need Node in the build stage. This is not covered by the generated Dockerfile.
- Background work: Laravel queue workers and the scheduler add a second process type and a scheduler to build and monitor.
- Wildcard TLS: needs DNS-01 validation, so the DNS provider must have an API Caddy supports.
- Single server: a VPS failure takes everything down, and restoring from the R2 backups is the only recovery. Running several data engines on one VPS also competes for RAM, so each engine starts only when a project first asks for it.

### Open questions

- Which DNS provider and domain will host the apps?
- Who are the first users, and do they bring their own repos?
- Is a dashboard required for the first demo, or is an API and CLI enough?
