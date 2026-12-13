import Link from "next/link";
import { notFound } from "next/navigation";
import { deployments, projects } from "@/lib/mock";
import { DeployTable } from "@/components/deploy-table";
import { LogBlock, SectionCard } from "@/components/blocks";
import { StatusDot } from "@/components/status";
import { ArrowRight } from "lucide-react";

export default async function OverviewPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  const project = projects.find((p) => p.slug === slug);
  if (!project) notFound();
  const rows = deployments[slug] ?? [];
  const prod = rows.find((d) => d.production) ?? rows[0];

  return (
    <>
      <SectionCard title="Production" sub={`${project.branch} · ${prod.sha} · ready in ${prod.duration}`} right={<StatusDot status="ready" />}>
        <p className="font-display text-[28px] leading-tight">{project.name} is live.</p>
        <div className="mt-4 flex flex-wrap gap-2 font-mono text-[13px]">
          <code className="rounded-full border border-border bg-surface px-3.5 py-1.5">{project.domain}</code>
          <code className="rounded-full border border-border bg-surface px-3.5 py-1.5">
            {project.name}--{prod.sha.slice(0, 5)}.{project.domain.split(".").slice(1).join(".")}
          </code>
        </div>
        <div className="mt-4 flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-muted-foreground">
          <span>
            PHP <span className="font-medium text-foreground">{project.php}</span>
          </span>
          <span>
            {project.type} <span className="font-medium text-foreground">{project.type === "Laravel" ? 11 : "plain"}</span>
          </span>
          <span>
            Database{" "}
            <span className="font-mono text-foreground">
              {project.db} · MySQL
            </span>
          </span>
          <span>
            Uptime <span className="font-medium text-foreground">{project.uptime} · 30d</span>
          </span>
        </div>
      </SectionCard>

      <SectionCard title="Latest pipeline" sub={`${prod.sha} · pushed 12 min ago`} right={<StatusDot status="ready" />}>
        <div className="grid grid-cols-1 md:grid-cols-3 md:divide-x md:divide-border">
          <div className="py-2 md:py-0 md:pr-6">
            <h3 className="text-sm font-medium">1 · Clone and detect</h3>
            <p className="mt-1 text-[13px] text-muted-foreground">
              {project.type} detected{project.type === "Laravel" ? ": artisan, public/index.php" : ": index.php"}; PHP ^
              {project.php}.
            </p>
          </div>
          <div className="py-4 md:py-0 md:px-6">
            <h3 className="text-sm font-medium">2 · Build image</h3>
            <p className="mt-1 text-[13px] text-muted-foreground">
              php-{project.php}-apache, pdo_mysql, opcache; storage/ persisted.
            </p>
          </div>
          <div className="py-2 md:py-0 md:pl-6">
            <h3 className="text-sm font-medium">3 · Flip route</h3>
            <p className="mt-1 text-[13px] text-muted-foreground">
              Proxy moved app.domain to the new container; old kept for rollback.
            </p>
          </div>
        </div>
        <LogBlock
          className="mt-4"
          log={`$ docker build -t ${project.name}:${prod.sha}\n$ healthcheck GET / → 200\n${project.domain} → live\nrollback: ${project.name}:${rows[3]?.sha ?? "previous"} kept`}
        />
      </SectionCard>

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
        <DeployTable slug={slug} rows={rows.slice(0, 4)} />
      </SectionCard>

      <div className="grid grid-cols-1 gap-6 md:grid-cols-3">
        <SectionCard title="Database">
          <p className="text-[13px] text-muted-foreground">MySQL on the private network, not published.</p>
          <dl className="mt-3 space-y-2 text-[13px]">
            {[["Database", project.db], ["User", `${project.name}_app`], ["Host", "mysql:3306"]].map(([k, v]) => (
              <div key={k} className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="text-muted-foreground">{k}</dt>
                <dd className="font-mono text-xs">{v}</dd>
              </div>
            ))}
          </dl>
        </SectionCard>
        <SectionCard title="Cron">
          <p className="text-[13px] text-muted-foreground">Next run from the production image.</p>
          <dl className="mt-3 space-y-2 text-[13px]">
            {[["schedule:run", "* * * * *"], ["Last exit", "0 · 41s"], ["Worker", "queue:work · up"]].map(([k, v]) => (
              <div key={k} className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="text-muted-foreground">{k}</dt>
                <dd className="font-mono text-xs">{v}</dd>
              </div>
            ))}
          </dl>
        </SectionCard>
        <SectionCard title="Backups">
          <p className="text-[13px] text-muted-foreground">Nightly to your R2 bucket, encrypted.</p>
          <dl className="mt-3 space-y-2 text-[13px]">
            <div className="flex justify-between border-t border-dashed border-border pt-2">
              <dt className="text-muted-foreground">Last night</dt>
              <dd className="font-mono text-xs">84 MB · ok</dd>
            </div>
            <div className="flex justify-between border-t border-dashed border-border pt-2">
              <dt className="text-muted-foreground">Retention</dt>
              <dd className="font-mono text-xs">7 daily · 4 weekly</dd>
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
