"use client";

import { useEffect, useState } from "react";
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
import { AppShell } from "@/components/app-shell";
import { SectionCard } from "@/components/blocks";
import { RequireAuth } from "@/lib/auth";
import { ApiError, api, timeAgo, type AuditEntry, type Project, type SecretGroupDetail } from "@/lib/api";
import { Plus } from "lucide-react";

function GroupDialog({ group, projects, onDone }: { group: SecretGroupDetail; projects: Project[]; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [detail, setDetail] = useState(group);
  const [name, setName] = useState("");
  const [value, setValue] = useState("");
  const [attach, setAttach] = useState("");
  const byId = Object.fromEntries(projects.map((p) => [p.id, p]));

  function refresh() {
    api.group(group.id).then(setDetail).catch(() => {});
  }

  async function saveVar(e: React.FormEvent) {
    e.preventDefault();
    try {
      await api.setGroupVar(group.id, name.trim(), value);
      toast.success(`${name.trim()} saved`);
      setName("");
      setValue("");
      refresh();
      onDone();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Save failed");
    }
  }

  async function dropVar(v: string) {
    try {
      await api.deleteGroupVar(group.id, v);
      toast.success(`${v} deleted`);
      refresh();
      onDone();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Delete failed");
    }
  }

  async function attachProject(e: React.FormEvent) {
    e.preventDefault();
    const p = projects.find((x) => x.slug === attach.trim());
    if (!p) {
      toast.error("No project with that slug");
      return;
    }
    try {
      await api.attachGroup(group.id, p.id);
      toast.success(`Attached to ${p.slug}`);
      setAttach("");
      refresh();
      onDone();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Attach failed");
    }
  }

  async function detach(pid: number) {
    try {
      await api.detachGroup(group.id, pid);
      toast.success("Detached");
      refresh();
      onDone();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Detach failed");
    }
  }

  return (
    <Dialog open={open} onOpenChange={(o) => { setOpen(o); if (o) refresh(); }}>
      <DialogTrigger render={<Button variant="link" size="sm" className="font-mono">{detail.name}</Button>} />
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle className="font-display text-xl">{detail.name}</DialogTitle>
          <DialogDescription>{detail.description || "Values are write-only."}</DialogDescription>
        </DialogHeader>
        <h3 className="text-sm font-medium">Variables</h3>
        <div className="flex flex-col gap-1.5">
          {detail.vars.map((v) => (
            <div key={v.name} className="flex items-center gap-2 font-mono text-[13px]">
              <span className="flex-1">{v.name}</span>
              <span className="text-xs text-muted-foreground">{timeAgo(v.updated_at)}</span>
              <Button variant="link" size="sm" className="text-destructive" onClick={() => void dropVar(v.name)}>
                Delete
              </Button>
            </div>
          ))}
          {detail.vars.length === 0 && <p className="text-[13px] text-muted-foreground">No variables yet.</p>}
        </div>
        <form onSubmit={saveVar} className="flex gap-2">
          <Input placeholder="NAME" className="font-mono" value={name} onChange={(e) => setName(e.target.value)} required />
          <Input placeholder="value" type="password" value={value} onChange={(e) => setValue(e.target.value)} required />
          <Button type="submit" size="sm" className="shrink-0 rounded-full">Save</Button>
        </form>
        <h3 className="mt-2 text-sm font-medium">Attached projects</h3>
        <div className="flex flex-col gap-1.5">
          {detail.projects.map((pid) => (
            <div key={pid} className="flex items-center gap-2 font-mono text-[13px]">
              <span className="flex-1">{byId[pid]?.slug ?? `#${pid}`}</span>
              <Button variant="link" size="sm" className="text-destructive" onClick={() => void detach(pid)}>
                Detach
              </Button>
            </div>
          ))}
          {detail.projects.length === 0 && <p className="text-[13px] text-muted-foreground">Attached nowhere.</p>}
        </div>
        <form onSubmit={attachProject} className="flex gap-2">
          <Input placeholder="project slug" className="font-mono" value={attach} onChange={(e) => setAttach(e.target.value)} required />
          <Button type="submit" size="sm" className="shrink-0 rounded-full">Attach</Button>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function NewGroupDialog({ onDone }: { onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await api.createGroup(name.trim(), description.trim());
      toast.success(`Group ${name.trim()} created`);
      setOpen(false);
      setName("");
      setDescription("");
      onDone();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Create failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={
          <Button className="rounded-full">
            <Plus className="h-4 w-4" strokeWidth={1.5} /> New group
          </Button>
        }
      />
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-display text-xl">New group</DialogTitle>
          <DialogDescription>Attach it to projects instead of copying values.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="gname">Name</Label>
            <Input id="gname" className="font-mono" value={name} onChange={(e) => setName(e.target.value)} required />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="gdesc">Description</Label>
            <Input id="gdesc" value={description} onChange={(e) => setDescription(e.target.value)} />
          </div>
          <DialogFooter>
            <Button type="submit" disabled={busy} className="rounded-full">
              {busy ? "Creating…" : "Create group"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function SecretsBody() {
  const [groups, setGroups] = useState<SecretGroupDetail[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [audit, setAudit] = useState<AuditEntry[]>([]);

  function load() {
    api.projects().then(setProjects).catch(() => {});
    api
      .groups()
      .then((gs) => Promise.all(gs.map((g) => api.group(g.id))))
      .then(setGroups)
      .catch(() => {});
    api.audit().then(setAudit).catch(() => {});
  }

  useEffect(load, []);

  async function redeploy(g: SecretGroupDetail) {
    try {
      const res = await api.redeployGroup(g.id) as { started: number[]; skipped: { project_id: number; reason: string }[] };
      toast.success(`Redeploying ${res.started.length} project${res.started.length === 1 ? "" : "s"}`);
      if (res.skipped.length) toast.warning(`${res.skipped.length} skipped`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Redeploy failed");
    }
  }

  async function remove(g: SecretGroupDetail) {
    if (!confirm(`Delete group "${g.name}"? Attached projects lose its variables on their next deploy.`)) return;
    try {
      await api.deleteGroup(g.id);
      toast.success("Group deleted");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Delete failed");
    }
  }

  return (
    <AppShell pathname="/secrets" context="All Projects" contextSub="Vault · admin only" actions={<NewGroupDialog onDone={load} />}>
      <SectionCard title="Groups" sub="attach a group to any project instead of copying values">
        <div className="overflow-x-auto">
          <Table className="min-w-[560px]">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Variables</TableHead>
                <TableHead>Projects</TableHead>
                <TableHead>Updated</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {groups.map((g) => (
                <TableRow key={g.id}>
                  <TableCell>
                    <GroupDialog group={g} projects={projects} onDone={load} />
                  </TableCell>
                  <TableCell>{g.vars.length}</TableCell>
                  <TableCell>{g.projects.length}</TableCell>
                  <TableCell className="text-muted-foreground">{timeAgo(g.created_at)}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="link" size="sm" onClick={() => void redeploy(g)}>
                      Redeploy all
                    </Button>
                    <Button variant="link" size="sm" className="text-destructive" onClick={() => void remove(g)}>
                      Delete
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
        {groups.length === 0 && <p className="mt-3 text-[13px] text-muted-foreground">No groups yet.</p>}
      </SectionCard>
      <SectionCard title="Audit log" sub="every create, change, attach and detach">
        <div className="flex flex-col gap-2 font-mono text-xs">
          {audit.map((a) => (
            <p key={a.id}>
              {timeAgo(a.created_at)} · {a.email} {a.action} {a.detail}
            </p>
          ))}
          {audit.length === 0 && <p className="text-muted-foreground">Nothing recorded yet.</p>}
        </div>
      </SectionCard>
    </AppShell>
  );
}

export default function SecretsPage() {
  return (
    <RequireAuth admin>
      <SecretsBody />
    </RequireAuth>
  );
}
