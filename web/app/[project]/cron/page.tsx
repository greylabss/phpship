import { notFound } from "next/navigation";
import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cronJobs, projects } from "@/lib/mock";
import { SectionCard } from "@/components/blocks";
import { Plus } from "lucide-react";

export default async function CronPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  if (!projects.some((p) => p.slug === slug)) notFound();

  return (
    <SectionCard
      title="Cron jobs and workers"
      sub="runs use the production image, never the web container"
      right={
        <Button size="sm" className="rounded-full">
          <Plus className="h-4 w-4" strokeWidth={1.5} /> Add job
        </Button>
      }
    >
      <div className="overflow-x-auto">
        <Table className="min-w-[560px]">
          <TableHeader>
            <TableRow>
              <TableHead>Command</TableHead>
              <TableHead>Schedule</TableHead>
              <TableHead>Last exit</TableHead>
              <TableHead>Last duration</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {cronJobs.map((j) => (
              <TableRow key={j.name}>
                <TableCell className="font-mono text-[13px]">{j.name}</TableCell>
                <TableCell className="font-mono text-[13px]">{j.schedule}</TableCell>
                <TableCell className="font-mono text-[13px]">{j.lastExit}</TableCell>
                <TableCell className="font-mono text-[13px]">{j.lastDuration}</TableCell>
                <TableCell className="text-right">
                  <Button variant="link" size="sm">
                    Run now
                  </Button>
                  <Button variant="link" size="sm">
                    Runs
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
    </SectionCard>
  );
}
