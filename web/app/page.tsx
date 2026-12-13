import Link from "next/link";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { AppShell } from "@/components/app-shell";
import { StatusDot } from "@/components/status";
import { deployments, projects } from "@/lib/mock";
import { ArrowUpRight, Plus } from "lucide-react";

export default function ProjectsPage() {
  return (
    <AppShell
      pathname="/"
      context="All Projects"
      contextSub="2 projects · all healthy"
      actions={
        <Dialog>
          <DialogTrigger
            render={
              <Button className="rounded-full">
                <Plus className="h-4 w-4" strokeWidth={1.5} /> New project
              </Button>
            }
          />
          <DialogContent>
            <DialogHeader>
              <DialogTitle className="font-display text-xl">New project</DialogTitle>
              <DialogDescription>Connect a GitHub repo. Deploys start on push to the production branch.</DialogDescription>
            </DialogHeader>
            <div className="flex flex-col gap-4">
              <div className="flex flex-col gap-2">
                <Label htmlFor="repo">Repository</Label>
                <Input id="repo" placeholder="github.com/acme/store" />
              </div>
              <div className="flex flex-col gap-2">
                <Label htmlFor="branch">Production branch</Label>
                <Input id="branch" defaultValue="main" />
              </div>
            </div>
            <DialogFooter>
              <Button className="rounded-full">Connect repo</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      }
    >
      <div className="grid grid-cols-1 gap-6 md:grid-cols-2">
        {projects.map((p) => {
          const prod = deployments[p.slug].find((d) => d.production);
          return (
            <Link key={p.slug} href={`/${p.slug}`}>
              <Card className="transition-colors hover:border-ring">
                <CardHeader>
                  <div className="flex items-center gap-2.5">
                    <StatusDot status="ready" />
                    <CardTitle className="font-display text-2xl">{p.name}</CardTitle>
                    <Badge variant="secondary" className="rounded-full font-normal">
                      {p.type}
                    </Badge>
                  </div>
                  <CardDescription className="font-mono text-xs">{p.domain}</CardDescription>
                </CardHeader>
                <CardContent className="flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-muted-foreground">
                  <span>
                    PHP <span className="font-medium text-foreground">{p.php}</span>
                  </span>
                  <span>
                    Production <span className="font-mono text-foreground">{p.prodSha}</span>
                  </span>
                  <span>
                    Deploys this week <span className="font-medium text-foreground">{p.deploysThisWeek}</span>
                  </span>
                </CardContent>
                <CardFooter className="text-sm font-medium">
                  Open dashboard <ArrowUpRight className="ml-1 h-4 w-4" strokeWidth={1.5} />
                </CardFooter>
              </Card>
            </Link>
          );
        })}
      </div>
    </AppShell>
  );
}
