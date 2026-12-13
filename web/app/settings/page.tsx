"use client";

import { useEffect, useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { AppShell } from "@/components/app-shell";
import { SectionCard } from "@/components/blocks";
import { RequireAuth, useAuth } from "@/lib/auth";
import { ApiError, api, timeAgo, type ApiToken, type BackupConfig, type Project } from "@/lib/api";
import { Plus } from "lucide-react";

function UsersCard({ projects }: { projects: Project[] }) {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState("member");
  const [all, setAll] = useState(true);
  const [slugs, setSlugs] = useState("");
  const [busy, setBusy] = useState(false);
  const bySlug = Object.fromEntries(projects.map((p) => [p.slug, p.id]));

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const ids: number[] = [];
    if (!all) {
      for (const s of slugs.split(",").map((x) => x.trim()).filter(Boolean)) {
        if (!(s in bySlug)) {
          toast.error(`No project "${s}"`);
          return;
        }
        ids.push(bySlug[s]);
      }
    }
    setBusy(true);
    try {
      await api.createUser({ email: email.trim(), password, role, all_projects: role === "admin" ? true : all, projects: ids });
      toast.success(`User ${email.trim()} created — hand them the password directly`);
      setEmail("");
      setPassword("");
      setSlugs("");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Create failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <SectionCard title="Users" sub="no email needed · hand new users their password directly">
      <form onSubmit={submit} className="grid max-w-md flex-col gap-4">
        <div className="flex flex-col gap-2">
          <Label htmlFor="uemail">Email</Label>
          <Input id="uemail" type="email" value={email} onChange={(e) => setEmail(e.target.value)} required />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="upw">Initial password</Label>
          <Input id="upw" type="password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </div>
        <div className="flex gap-3">
          <div className="flex flex-1 flex-col gap-2">
            <Label>Role</Label>
            <Select value={role} onValueChange={(v) => setRole(v ?? "member")}>
              <SelectTrigger className="rounded-xl">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="member">member</SelectItem>
                <SelectItem value="admin">admin</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="flex flex-1 flex-col gap-2">
            <Label>Access</Label>
            <Select value={all ? "all" : "some"} onValueChange={(v) => setAll(v === "all")}>
              <SelectTrigger className="rounded-xl">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">all projects</SelectItem>
                <SelectItem value="some">specific projects</SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>
        {!all && role !== "admin" && (
          <div className="flex flex-col gap-2">
            <Label htmlFor="uslugs">Project slugs (comma separated)</Label>
            <Input id="uslugs" className="font-mono text-xs" placeholder="acme, blog" value={slugs} onChange={(e) => setSlugs(e.target.value)} />
          </div>
        )}
        <div>
          <Button type="submit" disabled={busy} className="rounded-full">
            {busy ? "Creating…" : "Create user"}
          </Button>
        </div>
      </form>
    </SectionCard>
  );
}

function TokensCard() {
  const [tokens, setTokens] = useState<ApiToken[]>([]);
  const [name, setName] = useState("");
  const [fresh, setFresh] = useState("");
  const [busy, setBusy] = useState(false);

  function load() {
    api.tokens().then(setTokens).catch(() => {});
  }

  useEffect(load, []);

  async function create(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      const t = await api.createToken(name.trim() || "cli");
      setFresh(t.token);
      setName("");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Create failed");
    } finally {
      setBusy(false);
    }
  }

  async function remove(id: number) {
    try {
      await api.deleteToken(id);
      toast.success("Token revoked");
      load();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Revoke failed");
    }
  }

  return (
    <SectionCard title="API tokens" sub="the CLI uses these · limited to what you can access">
      <div className="flex flex-col gap-2 font-mono text-xs">
        {tokens.map((t) => (
          <div key={t.id} className="flex items-center gap-2">
            <span className="flex-1">
              {t.name} <span className="text-muted-foreground">· created {timeAgo(t.created_at)}</span>
            </span>
            <Button variant="link" size="sm" className="text-destructive" onClick={() => void remove(t.id)}>
              Revoke
            </Button>
          </div>
        ))}
        {tokens.length === 0 && <p className="text-muted-foreground">No tokens yet.</p>}
      </div>
      {fresh && (
        <div className="mt-3 rounded-xl border border-border bg-surface p-3">
          <p className="text-[13px] text-muted-foreground">Copy it now — it is shown once:</p>
          <code className="mt-1 block break-all font-mono text-xs">{fresh}</code>
        </div>
      )}
      <form onSubmit={create} className="mt-3 flex gap-2">
        <Input placeholder="laptop" value={name} onChange={(e) => setName(e.target.value)} className="max-w-xs" />
        <Button type="submit" size="sm" disabled={busy} className="rounded-full">
          <Plus className="h-4 w-4" strokeWidth={1.5} /> {busy ? "Creating…" : "New token"}
        </Button>
      </form>
    </SectionCard>
  );
}

