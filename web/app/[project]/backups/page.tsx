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
import { StatusDot } from "@/components/status";
import { ApiError, api, formatBytes, timeAgo, type Backup } from "@/lib/api";
import { useProject } from "@/lib/projects";

function RestoreDialog({ backup, onDone }: { backup: Backup; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [database, setDatabase] = useState("");
  const [busy, setBusy] = useState(false);
  const isVolume = backup.kind === "volume";

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!isVolume && !confirm(isVolume ? "Restore these files into the live deployment?" : database ? `Restore into NEW database "${database}"?` : "Restore into the ORIGINAL database, overwriting it?")) return;
    setBusy(true);
    try {
      await api.restoreBackup(backup.id, database.trim());
      toast.success(`Backup #${backup.id} restored`);
      setOpen(false);
      onDone();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Restore failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button variant="link" size="sm">Restore</Button>} />
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-display text-xl">Restore #{backup.id}</DialogTitle>
          <DialogDescription>
            {isVolume ? "Files land back in the live deployment." : "Empty restores into the original database; a name creates a scratch one."}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          {!isVolume && (
            <div className="flex flex-col gap-2">
              <Label htmlFor="db">Target database (empty = original)</Label>
              <Input id="db" className="font-mono" placeholder="scratch_check" value={database} onChange={(e) => setDatabase(e.target.value)} />
            </div>
          )}
          <DialogFooter>
            <Button type="submit" disabled={busy} className="rounded-full">
              {busy ? "Restoring…" : "Restore"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export default function BackupsPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const [backups, setBackups] = useState<Backup[] | null>(null);
  const [running, setRunning] = useState(false);

  function load() {
    if (!project) return;
    api.backups(project.id).then(setBackups).catch(() => {});
  }

  useEffect(load, [project]);

  useEffect(() => {
    if (!backups?.some((b) => b.status === "running")) return;
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  });

  async function runNow() {
    if (!project) return;
    setRunning(true);
    try {
      await api.runBackup(project.id);
      toast.success("Backup started");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Backup failed");
    } finally {
      setRunning(false);
    }
  }

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;

  return (
    <SectionCard
      title="Backups"
      sub={`encrypted on the server · ${project.backup_keep_daily} daily + ${project.backup_keep_weekly} weekly · ${project.backup_schedule}`}
      right={
        <Button size="sm" className="rounded-full" disabled={running} onClick={() => void runNow()}>
          {running ? "Starting…" : "Run backup now"}
        </Button>
      }
    >
      <div className="overflow-x-auto">
        <Table className="min-w-[620px]">
          <TableHeader>
            <TableRow>
              <TableHead>Status</TableHead>
              <TableHead>Backup</TableHead>
              <TableHead>Kind</TableHead>
              <TableHead>When</TableHead>
              <TableHead>Size</TableHead>
              <TableHead>Checksum</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {(backups ?? []).map((b) => (
              <TableRow key={b.id}>
                <TableCell>
                  <span className="inline-flex items-center gap-1.5 text-[13px]">
                    <StatusDot status={b.status === "success" ? "ready" : b.status === "running" ? "building" : "failed"} pulse />
                    {b.status}
                  </span>
                </TableCell>
                <TableCell className="font-mono text-[13px]">#{b.id}</TableCell>
                <TableCell className="font-mono text-[13px]">{b.kind}</TableCell>
                <TableCell className="text-muted-foreground">{timeAgo(b.created_at)}</TableCell>
                <TableCell className="font-mono text-[13px]">{formatBytes(b.size_bytes)}</TableCell>
                <TableCell className="font-mono text-[13px]" title={b.error || b.checksum}>
                  {b.checksum ? `${b.checksum.slice(0, 12)}…` : b.error ? "error" : "—"}
                </TableCell>
                <TableCell className="text-right">
                  {b.status === "success" && <RestoreDialog backup={b} onDone={load} />}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      {backups && backups.length === 0 && (
        <p className="mt-3 text-[13px] text-muted-foreground">No backups yet. Run one, or wait for the nightly schedule.</p>
      )}
      <p className="mt-3 text-[13px] text-muted-foreground">
        Restore targets the original database or a scratch one. A scratch restore is how backups get tested.
      </p>
    </SectionCard>
  );
}
