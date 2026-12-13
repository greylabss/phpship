import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import type { DeployStatus } from "@/lib/mock";

const dot: Record<DeployStatus, string> = {
  ready: "bg-success",
  building: "bg-brand",
  deploying: "bg-brand",
  queued: "bg-muted-foreground",
  failed: "bg-destructive",
  superseded: "bg-muted-foreground",
  stopped: "bg-muted-foreground",
};

export function StatusDot({ status, pulse = false }: { status: DeployStatus; pulse?: boolean }) {
  return (
    <span
      className={cn(
        "h-2.5 w-2.5 rounded-full",
        dot[status],
        pulse && status === "building" && "animate-[status-pulse_1.6s_ease-in-out_infinite]"
      )}
    />
  );
}

export function StatusBadge({ status }: { status: DeployStatus }) {
  return (
    <Badge variant="outline" className="gap-1.5 rounded-full font-normal">
      <StatusDot status={status} pulse />
      {status}
    </Badge>
  );
}
