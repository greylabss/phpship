import Link from "next/link";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { Deployment } from "@/lib/mock";
import { StatusBadge } from "@/components/status";

export function DeployTable({ slug, rows }: { slug: string; rows: Deployment[] }) {
  return (
    <div className="overflow-x-auto">
      <Table className="min-w-[640px]">
        <TableHeader>
          <TableRow>
            <TableHead>Status</TableHead>
            <TableHead>SHA</TableHead>
            <TableHead>Branch</TableHead>
            <TableHead>Time</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((d) => (
            <TableRow key={d.sha}>
              <TableCell>
                <StatusBadge status={d.status} />
              </TableCell>
              <TableCell className="font-mono text-[13px]">
                <Link href={`/${slug}/deployments/${d.sha}`} className="underline decoration-border underline-offset-4">
                  {d.sha}
                </Link>
              </TableCell>
              <TableCell>{d.branch}</TableCell>
              <TableCell className="text-muted-foreground">{d.time}</TableCell>
              <TableCell>
                <div className="flex justify-end gap-4 text-[13px] font-medium">
                  <Link href={`/${slug}/logs`} className="underline underline-offset-4">
                    Logs
                  </Link>
                  {d.status === "failed" && (
                    <button className="text-destructive underline underline-offset-4">Roll back</button>
                  )}
                  {d.status === "ready" && !d.production && (
                    <button className="underline underline-offset-4">Promote</button>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </div>
  );
}
