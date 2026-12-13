"use client";

import { useState } from "react";
import Link from "next/link";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Logo } from "@/components/logo";
import { ApiError } from "@/lib/api";
import { useAuth } from "@/lib/auth";

function BrandPanel({ title, sub }: { title: string; sub: string }) {
  return (
    <div className="flex flex-col justify-between gap-10 bg-[#0a0a12] p-8 text-white dark:bg-[#050507]">
      <div className="flex items-center gap-2.5 font-display text-xl">
        <Logo className="h-7 w-7" />
        phpship
      </div>
      <div>
        <p className="font-display text-3xl leading-tight">{title}</p>
        <p className="mt-2 text-sm text-white/60">{sub}</p>
      </div>
      <p className="font-mono text-xs text-[#f0abfc]">push · build · live</p>
    </div>
  );
}

export function AuthShell({
  panelTitle,
  panelSub,
  title,
  sub,
  children,
}: {
  panelTitle: string;
  panelSub: string;
  title: string;
  sub: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex min-h-screen items-center justify-center bg-background p-4">
      <Card className="grid w-full max-w-[760px] grid-cols-1 overflow-hidden p-0 md:grid-cols-2">
        <BrandPanel title={panelTitle} sub={panelSub} />
        <CardContent className="flex flex-col justify-center gap-4 p-8">
          <div>
            <h1 className="font-display text-2xl">{title}</h1>
            <p className="mt-1 text-sm text-muted-foreground">{sub}</p>
          </div>
          {children}
        </CardContent>
      </Card>
    </div>
  );
}

export default function LoginPage() {
  const { login } = useAuth();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await login(email, password);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Sign in failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <AuthShell
      panelTitle="Your server. Your rules."
      panelSub="Deploys, databases and backups on a VPS you control."
      title="Sign in"
      sub="Use the account your admin gave you."
    >
      <form onSubmit={submit} className="flex flex-col gap-4">
        <div className="flex flex-col gap-2">
          <Label htmlFor="email">Email</Label>
          <Input
            id="email"
            type="email"
            placeholder="you@example.com"
            autoComplete="username"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            required
          />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="password">Password</Label>
          <Input
            id="password"
            type="password"
            placeholder="••••••••"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            required
          />
        </div>
        {error && <p className="text-[13px] text-destructive">{error}</p>}
        <Button type="submit" disabled={busy} className="mt-1 w-full rounded-full">
          {busy ? "Signing in…" : "Sign in"}
        </Button>
      </form>
      <p className="text-[13px] text-muted-foreground">
        First run? <Link href="/setup" className="underline underline-offset-4">Create the admin account</Link>.
        Locked out? Ask whoever has shell access to run{" "}
        <code className="font-mono text-foreground">phpship reset-password</code>.
      </p>
    </AuthShell>
  );
}
