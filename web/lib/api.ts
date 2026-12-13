// Typed client for the phpship Go API. Session auth rides the HttpOnly
// cookie (same-origin through the /api rewrite); mutating requests
// carry the session CSRF token in X-CSRF-Token.

export type DeployStatus =
  | "queued"
  | "building"
  | "deploying"
  | "ready"
  | "failed"
  | "superseded"
  | "stopped";

export interface Me {
  id: number;
  email: string;
  role: string;
  csrf: string;
}

export interface Project {
  id: number;
  slug: string;
  name: string;
  repo_url: string;
  branch: string;
  prod_sha: string;
  created_at: string;
  needs_redeploy: boolean;
  migrate_command: string;
  cpu_limit: string;
  memory_limit: string;
  storage_path: string;
  backup_enabled: boolean;
  backup_schedule: string;
  backup_keep_daily: number;
  backup_keep_weekly: number;
}

export interface Deployment {
  id: number;
  project_id: number;
  sha: string;
  branch: string;
  status: DeployStatus;
  duration_ms: number;
  error: string;
  production: boolean;
  container: string;
  port: number;
  created_at: string;
}

export interface EnvVar {
  name: string;
  updated_at: string;
}

export interface Service {
  project_id: number;
  engine: string;
  db_name: string;
  db_user: string;
  host: string;
  created_at: string;
}

export interface CronJob {
  id: number;
  project_id: number;
  name: string;
  schedule: string;
  command: string;
  timeout_secs: number;
  enabled: boolean;
  created_at: string;
}

export interface CronRun {
  id: number;
  job_id: number;
  status: string;
  exit_code: number;
  duration_ms: number;
  output: string;
  started_at: string;
  finished_at: string;
}

export interface Worker {
  project_id: number;
  command: string;
  enabled: boolean;
  container: string;
  updated_at: string;
}

export interface Backup {
  id: number;
  project_id: number | null;
  kind: string;
  object_key: string;
  size_bytes: number;
  checksum: string;
  status: string;
  error: string;
  duration_ms: number;
  created_at: string;
}

export interface SecretGroup {
  id: number;
  name: string;
  description: string;
  created_at: string;
}

export interface SecretGroupDetail extends SecretGroup {
  vars: EnvVar[];
  projects: number[];
}

export interface AuditEntry {
  id: number;
  created_at: string;
  user_id: number;
  email: string;
  action: string;
  detail: string;
}

export interface ApiToken {
  id: number;
  name: string;
  created_at: string;
}

export interface BackupConfig {
  configured: boolean;
  endpoint: string;
  bucket: string;
  region: string;
  access_key: string;
}

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

let csrf = "";

