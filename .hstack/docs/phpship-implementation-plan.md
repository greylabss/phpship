# phpship implementation plan

Built from [php-deployment-platform-mvp.md](/Users/shellhaki/phpship/.hstack/docs/php-deployment-platform-mvp.md). Workspace is empty (no code yet); Go 1.27.3 is installed; the local Docker daemon is down, so Docker-backed checks run on the VPS or CI until then.

## Goal

Build the self-hosted PHP/Laravel deploy platform as one Go binary plus Caddy plus MySQL under compose, phase by phase, each phase ending in the guide's demo.

## Product direction (greyship is UI reference only)

From greyship we take only the UI structure (sidebar, top bar, cards, page grammar),
recolored to phpship's decided theme (magenta on near-black dark, neutral light) and filled
with phpship's offering. There is no separate greyship product to build.

The GreyLabs PHP runtime vision in
[greylabs-php-vision.md](/Users/shellhaki/phpship/.hstack/docs/greylabs-php-vision.md) belongs
to phpship itself: after the container-generic deploy platform works (phases 1–2), phpship
gains PHP-native execution (FPM, OPcache, preloading, FrankenPHP, RoadRunner, JIT, profiles,
observability) per
[greyship-implementation-plan.md](/Users/shellhaki/phpship/.hstack/docs/greyship-implementation-plan.md)
— read that file as "phpship runtime phases", all five in scope.

## Success criteria

1. Phase 1: a sample Laravel app and a plain PHP app each load at its own subdomain.
2. Phase 2: a production push goes live with no downtime; a broken build never replaces the running one; the same flow works from the CLI.
3. Phase 3: a Laravel app with a database survives redeploy with data and uploads intact.
4. Phase 4: a new user signs in, connects a repo, and deploys without touching the server.
5. Phase 5: a Laravel app with Redis queue, worker, and scheduled job runs; its nightly backup lands in R2; a restore into a scratch database works.

## Key decisions

| Choice | Why | Rejected |
|---|---|---|
| Stdlib `net/http` `ServeMux` only, no web framework | Go 1.22+ patterns cover method, host, and path; one binary stays small | A router dependency adds surface for zero gain at this API size |
| SQLite via `modernc.org/sqlite` (CGo-free) | Single static binary, no build toolchain on the VPS; Postgres stays a later option per the guide | cgo-based drivers break the one-command install on machines without gcc |
| Shell out to the Docker CLI for build/run/remove | The guide specifies CLI wrapping; `--env-file` keeps secrets out of `ps`; no SDK to track | Docker Go SDK: version skew with the host daemon, no benefit for run/lookup/remove |
| Caddy on-demand TLS with an `ask` endpoint on the Go binary | No DNS provider API needed; the platform answers which hostnames are known | Wildcard DNS-01 now: needs provider support the owner may not have; keep as upgrade |
| Passwords: argon2id via `x/crypto/argon2.IDKey` | The guide mandates argon2id; this is its canonical Go implementation | bcrypt: weaker memory hardness for the same cost |
| Secrets at rest: AES-GCM (stdlib) with the platform key from `.env` | No new dependency; API returns names only, per the guide | External KMS: wrong for a single-VPS self-host |

## Repo layout

```
cmd/phpship/        main: server, setup, reset-password, CLI dispatch
internal/api/       REST handlers, session + API-token auth
internal/webhook/   GitHub HMAC verify, project/branch mapping, queue
internal/build/     clone, detect (composer.json/public/artisan), Dockerfile gen, docker build, log streaming
internal/runtime/   docker run/port/remove wrapper, --env-file handling
internal/router/    Host-header reverse proxy, 503 with no live deployment, Caddy ask endpoint
internal/store/     SQLite schema + queries (projects, deployments, databases, users, secrets, jobs)
internal/services/  provisioner interface + mysql first (postgres/redis/rabbit in phase 5)
internal/scheduler/ cron runner, worker supervision, platform jobs (backups, retention)
internal/secrets/   groups, attach resolution order, AES-GCM envelope
internal/users/     argon2id, roles, grants, rate limiting, reset-password
deploy/             compose file, Caddyfile, install script, .env template
fixtures/           plain-php/ and laravel-sample/ apps used by black-box checks
```

## Phase 1 — core deploy

Scope: project API, first-user setup + login, manual deploy, clone, detect, build, run, subdomain routing.

1. Store + users: schema, argon2id login, zero-users setup endpoint (returns 404 once a user exists), session cookie + personal tokens.
2. Projects CRUD + manual deploy trigger; deployments table with the guide's statuses.
3. Detector: artisan → Laravel; else composer.json/index.php/public/index.php → plain PHP. PHP 8.1–8.4 from `phpship.json` or composer constraint, default 8.3.
4. Dockerfile generator: php-`<ver>`-apache, mod_rewrite + AllowOverride, base extensions plus `ext-*` from composer, cached `composer install --no-dev`, own-Dockerfile passthrough with EXPOSE/`phpship.json` port.
5. Runtime: run on random 127.0.0.1 port (compose mode: container name on shared net), env via `--env-file`, health-check `/`, flip + rollback-keep on success, remove old.
6. Router by Host header; compose + Caddyfile with on-demand TLS pointed at the ask endpoint.
7. CLI: login, link, projects, deploy (from Git), logs.

Validation: `go build ./...`; `go test ./internal/...`; black-box on a Docker host — deploy `fixtures/plain-php` and `fixtures/laravel-sample`, curl both subdomains, expect 200. Done = success criterion 1.

