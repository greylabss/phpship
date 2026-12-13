import { notFound } from "next/navigation";
import { Button } from "@/components/ui/button";
import { projects } from "@/lib/mock";
import { SectionCard } from "@/components/blocks";
import { Badge } from "@/components/ui/badge";
import { StatusDot } from "@/components/status";

const engines = [
  {
    name: "MySQL",
    state: "running" as const,
    tenant: "database acme · user acme_app",
    env: "DB_* · DATABASE_URL",
    note: "Shared server on the private network. Nightly dumps to R2.",
  },
  {
    name: "Postgres",
    state: "off" as const,
    tenant: "no role provisioned",
    env: "DB_* · DATABASE_URL",
    note: "Starts on first request. One role per project.",
  },
  {
    name: "Redis",
    state: "off" as const,
    tenant: "no ACL user provisioned",
    env: "REDIS_* · REDIS_PREFIX=acme:*",
    note: "Laravel queues run here by default. Starts on first request.",
  },
  {
    name: "RabbitMQ",
    state: "off" as const,
    tenant: "no vhost provisioned",
    env: "RABBITMQ_URL",
    note: "For apps that need AMQP. Starts on first request.",
  },
];

export default async function ServicesPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  if (!projects.some((p) => p.slug === slug)) notFound();

  return (
    <>
      <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
        {engines.map((e) => (
          <SectionCard
            key={e.name}
            title={e.name}
            right={
              e.state === "running" ? (
                <Badge variant="outline" className="gap-1.5 rounded-full font-normal">
                  <StatusDot status="ready" /> running
                </Badge>
              ) : (
                <Badge variant="secondary" className="rounded-full font-normal">
                  off
                </Badge>
              )
            }
          >
            <p className="text-[13px] text-muted-foreground">{e.note}</p>
            <dl className="mt-3 space-y-2 text-[13px]">
              <div className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="text-muted-foreground">Tenant</dt>
                <dd className="font-mono text-xs">{e.tenant}</dd>
              </div>
              <div className="flex justify-between border-t border-dashed border-border pt-2">
                <dt className="text-muted-foreground">Injected</dt>
                <dd className="font-mono text-xs">{e.env}</dd>
              </div>
            </dl>
            <div className="mt-4">
              {e.state === "running" ? (
                <Button variant="secondary" size="sm" className="rounded-full">
                  Rotate password
                </Button>
              ) : (
                <Button size="sm" className="rounded-full">
                  Provision {e.name}
                </Button>
              )}
            </div>
          </SectionCard>
        ))}
      </div>
      <SectionCard title="Drop a service" sub="drops the tenant and its data">
        <div className="flex flex-wrap items-center gap-3">
          <p className="text-sm text-muted-foreground">Deleting the project drops every tenant with it.</p>
          <Button variant="secondary" size="sm" className="rounded-full">
            Remove Redis
          </Button>
        </div>
      </SectionCard>
    </>
  );
}
