"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { toast } from "sonner";
import { Button, buttonVariants } from "@/components/ui/button";
import { LogBlock, SectionCard } from "@/components/blocks";
import { StatusBadge } from "@/components/status";
import { ApiError, api, formatDuration, shortSha, timeAgo, type Deployment } from "@/lib/api";
import { previewUrl, useMeta, useProject } from "@/lib/projects";

export default function DeploymentDetailPage() {
  const { project: slug, sha } = useParams<{ project: string; sha: string }>();
  const { project } = useProject(slug);
  const domain = useMeta();
  const router = useRouter();
  const [dep, setDep] = useState<Deployment | null>(null);
  const [log, setLog] = useState("Loading…");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!project) return;
    let live = true;
    api
      .deployments(project.id)
      .then((rows) => live && setDep(rows.find((d) => d.sha === sha || d.sha.startsWith(sha)) ?? null))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [project, sha]);

  useEffect(() => {
    if (!project || !dep) return;
    let live = true;
    let timer: ReturnType<typeof setInterval> | undefined;
    const load = () =>
      api
        .deploymentLogs(project.id, dep.id, "build", 2000)
        .then((t) => live && setLog(t || "(no output yet)"))
        .catch(() => live && setLog("(log unavailable)"));
    load();
    if (["queued", "building", "deploying"].includes(dep.status)) {
      timer = setInterval(load, 4000);
    }
    return () => {
      live = false;
      if (timer) clearInterval(timer);
    };
  }, [project, dep]);

  async function promote() {
    if (!project || !dep) return;
    setBusy(true);
    try {
      await api.rollback(project.id, dep.id);
      toast.success("Promoted to production");
      router.push(`/${slug}/deployments`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Promote failed");
    } finally {
      setBusy(false);
    }
  }

  async function stop() {
    if (!project || !dep) return;
    setBusy(true);
    try {
      await api.stopDeployment(project.id, dep.id);
      toast.success("Deployment stopped");
      router.push(`/${slug}/deployments`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Stop failed");
    } finally {
      setBusy(false);
    }
  }

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;
  if (dep === null)
    return (
      <SectionCard title="Deployment not found" sub={sha}>
        <Link href={`/${slug}/deployments`} className="text-sm font-medium underline underline-offset-4">
          Back to deployments
        </Link>
      </SectionCard>
    );

  return (
    <>
      <SectionCard
        title={`Deployment ${shortSha(dep.sha)}`}
        sub={`${dep.branch} · ${timeAgo(dep.created_at)} · took ${formatDuration(dep.duration_ms)}`}
        right={<StatusBadge status={dep.status} />}
      >
        <div className="flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-muted-foreground">
          <span>
            Preview <code className="font-mono text-foreground">{previewUrl(project.slug, dep.id, domain)}</code>
          </span>
          <span>
            Image <code className="font-mono text-foreground">{project.slug}:{shortSha(dep.sha)}</code>
          </span>
          {dep.production && <span className="font-medium text-foreground">Serving production</span>}
        </div>
        {dep.error && <p className="mt-3 text-[13px] text-destructive">{dep.error}</p>}
        <div className="mt-4 flex flex-wrap gap-2">
          {dep.status === "ready" && !dep.production && (
            <Button className="rounded-full" disabled={busy} onClick={() => void promote()}>
              Promote to production
            </Button>
          )}
          {["queued", "building", "deploying"].includes(dep.status) && (
            <Button variant="secondary" className="rounded-full" disabled={busy} onClick={() => void stop()}>
              Stop
            </Button>
          )}
          <Link href={`/${slug}/logs?dep=${dep.id}`} className={buttonVariants({ variant: "secondary", className: "rounded-full" })}>
            Full logs
          </Link>
        </div>
      </SectionCard>
      <SectionCard title="Build log" sub={shortSha(dep.sha)}>
        <LogBlock log={log} />
      </SectionCard>
    </>
  );
}
