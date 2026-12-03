import { useState, type ReactNode } from "react";
import { CheckIcon, CopyIcon, InboxIcon, TriangleAlertIcon } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { APIError } from "@/api";
import { useI18n } from "@/i18n";
import { phaseTone, type Tone } from "@/lib/format";
import { cn } from "@/lib/utils";

export function ErrorNotice({ error, className }: { error: unknown; className?: string }) {
  const { t } = useI18n();
  if (!error) {
    return null;
  }
  const api = error instanceof APIError ? error : undefined;
  const message = api
    ? api.message
    : error instanceof Error
      ? error.message
      : String(error);
  const title =
    api?.status === 401
      ? t("error.unauthorized")
      : api?.status === 403
        ? t("error.forbidden")
        : api?.status === 404
          ? t("error.notFound")
          : api?.code === "CAPABILITY_DISABLED"
            ? t("error.capability")
            : t("common.error");
  return (
    <Alert variant="destructive" className={className}>
      <TriangleAlertIcon className="mt-0.5 h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
      <div className="min-w-0">
        <AlertTitle>{title}</AlertTitle>
        <AlertDescription className="break-words">{message}</AlertDescription>
        {api?.hint ? (
          <AlertDescription className="mt-1 break-words">
            {t("error.hint", { hint: api.hint })}
          </AlertDescription>
        ) : null}
      </div>
    </Alert>
  );
}

export function StatusPill({ phase, className }: { phase?: string; className?: string }) {
  const { t } = useI18n();
  if (!phase) {
    return <span className="text-xs text-muted-foreground">{t("common.unknown")}</span>;
  }
  const tone = phaseTone(phase);
  return (
    <Badge
      variant={tone === "muted" ? "outline" : tone === "danger" ? "destructive" : tone}
      className={cn("gap-1.5 font-mono text-[11px]", className)}
    >
      <span
        className={cn(
          "inline-block h-1.5 w-1.5 rounded-full",
          tone === "success" && "bg-emerald-500",
          tone === "warning" && "bg-amber-500",
          tone === "danger" && "bg-destructive",
          tone === "info" && "bg-blue-500",
          tone === "muted" && "bg-muted-foreground/60",
        )}
        aria-hidden="true"
      />
      {phase}
    </Badge>
  );
}

export function ToneDot({ tone }: { tone: Tone }) {
  return (
    <span
      className={cn(
        "inline-block h-2 w-2 rounded-full",
        tone === "success" && "bg-emerald-500",
        tone === "warning" && "bg-amber-500",
        tone === "danger" && "bg-destructive",
        tone === "info" && "bg-blue-500",
        tone === "muted" && "bg-muted-foreground/50",
      )}
      aria-hidden="true"
    />
  );
}

export function EmptyState({
  title,
  hint,
  action,
  icon,
}: {
  title: string;
  hint?: string;
  action?: ReactNode;
  icon?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center justify-center gap-2.5 px-6 py-14 text-center">
      <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-border/70 bg-muted/50 text-muted-foreground">
        {icon ?? <InboxIcon className="h-5 w-5" aria-hidden="true" />}
      </div>
      <div className="text-[13px] font-medium text-foreground">{title}</div>
      {hint ? <div className="max-w-md text-xs leading-relaxed text-muted-foreground">{hint}</div> : null}
      {action ? <div className="mt-1.5">{action}</div> : null}
    </div>
  );
}

export function CopyButton({ value, label }: { value: string; label?: string }) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  return (
    <Button
      type="button"
      variant="ghost"
      size="sm"
      className="h-7 gap-1 px-2 text-xs text-muted-foreground"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(value);
          setCopied(true);
          window.setTimeout(() => setCopied(false), 1600);
        } catch {
          setCopied(false);
        }
      }}
    >
      {copied ? <CheckIcon className="h-3.5 w-3.5" /> : <CopyIcon className="h-3.5 w-3.5" />}
      {label ?? (copied ? t("common.copied") : t("common.copy"))}
    </Button>
  );
}

export function InfoRow({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-[11.5px] font-medium text-muted-foreground">{label}</span>
      <span className="break-words text-[13px] leading-relaxed text-foreground">{children}</span>
    </div>
  );
}

export function LoadingBlock({ rows = 5 }: { rows?: number }) {
  return (
    <div className="flex flex-col gap-2 p-4">
      {Array.from({ length: rows }).map((_, index) => (
        <div
          key={index}
          className="h-8 w-full animate-pulse rounded-md bg-muted/60"
          style={{ animationDelay: `${index * 60}ms` }}
        />
      ))}
    </div>
  );
}

const hiddenKeys = new Set([
  "managedFields",
  "resourceVersion",
  "generation",
  "selfLink",
  "uid",
]);

/** Flatten an object into human-readable leaf rows for DetailGrid. */
export function flattenObject(
  value: unknown,
  prefix = "",
  out: Array<{ key: string; value: string }> = [],
  depth = 0,
): Array<{ key: string; value: string }> {
  if (depth > 4) {
    return out;
  }
  if (value === null || value === undefined) {
    return out;
  }
  if (Array.isArray(value)) {
    if (value.length === 0) {
      out.push({ key: prefix, value: "[]" });
      return out;
    }
    const scalars = value.every(
      (item) => typeof item === "string" || typeof item === "number" || typeof item === "boolean",
    );
    if (scalars) {
      out.push({ key: prefix, value: value.map((item) => String(item)).join(", ") });
      return out;
    }
    out.push({ key: prefix, value: `${value.length} item(s)` });
    return out;
  }
  if (typeof value === "object") {
    for (const [key, child] of Object.entries(value as Record<string, unknown>)) {
      if (hiddenKeys.has(key)) {
        continue;
      }
      flattenObject(child, prefix ? `${prefix}.${key}` : key, out, depth + 1);
    }
    return out;
  }
  out.push({ key: prefix, value: String(value) });
  return out;
}

export function JsonBlock({ value, className }: { value: unknown; className?: string }) {
  const text = JSON.stringify(value, null, 2);
  return (
    <div className={cn("relative rounded-lg border border-border/70 bg-muted/30", className)}>
      <div className="absolute right-2 top-2">
        <CopyButton value={text} />
      </div>
      <pre className="max-h-[420px] overflow-auto p-4 pr-20 font-mono text-[11.5px] leading-relaxed text-foreground">
        {text}
      </pre>
    </div>
  );
}
