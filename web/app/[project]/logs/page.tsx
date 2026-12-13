"use client";

import { useEffect, useState } from "react";
import { useParams, useSearchParams } from "next/navigation";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { LogBlock, SectionCard } from "@/components/blocks";
import { api, shortSha, type Deployment } from "@/lib/api";
import { useProject } from "@/lib/projects";

export default function LogsPage() {
  const { project: slug } = useParams<{ project: string }>();
  const search = useSearchParams();
  const { project } = useProject(slug);
  const [rows, setRows] = useState<Deployment[]>([]);
  const [depId, setDepId] = useState<string>("");
  const [kind, setKind] = useState<"build" | "runtime">("build");
  const [following, setFollowing] = useState(false);
  const [log, setLog] = useState("Loading…");

  useEffect(() => {
    if (!project) return;
    api.deployments(project.id).then(setRows).catch(() => {});
  }, [project]);

  useEffect(() => {
    const q = search.get("dep");
    if (q) setDepId(q);
  }, [search]);

  useEffect(() => {
    if (!rows.length && !depId) return;
    if (!depId && rows.length) setDepId(String(rows[0].id));
  }, [rows, depId]);

  useEffect(() => {
    if (!project || !depId) return;
    let live = true;
    let timer: ReturnType<typeof setInterval> | undefined;
    const load = () =>
      api
        .deploymentLogs(project.id, Number(depId), kind, 2000)
        .then((t) => live && setLog(t || "(no output)"))
        .catch(() => live && setLog("(log unavailable)"));
    load();
    if (following) timer = setInterval(load, 3000);
    return () => {
      live = false;
      if (timer) clearInterval(timer);
    };
  }, [project, depId, kind, following]);

  return (
    <SectionCard
      title="Logs"
      sub="build output streams here while a deploy runs"
      right={
        <div className="flex gap-2">
          <Select value={kind} onValueChange={(v) => setKind((v ?? "build") as "build" | "runtime")}>
            <SelectTrigger className="h-9 w-[130px] rounded-xl text-[13px]">
              <SelectValue placeholder="Kind" />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="build">Build</SelectItem>
              <SelectItem value="runtime">Runtime</SelectItem>
            </SelectContent>
          </Select>
          <Select value={depId} onValueChange={(v) => setDepId(v ?? "")}>
            <SelectTrigger className="h-9 w-[200px] rounded-xl text-[13px]">
              <SelectValue placeholder="Deployment" />
            </SelectTrigger>
            <SelectContent>
              {rows.map((d) => (
                <SelectItem key={d.id} value={String(d.id)} className="font-mono text-xs">
                  #{d.id} {shortSha(d.sha)} · {d.status}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button
            variant={following ? "default" : "secondary"}
            size="sm"
            className="rounded-full"
            onClick={() => setFollowing((f) => !f)}
          >
            {following ? "Following…" : "Follow"}
          </Button>
        </div>
      }
    >
      <LogBlock log={log} />
      <p className="mt-3 text-[13px] text-muted-foreground">
        {following ? "Refreshing every few seconds." : "Follow streams new lines without reloading."}
      </p>
    </SectionCard>
  );
}
