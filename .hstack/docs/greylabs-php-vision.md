# GreyLabs PHP
## Language-Native Hosting and Runtime Engineering

### 1. Vision

GreyLabs PHP is a specialized deployment and hosting platform engineered to take full advantage of PHP's runtime, execution models, performance capabilities and ecosystem.

Traditional deployment platforms can host PHP applications by running them inside Docker containers. However, container compatibility alone doesn't guarantee that the hosting infrastructure takes advantage of PHP's capabilities.

PHP has a rich runtime ecosystem with features such as PHP-FPM, OPcache, preloading, JIT compilation, Fibers and persistent application workers.

GreyLabs aims to make these capabilities first-class parts of its hosting infrastructure.

Rather than treating PHP as another application running inside a container, we want to build infrastructure that understands how PHP applications work and optimizes their execution accordingly.

### 2. Core Engineering Principles

1. PHP-native execution: Understand and leverage PHP's native execution models instead of treating every application as a generic process.
2. Runtime intelligence: Automatically configure PHP versions, extensions, process managers and runtime settings.
3. Workload awareness: Optimize applications based on their actual workload characteristics.
4. Framework awareness: Understand popular PHP frameworks and their deployment requirements.
5. Developer control: Provide sensible defaults while allowing developers to override advanced configurations.
6. Self-hosted first: Every capability should work on infrastructure controlled by the developer or organization.

---

# 3. PHP Runtime and Execution Management

## 3.1 PHP-FPM Management

### What it is

PHP-FPM (FastCGI Process Manager) is PHP's primary process manager for serving web applications.

It maintains pools of PHP worker processes that receive and execute incoming requests.

Unlike traditional CGI execution, where a new process may be created for individual requests, PHP-FPM keeps workers alive and reuses them across requests.

PHP-FPM supports three major process management strategies:

- Static: Maintains a fixed number of workers.
- Dynamic: Adjusts the number of workers according to demand within configured limits.
- Ondemand: Creates workers when requests arrive and terminates idle workers after a configured period.

### Why it matters

PHP-FPM configuration directly affects application concurrency, memory consumption and request handling.

Most developers shouldn't have to manually calculate worker counts, configure process pools or understand every FPM directive just to deploy a PHP application.

GreyLabs should make PHP-FPM an intelligently managed runtime component.

### Implementation

Build a PHP-FPM management service responsible for:

1. Detecting application resource limits.
2. Measuring or estimating worker memory consumption.
3. Calculating safe worker limits.
4. Generating FPM pool configurations.
5. Starting and supervising PHP-FPM.
6. Monitoring active, idle and busy workers.
7. Detecting worker saturation.
8. Gracefully recycling unhealthy or excessively long-running workers.

Important configuration parameters include:

- pm
- pm.max_children
- pm.start_servers
- pm.min_spare_servers
- pm.max_spare_servers
- pm.max_requests
- request_terminate_timeout
- process_idle_timeout

Worker calculations should account for memory available to PHP-FPM, the measured memory footprint of workers and memory reserved for other processes.

For dynamic process management, GreyLabs should also consider minimum and maximum spare workers.

### Advanced capability

Implement adaptive FPM configuration.

The platform can observe worker utilization and memory consumption over time, then recommend or apply safer configuration adjustments.

Configuration changes should be validated before application and should never exceed the application's resource limits.

---

## 3.2 OPcache Optimization

### What it is

PHP normally parses and compiles source code into bytecode before executing it.

OPcache stores compiled bytecode in shared memory, allowing subsequent requests to reuse previously compiled code.

This eliminates much of the repeated parsing and compilation overhead.

### Why it matters

OPcache is one of the most important PHP production optimizations.

Without proper configuration, applications may waste resources repeatedly compiling code that hasn't changed.

GreyLabs should enable and intelligently configure OPcache for production deployments.

### Implementation

Build an OPcache configuration manager.

It should:

