import { notFound } from "next/navigation";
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
import { envVars, projects } from "@/lib/mock";
import { SectionCard } from "@/components/blocks";
import { Badge } from "@/components/ui/badge";
import { Plus } from "lucide-react";

export default async function EnvPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  if (!projects.some((p) => p.slug === slug)) notFound();

  return (
    <>
      <SectionCard
        title="Environment variables"
        sub="values are write-only · the API never returns them"
        right={
          <Dialog>
            <DialogTrigger
              render={
                <Button size="sm" className="rounded-full">
                  <Plus className="h-4 w-4" strokeWidth={1.5} /> Add variable
                </Button>
              }
            />
            <DialogContent>
              <DialogHeader>
                <DialogTitle className="font-display text-xl">Add variable</DialogTitle>
                <DialogDescription>Takes effect on the next deploy.</DialogDescription>
              </DialogHeader>
              <div className="flex flex-col gap-4">
                <div className="flex flex-col gap-2">
                  <Label htmlFor="k">Name</Label>
                  <Input id="k" placeholder="APP_DEBUG" className="font-mono" />
                </div>
                <div className="flex flex-col gap-2">
                  <Label htmlFor="v">Value</Label>
                  <Input id="v" type="password" placeholder="stored encrypted" />
                </div>
              </div>
              <DialogFooter>
                <Button className="rounded-full">Save variable</Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        }
      >
        <div className="overflow-x-auto">
          <Table className="min-w-[560px]">
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Source</TableHead>
                <TableHead>Updated</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {envVars.map((e) => (
                <TableRow key={e.name}>
                  <TableCell className="font-mono text-[13px]">{e.name}</TableCell>
                  <TableCell>
                    <Badge variant="secondary" className="rounded-full font-normal">
                      {e.source}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-muted-foreground">{e.updated}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="link" size="sm">
                      Replace
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      </SectionCard>
      <SectionCard
        title="Resolution order"
        sub="what wins when a name appears twice"
      >
        <ol className="list-decimal space-y-1 pl-5 text-sm">
          <li>Project variables</li>
          <li>Groups attached later beat groups attached earlier</li>
          <li>Data-service injection comes last</li>
        </ol>
      </SectionCard>
    </>
  );
}