## Phase 2 — git-driven deploys

Scope: webhook, queue, health-checked cutover, rollback, live logs, CLI parity.

1. `POST /webhooks/github/{project}`: HMAC-SHA256 verify with per-project secret, constant-time compare, map repo+branch, enqueue. Bad signature → 401, nothing queued.
2. Single-flight build queue per project; superseded builds marked `superseded`, never run.
3. Cutover: health-check new container, flip route, stop old, keep image for `rollback`; failed check → `failed`, route untouched.
4. Build logs to files, `logs --follow` streams them; CLI `deploy --prod`, `promote`, `rollback`, `stop`, `ls`.
5. Tests: HMAC accept/reject vectors, queue supersede ordering, cutover with a fixture whose health endpoint toggles 200/500.

Validation: push to a fixture repo branch → live with no downtime (curl loop shows no 5xx); push a broken fixture → route still serves old; same from CLI. Done = success criterion 2.

## Phase 3 — config and data

Scope: env vars, shared secrets, MySQL provisioning, storage volume, optional migrations.

1. Env CRUD + resolution order (project > later groups > earlier groups > data-service injection); names-only API.
2. Secret groups + attach/detach, audit log, redeploy-needed marking + one-action redeploy-all.
3. MySQL provisioner: root creds server-side only, CREATE DATABASE/USER + GRANT on one DB, connection cap, encrypted creds, inject `DB_*`/`DATABASE_URL`; drop on service/project delete; rotate + redeploy.
4. `storage/` named volume per project, remounted each deploy; optional `post_build`/migration step before the flip (failure fails the deploy).
5. Resource limits on builds (CPU/memory/time), concurrent-build cap.

Validation: Laravel fixture with DB writes a row and an upload, redeploy, row + file intact; rotation + redeploy reconnects; group change marks projects. Done = success criterion 3.

## Phase 4 — polish

Scope: dashboard, wildcard TLS path, custom domains, preview URLs.

1. Dashboard (follows approved DESIGN.md): projects, deployments, logs, env, services, cron, backups pages.
2. `app--<id>.domain` preview routing for every deployment; promote-to-production action.
3. Custom domains: user CNAMEs to the server, on-demand TLS covers them via the same ask check.
4. First-run UX pass: setup → add project → deploy without SSH.

Validation: scripted click-through of the guide's demo on a fresh VPS; preview URL serves the exact deployment; custom domain serves HTTPS. Done = success criterion 4.

## Phase 5 — data stack and operations

Scope: Postgres/Redis/RabbitMQ provisioners, R2 backups + restore, cron, workers.

1. One provisioner implementation per engine behind the phase-3 interface; engines start on first request.
2. R2 settings + test upload/download on save; nightly per-project schedule; 7-daily/4-weekly retention; run records (size, checksum, status, duration); failed run alerts.
3. `backups run/restore/ls`; restore targets original or scratch DB.
4. Cron: schedule + command in `phpship.json`/API, runs as short-lived containers from the production image, timeout + no-overlap; `schedule:run` offered on new Laravel projects.
5. Worker process type (`queue:work`), crash restart, replaced each deploy; platform jobs ride the same scheduler.

Validation: Laravel fixture + Redis queue + worker + minutely job; fake-clock or short-schedule run shows job output; backup lands in R2 (checksum matches); restore into scratch DB serves the data. Done = success criterion 5.

## How the work runs (hstack, size L)

- Full loop per phase: `TASK.md` → `MAP.md` → `PLAN.md` → build with `PROGRESS.md` → `EVIDENCE.md` before any done claim, all under `.hstack/work/`.
- Read `languages/go/SKILL.md` before the first Go edit and log the ROUTE; triggers to expect: `engineering/testing` (every phase), `engineering/security` (webhook, auth, tokens), `engineering/data` (provisioners, migrations, backups), `think/sources` (any unread CLI flag or config key).
- Trap-table pass before each phase report; step 0 of every build is the Go guide, not the code.

## Risks

- Docker socket mount = root-equivalent on the host: acceptable single-owner dedicated server per the guide; state it in the README.
- Local daemon is down: Docker-backed checks need the VPS/CI until Docker runs here.
- Single server: VPS loss means R2 restore is the only recovery; rehearse it in phase 5.
- Vite/Node frontend builds are out of scope for generated Dockerfiles (guide risk); document the escape hatch (own Dockerfile).
- SQLite → Postgres later: keep the store behind an interface from day one so the move is a new implementation, not a rewrite.

## Open questions

Checked against the empty repo: no answers yet. From the guide: which DNS provider and domain hosts the apps; who the first users are and whether they bring repos; whether a dashboard is required for the first demo or API + CLI suffice. Defaults assumed: any DNS (HTTP-01 needs none), fixture apps for demos, dashboard in phase 4 as specified.

## Sources

- https://caddyserver.com/docs/automatic-https (on-demand TLS at first handshake; `ask` endpoint restricts which hostnames get certificates)
- https://pkg.go.dev/modernc.org/sqlite (CGo-free SQLite port, v1.64.0, BSD-3-Clause)
- https://pkg.go.dev/golang.org/x/crypto/argon2 (`IDKey` = argon2id with time/memory/threads parameters)
- Local `go doc net/http` under Go 1.27.3 (`ServeMux` patterns match method, host, and path)