1. Enable OPcache in production by default.
2. Allocate appropriate shared memory.
3. Configure the maximum number of cached scripts.
4. Configure interned string memory.
5. Set production timestamp validation behaviour.
6. Monitor cache utilization and cache misses.
7. Handle cache invalidation during deployments.

Important settings include:

- opcache.enable
- opcache.memory_consumption
- opcache.interned_strings_buffer
- opcache.max_accelerated_files
- opcache.validate_timestamps
- opcache.revalidate_freq
- opcache.file_cache

For immutable production releases, timestamp validation can be disabled to avoid unnecessary filesystem checks.

However, GreyLabs must ensure that every release gets a fresh or correctly invalidated OPcache state.

### Advanced capability

Build automatic OPcache sizing based on the number of application scripts and observed cache utilization.

The platform should detect insufficient cache allocation and recommend adjustments.

---

## 3.3 PHP Preloading

### What it is

PHP preloading allows classes, interfaces, traits and functions to be loaded into persistent memory when the PHP runtime starts.

Unlike ordinary OPcache caching, preloaded code remains available to PHP workers throughout their lifecycle.

This reduces repeated loading of commonly used application code.

### Why it matters

Frameworks often contain large collections of classes that are repeatedly used throughout application execution.

Preloading can reduce some of this repeated initialization and loading overhead.

### Implementation

Build a preloading configuration generator.

It should:

1. Inspect the application's dependency tree.
2. Identify suitable frequently used classes and files.
3. Generate a preload script.
4. Configure opcache.preload.
5. Restart the PHP runtime when the preload configuration changes.
6. Validate that the generated preload script works.

Do not blindly preload every PHP file.

Some files have execution side effects or dependencies that make indiscriminate preloading unsafe.

Initially, allow developers to provide their own preload scripts. Introduce automatic generation after establishing reliable framework-specific rules.

### Important consideration

Preloaded code is tied to the lifetime of the PHP process. New deployments must start fresh processes with the appropriate code loaded.

---

# 4. Persistent Execution Models

## 4.1 FrankenPHP Integration

### What it is

FrankenPHP is a modern PHP application server built around Caddy.

It provides PHP execution through an integrated HTTP server and supports persistent worker mode.

In worker mode, the PHP application can bootstrap once and handle multiple requests without repeating the entire application initialization process for each request.

### Why it matters

Traditional PHP-FPM applications generally initialize request-specific application state on each request.

Persistent workers allow applications to reuse bootstrapped application state, potentially reducing framework initialization overhead.

This is particularly interesting for Laravel and Symfony applications.

### Implementation

Integrate FrankenPHP as a first-class PHP execution engine.

Build an execution adapter responsible for:

1. Detecting FrankenPHP compatibility.
2. Selecting the appropriate FrankenPHP version.
3. Building or obtaining a compatible runtime image.
4. Generating Caddy and FrankenPHP configuration.
5. Starting the application.
6. Configuring worker counts.
7. Monitoring worker memory and health.
8. Restarting workers gracefully during deployments.

Support both traditional FrankenPHP execution and worker mode.

### Worker lifecycle management

Persistent workers introduce additional responsibilities.

Unlike ordinary request-scoped execution, workers can retain state between requests.

GreyLabs should:

- Monitor worker memory consumption.
- Support worker recycling.
- Handle graceful shutdowns.
- Detect worker crashes.
- Ensure request-specific state is reset.
- Provide configurable maximum requests per worker where supported.

Never assume that an application designed for PHP-FPM is automatically safe to run in persistent worker mode.

---

## 4.2 RoadRunner Integration

### What it is

RoadRunner is a PHP application server and process manager written in Go.

It uses a long-running application server to distribute incoming requests to persistent PHP worker processes.

PHP workers communicate with RoadRunner through its worker protocol.

### Why it matters

RoadRunner provides another approach to persistent PHP execution.

It allows PHP applications to reuse bootstrapped application state and can provide different performance and operational characteristics from PHP-FPM.

### Implementation

Build a RoadRunner runtime adapter.

It should:

