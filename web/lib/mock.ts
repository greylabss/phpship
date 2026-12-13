export type DeployStatus =
  | "queued"
  | "building"
  | "deploying"
  | "ready"
  | "failed"
  | "superseded"
  | "stopped";

export interface Deployment {
  sha: string;
  branch: string;
  status: DeployStatus;
  time: string;
  duration: string;
  production?: boolean;
}

export interface Project {
  slug: string;
  name: string;
  type: "Laravel" | "Plain PHP";
  php: string;
  repo: string;
  branch: string;
  prodSha: string;
  domain: string;
  db: string;
  deploysThisWeek: number;
  uptime: string;
}

export const projects: Project[] = [
  {
    slug: "acme",
    name: "acme",
    type: "Laravel",
    php: "8.3",
    repo: "github.com/acme/store",
    branch: "main",
    prodSha: "a3f9c1d",
    domain: "acme.phpship.example",
    db: "acme",
    deploysThisWeek: 6,
    uptime: "99.98%",
  },
  {
    slug: "blog",
    name: "blog",
    type: "Plain PHP",
    php: "8.2",
    repo: "github.com/acme/blog",
    branch: "main",
    prodSha: "e77b2f0",
    domain: "blog.phpship.example",
    db: "blog",
    deploysThisWeek: 2,
    uptime: "99.95%",
  },
];

export const deployments: Record<string, Deployment[]> = {
  acme: [
    { sha: "a3f9c1d", branch: "main", status: "ready", time: "12 min ago", duration: "2m 41s", production: true },
    { sha: "b81e4a0", branch: "billing-page", status: "building", time: "3 min ago", duration: "—" },
    { sha: "9c2d77f", branch: "main", status: "failed", time: "2 h ago", duration: "1m 08s" },
    { sha: "a3f8e02", branch: "main", status: "ready", time: "yesterday", duration: "2m 55s" },
    { sha: "77aa1c9", branch: "main", status: "superseded", time: "yesterday", duration: "0m 52s" },
    { sha: "51f0d3e", branch: "preview-nav", status: "stopped", time: "2 d ago", duration: "2m 12s" },
  ],
  blog: [
    { sha: "e77b2f0", branch: "main", status: "ready", time: "3 h ago", duration: "1m 20s", production: true },
    { sha: "c19d4aa", branch: "main", status: "ready", time: "4 d ago", duration: "1m 15s" },
  ],
};

export interface EnvVar {
  name: string;
  source: "project" | "stripe-keys" | "mail-smtp" | "data service";
  updated: string;
}

export const envVars: EnvVar[] = [
  { name: "APP_KEY", source: "project", updated: "2 d ago" },
  { name: "APP_ENV", source: "project", updated: "2 d ago" },
  { name: "APP_URL", source: "project", updated: "12 min ago" },
  { name: "STRIPE_SECRET", source: "stripe-keys", updated: "5 d ago" },
  { name: "MAIL_PASSWORD", source: "mail-smtp", updated: "5 d ago" },
  { name: "DB_HOST", source: "data service", updated: "on every deploy" },
  { name: "DB_DATABASE", source: "data service", updated: "on every deploy" },
  { name: "DATABASE_URL", source: "data service", updated: "on every deploy" },
];

export interface SecretGroup {
  name: string;
  vars: number;
  projects: number;
  updated: string;
}

export const secretGroups: SecretGroup[] = [
  { name: "stripe-keys", vars: 2, projects: 2, updated: "5 d ago" },
  { name: "mail-smtp", vars: 4, projects: 1, updated: "5 d ago" },
];

export interface CronJob {
  name: string;
  schedule: string;
  lastExit: string;
  lastDuration: string;
}

export const cronJobs: CronJob[] = [
  { name: "php artisan schedule:run", schedule: "* * * * *", lastExit: "0", lastDuration: "41s" },
  { name: "php artisan queue:work", schedule: "worker · always up", lastExit: "—", lastDuration: "—" },
  { name: "nightly backup", schedule: "0 3 * * *", lastExit: "0", lastDuration: "6m 12s" },
];

export interface Backup {
  id: string;
  when: string;
  size: string;
  checksum: string;
  status: "ok" | "failed";
}

export const backups: Backup[] = [
  { id: "bkp-2026-12-10", when: "last night 03:00", size: "84 MB", checksum: "sha256:9f2c…", status: "ok" },
  { id: "bkp-2026-12-09", when: "Tue 03:00", size: "83 MB", checksum: "sha256:41ad…", status: "ok" },
  { id: "bkp-2026-12-08", when: "Mon 03:00", size: "83 MB", checksum: "sha256:c700…", status: "ok" },
  { id: "bkp-2026-12-07", when: "Sun 03:00", size: "—", checksum: "—", status: "failed" },
];

export const buildLog = `$ git clone --branch main git@github.com:acme/store.git
$ cd store && composer install --no-dev
  47 packages installed in 18s
$ docker build -t acme:a3f9c1d .
  [+] Building 96.4s (14/14) FINISHED
$ docker run -d --env-file .env.run -p 127.0.0.1:49152:80 acme:a3f9c1d
$ healthcheck GET / → 200 in 1.2s
$ route acme.phpship.example → 127.0.0.1:49152
  ready in 2m 41s`;
