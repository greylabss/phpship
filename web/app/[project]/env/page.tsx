"use client";

import { useEffect, useState } from "react";
import { useParams } from "next/navigation";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { SectionCard } from "@/components/blocks";
import { Badge } from "@/components/ui/badge";
import { ApiError, api, timeAgo, type EnvVar, type SecretGroupDetail, type Service } from "@/lib/api";
import { useProject } from "@/lib/projects";
import { useAuth } from "@/lib/auth";
import { Plus } from "lucide-react";

const SERVICE_VARS: Record<string, string[]> = {
  mysql: ["DB_HOST", "DB_PORT", "DB_DATABASE", "DB_USERNAME", "DB_PASSWORD", "DATABASE_URL"],
  postgres: ["DB_HOST", "DB_PORT", "DB_DATABASE", "DB_USERNAME", "DB_PASSWORD", "DATABASE_URL"],
  redis: ["REDIS_HOST", "REDIS_PORT", "REDIS_PASSWORD", "REDIS_URL", "REDIS_PREFIX"],
  rabbitmq: ["RABBITMQ_HOST", "RABBITMQ_PORT", "RABBITMQ_USER", "RABBITMQ_PASSWORD", "RABBITMQ_VHOST", "RABBITMQ_URL"],
};

function VarDialog({
  title,
  description,
  action,
  initialName = "",
  onSave,
}: {
  title: string;
  description: string;
  action: string;
  initialName?: string;
  onSave: (name: string, value: string) => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState(initialName);
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await onSave(name.trim(), value);
      toast.success(`${name.trim()} saved`);
      setOpen(false);
      setName(initialName);
      setValue("");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Save failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => { setOpen(o); if (o) setName(initialName); }}>
      <DialogTrigger
        render={
          initialName ? (
            <Button variant="link" size="sm">Replace</Button>
          ) : (
            <Button size="sm" className="rounded-full">
              <Plus className="h-4 w-4" strokeWidth={1.5} /> {action}
            </Button>
          )
        }
      />
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-display text-xl">{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="k">Name</Label>
            <Input id="k" placeholder="APP_DEBUG" className="font-mono" value={name} onChange={(e) => setName(e.target.value)} required disabled={initialName !== ""} />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="v">Value</Label>
            <Input id="v" type="password" placeholder="stored encrypted" value={value} onChange={(e) => setValue(e.target.value)} required />
          </div>
          <DialogFooter>
            <Button type="submit" disabled={busy} className="rounded-full">
              {busy ? "Saving…" : "Save variable"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export default function EnvPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const { me } = useAuth();
  const [vars, setVars] = useState<EnvVar[] | null>(null);
  const [services, setServices] = useState<Service[]>([]);
  const [groups, setGroups] = useState<SecretGroupDetail[]>([]);

  function load() {
    if (!project) return;
    api.env(project.id).then(setVars).catch(() => {});
    api.services(project.id).then(setServices).catch(() => {});
  }

  useEffect(load, [project]);

  useEffect(() => {
    if (!project || me?.role !== "admin") return;
    let live = true;
    api
      .groups()
      .then((gs) => Promise.all(gs.map((g) => api.group(g.id))))
      .then((details) => live && setGroups(details.filter((g) => g.projects.includes(project.id))))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [project, me]);

  async function save(name: string, value: string) {
    if (!project) return;
    await api.setEnv(project.id, name, value);
    load();
  }

  async function remove(name: string) {
    if (!project) return;
    if (!confirm(`Delete ${name}? It disappears on the next deploy.`)) return;
    try {
      await api.deleteEnv(project.id, name);
      toast.success(`${name} deleted`);
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Delete failed");
    }
  }

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;

  return (
    <>
      <SectionCard
        title="Environment variables"
        sub="values are write-only · the API never returns them"
        right={<VarDialog title="Add variable" description="Takes effect on the next deploy." action="Add variable" onSave={save} />}
      >
        <div className="overflow-x-auto">
          <Table className="min-w-[560px]">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Source</TableHead>
                <TableHead>Updated</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(vars ?? []).map((e) => (
                <TableRow key={e.name}>
                  <TableCell className="font-mono text-[13px]">{e.name}</TableCell>
                  <TableCell>
                    <Badge variant="secondary" className="rounded-full font-normal">project</Badge>
                  </TableCell>
                  <TableCell className="text-muted-foreground">{timeAgo(e.updated_at)}</TableCell>
                  <TableCell className="text-right">
                    <VarDialog title={`Replace ${e.name}`} description="Takes effect on the next deploy." action="Replace" initialName={e.name} onSave={save} />
                    <Button variant="link" size="sm" className="text-destructive" onClick={() => void remove(e.name)}>
                      Delete
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
              {groups.flatMap((g) =>
                g.vars.map((v) => (
                  <TableRow key={`${g.name}:${v.name}`}>
                    <TableCell className="font-mono text-[13px]">{v.name}</TableCell>
                    <TableCell>
                      <Badge variant="secondary" className="rounded-full font-normal">{g.name}</Badge>
                    </TableCell>
                    <TableCell className="text-muted-foreground">{timeAgo(v.updated_at)}</TableCell>
                    <TableCell className="text-right text-muted-foreground text-[13px]">managed in Vault</TableCell>
                  </TableRow>
                ))
              )}
              {services.flatMap((s) =>
                (SERVICE_VARS[s.engine] ?? []).map((n) => (
                  <TableRow key={`${s.engine}:${n}`}>
                    <TableCell className="font-mono text-[13px]">{n}</TableCell>
                    <TableCell>
                      <Badge variant="secondary" className="rounded-full font-normal">data service</Badge>
                    </TableCell>
                    <TableCell className="text-muted-foreground">on every deploy</TableCell>
                    <TableCell className="text-right" />
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </div>
        {vars && vars.length === 0 && groups.length === 0 && services.length === 0 && (
          <p className="mt-3 text-[13px] text-muted-foreground">No variables yet.</p>
        )}
      </SectionCard>
      <SectionCard title="Resolution order" sub="what wins when a name appears twice">
        <ol className="list-decimal space-y-1 pl-5 text-sm">
          <li>Project variables</li>
          <li>Groups attached later beat groups attached earlier</li>
          <li>Data-service injection comes last</li>
        </ol>
      </SectionCard>
    </>
  );
}
