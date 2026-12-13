"use client";

import { useEffect, useState } from "react";
import { useParams } from "next/navigation";
import { SectionCard } from "@/components/blocks";
import { StatusDot } from "@/components/status";
import { api, type Deployment } from "@/lib/api";
import { appUrl, previewUrl, useMeta, useProject } from "@/lib/projects";

export default function DomainsPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const domain = useMeta();
  const [rows, setRows] = useState<Deployment[]>([]);

  useEffect(() => {
    if (!project) return;
    api.deployments(project.id).then(setRows).catch(() => {});
  }, [project]);

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;
  const prod = rows.find((d) => d.production);
  const others = rows.filter((d) => !d.production).slice(0, 5);

  return (
    <>
      <SectionCard title="Preview URLs" sub="one per deployment, served by the same router">
        <div className="flex flex-col gap-2 font-mono text-[13px]">
          <div className="flex items-center gap-2.5">
            <StatusDot status={prod ? prod.status : "queued"} />
            <code>{appUrl(project.slug, domain)} → production</code>
          </div>
          {prod && (
            <div className="flex items-center gap-2.5">
              <StatusDot status={prod.status} />
              <code>{previewUrl(project.slug, prod.id, domain)} → pinned #{prod.id}</code>
            </div>
          )}
          {others.map((d) => (
            <div key={d.id} className="flex items-center gap-2.5">
              <StatusDot status={d.status} pulse />
              <code>
                {previewUrl(project.slug, d.id, domain)} → {d.status}
              </code>
            </div>
          ))}
          {rows.length === 0 && <p className="font-sans text-sm text-muted-foreground">No deployments yet.</p>}
        </div>
      </SectionCard>
      <SectionCard title="Custom domains" sub="point a CNAME at the server · HTTPS is issued on first visit">
        <div className="flex flex-col items-start gap-3 sm:flex-row sm:items-center">
          <p className="text-sm text-muted-foreground">
            Custom domains are not wired yet. The platform answers Caddy&apos;s hostname check, so no DNS provider
            API is needed once they are.
          </p>
        </div>
      </SectionCard>
    </>
  );
}
