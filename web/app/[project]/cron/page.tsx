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
import { LogBlock, SectionCard } from "@/components/blocks";
import { ApiError, api, formatDuration, timeAgo, type CronJob, type CronRun, type Worker } from "@/lib/api";
import { useProject } from "@/lib/projects";
import { Plus } from "lucide-react";

function AddJobDialog({ projectId, onDone }: { projectId: number; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [schedule, setSchedule] = useState("*/5 * * * *");
  const [command, setCommand] = useState("php artisan schedule:run");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await api.createCron(projectId, name.trim() || command.trim(), schedule.trim(), command.trim());
      toast.success("Job created");
      setOpen(false);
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
          <Button size="sm" className="rounded-full">
            <Plus className="h-4 w-4" strokeWidth={1.5} /> Add job
          </Button>
        }
      />
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-display text-xl">Add job</DialogTitle>
          <DialogDescription>Runs from the production image on its schedule.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="jname">Name</Label>
            <Input id="jname" value={name} onChange={(e) => setName(e.target.value)} placeholder="defaults to the command" />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="jsched">Schedule (cron)</Label>
            <Input id="jsched" className="font-mono" value={schedule} onChange={(e) => setSchedule(e.target.value)} required />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="jcmd">Command</Label>
            <Input id="jcmd" className="font-mono" value={command} onChange={(e) => setCommand(e.target.value)} required />
          </div>
          <DialogFooter>
            <Button type="submit" disabled={busy} className="rounded-full">
              {busy ? "Creating…" : "Create job"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function RunsDialog({ projectId, job }: { projectId: number; job: CronJob }) {
  const [open, setOpen] = useState(false);
  const [runs, setRuns] = useState<CronRun[] | null>(null);

  useEffect(() => {
    if (!open) return;
    api.cronRuns(projectId, job.id).then(setRuns).catch(() => setRuns([]));
  }, [open, projectId, job.id]);

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger render={<Button variant="link" size="sm">Runs</Button>} />
      <DialogContent className="max-w-2xl">
        <DialogHeader>
          <DialogTitle className="font-display text-xl">Recent runs</DialogTitle>
          <DialogDescription className="font-mono text-xs">{job.command}</DialogDescription>
        </DialogHeader>
        {!runs && <p className="text-sm text-muted-foreground">Loading…</p>}
        {runs && runs.length === 0 && <p className="text-sm text-muted-foreground">No runs yet.</p>}
        <div className="flex max-h-[50vh] flex-col gap-3 overflow-y-auto">
          {runs?.map((r) => (
            <div key={r.id} className="rounded-xl border border-border p-3">
              <p className="font-mono text-xs text-muted-foreground">
                {timeAgo(r.started_at)} · exit {r.exit_code} · {formatDuration(r.duration_ms)} · {r.status}
              </p>
              {r.output && <LogBlock className="mt-2" log={r.output.slice(-2000)} />}
            </div>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}

export default function CronPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const [jobs, setJobs] = useState<CronJob[] | null>(null);
  const [worker, setWorker] = useState<Worker | null>(null);
  const [workerCmd, setWorkerCmd] = useState("");
  const [busy, setBusy] = useState(false);

  function load() {
    if (!project) return;
    api.cron(project.id).then(setJobs).catch(() => {});
    api.worker(project.id).then(setWorker).catch(() => setWorker(null));
  }

  useEffect(load, [project]);

  async function trigger(job: CronJob) {
    if (!project) return;
    try {
      await api.triggerCron(project.id, job.id);
      toast.success(`Triggered ${job.name}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Trigger failed");
    }
  }

  async function remove(job: CronJob) {
    if (!project) return;
    if (!confirm(`Delete job "${job.name}"?`)) return;
    try {
      await api.deleteCron(project.id, job.id);
      toast.success("Job deleted");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Delete failed");
    }
  }

  async function saveWorker() {
    if (!project) return;
    setBusy(true);
    try {
      await api.setWorker(project.id, workerCmd.trim());
      toast.success("Worker saved — it restarts from the production image");
      setWorkerCmd("");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Save failed");
    } finally {
      setBusy(false);
    }
  }

  async function removeWorker() {
    if (!project) return;
    if (!confirm("Remove the worker?")) return;
    try {
      await api.deleteWorker(project.id);
      toast.success("Worker removed");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Remove failed");
    }
  }

  if (!project) return <p className="text-sm text-muted-foreground">Loading…</p>;

  return (
    <>
      <SectionCard
        title="Cron jobs and workers"
        sub="runs use the production image, never the web container"
        right={<AddJobDialog projectId={project.id} onDone={load} />}
      >
        <div className="overflow-x-auto">
          <Table className="min-w-[560px]">
            <TableHeader>
              <TableRow>
                <TableHead>Command</TableHead>
                <TableHead>Schedule</TableHead>
                <TableHead>Enabled</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {(jobs ?? []).map((j) => (
                <TableRow key={j.id}>
                  <TableCell className="font-mono text-[13px]">{j.command}</TableCell>
                  <TableCell className="font-mono text-[13px]">{j.schedule}</TableCell>
                  <TableCell className="font-mono text-[13px]">{j.enabled ? "yes" : "no"}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="link" size="sm" onClick={() => void trigger(j)}>
                      Run now
                    </Button>
                    <RunsDialog projectId={project.id} job={j} />
                    <Button variant="link" size="sm" className="text-destructive" onClick={() => void remove(j)}>
                      Delete
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
        {jobs && jobs.length === 0 && <p className="mt-3 text-[13px] text-muted-foreground">No jobs yet.</p>}
      </SectionCard>
      <SectionCard title="Worker" sub="one long-running command, replaced on every deploy">
        {worker ? (
          <div className="flex flex-wrap items-center gap-3">
            <code className="font-mono text-[13px]">{worker.command}</code>
            <span className="text-[13px] text-muted-foreground">{worker.enabled ? "enabled" : "disabled"}</span>
            <Button variant="secondary" size="sm" className="rounded-full text-destructive" onClick={() => void removeWorker()}>
              Remove worker
            </Button>
          </div>
        ) : (
          <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
            <div className="flex flex-1 flex-col gap-2">
              <Label htmlFor="wcmd">Command</Label>
              <Input
                id="wcmd"
                className="font-mono"
                placeholder="php artisan queue:work"
                value={workerCmd}
                onChange={(e) => setWorkerCmd(e.target.value)}
              />
            </div>
            <Button className="rounded-full" disabled={busy || !workerCmd.trim()} onClick={() => void saveWorker()}>
              {busy ? "Saving…" : "Set worker"}
            </Button>
          </div>
        )}
      </SectionCard>
    </>
  );
}
