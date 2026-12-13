import Link from "next/link";
import { notFound } from "next/navigation";
import { Button, buttonVariants } from "@/components/ui/button";
import { AppShell } from "@/components/app-shell";
import { ProjectTabs } from "@/components/project-tabs";
import { projects } from "@/lib/mock";

export function generateStaticParams() {
  return projects.map((p) => ({ project: p.slug }));
}

export default async function ProjectLayout({
  children,
  params,
}: {
  children: React.ReactNode;
  params: Promise<{ project: string }>;
}) {
  const { project: slug } = await params;
  const project = projects.find((p) => p.slug === slug);
  if (!project) notFound();

  return (
    <AppShell
      pathname={`/${slug}`}
      context={project.name}
      contextSub={`${project.repo} · ${project.branch}`}
      actions={
        <>
          <Link
            href={`/${slug}/logs`}
            className={buttonVariants({ variant: "secondary", className: "rounded-full" })}
          >
            View logs
          </Link>
          <Button className="rounded-full">Deploy</Button>
        </>
      }
    >
      <ProjectTabs slug={slug} />
      {children}
    </AppShell>
  );
}
