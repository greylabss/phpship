"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { toast } from "sonner";
import { DeployTable } from "@/components/deploy-table";
import { LogBlock, SectionCard } from "@/components/blocks";
import { StatusDot } from "@/components/status";
import { ApiError, api, formatDuration, shortSha, timeAgo, type Backup, type CronJob, type Deployment, type Service, type Worker } from "@/lib/api";
import { appUrl, previewUrl, useMeta, useProject } from "@/lib/projects";
import { ArrowRight } from "lucide-react";

export default function OverviewPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const domain = useMeta();
  const [deployments, setDeployments] = useState<Deployment[] | null>(null);
  const [services, setServices] = useState<Service[]>([]);
  const [jobs, setJobs] = useState<CronJob[]>([]);
  const [worker, setWorker] = useState<Worker | null>(null);
  const [backups, setBackups] = useState<Backup[]>([]);
  const [pipeLog, setPipeLog] = useState("");

  useEffect(() => {
    if (!project) return;
    let live = true;
    const id = project.id;
    api.deployments(id).then((d) => live && setDeployments(d)).catch(() => {});
    api.services(id).then((s) => live && setServices(s)).catch(() => {});
    api.cron(id).then((j) => live && setJobs(j)).catch(() => {});
    api.worker(id).then((w) => live && setWorker(w)).catch(() => {});
    api.backups(id).then((b) => live && setBackups(b)).catch(() => {});
    return () => {
      live = false;
    };
  }, [project]);

  const rows = deployments ?? [];
  const prod = rows.find((d) => d.production) ?? rows[0];
  const latest = rows[0];

  useEffect(() => {
    if (!project || !latest) return;
    let live = true;
    api
      .deploymentLogs(project.id, latest.id, "build", 40)
      .then((log) => live && setPipeLog(log.trim().split("\n").slice(-14).join("\n")))
      .catch(() => live && setPipeLog(""));
    return () => {
      live = false;
    };
  }, [project, latest?.id]);

  async function promote(d: Deployment) {
    if (!project) return;
    try {
      await api.rollback(project.id, d.id);
      toast.success(`Deployment ${shortSha(d.sha)} is now production`);
      api.deployments(project.id).then(setDeployments).catch(() => {});
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Promote failed");
    }
  }

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;
  const latestBackup = backups.find((b) => b.status === "success");

  return (
    <>
      <SectionCard
        title="Production"
        sub={prod ? `${prod.branch} · ${shortSha(prod.sha)} · ready in ${formatDuration(prod.duration_ms)}` : "no deployments yet"}
        right={<StatusDot status={prod ? prod.status : "queued"} />}
      >
        <p className="font-display text-[28px] leading-tight">{project.name} is live.</p>
        <div className="mt-4 flex flex-wrap gap-2 font-mono text-[13px]">
          <code className="rounded-full border border-border bg-surface px-3.5 py-1.5">{appUrl(project.slug, domain)}</code>
          {prod && (
            <code className="rounded-full border border-border bg-surface px-3.5 py-1.5">
              {previewUrl(project.slug, prod.id, domain)}
            </code>
          )}
        </div>
        <div className="mt-4 flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-muted-foreground">
          <span>
            Branch <span className="font-medium text-foreground">{project.branch}</span>
          </span>
          <span>
            Production <span className="font-mono text-foreground">{project.prod_sha ? shortSha(project.prod_sha) : "—"}</span>
          </span>
          <span>
            Services{" "}
            <span className="font-medium text-foreground">
              {services.length ? services.map((s) => s.engine).join(", ") : "none"}
            </span>
          </span>
          {project.needs_redeploy && (
            <span className="font-medium text-foreground">Redeploy to apply config changes</span>
          )}
        </div>
      </SectionCard>

      {latest && (
        <SectionCard
          title="Latest pipeline"
          sub={`${shortSha(latest.sha)} · ${timeAgo(latest.created_at)}`}
          right={<StatusDot status={latest.status} pulse />}
        >
          <div className="grid grid-cols-1 md:grid-cols-3 md:divide-x md:divide-border">
            <div className="py-2 md:py-0 md:pr-6">
              <h3 className="text-sm font-medium">1 · Clone and detect</h3>
              <p className="mt-1 text-[13px] text-muted-foreground">
                Branch {latest.branch} at {shortSha(latest.sha)}; the Dockerfile is generated from what the repo holds.
              </p>
            </div>
            <div className="py-4 md:py-0 md:px-6">
              <h3 className="text-sm font-medium">2 · Build image</h3>
              <p className="mt-1 text-[13px] text-muted-foreground">
                Built and health-checked before it can serve. Failures never touch production.
              </p>
            </div>
            <div className="py-2 md:py-0 md:pl-6">
              <h3 className="text-sm font-medium">3 · Flip route</h3>
              <p className="mt-1 text-[13px] text-muted-foreground">
                {latest.production
                  ? "This deployment serves production."
                  : latest.status === "ready"
                    ? "Healthy image kept; promote it to flip the route."
                    : `Currently ${latest.status}.`}
              </p>
            </div>
          </div>
          {pipeLog && <LogBlock className="mt-4" log={pipeLog} />}
          {latest.error && <p className="mt-3 text-[13px] text-destructive">{latest.error}</p>}
        </SectionCard>
      )}

      <SectionCard
        title="Deployments"
        sub={`${project.branch} is production`}
        right={
          <Link
            href={`/${slug}/deployments`}
            className="inline-flex items-center gap-1 px-0 text-[13px] font-medium underline underline-offset-4"
          >
            All <ArrowRight className="h-4 w-4" strokeWidth={1.5} />
          </Link>
        }
      >
        <DeployTable slug={slug} rows={rows.slice(0, 4)} onPromote={(d) => void promote(d)} />
      </SectionCard>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-3">
        <SectionCard title="Database">
          <p className="text-[13px] text-muted-foreground">Shared servers on the private network, not published.</p>
          <dl className="mt-3 space-y-2 text-[13px]">
            {services.length === 0 && <p className="text-[13px] text-muted-foreground">No services provisioned.</p>}
            {services.map((s) => (
              <div key={s.engine} className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="text-muted-foreground">{s.engine}</dt>
                <dd className="font-mono text-xs">{s.db_name}</dd>
              </div>
            ))}
          </dl>
        </SectionCard>
        <SectionCard title="Cron">
          <p className="text-[13px] text-muted-foreground">Next run from the production image.</p>
          <dl className="mt-3 space-y-2 text-[13px]">
            {jobs.length === 0 && !worker && (
              <p className="text-[13px] text-muted-foreground">No jobs or workers.</p>
            )}
            {jobs.slice(0, 2).map((j) => (
              <div key={j.id} className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="max-w-[55%] truncate font-mono text-xs">{j.command}</dt>
                <dd className="font-mono text-xs">{j.schedule}</dd>
              </div>
            ))}
            {worker && (
              <div className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="text-muted-foreground">Worker</dt>
                <dd className="max-w-[55%] truncate font-mono text-xs">{worker.command}</dd>
              </div>
            )}
          </dl>
        </SectionCard>
        <SectionCard title="Backups">
          <p className="text-[13px] text-muted-foreground">Encrypted on the server, then uploaded.</p>
          <dl className="mt-3 space-y-2 text-[13px]">
            <div className="flex justify-between border-t border-dashed border-border pt-2">
              <dt className="text-muted-foreground">Latest</dt>
              <dd className="font-mono text-xs">
                {latestBackup ? `${latestBackup.kind} · ${timeAgo(latestBackup.created_at)}` : "none yet"}
              </dd>
            </div>
            <div className="flex justify-between border-t border-dashed border-border pt-2">
              <dt className="text-muted-foreground">Retention</dt>
              <dd className="font-mono text-xs">
                {project.backup_keep_daily} daily · {project.backup_keep_weekly} weekly
              </dd>
            </div>
            <div className="flex justify-between border-t border-dashed border-border pt-2">
              <dt className="text-muted-foreground">Restore</dt>
              <dd>
                <Link href={`/${slug}/backups`} className="text-[13px] font-medium underline underline-offset-4">
                  into scratch DB
                </Link>
              </dd>
            </div>
          </dl>
        </SectionCard>
      </div>
    </>
  );
}
