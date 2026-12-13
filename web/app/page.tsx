"use client";

import { useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { AppShell } from "@/components/app-shell";
import { StatusDot } from "@/components/status";
import { RequireAuth, useAuth } from "@/lib/auth";
import { ApiError, api, shortSha, type Deployment } from "@/lib/api";
import { appUrl, useMeta, useProjects } from "@/lib/projects";
import { ArrowUpRight, Plus } from "lucide-react";
import { useEffect } from "react";

function NewProjectDialog({ onCreated }: { onCreated: (slug: string) => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [repo, setRepo] = useState("");
  const [branch, setBranch] = useState("main");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const p = await api.createProject(name.trim(), repo.trim(), branch.trim() || "main");
      toast.success(`Project ${p.slug} connected`);
      setOpen(false);
      setName("");
      setRepo("");
      setBranch("main");
      onCreated(p.slug);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Could not create project");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger
        render={
          <Button className="rounded-full">
            <Plus className="h-4 w-4" strokeWidth={1.5} /> New project
          </Button>
        }
      />
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="font-display text-xl">New project</DialogTitle>
          <DialogDescription>Connect a GitHub repo. Deploys start on push to the production branch.</DialogDescription>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="name">Name</Label>
            <Input id="name" placeholder="store" value={name} onChange={(e) => setName(e.target.value)} required />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="repo">Repository</Label>
            <Input
              id="repo"
              placeholder="https://github.com/acme/store.git"
              className="font-mono text-xs"
              value={repo}
              onChange={(e) => setRepo(e.target.value)}
              required
            />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="branch">Production branch</Label>
            <Input id="branch" value={branch} onChange={(e) => setBranch(e.target.value)} />
          </div>
          <DialogFooter>
            <Button type="submit" disabled={busy} className="rounded-full">
              {busy ? "Connecting…" : "Connect repo"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ProjectsBody() {
  const { projects, error, refresh } = useProjects();
  const { me } = useAuth();
  const domain = useMeta();
  const router = useRouter();
  const [deploys, setDeploys] = useState<Record<number, Deployment[]>>({});

  useEffect(() => {
    if (!projects) return;
    let live = true;
    Promise.all(projects.map((p) => api.deployments(p.id).then((d) => [p.id, d] as const)))
      .then((pairs) => {
        if (!live) return;
        setDeploys(Object.fromEntries(pairs));
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [projects]);

  const healthy = projects?.length ?? 0;

  return (
    <AppShell
      pathname="/"
      context="All Projects"
      contextSub={projects ? `${healthy} project${healthy === 1 ? "" : "s"}` : "…"}
      actions={me?.role === "admin" ? <NewProjectDialog onCreated={(slug) => { refresh(); router.push(`/${slug}`); }} /> : null}
    >
      {error && <p className="text-sm text-destructive">{error}</p>}
      {!projects && !error && <p className="text-sm text-muted-foreground">Loading projects…</p>}
      {projects && projects.length === 0 && (
        <Card>
          <CardHeader>
            <CardTitle className="font-display text-xl">No projects yet</CardTitle>
            <CardDescription>
              {me?.role === "admin" ? "Connect a repo to ship your first deploy." : "Ask your admin to grant you a project."}
            </CardDescription>
          </CardHeader>
        </Card>
      )}
      <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
        {projects?.map((p) => {
          const rows = deploys[p.id] ?? [];
          const prod = rows.find((d) => d.production);
          const week = rows.filter((d) => Date.now() - new Date(d.created_at).getTime() < 7 * 86400_000).length;
          return (
            <Link key={p.slug} href={`/${p.slug}`}>
              <Card className="transition-colors hover:border-ring">
                <CardHeader>
                  <div className="flex items-center gap-2.5">
                    <StatusDot status={prod ? "ready" : "queued"} />
                    <CardTitle className="font-display text-2xl">{p.name}</CardTitle>
                    {p.needs_redeploy && (
                      <Badge variant="secondary" className="rounded-full font-normal">
                        needs redeploy
                      </Badge>
                    )}
                  </div>
                  <CardDescription className="font-mono text-xs">{appUrl(p.slug, domain)}</CardDescription>
                </CardHeader>
                <CardContent className="flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-muted-foreground">
                  <span>
                    Branch <span className="font-medium text-foreground">{p.branch}</span>
                  </span>
                  <span>
                    Production{" "}
                    <span className="font-mono text-foreground">{p.prod_sha ? shortSha(p.prod_sha) : "—"}</span>
                  </span>
                  <span>
                    Deploys this week <span className="font-medium text-foreground">{week}</span>
                  </span>
                </CardContent>
                <CardFooter className="text-sm font-medium">
                  Open dashboard <ArrowUpRight className="ml-1 h-4 w-4" strokeWidth={1.5} />
                </CardFooter>
              </Card>
            </Link>
          );
        })}
      </div>
    </AppShell>
  );
}

export default function ProjectsPage() {
  return (
    <RequireAuth>
      <ProjectsBody />
    </RequireAuth>
  );
}