1. Detect compatible PHP applications.
2. Install and configure RoadRunner.
3. Generate RoadRunner configuration.
4. Start and supervise the RoadRunner server.
5. Manage PHP worker processes.
6. Monitor worker health and memory.
7. Configure worker recycling.
8. Support graceful application restarts.

Support application-specific configuration and framework integrations.

### Important consideration

RoadRunner's PHP workers are persistent processes.

Application code must be compatible with persistent execution. GreyLabs should expose this as an explicit execution mode rather than automatically enabling it for every application.

---

## 4.3 PHP CLI and Background Workers

### What it is

PHP applications can run background tasks through CLI processes.

Examples include queue consumers, scheduled jobs, event processors and long-running scripts.

Frameworks such as Laravel provide dedicated queue workers and scheduling systems.

### Why it matters

Web applications are not limited to HTTP request handling.

A production PHP application might need:

- Queue processing.
- Email delivery.
- Scheduled jobs.
- Background data processing.
- Event consumers.

These workloads need different process management from web requests.

### Implementation

Build a native background process manager.

It should support:

1. Multiple independent PHP CLI processes.
2. Custom startup commands.
3. Process supervision.
4. Automatic restart after failures.
5. Configurable concurrency.
6. Graceful shutdown.
7. Resource limits.
8. Logs and process metrics.

Allow developers to define multiple process types.

Example:

    web: php-fpm
    worker: php artisan queue:work
    scheduler: php artisan schedule:work

The actual commands should be configurable rather than hardcoded.

For Laravel, provide optional queue worker integration and support graceful worker restarts during deployments.

For scheduled jobs, implement a scheduler that triggers commands according to user-defined schedules.

Avoid treating background workers as ordinary web processes. Their lifecycle and scaling requirements are different.

---

# 5. PHP Language-Level Performance Features

## 5.1 Fibers and Asynchronous Execution

### What it is

Fibers were introduced in PHP 8.1.

They provide a mechanism for suspending and resuming execution within a PHP program.

They form a foundation for cooperative concurrency in asynchronous PHP libraries and frameworks.

### Why it matters

Fibers allow PHP libraries to implement asynchronous execution without requiring developers to manually manage every low-level execution detail.

They are useful in ecosystems such as Amp and ReactPHP.

However, Fibers alone do not make synchronous PHP applications asynchronous.

### Implementation

Initially, provide runtime compatibility for asynchronous PHP applications.

Support:

- Compatible PHP versions.
- Required extensions.
- Appropriate execution modes.
- Long-running CLI processes.
- Framework and library requirements.

Explore specialized execution profiles for applications using Amp, ReactPHP and other asynchronous ecosystems.

Do not automatically convert ordinary PHP applications into asynchronous applications.

---

## 5.2 JIT Compilation

### What it is

PHP's JIT compiler is integrated into OPcache.

It can compile frequently executed code into native machine code.

### Why it matters

JIT can improve certain CPU-intensive PHP workloads.

However, its benefits vary significantly depending on application characteristics.

Database-heavy and network-heavy web applications may see little improvement because their execution time is often dominated by waiting on external systems.

### Implementation

Build a configurable JIT optimization system.

It should:

1. Support PHP JIT configuration.
2. Allow different JIT settings.
3. Monitor memory consumption.
4. Benchmark workloads with JIT enabled and disabled.
5. Provide performance recommendations.

Do not enable JIT indiscriminately.

Use actual workload benchmarks to determine whether it provides meaningful improvements.

---

# 6. PHP Extension Management

### What it is

PHP extensions add functionality to the PHP runtime.

Examples include:

- PDO
- Redis
- cURL
- Intl
- GD
- Imagick
- OPcache
- Swoole
- Xdebug

Some applications depend on extensions for database access, image processing, caching or other capabilities.

### Why it matters

Developers should not have to manually build custom PHP images every time an application needs an extension.

GreyLabs should understand extension requirements and make compatible extensions available automatically.

### Implementation

Build an extension detection and management system.

It should:

