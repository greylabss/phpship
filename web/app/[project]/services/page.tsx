"use client";

import { useEffect, useState } from "react";
import { useParams } from "next/navigation";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { SectionCard } from "@/components/blocks";
import { Badge } from "@/components/ui/badge";
import { StatusDot } from "@/components/status";
import { ApiError, api, type Service } from "@/lib/api";
import { useProject } from "@/lib/projects";

const engines = [
  { key: "mysql", name: "MySQL", env: "DB_* · DATABASE_URL", empty: "no database provisioned", note: "Shared server on the private network. Nightly dumps to R2." },
  { key: "postgres", name: "Postgres", env: "DB_* · DATABASE_URL", empty: "no role provisioned", note: "Starts on first request. One role per project." },
  { key: "redis", name: "Redis", env: "REDIS_* · REDIS_PREFIX", empty: "no ACL user provisioned", note: "Laravel queues run here by default. Starts on first request." },
  { key: "rabbitmq", name: "RabbitMQ", env: "RABBITMQ_URL", empty: "no vhost provisioned", note: "For apps that need AMQP. Starts on first request." },
];

export default function ServicesPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const [services, setServices] = useState<Service[] | null>(null);
  const [busy, setBusy] = useState("");

  function load() {
    if (!project) return;
    api.services(project.id).then(setServices).catch(() => {});
  }

  useEffect(load, [project]);

  async function run(label: string, fn: () => Promise<unknown>) {
    setBusy(label);
    try {
      await fn();
      toast.success(label);
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Action failed");
    } finally {
      setBusy("");
    }
  }

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;
  const byEngine = Object.fromEntries((services ?? []).map((s) => [s.engine, s]));

  return (
    <>
      <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
        {engines.map((e) => {
          const svc = byEngine[e.key];
          return (
            <SectionCard
              key={e.key}
              title={e.name}
              right={
                svc ? (
                  <Badge variant="outline" className="gap-1.5 rounded-full font-normal">
                    <StatusDot status="ready" /> running
                  </Badge>
                ) : (
                  <Badge variant="secondary" className="rounded-full font-normal">off</Badge>
                )
              }
            >
              <p className="text-[13px] text-muted-foreground">{e.note}</p>
              <dl className="mt-3 space-y-2 text-[13px]">
                <div className="flex justify-between border-t border-dashed border-border pt-2">
                  <dt className="text-muted-foreground">Tenant</dt>
                  <dd className="font-mono text-xs">{svc ? `${svc.db_name} · ${svc.db_user}` : e.empty}</dd>
                </div>
                <div className="flex justify-between border-t border-dashed border-border pt-2">
                  <dt className="text-muted-foreground">Injected</dt>
                  <dd className="font-mono text-xs">{e.env}</dd>
                </div>
              </dl>
              <div className="mt-4 flex flex-wrap gap-2">
                {svc ? (
                  <>
                    <Button
                      variant="secondary"
                      size="sm"
                      className="rounded-full"
                      disabled={busy !== ""}
                      onClick={() => void run(`Rotated ${e.name} password`, () => api.rotateService(project.id, e.key))}
                    >
                      {busy ? "Working…" : "Rotate password"}
                    </Button>
                    <Button
                      variant="secondary"
                      size="sm"
                      className="rounded-full text-destructive"
                      disabled={busy !== ""}
                      onClick={() => {
                        if (confirm(`Drop the ${e.name} tenant and its data?`)) {
                          void run(`Dropped ${e.name}`, () => api.dropService(project.id, e.key));
                        }
                      }}
                    >
                      Drop
                    </Button>
                  </>
                ) : (
                  <Button
                    size="sm"
                    className="rounded-full"
                    disabled={busy !== ""}
                    onClick={() => void run(`Provisioned ${e.name}`, () => api.provisionService(project.id, e.key))}
                  >
                    {busy ? "Working…" : `Provision ${e.name}`}
                  </Button>
                )}
              </div>
            </SectionCard>
          );
        })}
      </div>
      <SectionCard title="Drop a service" sub="drops the tenant and its data">
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-sm text-muted-foreground">Deleting the project drops every tenant with it.</p>
        </div>
      </SectionCard>
    </>
  );
}