function StorageCard() {
  const [cfg, setCfg] = useState<BackupConfig | null>(null);
  const [endpoint, setEndpoint] = useState("");
  const [bucket, setBucket] = useState("");
  const [region, setRegion] = useState("auto");
  const [accessKey, setAccessKey] = useState("");
  const [secretKey, setSecretKey] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api
      .backupConfig()
      .then((c) => {
        setCfg(c);
        setEndpoint(c.endpoint);
        setBucket(c.bucket);
        setRegion(c.region || "auto");
        setAccessKey(c.access_key);
      })
      .catch(() => {});
  }, []);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    try {
      await api.setBackupConfig({ endpoint: endpoint.trim(), bucket: bucket.trim(), region: region.trim() || "auto", access_key: accessKey.trim(), secret_key: secretKey });
      toast.success("Storage saved and tested");
      setSecretKey("");
      const c = await api.backupConfig();
      setCfg(c);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Save failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <SectionCard title="Backups storage" sub={cfg?.configured ? "configured · a test upload runs on save" : "one R2 bucket for every project"}>
      <form onSubmit={submit} className="grid max-w-md flex-col gap-4">
        <div className="flex flex-col gap-2">
          <Label htmlFor="r2endpoint">Endpoint</Label>
          <Input id="r2endpoint" placeholder="https://&lt;account&gt;.r2.cloudflarestorage.com" className="font-mono text-xs" value={endpoint} onChange={(e) => setEndpoint(e.target.value)} required />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="r2bucket">Bucket</Label>
          <Input id="r2bucket" className="font-mono text-xs" value={bucket} onChange={(e) => setBucket(e.target.value)} required />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="r2region">Region</Label>
          <Input id="r2region" className="font-mono text-xs" value={region} onChange={(e) => setRegion(e.target.value)} />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="r2ak">Access key ID</Label>
          <Input id="r2ak" className="font-mono text-xs" value={accessKey} onChange={(e) => setAccessKey(e.target.value)} required />
        </div>
        <div className="flex flex-col gap-2">
          <Label htmlFor="r2sk">Secret access key</Label>
          <Input id="r2sk" type="password" placeholder={cfg?.configured ? "unchanged unless you type a new one" : "stored encrypted"} value={secretKey} onChange={(e) => setSecretKey(e.target.value)} required={!cfg?.configured} />
        </div>
        <div>
          <Button type="submit" disabled={busy} className="rounded-full">
            {busy ? "Testing…" : "Save and test"}
          </Button>
        </div>
      </form>
    </SectionCard>
  );
}

function SettingsBody() {
  const { me } = useAuth();
  const [projects, setProjects] = useState<Project[]>([]);

  useEffect(() => {
    if (me?.role === "admin") api.projects().then(setProjects).catch(() => {});
  }, [me]);

  return (
    <AppShell pathname="/settings" context="All Projects" contextSub="admin only">
      <SectionCard title="Profile" sub={`${me?.role ?? ""}`}>
        <div className="grid max-w-md flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label>Email</Label>
            <Input value={me?.email ?? ""} disabled />
          </div>
          <p className="text-[13px] text-muted-foreground">
            Password changes happen on the server: <code className="font-mono text-foreground">phpship reset-password</code>.
          </p>
        </div>
      </SectionCard>
      {me?.role === "admin" && <UsersCard projects={projects} />}
      <TokensCard />
      {me?.role === "admin" && <StorageCard />}
    </AppShell>
  );
}

export default function SettingsPage() {
  return (
    <RequireAuth>
      <SettingsBody />
    </RequireAuth>
  );
}
