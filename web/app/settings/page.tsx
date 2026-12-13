import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { AppShell } from "@/components/app-shell";
import { SectionCard } from "@/components/blocks";
import { Plus } from "lucide-react";

export default function SettingsPage() {
  return (
    <AppShell pathname="/settings" context="All Projects" contextSub="admin only">
      <SectionCard title="Profile" sub="admin · all projects">
        <div className="grid max-w-md flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="email">Email</Label>
            <Input id="email" defaultValue="admin@phpship.example" />
          </div>
          <div>
            <Button variant="secondary" className="rounded-full">
              Change password
            </Button>
          </div>
        </div>
      </SectionCard>
      <SectionCard
        title="API tokens"
        sub="the CLI uses these · limited to what you can access"
        right={
          <Button size="sm" className="rounded-full">
            <Plus className="h-4 w-4" strokeWidth={1.5} /> New token
          </Button>
        }
      >
        <div className="flex flex-col gap-2 font-mono text-xs">
          <p>
            laptop <span className="text-muted-foreground">· created Dec 1 · last used 2 h ago</span>
          </p>
          <p>
            ci-deploy <span className="text-muted-foreground">· created Nov 20 · last used 12 min ago</span>
          </p>
        </div>
      </SectionCard>
      <SectionCard title="Backups storage" sub="one R2 bucket for every project">
        <div className="grid max-w-md flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="r2endpoint">Endpoint</Label>
            <Input id="r2endpoint" defaultValue="https://abc123.r2.cloudflarestorage.com" className="font-mono text-xs" />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="r2bucket">Bucket</Label>
            <Input id="r2bucket" defaultValue="phpship-backups" className="font-mono text-xs" />
          </div>
          <div>
            <Button className="rounded-full">Save and test</Button>
          </div>
        </div>
      </SectionCard>
      <SectionCard title="Danger zone" sub="irreversible">
        <Button variant="secondary" size="sm" className="rounded-full text-destructive">
          Delete the last admin
        </Button>
        <p className="mt-2 text-[13px] text-muted-foreground">
          The platform refuses this while they are the only admin left.
        </p>
      </SectionCard>
    </AppShell>
  );
}