export function setCsrf(token: string) {
  csrf = token;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {};
  if (init?.body) headers["Content-Type"] = "application/json";
  if (init?.method && init.method !== "GET" && init.method !== "HEAD" && csrf) {
    headers["X-CSRF-Token"] = csrf;
  }
  const res = await fetch(path, { ...init, headers, credentials: "include" });
  if (!res.ok) {
    let message = res.statusText;
    try {
      const body = await res.json();
      if (body && typeof body.error === "string") message = body.error;
    } catch {
      /* keep status text */
    }
    throw new ApiError(res.status, message);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export async function requestText(path: string): Promise<string> {
  const res = await fetch(path, { credentials: "include" });
  if (!res.ok) {
    let message = res.statusText;
    try {
      const body = await res.json();
      if (body && typeof body.error === "string") message = body.error;
    } catch {
      /* keep status text */
    }
    throw new ApiError(res.status, message);
  }
  return await res.text();
}

export const api = {
  me: () => request<Me>("/api/me"),
  meta: () => request<{ apps_domain: string }>("/api/meta"),
  setup: (email: string, password: string) =>
    request<Me>("/api/setup", { method: "POST", body: JSON.stringify({ email, password }) }),
  login: (email: string, password: string) =>
    request<Me>("/api/login", { method: "POST", body: JSON.stringify({ email, password }) }),
  logout: () => request("/api/logout", { method: "POST" }),

  projects: () => request<Project[]>("/api/projects"),
  createProject: (name: string, repo_url: string, branch: string) =>
    request<Project>("/api/projects", { method: "POST", body: JSON.stringify({ name, repo_url, branch }) }),
  deleteProject: (id: number) => request(`/api/projects/${id}`, { method: "DELETE" }),
  deployments: (id: number) => request<Deployment[]>(`/api/projects/${id}/deployments`),
  deploy: (id: number) =>
    request<{ id: number; status: string }>(`/api/projects/${id}/deploy`, { method: "POST" }),
  rollback: (id: number, deployment_id: number) =>
    request(`/api/projects/${id}/rollback`, { method: "POST", body: JSON.stringify({ deployment_id }) }),
  stopDeployment: (id: number, depId: number) =>
    request(`/api/projects/${id}/deployments/${depId}/stop`, { method: "POST" }),
  deploymentLogs: (id: number, depId: number, type: string, tail = 2000) =>
    requestText(`/api/projects/${id}/deployments/${depId}/logs?type=${type}&tail=${tail}`),

  env: (id: number) => request<EnvVar[]>(`/api/projects/${id}/env`),
  setEnv: (id: number, name: string, value: string) =>
    request(`/api/projects/${id}/env`, { method: "PUT", body: JSON.stringify({ name, value }) }),
  deleteEnv: (id: number, name: string) =>
    request(`/api/projects/${id}/env/${encodeURIComponent(name)}`, { method: "DELETE" }),

  groups: () => request<SecretGroup[]>("/api/groups"),
  createGroup: (name: string, description: string) =>
    request<SecretGroup>("/api/groups", { method: "POST", body: JSON.stringify({ name, description }) }),
  group: (gid: number) => request<SecretGroupDetail>(`/api/groups/${gid}`),
  deleteGroup: (gid: number) => request(`/api/groups/${gid}`, { method: "DELETE" }),
  setGroupVar: (gid: number, name: string, value: string) =>
    request(`/api/groups/${gid}/vars`, { method: "PUT", body: JSON.stringify({ name, value }) }),
  deleteGroupVar: (gid: number, name: string) =>
    request(`/api/groups/${gid}/vars/${encodeURIComponent(name)}`, { method: "DELETE" }),
  attachGroup: (gid: number, project_id: number) =>
    request(`/api/groups/${gid}/attach`, { method: "POST", body: JSON.stringify({ project_id }) }),
  detachGroup: (gid: number, project_id: number) =>
    request(`/api/groups/${gid}/detach`, { method: "POST", body: JSON.stringify({ project_id }) }),
  redeployGroup: (gid: number) => request(`/api/groups/${gid}/redeploy`, { method: "POST" }),
  audit: () => request<AuditEntry[]>("/api/audit?limit=50"),

  services: (id: number) => request<Service[]>(`/api/projects/${id}/services`),
  provisionService: (id: number, engine: string) =>
    request<Service>(`/api/projects/${id}/services`, { method: "POST", body: JSON.stringify({ engine }) }),
  dropService: (id: number, engine: string) =>
    request(`/api/projects/${id}/services/${engine}`, { method: "DELETE" }),
  rotateService: (id: number, engine: string) =>
    request(`/api/projects/${id}/services/${engine}/rotate`, { method: "POST" }),

  cron: (id: number) => request<CronJob[]>(`/api/projects/${id}/cron`),
  createCron: (id: number, name: string, schedule: string, command: string) =>
    request<CronJob>(`/api/projects/${id}/cron`, { method: "POST", body: JSON.stringify({ name, schedule, command }) }),
  deleteCron: (id: number, job: number) =>
    request(`/api/projects/${id}/cron/${job}`, { method: "DELETE" }),
  triggerCron: (id: number, job: number) =>
    request(`/api/projects/${id}/cron/${job}/run`, { method: "POST" }),
  cronRuns: (id: number, job: number) => request<CronRun[]>(`/api/projects/${id}/cron/${job}/runs`),

  worker: (id: number) => request<Worker>(`/api/projects/${id}/worker`),
  setWorker: (id: number, command: string) =>
    request(`/api/projects/${id}/worker`, { method: "PUT", body: JSON.stringify({ command }) }),
  deleteWorker: (id: number) => request(`/api/projects/${id}/worker`, { method: "DELETE" }),
  workerLogs: (id: number, tail = 500) =>
    requestText(`/api/projects/${id}/worker/logs?tail=${tail}`),

  backups: (id: number) => request<Backup[]>(`/api/projects/${id}/backups`),
  runBackup: (id: number) => request(`/api/projects/${id}/backups/run`, { method: "POST" }),
  restoreBackup: (bid: number, database: string) =>
    request(`/api/backups/${bid}/restore`, { method: "POST", body: JSON.stringify({ database }) }),
  backupConfig: () => request<BackupConfig>("/api/backups/config"),
  setBackupConfig: (cfg: { endpoint: string; bucket: string; region: string; access_key: string; secret_key: string }) =>
    request<{ ok: boolean; tested: boolean }>("/api/backups/config", { method: "PUT", body: JSON.stringify(cfg) }),

  createUser: (body: { email: string; password: string; role: string; all_projects: boolean; projects: number[] }) =>
    request<{ id: number; email: string; role: string }>("/api/users", { method: "POST", body: JSON.stringify(body) }),

  tokens: () => request<ApiToken[]>("/api/tokens"),
  createToken: (name: string) =>
    request<{ id: number; name: string; token: string }>("/api/tokens", { method: "POST", body: JSON.stringify({ name }) }),
  deleteToken: (id: number) => request(`/api/tokens/${id}`, { method: "DELETE" }),
};

// ---- formatting helpers ----

export function timeAgo(iso: string): string {
  const s = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} h ago`;
  const d = Math.floor(h / 24);
  if (d < 30) return `${d} d ago`;
  return new Date(iso).toLocaleDateString();
}

export function formatBytes(n: number): string {
  if (!n) return "—";
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB"];
  let v = n / 1024;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u++;
  }
  return `${v >= 100 ? Math.round(v) : v.toFixed(1)} ${units[u]}`;
}

export function formatDuration(ms: number): string {
  if (!ms) return "—";
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s`;
  return `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

export function shortSha(sha: string): string {
  return sha.length > 7 ? sha.slice(0, 7) : sha;
}
