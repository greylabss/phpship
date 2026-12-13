"use client";

import { useState } from "react";
import Link from "next/link";
import { useParams, usePathname, useRouter } from "next/navigation";
import { toast } from "sonner";
import { Button, buttonVariants } from "@/components/ui/button";
import { AppShell } from "@/components/app-shell";
import { ProjectTabs } from "@/components/project-tabs";
import { RequireAuth } from "@/lib/auth";
import { ApiError, api } from "@/lib/api";
import { useProject } from "@/lib/projects";

function Shell({ children }: { children: React.ReactNode }) {
  const params = useParams<{ project: string }>();
  const pathname = usePathname();
  const router = useRouter();
  const slug = params.project;
  const { project, missing } = useProject(slug);
  const [deploying, setDeploying] = useState(false);

  if (missing) {
    return (
      <AppShell pathname={pathname} context={slug} contextSub="not found">
        <p className="text-sm text-muted-foreground">
          No project named <span className="font-mono">{slug}</span>. <Link href="/" className="underline underline-offset-4">Back to projects</Link>.
        </p>
      </AppShell>
    );
  }

  async function deploy() {
    if (!project) return;
    setDeploying(true);
    try {
      const dep = await api.deploy(project.id);
      toast.success(`Deploy #${dep.id} queued`);
      router.push(`/${slug}/deployments`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Deploy failed");
    } finally {
      setDeploying(false);
    }
  }

  return (
    <AppShell
      pathname={pathname}
      context={project?.name ?? slug}
      contextSub={project ? `${project.repo_url} · ${project.branch}` : "…"}
      projectSlug={slug}
      actions={
        <>
          <Link href={`/${slug}/logs`} className={buttonVariants({ variant: "secondary", className: "rounded-full" })}>
            View logs
          </Link>
          <Button className="rounded-full" disabled={!project || deploying} onClick={() => void deploy()}>
            {deploying ? "Deploying…" : "Deploy"}
          </Button>
        </>
      }
    >
      <ProjectTabs slug={slug} />
      {children}
    </AppShell>
  );
}

export default function ProjectLayout({ children }: { children: React.ReactNode }) {
  return (
    <RequireAuth>
      <Shell>{children}</Shell>
    </RequireAuth>
  );
}
