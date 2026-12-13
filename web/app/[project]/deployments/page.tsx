import { notFound } from "next/navigation";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { deployments, projects } from "@/lib/mock";
import { DeployTable } from "@/components/deploy-table";
import { SectionCard } from "@/components/blocks";

export default async function DeploymentsPage({ params }: { params: Promise<{ project: string }> }) {
  const { project: slug } = await params;
  if (!projects.some((p) => p.slug === slug)) notFound();
  const rows = deployments[slug] ?? [];

  return (
    <SectionCard title="Deployments" sub={`${rows.length} shown · ${slug}`}>
      <div className="mb-4 flex flex-col gap-2 sm:flex-row">
        <Input placeholder="Filter by SHA or branch" className="h-10 rounded-xl sm:max-w-xs" />
        <Select defaultValue="all">
          <SelectTrigger className="h-10 rounded-xl sm:w-[180px]">
            <SelectValue placeholder="Status" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All statuses</SelectItem>
            <SelectItem value="ready">ready</SelectItem>
            <SelectItem value="building">building</SelectItem>
            <SelectItem value="failed">failed</SelectItem>
          </SelectContent>
        </Select>
      </div>
      <DeployTable slug={slug} rows={rows} />
    </SectionCard>
  );
}