1. Inspect Composer dependencies and application configuration.
2. Detect required extensions where possible.
3. Resolve compatible extension versions.
4. Install extensions during the build stage.
5. Verify extensions are loaded.
6. Support custom extensions.
7. Separate development-only extensions from production extensions.

Maintain versioned runtime images containing common extensions.

For native extensions, ensure that the PHP version, architecture, ABI and system libraries are compatible.

Do not assume Composer metadata always describes every extension requirement. Allow developers to explicitly declare missing requirements.

---

# 7. Composer-Aware Build System

### What it is

Composer is PHP's dependency manager.

It resolves dependencies, installs packages and generates autoloading information.

### Why it matters

Composer is central to modern PHP development.

A generic build system may install dependencies without taking full advantage of Composer's production capabilities.

### Implementation

Build a Composer-aware deployment pipeline.

It should:

1. Detect composer.json and composer.lock.
2. Install dependencies using the lockfile.
3. Support production dependency installation.
4. Optimize Composer autoloading.
5. Cache dependencies between builds.
6. Separate build dependencies from production runtime dependencies.
7. Support private Composer repositories.
8. Verify the dependency installation.

Recommended production operations include:

    composer install --no-dev --prefer-dist --optimize-autoloader

For suitable applications, investigate classmap authoritative mode.

Do not blindly enable optimization options that conflict with applications relying on runtime-generated classes or dynamic autoloading.

Build caching should be based on dependency manifests and relevant build inputs rather than the entire application source.

---

# 8. Framework-Aware Deployment

GreyLabs should understand the major PHP frameworks and their deployment requirements.

## Laravel

Implement:

- Automatic framework detection.
- Composer dependency installation.
- Configuration caching.
- Route caching where compatible.
- Event caching.
- View compilation.
- Queue worker management.
- Scheduler integration.
- Optional Octane integration.
- Optional FrankenPHP and RoadRunner execution.

Example production optimizations:

    php artisan config:cache
    php artisan route:cache
    php artisan event:cache
    php artisan view:cache

These commands should run only where supported and appropriate.

## Symfony

Implement:

- Production environment configuration.
- Container compilation.
- Cache warming.
- Composer optimization.
- Worker management.
- Runtime configuration.

## WordPress

Implement:

- PHP-FPM configuration.
- OPcache optimization.
- Required extension detection.
- Upload directory persistence.
- Database connectivity.
- Production configuration.
- Optional object caching integration.

## Drupal

Implement:

- Production configuration.
- Cache rebuilding.
- Composer dependency optimization.
- Required extension detection.
- Persistent file storage.
- Appropriate PHP-FPM configuration.

Framework detection should select sensible defaults, not impose framework-specific behaviour on every application.

---

# 9. Runtime Observability

A hosting platform cannot intelligently optimize what it cannot observe.

GreyLabs should provide PHP-specific observability.

### Metrics to collect

PHP-FPM:
- Active workers.
- Idle workers.
- Maximum active workers.
- Listen queue.
- Slow requests.
- Worker restarts.

OPcache:
- Memory usage.
- Cached scripts.
- Cache hits and misses.
- Cache restarts.

Persistent workers:
- Worker uptime.
- Memory consumption.
- Requests handled.
- Worker restarts.
- Crashes.

Application:
- Request throughput.
- Response latency.
- Error rates.
- CPU usage.
- Memory usage.

### Implementation

Build a metrics collection agent that integrates with the runtime managers.

Use PHP-FPM status endpoints where available, OPcache APIs where appropriate and process-level metrics for persistent workers.

Expose the collected data through a unified deployment dashboard.

Avoid exposing sensitive application data through metrics endpoints.

---

# 10. Intelligent Deployment Profiles

Rather than forcing every PHP application into one execution model, GreyLabs should provide different deployment profiles.

### Traditional PHP

For WordPress, conventional Laravel deployments and other applications suited to PHP-FPM.

- PHP-FPM.
- OPcache.
- Production extensions.
- Intelligent worker configuration.

### Persistent PHP

