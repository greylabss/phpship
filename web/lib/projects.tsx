"use client";

import { useEffect, useState } from "react";
import { ApiError, api, type Project } from "@/lib/api";

export function useProjects() {
  const [projects, setProjects] = useState<Project[] | null>(null);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);

  useEffect(() => {
    let live = true;
    api
      .projects()
      .then((p) => live && setProjects(p))
      .catch((e) => live && setError(e instanceof ApiError ? e.message : "Failed to load projects"));
    return () => {
      live = false;
    };
  }, [reload]);

  return { projects, error, refresh: () => setReload((n) => n + 1) };
}

export function useProject(slug: string) {
  const { projects, error, refresh } = useProjects();
  const project = projects?.find((p) => p.slug === slug) ?? null;
  const missing = projects !== null && !project;
  return { project, missing, error, refresh };
}

export function useMeta() {
  const [domain, setDomain] = useState("apps.example.com");
  useEffect(() => {
    let live = true;
    api
      .meta()
      .then((m) => live && m.apps_domain && setDomain(m.apps_domain))
      .catch(() => {});
    return () => {
      live = false;
    };
  }, []);
  return domain;
}

function schemeFor(domain: string): string {
  const lower = domain.toLowerCase();
  for (const local of ["localhost", "127.", ".local", ".test"]) {
    if (lower.includes(local)) return "http";
  }
  return "https";
}

export function appUrl(slug: string, domain: string): string {
  return `${schemeFor(domain)}://${slug}.${domain}`;
}

export function previewUrl(slug: string, depId: number, domain: string): string {
  return `${schemeFor(domain)}://${slug}--${depId}.${domain}`;
}
