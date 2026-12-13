"use client";

import { useEffect, useState } from "react";
import { useParams } from "next/navigation";
import { toast } from "sonner";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { DeployTable } from "@/components/deploy-table";
import { SectionCard } from "@/components/blocks";
import { ApiError, api, shortSha, type Deployment } from "@/lib/api";
import { useProject } from "@/lib/projects";

export default function DeploymentsPage() {
  const { project: slug } = useParams<{ project: string }>();
  const { project } = useProject(slug);
  const [rows, setRows] = useState<Deployment[] | null>(null);
  const [filter, setFilter] = useState("");
  const [status, setStatus] = useState("all");

  function load() {
    if (!project) return;
    api.deployments(project.id).then(setRows).catch(() => {});
  }

  useEffect(load, [project]);

  // Live-update while anything is still moving.
  useEffect(() => {
    if (!rows?.some((d) => ["queued", "building", "deploying"].includes(d.status))) return;
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  });

  async function promote(d: Deployment) {
    if (!project) return;
    try {
      await api.rollback(project.id, d.id);
      toast.success(`Deployment ${shortSha(d.sha)} is now production`);
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Promote failed");
    }
  }

  const shown = (rows ?? []).filter(
    (d) =>
      (status === "all" || d.status === status) &&
      (filter === "" || d.sha.includes(filter) || d.branch.includes(filter))
  );

  return (
    <SectionCard title="Deployments" sub={`${shown.length} shown · ${slug}`}>
      <div className="mb-4 flex flex-col gap-2 sm:flex-row">
        <Input
          placeholder="Filter by SHA or branch"
          className="h-10 rounded-xl sm:max-w-xs"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
        <Select value={status} onValueChange={(v) => setStatus(v ?? "all")}>
          <SelectTrigger className="h-10 rounded-xl sm:w-[180px]">
            <SelectValue placeholder="Status" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All statuses</SelectItem>
            <SelectItem value="ready">ready</SelectItem>
            <SelectItem value="building">building</SelectItem>
            <SelectItem value="failed">failed</SelectItem>
          </SelectContent>
        </Select>
      </div>
      {rows === null ? (
        <p className="text-sm text-muted-foreground">Loading…</p>
      ) : (
        <DeployTable slug={slug} rows={shown} onPromote={(d) => void promote(d)} />
      )}
    </SectionCard>
  );
}