For applications compatible with long-running execution.

- FrankenPHP worker mode.
- RoadRunner.
- Persistent application state.
- Worker recycling.
- Memory monitoring.

### Asynchronous PHP

For applications using asynchronous execution libraries.

- Compatible runtime.
- Required extensions.
- Long-running processes.
- Background task management.

### Background PHP

For queue workers and other non-HTTP processes.

- CLI execution.
- Process supervision.
- Scheduling.
- Configurable concurrency.
- Graceful restarts.

Developers should be able to choose their execution profile or allow GreyLabs to recommend one based on application detection.

---

# 11. Proposed Internal Architecture

Organize the PHP platform into independent subsystems.

### PHP Build Manager

Responsible for:
- PHP version selection.
- Composer installation.
- Extension resolution.
- Framework detection.
- Build caching.
- Production optimizations.

### PHP Runtime Manager

Responsible for:
- PHP-FPM.
- FrankenPHP.
- RoadRunner.
- PHP CLI.
- Runtime configuration.

### PHP Process Manager

Responsible for:
- Web processes.
- Background workers.
- Scheduled jobs.
- Process supervision.
- Graceful restarts.

### PHP Observability Agent

Responsible for:
- Runtime metrics.
- Process metrics.
- Performance data.
- Health checks.
- Runtime diagnostics.

These subsystems should communicate through well-defined interfaces rather than being tightly coupled.

---

# 12. Implementation Roadmap

## Phase 1: Native PHP Hosting Foundation

- PHP version management.
- Composer-aware builds.
- Extension management.
- PHP-FPM integration.
- Automatic FPM configuration.
- OPcache production configuration.
- HTTP routing and TLS integration.
- Health checks and logs.

Goal: Host conventional PHP applications reliably.

## Phase 2: Advanced PHP Runtime Management

- Adaptive PHP-FPM tuning.
- OPcache monitoring.
- Preloading support.
- Background process management.
- Scheduled jobs.
- Graceful deployment lifecycle.

Goal: Provide better runtime management than conventional container-based hosting.

## Phase 3: Persistent Execution

- FrankenPHP integration.
- FrankenPHP worker mode.
- RoadRunner integration.
- Persistent worker lifecycle management.
- Memory monitoring.
- Worker recycling.
- Laravel Octane integration.

Goal: Make persistent PHP execution a first-class hosting capability.

## Phase 4: Advanced Performance

- JIT configuration and benchmarking.
- Async PHP execution profiles.
- Advanced framework optimizations.
- Runtime recommendations.
- Workload-aware resource tuning.

Goal: Leverage PHP's more advanced runtime capabilities.

## Phase 5: Production Intelligence

- Automated performance recommendations.
- Runtime anomaly detection.
- Advanced metrics.
- Resource-aware configuration.
- Multi-node execution support.

Goal: Make GreyLabs PHP increasingly intelligent about how applications execute.

---

# 13. Engineering Principles and Constraints

1. Never enable an optimization simply because it exists. Benchmark it first.
2. Preserve compatibility with standard PHP applications.
3. Never assume every application supports persistent execution.
4. Keep application data isolated between requests and workers.
5. Make runtime configuration reproducible and version-controlled.
6. Ensure deployments support graceful shutdowns and rollbacks.
7. Never allow automatic tuning to exceed resource limits.
8. Keep the platform self-hostable without requiring proprietary managed services.
9. Expose advanced runtime controls without making basic deployment complicated.
10. Measure performance against a conventional, correctly configured PHP deployment.

### Definition of Success

GreyLabs PHP should make it possible to deploy a PHP application without manually constructing runtime images, tuning PHP-FPM, configuring OPcache, managing workers or understanding every framework-specific deployment requirement.

At the same time, experienced PHP developers should have access to advanced runtime configuration and execution models.

The ultimate objective is not simply to make PHP applications deployable.

It is to build hosting infrastructure that understands PHP deeply enough to run applications intelligently and efficiently.

**GreyLabs: Not just language compatible. Language optimized.**
