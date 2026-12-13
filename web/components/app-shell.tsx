"use client";

import { useState } from "react";
import Link from "next/link";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import {
  Archive,
  ChevronsUpDown,
  Clock,
  Database,
  Globe,
  KeyRound,
  LayoutGrid,
  Rocket,
  Settings,
  Vault,
  FolderKanban,
  PanelLeftClose,
  PanelLeftOpen,
} from "lucide-react";
import { Logo } from "@/components/logo";
import { ThemeToggle } from "@/components/theme-toggle";
import { useAuth } from "@/lib/auth";
import { cn } from "@/lib/utils";

function navFor(slug?: string) {
  const project = slug
    ? [
        { href: `/${slug}`, label: "Overview", icon: LayoutGrid, match: (p: string) => p === `/${slug}` },
        { href: `/${slug}/deployments`, label: "Deployments", icon: Rocket, match: (p: string) => p === `/${slug}/deployments` },
        { href: `/${slug}/services`, label: "Databases", icon: Database, match: (p: string) => p === `/${slug}/services` },
        { href: `/${slug}/domains`, label: "Domains", icon: Globe, match: (p: string) => p === `/${slug}/domains` },
        { href: `/${slug}/cron`, label: "Cronjobs", icon: Clock, match: (p: string) => p === `/${slug}/cron` },
        { href: `/${slug}/backups`, label: "Backups", icon: Archive, match: (p: string) => p === `/${slug}/backups` },
      ]
    : [];
  return [
    ...project,
    { href: "/", label: "Projects", icon: FolderKanban, match: (p: string) => p === "/" },
    { href: "/secrets", label: "Vault", icon: Vault, match: (p: string) => p.startsWith("/secrets") },
    { href: "/settings", label: "Settings", icon: Settings, match: (p: string) => p.startsWith("/settings") },
  ];
}

function sectionFor(pathname: string): string {
  const seg = pathname.split("/").filter(Boolean);
  if (seg.length === 0) return "Projects";
  if (seg[0] === "secrets") return "Vault";
  if (seg[0] === "settings") return "Settings";
  const rest = seg.slice(1);
  if (rest.length === 0) return "Overview";
  if (rest[0] === "deployments" && rest[1]) return `Deployment ${rest[1].slice(0, 7)}`;
  const map: Record<string, string> = {
    deployments: "Deployments",
    logs: "Logs",
    env: "Env",
    services: "Databases",
    cron: "Cronjobs",
    backups: "Backups",
    domains: "Domains",
  };
  return map[rest[0]] ?? rest[0];
}

export function AppShell({
  pathname,
  context,
  contextSub,
  actions,
  projectSlug,
  children,
}: {
  pathname: string;
  context: string;
  contextSub?: string;
  actions?: React.ReactNode;
  projectSlug?: string;
  children: React.ReactNode;
}) {
  const [collapsed, setCollapsed] = useState(false);
  const { me, logout } = useAuth();
  const section = sectionFor(pathname);
  const nav = navFor(projectSlug);
  return (
    <div
      className={cn(
        "grid min-h-screen grid-cols-1",
        collapsed ? "md:grid-cols-[68px_1fr]" : "md:grid-cols-[240px_1fr]"
      )}
    >
      <aside className="min-w-0 border-b border-border bg-card md:border-r md:border-b-0">
        <div
          className={cn(
            "flex max-w-full flex-row items-center gap-1 overflow-x-auto p-3 md:sticky md:top-0 md:h-screen md:flex-col md:overflow-visible md:p-4",
            collapsed ? "md:items-center" : "md:items-stretch"
          )}
        >
          <div className="flex shrink-0 items-center gap-1 px-0 pb-0 md:w-full md:pb-4">
            <Link href="/" className="flex items-center gap-2 px-2 font-display text-xl" title="phpship">
              <Logo />
              <span className={cn(collapsed && "md:hidden")}>phpship</span>
            </Link>
            <button
              type="button"
              onClick={() => setCollapsed((c) => !c)}
              aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
              title={collapsed ? "Expand sidebar" : "Collapse sidebar"}
              className="ml-auto hidden rounded-lg p-1.5 text-muted-foreground hover:bg-surface hover:text-foreground md:inline-flex"
            >
              {collapsed ? (
                <PanelLeftOpen className="h-4 w-4" strokeWidth={1.5} />
              ) : (
                <PanelLeftClose className="h-4 w-4" strokeWidth={1.5} />
              )}
            </button>
          </div>
          {nav.map((item) => {
            const active = item.match(pathname);
            return (
              <Link
                key={item.href}
                href={item.href}
                title={item.label}
                className={cn(
                  "flex h-9 shrink-0 items-center gap-3 rounded-xl px-2.5 text-[15px] whitespace-nowrap transition-colors duration-150",
                  active ? "bg-surface font-medium text-foreground" : "text-muted-foreground hover:bg-surface hover:text-foreground",
                  collapsed && "md:justify-center md:px-0"
                )}
              >
                <item.icon className="h-4 w-4 shrink-0" strokeWidth={1.5} />
                <span className={cn(collapsed && "md:hidden")}>{item.label}</span>
              </Link>
            );
          })}
          <button
            type="button"
            onClick={() => void logout()}
            title="Sign out"
            className="mt-auto hidden w-full items-center gap-2.5 rounded-xl border-t border-border px-0 pt-3 text-left hover:opacity-80 md:flex"
          >
            <Avatar className="h-8 w-8 rounded-full bg-primary text-primary-foreground">
              <AvatarFallback className="bg-primary text-xs text-primary-foreground">
                {(me?.email ?? "?").slice(0, 1).toUpperCase()}
              </AvatarFallback>
            </Avatar>
            <div className={cn("min-w-0 text-sm leading-tight", collapsed && "md:hidden")}>
              <div className="truncate">{me?.email ?? "…"}</div>
              <div className="text-xs text-muted-foreground">{me?.role ?? ""} · sign out</div>
            </div>
          </button>
        </div>
      </aside>
      <div className="min-w-0">
        <header className="sticky top-0 z-10 grid h-14 grid-cols-[1fr_auto_1fr] items-center gap-3 border-b border-border bg-card px-4 md:px-8">
          <div className="flex min-w-0 justify-start">
            <Link
              href="/"
              title="Switch project"
              className="flex min-w-0 items-center gap-2 rounded-lg px-1 py-1 text-left hover:bg-surface"
            >
              <span className="min-w-0">
                <span className="flex items-center gap-1.5 text-sm font-medium">
                  <span className="truncate">{context}</span>
                  <ChevronsUpDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground" strokeWidth={1.5} />
                </span>
                {contextSub && (
                  <span className="block truncate text-xs text-muted-foreground">{contextSub}</span>
                )}
              </span>
            </Link>
          </div>
          <h1 className="hidden text-[15px] font-medium md:block">{section}</h1>
          <div className="flex shrink-0 items-center justify-end gap-2">
            {actions}
            <ThemeToggle />
          </div>
        </header>
        <main className="mx-auto flex w-full max-w-[1120px] flex-col gap-6 p-4 md:p-8">{children}</main>
      </div>
    </div>
  );
}

export function KeyIcon() {
  return <KeyRound className="h-4 w-4" strokeWidth={1.5} />;
}
