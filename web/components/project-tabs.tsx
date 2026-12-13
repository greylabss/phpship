"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { cn } from "@/lib/utils";

const tabs = [
  { label: "Overview", suffix: "" },
  { label: "Deployments", suffix: "/deployments" },
  { label: "Logs", suffix: "/logs" },
  { label: "Env", suffix: "/env" },
  { label: "Databases", suffix: "/services" },
  { label: "Cronjobs", suffix: "/cron" },
  { label: "Backups", suffix: "/backups" },
  { label: "Domains", suffix: "/domains" },
];

export function ProjectTabs({ slug }: { slug: string }) {
  const pathname = usePathname();
  return (
    <nav className="flex gap-1 overflow-x-auto border-b border-border" aria-label="Project sections">
      {tabs.map((t) => {
        const href = `/${slug}${t.suffix}`;
        const active = t.suffix === "" ? pathname === href : pathname.startsWith(href);
        return (
          <Link
            key={t.suffix}
            href={href}
            className={cn(
              "shrink-0 border-b-2 px-3 py-2.5 text-sm whitespace-nowrap",
              active
                ? "border-foreground font-medium"
                : "border-transparent text-muted-foreground hover:text-foreground"
            )}
          >
            {t.label}
          </Link>
        );
      })}
    </nav>
  );
}
