import Link from "next/link";
import { notFound } from "next/navigation";
import { Button, buttonVariants } from "@/components/ui/button";
import { deployments, projects } from "@/lib/mock";
import { LogBlock, SectionCard } from "@/components/blocks";
import { StatusBadge } from "@/components/status";

const detailLog = `$ git clone --branch main (a3f9c1d)
$ composer install --no-dev — 47 packages in 18s
$ docker build -t acme:a3f9c1d — 96.4s
$ docker run -d --env-file .env.run -p 127.0.0.1:49152:80
$ healthcheck GET / → 200 in 1.2s
$ route acme.phpship.example → 127.0.0.1:49152
  ready in 2m 41s · previous image kept for rollback`;

export function generateStaticParams() {
  return Object.entries(deployments).flatMap(([project, rows]) =>
    rows.map((d) => ({ project, sha: d.sha }))
  );
}

export default async function DeploymentDetailPage({
  params,
}: {
  params: Promise<{ project: string; sha: string }>;
}) {
  const { project: slug, sha } = await params;
  const project = projects.find((p) => p.slug === slug);
  const d = deployments[slug]?.find((x) => x.sha === sha);
  if (!project || !d) notFound();

  return (
    <>
      <SectionCard
        title={`Deployment ${d.sha}`}
        sub={`${d.branch} · ${d.time} · took ${d.duration}`}
        right={<StatusBadge status={d.status} />}
      >
        <div className="flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-muted-foreground">
          <span>
            Preview{" "}
            <code className="font-mono text-foreground">
              {project.name}--{d.sha.slice(0, 5)}.{project.domain.split(".").slice(1).join(".")}
            </code>
          </span>
          <span>
            Image <code className="font-mono text-foreground">{project.name}:{d.sha}</code>
          </span>
        </div>
        <div className="mt-4 flex flex-wrap gap-2">
          {d.status === "ready" && !d.production && <Button className="rounded-full">Promote to production</Button>}
          {d.status === "failed" && <Button className="rounded-full">Roll back to previous</Button>}
          <Link
            href={`/${slug}/logs`}
            className={buttonVariants({ variant: "secondary", className: "rounded-full" })}
          >
            Full logs
          </Link>
        </div>
      </SectionCard>
      <SectionCard title="Build log" sub={`${d.sha}`}>
        <LogBlock log={detailLog} />
      </SectionCard>
    </>
  );
}
