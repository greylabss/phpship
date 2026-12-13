# phpship runtime plan (from the GreyLabs PHP vision)

Built from [greylabs-php-vision.md](/Users/shellhaki/phpship/.hstack/docs/greylabs-php-vision.md).
Note: "greyship" here is UI reference only — there is no separate product. This file plans
phpship's own PHP-native execution layer: where phpship phases 1–2 deploy PHP apps as
containers, these runtime phases run them on FPM, OPcache, preloading, FrankenPHP, and
RoadRunner. All five phases are in scope, in order, after phpship's deploy platform works.

## Success criteria

1. Phase 1: a Laravel app and a WordPress app each serve traffic on tuned FPM + OPcache with zero manual php.ini work.
2. Phase 2: FPM pools self-size from observed memory, OPcache is monitored, background processes and schedules run supervised.
3. Phase 3: the same Laravel app runs on FrankenPHP worker mode and on RoadRunner behind a profile switch, with recycling and memory guards.
4. Phase 4: JIT is benchmarked per workload and only enabled where it wins; async profiles exist for Amp/ReactPHP.
5. Phase 5: the dashboard shows runtime recommendations and anomalies; tuning never exceeds resource limits.

## Repo layout (new packages alongside phpship core)

```
internal/runtime/fpm/       pool config generation, supervision, saturation detection
internal/runtime/opcache/   ini generation, utilization monitor, invalidation on deploy
internal/runtime/preload/   preload script generation + validation
internal/runtime/franken/   FrankenPHP adapter (traditional + worker mode)
internal/runtime/roadrunner/ RoadRunner adapter
internal/runtime/proc/      background process supervision, scheduler
internal/runtime/observe/   metrics agent (FPM status, OPcache API, worker stats)
internal/runtime/profile/   deployment profiles: traditional, persistent, async, background
```

## Phase 1 — native PHP hosting foundation

Scope: vision sections 6, 7, 8 (partial), 3.1 (basic), 3.2 (basic).

1. PHP version management + Composer-aware builds (lockfile, --no-dev, optimized autoloader, manifest-based caching, private repos).
2. Extension detection from Composer + explicit declares, dev/prod split, ABI-compatible installs, loaded-check.
3. FPM pool generation from resource limits (static/dynamic/ondemand), supervision, health checks.
4. OPcache production ini (shared memory, max files, interned strings, timestamp policy) + invalidation on every release.
5. Framework detection: Laravel (artisan caches, view compile), Symfony (cache warm), WordPress (uploads persist, FPM+OPcache), Drupal (rebuild, files persist).

Validation: deploy Laravel + WordPress fixtures, curl 200, assert `opcache.enable=1` and generated pool file matches limits. Done = criterion 1.

## Phase 2 — advanced runtime management

Scope: vision sections 3.1 (adaptive), 3.2 (monitor), 3.3, 4.3, 9 (partial).

1. Adaptive FPM: observe worker memory/utilization, recommend or apply validated pool changes within limits.
2. OPcache monitor: utilization, hits/misses, restarts; auto-sizing recommendations.
3. Preloading: user scripts first, then generated scripts from framework rules; restart runtime on change; validate before use.
4. Process manager: multiple CLI process types, supervision, restarts, concurrency, graceful shutdown, schedules.
5. Observability agent v1: FPM status + OPcache metrics on the deployment dashboard; no sensitive data.

Validation: fixture under load shows pool resize recommendation; preload change restarts runtime; worker crash restarts with log; metrics visible. Done = criterion 2.

## Phase 3 — persistent execution

Scope: vision sections 4.1, 4.2, 10 (persistent), 9 (workers).

1. FrankenPHP adapter: compatibility detect, version select, Caddyfile generation, worker counts, health + memory monitor, graceful deploy restarts.
2. RoadRunner adapter: config generation, supervision, worker recycling, graceful restarts.
3. Profile switch per project (traditional vs persistent) with explicit opt-in; never auto-enable persistent mode.
4. Worker guards: max requests per worker, memory ceiling recycle, crash detect, state-reset guidance surfaced in UI.
5. Laravel Octane integration where the app supports it.

Validation: same fixture runs on FPM, FrankenPHP worker, and RoadRunner; kill a worker mid-traffic, no 5xx spike; memory leak fixture gets recycled. Done = criterion 3.

## Phase 4 — advanced performance

Scope: vision sections 5.1, 5.2, 10 (async), 8 (advanced).

1. JIT profiles (tracing/function, thresholds), per-project setting, memory accounting.
2. Benchmark harness: same workload with JIT on/off, report delta, recommend only on real wins.
3. Async execution profiles for Amp/ReactPHP apps: runtime, extensions, long-running supervision.
4. Advanced framework passes: authoritative classmaps where safe, deeper Laravel/Symfony caches.

Validation: CPU-bound fixture shows measured JIT gain and a recommendation; DB-bound fixture shows no gain and JIT stays off. Done = criterion 4.

## Phase 5 — production intelligence

Scope: vision section 9 (full), 10, constraints 1/7/10.

1. Recommendation engine over collected metrics (pool sizes, OPcache memory, JIT, profile fit).
2. Anomaly detection on latency, errors, worker saturation with alerts.
3. Resource-aware guardrails: no tuning output may exceed project limits; everything reproducible.
4. Benchmark every claim against a conventional correctly configured PHP deployment; publish deltas.

Validation: dashboard shows at least one correct recommendation on a misconfigured fixture; anomaly alert fires on injected failure. Done = criterion 5.

## Constraints (from vision section 13, enforced as build rules)

- Benchmark before enabling any optimization; never enable JIT, preloading, or persistent mode by default.
- Persistent execution is explicit opt-in per project with a compatibility warning.
- All runtime config is generated, versioned, and reproducible; deploys are graceful with rollback.
- Self-hostable: no phase may require a proprietary managed service.

## Open questions

- Runtime code lives in the `phpship` module under `internal/runtime/` (decided: no separate product).
- UI for runtime features (FPM pools, OPcache graphs, profile switch, worker health) goes in the
  existing phpship mock structure with phpship's offering and theme.
