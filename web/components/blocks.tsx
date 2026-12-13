import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { cn } from "@/lib/utils";

export function LogBlock({ log, className }: { log: string; className?: string }) {
  return (
    <pre
      className={cn(
        "overflow-x-auto rounded-xl bg-[#14171f] p-4 font-mono text-xs leading-relaxed text-[#E8E4DA] dark:bg-[#050508]",
        className
      )}
    >
      {log}
    </pre>
  );
}

export function SectionCard({
  title,
  sub,
  right,
  children,
}: {
  title: string;
  sub?: string;
  right?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <Card className="gap-0 overflow-hidden py-0 shadow-[0_1px_2px_rgba(20,20,30,0.05),0_8px_24px_rgba(20,20,30,0.05)] dark:shadow-none">
      <CardHeader className="flex-row items-center gap-2.5 border-b border-border px-6 py-4 [.border-b]:pb-4">
        <CardTitle className="text-sm font-medium">{title}</CardTitle>
        {sub && <CardDescription className="text-[13px]">{sub}</CardDescription>}
        {right && <CardAction>{right}</CardAction>}
      </CardHeader>
      <CardContent className="px-6 py-6">{children}</CardContent>
    </Card>
  );
}
