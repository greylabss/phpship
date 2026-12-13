import { notFound } from "next/navigation";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { deployments, buildLog, projects } from "@/lib/mock";
import { LogBlock, SectionCard } from "@/components/blocks";

export default async function LogsPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  if (!projects.some((p) => p.slug === slug)) notFound();
  const rows = deployments[slug] ?? [];

  return (
    <SectionCard
      title="Logs"
      sub="build output streams here while a deploy runs"
      right={
        <div className="flex gap-2">
          <Select defaultValue={rows[0]?.sha}>
            <SelectTrigger className="h-9 w-[160px] rounded-xl text-[13px]">
              <SelectValue placeholder="Deployment" />
            </SelectTrigger>
            <SelectContent>
              {rows.map((d) => (
                <SelectItem key={d.sha} value={d.sha} className="font-mono text-xs">
                  {d.sha} · {d.status}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button variant="secondary" size="sm" className="rounded-full">
            Follow
          </Button>
        </div>
      }
    >
      <LogBlock log={buildLog} />
      <p className="mt-3 text-[13px] text-muted-foreground">
        Showing the finished build. When a deploy runs, new lines appear here without reloading.
      </p>
    </SectionCard>
  );
}
