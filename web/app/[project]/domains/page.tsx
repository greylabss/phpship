import { notFound } from "next/navigation";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { projects } from "@/lib/mock";
import { SectionCard } from "@/components/blocks";
import { StatusDot } from "@/components/status";
import { Plus } from "lucide-react";

export default async function DomainsPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  const project = projects.find((p) => p.slug === slug);
  if (!project) notFound();

  return (
    <>
      <SectionCard title="Preview URLs" sub="one per deployment, served by the same router">
        <div className="flex flex-col gap-2 font-mono text-[13px]">
          <div className="flex items-center gap-2.5">
            <StatusDot status="ready" />
            <code>{project.domain} → production</code>
          </div>
          <div className="flex items-center gap-2.5">
            <StatusDot status="building" pulse />
            <code>
              {project.name}--b81e4.{project.domain.split(".").slice(1).join(".")} → building
            </code>
          </div>
        </div>
      </SectionCard>
      <SectionCard
        title="Custom domains"
        sub="point a CNAME at the server · HTTPS is issued on first visit"
        right={
          <Dialog>
            <DialogTrigger
              render={
                <Button size="sm" className="rounded-full">
                  <Plus className="h-4 w-4" strokeWidth={1.5} /> Add domain
                </Button>
              }
            />
            <DialogContent>
              <DialogHeader>
                <DialogTitle className="font-display text-xl">Add domain</DialogTitle>
                <DialogDescription>CNAME it at the server first, then add it here.</DialogDescription>
              </DialogHeader>
              <div className="flex flex-col gap-2">
                <Label htmlFor="domain">Domain</Label>
                <Input id="domain" placeholder="app.example.com" className="font-mono" />
              </div>
              <DialogFooter>
                <Button className="rounded-full">Add domain</Button>
              </DialogFooter>
            </DialogContent>
          </Dialog>
        }
      >
        <div className="flex flex-col items-start gap-3 sm:flex-row sm:items-center">
          <p className="text-sm text-muted-foreground">
            No custom domains yet. The platform answers Caddy&apos;s hostname check, so no DNS provider API is
            needed.
          </p>
        </div>
      </SectionCard>
    </>
  );
}
