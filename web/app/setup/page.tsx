import Link from "next/link";
import { buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { AuthShell } from "@/app/login/page";

export default function SetupPage() {
  return (
    <AuthShell
      panelTitle="One command. One server."
      panelSub="Install on a fresh VPS and create your admin here."
      title="Set up phpship"
      sub="This page stops working once anyone exists."
    >
      <div className="flex flex-col gap-2">
        <Label htmlFor="email">Email</Label>
        <Input id="email" type="email" placeholder="you@example.com" autoComplete="username" />
      </div>
      <div className="flex flex-col gap-2">
        <Label htmlFor="password">Password</Label>
        <Input id="password" type="password" placeholder="Choose a strong password" autoComplete="new-password" />
      </div>
      <Link href="/" className={buttonVariants({ className: "mt-1 w-full rounded-full" })}>
        Create admin and sign in
      </Link>
    </AuthShell>
  );
}
