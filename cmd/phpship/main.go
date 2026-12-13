// Command phpship is the single binary: the server and the everyday CLI.
package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"phpship/internal/api"
	"phpship/internal/backup"
	"phpship/internal/cli"
	"phpship/internal/cron"
	"phpship/internal/engine"
	"phpship/internal/mysql"
	"phpship/internal/postgres"
	"phpship/internal/rabbitmq"
	"phpship/internal/redis"
	"phpship/internal/router"
	"phpship/internal/runtime"
	"phpship/internal/secret"
	"phpship/internal/store"
	"phpship/internal/users"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "server":
		if err := runServer(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	case "setup":
		if err := runSetup(os.Args[2:], os.Stdin, os.Stdout, os.Stderr, termPassword); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	case "reset-password":
		if err := runResetPassword(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	case "state-backup":
		if err := runStateBackup(os.Args[2:], os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	case "state-restore":
		if err := runStateRestore(os.Args[2:], os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
	io := &cli.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
	io.Password = termPassword
	os.Exit(cli.Run(os.Args[1:], io, cli.Options{}))
}

// termPassword reads a secret without echo when stdin is a terminal.
func termPassword(prompt string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		var line string
		if _, err := fmt.Fscanln(os.Stdin, &line); err != nil {
			return "", err
		}
		return line, nil
	}
	fmt.Fprint(os.Stderr, prompt)
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	return string(b), err
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: phpship <command> [flags]")
	fmt.Fprintln(os.Stderr, "commands: server, setup, reset-password, state-backup, state-restore, login, logout, whoami, link, projects, deploy, ls, logs, open")
}

func runServer(args []string) error {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	addr := fs.String("addr", envOr("PHPSHIP_ADDR", "127.0.0.1:8080"), "API listen address")
	routerAddr := fs.String("router-addr", envOr("PHPSHIP_ROUTER_ADDR", "127.0.0.1:8081"), "app router listen address")
	domain := fs.String("domain", envOr("PHPSHIP_DOMAIN", "localhost"), "parent domain for app subdomains")
	internalToken := fs.String("internal-token", os.Getenv("PHPSHIP_INTERNAL_TOKEN"), "shared token for the Caddy ask endpoint")
	masterKey := fs.String("master-key", os.Getenv("PHPSHIP_MASTER_KEY"), "64-hex-char key for secrets at rest")
	mysqlRoot := fs.String("mysql-root-password", os.Getenv("PHPSHIP_MYSQL_ROOT_PASSWORD"), "root password for the managed MySQL server")
	pgRoot := fs.String("postgres-root-password", os.Getenv("PHPSHIP_POSTGRES_ROOT_PASSWORD"), "superuser password for the managed Postgres server")
	redisRoot := fs.String("redis-root-password", os.Getenv("PHPSHIP_REDIS_ROOT_PASSWORD"), "default-user password for the managed Redis server")
	rabbitRoot := fs.String("rabbitmq-root-password", os.Getenv("PHPSHIP_RABBITMQ_ROOT_PASSWORD"), "admin password for the managed RabbitMQ server")
	dataDir := fs.String("data-dir", envOr("PHPSHIP_DATA_DIR", "data"), "state directory")
	appRuntime := fs.String("app-runtime", os.Getenv("PHPSHIP_APP_RUNTIME"), "OCI runtime for app containers (runsc for gVisor isolation; empty = daemon default)")
	defaultCPU := fs.String("default-cpu", os.Getenv("PHPSHIP_DEFAULT_CPU"), "default --cpus for app containers (empty = unlimited)")
	defaultMem := fs.String("default-memory", os.Getenv("PHPSHIP_DEFAULT_MEMORY"), "default --memory for app containers, e.g. 512m (empty = unlimited)")
	secureCookie := fs.Bool("secure-cookie", os.Getenv("PHPSHIP_SECURE_COOKIE") != "", "set Secure on session cookies")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(*dataDir, "phpship.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	srv := api.NewServer(st, *secureCookie)
	srv.SetInternal(*internalToken, *domain)
	var box *secret.Box
	if *masterKey != "" {
		var err error
		box, err = secret.FromHex(*masterKey)
		if err != nil {
			return fmt.Errorf("master key: %v", err)
		}
		srv.SetSecrets(box)
	} else {
		log.Print("warning: no master key; env and secret writes are disabled")
	}
	deployer := &runtime.Deployer{
		Store:         st,
		Docker:        runtime.CLI{Runtime: *appRuntime},
		LogDir:        filepath.Join(*dataDir, "logs"),
		DefaultCPU:    *defaultCPU,
		DefaultMemory: *defaultMem,
	}
	engines := map[string]engine.Provisioner{}
	var redisMgr *redis.Manager
	if *mysqlRoot != "" && box != nil {
		mgr := &mysql.Manager{Store: st, Box: box, RootPassword: *mysqlRoot}
		srv.AddProvisioner(mysql.Engine, mgr)
		engines[mysql.Engine] = mgr
	} else {
		log.Print("warning: MySQL provisioning disabled (needs master key + mysql root password)")
	}
	if *pgRoot != "" && box != nil {
		mgr := &postgres.Manager{Store: st, Box: box, RootPassword: *pgRoot}
		srv.AddProvisioner(postgres.Engine, mgr)
		engines[postgres.Engine] = mgr
	} else {
		log.Print("warning: Postgres provisioning disabled (needs master key + postgres root password)")
	}
	if *redisRoot != "" && box != nil {
		mgr := &redis.Manager{Store: st, Box: box, RootPassword: *redisRoot}
		srv.AddProvisioner(redis.Engine, mgr)
		engines[redis.Engine] = mgr
		redisMgr = mgr
	} else {
		log.Print("warning: Redis provisioning disabled (needs master key + redis root password)")
	}
	if *rabbitRoot != "" && box != nil {
		mgr := &rabbitmq.Manager{Store: st, Box: box, RootPassword: *rabbitRoot}
		srv.AddProvisioner(rabbitmq.Engine, mgr)
		engines[rabbitmq.Engine] = mgr
	} else {
		log.Print("warning: RabbitMQ provisioning disabled (needs master key + rabbitmq root password)")
	}
	if len(engines) > 0 {
		deployer.Network = engine.NetworkName
		deployer.Docker = runtime.CLI{Network: engine.NetworkName, Runtime: *appRuntime}
	}
	if *appRuntime != "" {
		ok, err := runtime.CLI{}.HasRuntime(context.Background(), *appRuntime)
		if err != nil {
			return fmt.Errorf("app runtime %q: %v", *appRuntime, err)
		}
		if !ok {
			return fmt.Errorf("app runtime %q is not registered with the Docker daemon; refusing to run apps unisolated", *appRuntime)
		}
		log.Printf("app containers (web, worker, cron) will run under the %q runtime", *appRuntime)
	}
	srv.SetDeployer(deployer)
	srv.SetLimits(*defaultCPU, *defaultMem)
	sched := &cron.Scheduler{
		Store:         st,
		Docker:        deployer.Docker,
		Network:       deployer.Network,
		ResolveEnv:    srv.ResolveEnv,
		DefaultCPU:    *defaultCPU,
		DefaultMemory: *defaultMem,
	}
	schedCtx, stopSched := context.WithCancel(context.Background())
	defer stopSched()
	sched.Start(schedCtx)
	srv.SetScheduler(sched)
	brunner := &backup.Runner{Store: st, Box: box, Docker: deployer.Docker,
		Engines: map[string]backup.Engine{}}
	for name, mgr := range engines {
		if eng, ok := mgr.(backup.Engine); ok {
			brunner.Engines[name] = eng
		}
	}
	brunner.Start(schedCtx)
	if redisMgr != nil {
		go redisMgr.Start(schedCtx)
	}
	srv.SetBackupRunner(brunner)
	rt := &router.Router{Store: st, Domain: *domain}
	errc := make(chan error, 2)
	go func() {
		log.Printf("phpship api listening on http://%s (data %s)", *addr, *dataDir)
		errc <- http.ListenAndServe(*addr, srv.Handler())
	}()
	go func() {
		log.Printf("phpship router listening on http://%s (domain %s)", *routerAddr, *domain)
		errc <- http.ListenAndServe(*routerAddr, rt)
	}()
	return <-errc
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// runSetup creates the first (admin) user on a fresh install. Like the setup
// endpoint, it refuses to run once any user exists.
func runSetup(args []string, stdin io.Reader, stdout, stderr io.Writer, readPassword func(string) (string, error)) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", envOr("PHPSHIP_DATA_DIR", "data"), "state directory")
	emailFlag := fs.String("email", "", "admin email (prompted when empty)")
	passwordFlag := fs.String("password", "", "admin password (prompted when empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openDataDir(*dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	n, err := st.UserCount()
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("already set up (%d user(s) exist)", n)
	}
	email := strings.ToLower(strings.TrimSpace(*emailFlag))
	if email == "" {
		fmt.Fprint(stderr, "Email: ")
		if _, err := fmt.Fscanln(stdin, &email); err != nil {
			return fmt.Errorf("cannot read email: %v", err)
		}
		email = strings.ToLower(strings.TrimSpace(email))
	}
	if !validEmail(email) {
		return fmt.Errorf("invalid email")
	}
	password := *passwordFlag
	if password == "" {
		password, err = readPassword("Password: ")
		fmt.Fprintln(stderr)
		if err != nil {
			return fmt.Errorf("cannot read password: %v", err)
		}
	}
	hash, err := users.Hash(password)
	if err != nil {
		return err
	}
	u, err := st.CreateUser(email, hash, "admin", true, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created admin %s (#%d)\n", u.Email, u.ID)
	return nil
}

// runResetPassword sets a new password for a user and ends their sessions.
// With --password it uses the given one, otherwise it prints a random one.
func runResetPassword(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", envOr("PHPSHIP_DATA_DIR", "data"), "state directory")
	passwordFlag := fs.String("password", "", "new password (random when empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: phpship reset-password <email> [--password <p>]")
	}
	st, err := openDataDir(*dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	email := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	u, err := st.UserByEmail(email)
	if err != nil {
		return fmt.Errorf("no such user %q", email)
	}
	password := *passwordFlag
	random := password == ""
	if random {
		password, err = randomPassword(20)
		if err != nil {
			return err
		}
	}
	hash, err := users.Hash(password)
	if err != nil {
		return err
	}
	if err := st.SetPassword(u.ID, hash); err != nil {
		return err
	}
	if err := st.DeleteUserSessions(u.ID); err != nil {
		return err
	}
	if random {
		fmt.Fprintf(stdout, "Password reset for %s. New password (shown once): %s\n", u.Email, password)
	} else {
		fmt.Fprintf(stdout, "Password reset for %s\n", u.Email)
	}
	return nil
}

func openDataDir(dataDir string) (*store.Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	return store.Open(filepath.Join(dataDir, "phpship.db"))
}

// runStateBackup takes a platform state backup now, using the S3 config
// saved in the database. It works with the server running or stopped.
func runStateBackup(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("state-backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", envOr("PHPSHIP_DATA_DIR", "data"), "state directory")
	masterKey := fs.String("master-key", os.Getenv("PHPSHIP_MASTER_KEY"), "platform master key (hex)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *masterKey == "" {
		return fmt.Errorf("master key is required (--master-key or PHPSHIP_MASTER_KEY)")
	}
	box, err := secret.FromHex(*masterKey)
	if err != nil {
		return fmt.Errorf("master key: %v", err)
	}
	st, err := openDataDir(*dataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	r := &backup.Runner{Store: st, Box: box}
	if err := r.RunState(context.Background()); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "State backup complete.")
	return nil
}

// runStateRestore replaces the database with one state backup. The server
// must be stopped first; the current file is kept as a timestamped copy.
// S3 credentials come from flags because the database holding them is
// exactly what gets replaced.
func runStateRestore(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("state-restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", envOr("PHPSHIP_DATA_DIR", "data"), "state directory")
	masterKey := fs.String("master-key", os.Getenv("PHPSHIP_MASTER_KEY"), "platform master key (hex)")
	endpoint := fs.String("endpoint", os.Getenv("PHPSHIP_S3_ENDPOINT"), "S3 endpoint")
	bucket := fs.String("bucket", os.Getenv("PHPSHIP_S3_BUCKET"), "bucket name")
	region := fs.String("region", envOr("PHPSHIP_S3_REGION", "auto"), "region (auto for R2)")
	accessKey := fs.String("access-key", os.Getenv("PHPSHIP_S3_ACCESS_KEY"), "access key id")
	secretKey := fs.String("secret-key", os.Getenv("PHPSHIP_S3_SECRET_KEY"), "secret access key")
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: phpship state-restore <backup-id> [flags]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("bad backup id %q", fs.Arg(0))
	}
	if *masterKey == "" {
		return fmt.Errorf("master key is required (--master-key or PHPSHIP_MASTER_KEY)")
	}
	box, err := secret.FromHex(*masterKey)
	if err != nil {
		return fmt.Errorf("master key: %v", err)
	}
	cfg := backup.Config{Endpoint: *endpoint, Bucket: *bucket, Region: *region,
		AccessKey: *accessKey, SecretKey: *secretKey}
	if cfg.Endpoint == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return fmt.Errorf("endpoint, bucket, access key and secret key are all required")
	}
	st, err := openDataDir(*dataDir)
	if err != nil {
		return err
	}
	b, err := st.BackupByID(id)
	st.Close()
	objectKey, checksum, created := "", "", ""
	if err != nil {
		// Disaster path: the local database is gone, so resolve the
		// object from the bucket by the -<id>.bin suffix in its key.
		keys, lerr := cfg.Client().List(context.Background(), "phpship/state/")
		if lerr != nil {
			return fmt.Errorf("backup %d has no local record and the bucket list failed: %v", id, lerr)
		}
		want := fmt.Sprintf("-%d.bin", id)
		for _, k := range keys {
			if strings.HasSuffix(k, want) {
				objectKey = k
				break
			}
		}
		if objectKey == "" {
			return fmt.Errorf("backup %d not found in this database or the bucket", id)
		}
		created = objectKey
		fmt.Fprintln(stderr, "note: no local record; restoring by object key (checksum check skipped, encryption still verified)")
	} else {
		if b.ProjectID != nil || b.Kind != store.BackupState || b.Status != store.BackupSuccess {
			return fmt.Errorf("backup %d is not a successful state backup", id)
		}
		objectKey, checksum, created = b.ObjectKey, b.Checksum, b.CreatedAt.Format(time.RFC3339)
	}
	if !*yes {
		fmt.Fprintf(stderr, "Replace %s with state backup %d (created %s)? [y/N] ",
			filepath.Join(*dataDir, "phpship.db"), id, created)
		var answer string
		if _, err := fmt.Fscanln(stdin, &answer); err != nil {
			return fmt.Errorf("aborted")
		}
		if answer != "y" && answer != "Y" && answer != "yes" {
			return fmt.Errorf("aborted")
		}
	}
	tmp, err := os.CreateTemp(*dataDir, "restore-*.db")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)
	ctx := context.Background()
	if err := backup.RestoreStateFile(ctx, cfg, objectKey, checksum, tmpPath, box); err != nil {
		return err
	}
	// Sanity: the restored file opens and holds a projects table.
	probe, err := store.Open(tmpPath)
	if err != nil {
		return fmt.Errorf("restored file is not a database: %v", err)
	}
	probe.Close()
	dbPath := filepath.Join(*dataDir, "phpship.db")
	safety := filepath.Join(*dataDir, "phpship.db.pre-restore-"+time.Now().UTC().Format("20060102T150405Z"))
	if _, err := os.Stat(dbPath); err == nil {
		if err := os.Rename(dbPath, safety); err != nil {
			return fmt.Errorf("safety copy: %v", err)
		}
		fmt.Fprintf(stdout, "Current database kept as %s\n", safety)
	}
	if err := os.Rename(tmpPath, dbPath); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "State restored. Start the server to use it.")
	return nil
}

func validEmail(e string) bool {
	e = strings.TrimSpace(e)
	at := strings.Index(e, "@")
	return at > 0 && strings.Contains(e[at:], ".") && !strings.Contains(e, " ")
}

const passwordAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func randomPassword(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = passwordAlphabet[int(b[i])%len(passwordAlphabet)]
	}
	return string(b), nil
}
