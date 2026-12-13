"use client";

import Link from "next/link";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { formatDuration, shortSha, timeAgo, type Deployment } from "@/lib/api";
import { StatusBadge } from "@/components/status";

export function DeployTable({
  slug,
  rows,
  onPromote,
}: {
  slug: string;
  rows: Deployment[];
  onPromote?: (d: Deployment) => void;
}) {
  if (rows.length === 0) {
    return <p className="text-sm text-muted-foreground">No deployments yet. Push to the branch or deploy from here.</p>;
  }
  return (
    <div className="overflow-x-auto">
      <Table className="min-w-[640px]">
        <TableHeader>
          <TableRow>
            <TableHead>Status</TableHead>
            <TableHead>SHA</TableHead>
            <TableHead>Branch</TableHead>
            <TableHead>Time</TableHead>
            <TableHead>Duration</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((d) => (
            <TableRow key={d.id}>
              <TableCell>
                <StatusBadge status={d.status} />
              </TableCell>
              <TableCell className="font-mono text-[13px]">
                <Link href={`/${slug}/deployments/${d.sha}`} className="underline decoration-border underline-offset-4">
                  {shortSha(d.sha)}
                </Link>
                {d.production && <span className="ml-2 text-xs text-muted-foreground">prod</span>}
              </TableCell>
              <TableCell>{d.branch}</TableCell>
              <TableCell className="text-muted-foreground">{timeAgo(d.created_at)}</TableCell>
              <TableCell className="font-mono text-[13px]">{formatDuration(d.duration_ms)}</TableCell>
              <TableCell>
                <div className="flex justify-end gap-4 text-[13px] font-medium">
                  <Link href={`/${slug}/logs?dep=${d.id}`} className="underline underline-offset-4">
                    Logs
                  </Link>
                  {d.status === "ready" && !d.production && onPromote && (
                    <button onClick={() => onPromote(d)} className="underline underline-offset-4">
                      Promote
                    </button>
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
