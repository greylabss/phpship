import { notFound } from "next/navigation";
import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { backups, projects } from "@/lib/mock";
import { SectionCard } from "@/components/blocks";
import { StatusDot } from "@/components/status";

export default async function BackupsPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  if (!projects.some((p) => p.slug === slug)) notFound();

  return (
    <SectionCard
      title="Backups"
      sub="nightly to your R2 bucket · encrypted on the server · 7 daily + 4 weekly"
      right={
        <Button size="sm" className="rounded-full">
          Run backup now
        </Button>
      }
    >
      <div className="overflow-x-auto">
        <Table className="min-w-[620px]">
          <TableHeader>
            <TableRow>
              <TableHead>Status</TableHead>
              <TableHead>Backup</TableHead>
              <TableHead>When</TableHead>
              <TableHead>Size</TableHead>
              <TableHead>Checksum</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {backups.map((b) => (
              <TableRow key={b.id}>
                <TableCell>
                  <span className="inline-flex items-center gap-1.5 text-[13px]">
                    <StatusDot status={b.status === "ok" ? "ready" : "failed"} />
                    {b.status === "ok" ? "ok" : "failed"}
                  </span>
                </TableCell>
                <TableCell className="font-mono text-[13px]">{b.id}</TableCell>
                <TableCell className="text-muted-foreground">{b.when}</TableCell>
                <TableCell className="font-mono text-[13px]">{b.size}</TableCell>
                <TableCell className="font-mono text-[13px]">{b.checksum}</TableCell>
                <TableCell className="text-right">
                  <Button variant="link" size="sm">
                    Restore
                  </Button>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </div>
      <p className="mt-3 text-[13px] text-muted-foreground">
        Restore targets the original database or a scratch one. A scratch restore is how backups get tested.
      </p>
    </SectionCard>
  );
}
