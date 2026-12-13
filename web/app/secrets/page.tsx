import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { secretGroups } from "@/lib/mock";
import { AppShell } from "@/components/app-shell";
import { SectionCard } from "@/components/blocks";
import { Plus } from "lucide-react";

export default function SecretsPage() {
  return (
    <AppShell
      pathname="/secrets"
      context="All Projects"
      contextSub="Vault · admin only"
      actions={
        <Button className="rounded-full">
          <Plus className="h-4 w-4" strokeWidth={1.5} /> New group
        </Button>
      }
    >
      <SectionCard title="Groups" sub="attach a group to any project instead of copying values">
        <div className="overflow-x-auto">
          <Table className="min-w-[560px]">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Variables</TableHead>
                <TableHead>Projects</TableHead>
                <TableHead>Updated</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {secretGroups.map((g) => (
                <TableRow key={g.name}>
                  <TableCell className="font-mono text-[13px]">{g.name}</TableCell>
                  <TableCell>{g.vars}</TableCell>
                  <TableCell>{g.projects}</TableCell>
                  <TableCell className="text-muted-foreground">{g.updated}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="link" size="sm">
                      Attach
                    </Button>
                    <Button variant="link" size="sm">
                      Redeploy all
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      </SectionCard>
      <SectionCard title="Audit log" sub="every create, change, attach and detach">
        <div className="flex flex-col gap-2 font-mono text-xs">
          <p>Dec 10 · admin attached stripe-keys to acme</p>
          <p>Dec 6 · admin replaced MAIL_PASSWORD in mail-smtp</p>
          <p>Dec 6 · admin created mail-smtp</p>
        </div>
      </SectionCard>
    </AppShell>
  );
}
