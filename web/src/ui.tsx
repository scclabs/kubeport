import type { ReactNode } from "react";
import type { Cluster } from "./api";
import { EmptyDocIcon, LightbulbIcon, RefreshIcon } from "./icons";
import { useI18n } from "./i18n";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { PageHeader as ShellPageHeader, PageToolbar } from "@/components/console/page";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input, InputClear, InputGroup } from "@/components/ui/input";
import { CapacityMeter } from "@/components/ui/meter";
import {
  Pagination,
  PaginationEllipsis,
  PaginationItem,
  PaginationLink,
  PaginationList,
  PaginationNext,
  PaginationPrevious,
} from "@/components/ui/pagination";
import {
  SegmentedControlOption,
  SegmentedControlRoot,
  SegmentedControlThumb,
} from "@/components/ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  AlertCircleIcon,
  AlertTriangleIcon,
  CheckCircle2Icon,
  ChevronRightIcon,
  CircleDashedIcon,
  ClockIcon,
  InfoIcon,
  SearchIcon,
  XCircleIcon,
  XIcon,
} from "lucide-react";
import { cn } from "@/lib/utils";

export type Tone = "ready" | "degraded" | "failed" | "live" | "";

function phaseTone(phase: string): Tone {
  switch (phase) {
    case "Ready":
      return "ready";
    case "Degraded":
    case "Pending":
      return "degraded";
    case "Unhealthy":
    case "Failed":
      return "failed";
    default:
      return "";
  }
}

export function phaseToneForObject(phase: string): Tone {
  switch (phase.toLowerCase()) {
    case "running":
    case "ready":
    case "succeeded":
    case "completed":
    case "bound":
    case "active":
    case "healthy":
    case "online":
      return "ready";
    case "pending":
    case "queued":
    case "starting":
    case "stopping":
    case "snapshotting":
    case "restoring":
    case "recovering":
    case "idle":
    case "trashed":
    case "suspended":
    case "stopped":
    case "paused":
    case "disabled":
    case "building":
    case "provisioning":
    case "degraded":
    case "draining":
    case "purgedisabled":
      return "degraded";
    case "failed":
    case "invalid":
    case "error":
    case "unhealthy":
    case "terminated":
    case "offline":
    case "conflict":
    case "restoreconflict":
    case "restoreinvalid":
      return "failed";
    default:
      return "";
  }
}

export function StatusBadge({ phase, label }: { phase: string; label?: string }) {
  const { tPhase } = useI18n();
  const low = phase.toLowerCase();
  const isRunning = low === "running" || low === "inprogress" || low === "building" || low === "provisioning";
  const objTone = phaseToneForObject(phase);
  const text = label ?? tPhase(phase);

  if (isRunning) {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-md border border-primary/20 bg-primary/10 px-2 py-0.5 text-xs font-medium whitespace-nowrap text-primary">
        <span className="relative flex h-2 w-2 shrink-0" aria-hidden="true">
          <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-primary opacity-60 motion-reduce:animate-none" />
          <span className="relative inline-flex h-2 w-2 rounded-full bg-primary" />
        </span>
        <span>{text}</span>
      </span>
    );
  }

  if (objTone === "ready") {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-md border border-emerald-500/20 bg-emerald-500/10 px-2 py-0.5 text-xs font-medium whitespace-nowrap text-emerald-700 dark:text-emerald-400">
        <CheckCircle2Icon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>{text}</span>
      </span>
    );
  }

  if (objTone === "degraded") {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-md border border-amber-500/25 bg-amber-500/10 px-2 py-0.5 text-xs font-medium whitespace-nowrap text-amber-700 dark:text-amber-400">
        <ClockIcon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>{text}</span>
      </span>
    );
  }

  if (objTone === "failed") {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-md border border-destructive/20 bg-destructive/10 px-2 py-0.5 text-xs font-medium whitespace-nowrap text-destructive">
        <XCircleIcon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span>{text}</span>
      </span>
    );
  }

  return (
    <span className="inline-flex items-center gap-1.5 rounded-md border border-border bg-muted/60 px-2 py-0.5 text-xs font-medium whitespace-nowrap text-muted-foreground">
      <CircleDashedIcon className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span>{text}</span>
    </span>
  );
}

function toneToBadgeVariant(tone: Tone): BadgeProps["variant"] {
  switch (tone) {
    case "ready":
      return "success";
    case "degraded":
      return "warning";
    case "failed":
      return "destructive";
    case "live":
      return "info";
    default:
      return "secondary";
  }
}

export function Pill({ label, tone = "" }: { label: string; tone?: Tone }) {
  return <Badge variant={toneToBadgeVariant(tone)}>{label}</Badge>;
}

export function ClusterPill({ cluster }: { cluster: Cluster }) {
  return <Pill label={cluster.phase || "Unknown"} tone={phaseTone(cluster.phase ?? "")} />;
}

export function Notice({
  message,
  hint,
  kind = "warning",
  onDismiss,
}: {
  message: string;
  hint?: string;
  kind?: "info" | "warning" | "error";
  onDismiss?: () => void;
}) {
  const variant = kind === "error" ? "destructive" : kind;
  return (
    <Alert variant={variant} className="shadow-2xs">
      {kind === "error" ? (
        <AlertCircleIcon className="mt-0.5 h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
      ) : kind === "info" ? (
        <InfoIcon className="mt-0.5 h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
      ) : (
        <AlertTriangleIcon className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
      )}
      <div className="min-w-0 flex-1">
        <AlertTitle className="font-normal leading-relaxed">{message}</AlertTitle>
        {hint ? <AlertDescription className="font-mono text-[11.5px]">{hint}</AlertDescription> : null}
      </div>
      {onDismiss ? (
        <Button
          variant="ghost"
          size="icon-sm"
          className="h-6 w-6 shrink-0 text-muted-foreground"
          onClick={onDismiss}
          aria-label="Dismiss notice"
        >
          <XIcon className="h-3.5 w-3.5" aria-hidden="true" />
        </Button>
      ) : null}
    </Alert>
  );
}

export function Empty({
  title,
  body,
  tips,
  action,
  flat,
}: {
  title: string;
  body?: string;
  tips?: ReactNode[];
  action?: ReactNode;
  flat?: boolean;
}) {
  const { t } = useI18n();
  return (
    <div
      className={
        flat
          ? "flex flex-col items-center justify-center gap-2 py-12 px-6 text-center text-muted-foreground"
          : "flex flex-col items-center justify-center gap-2 rounded-xl border border-border/80 bg-card py-11 px-6 text-center text-muted-foreground shadow-xs"
      }
    >
      <div className="mb-1 opacity-80">
        <EmptyDocIcon />
      </div>
      <div className="text-[13px] font-medium text-foreground">{title}</div>
      {tips && tips.length > 0 ? (
        <div className="mt-2 min-w-[280px] max-w-[480px] rounded-lg border border-border/80 bg-muted/40 px-4 py-3 text-left">
          <div className="mb-2 flex items-center gap-1.5 text-xs font-medium text-foreground">
            <LightbulbIcon />
            <span>{t("empty.tryFollowing")}</span>
          </div>
          <ul className="m-0 flex flex-col gap-1.5 pl-4 text-xs text-muted-foreground list-disc">
            {tips.map((tip, idx) => (
              <li key={idx}>{tip}</li>
            ))}
          </ul>
        </div>
      ) : body ? (
        <div className="max-w-[480px] text-xs leading-relaxed text-muted-foreground">{body}</div>
      ) : null}
      {action ? <div className="mt-2 inline-flex items-center gap-2">{action}</div> : null}
    </div>
  );
}

export function Metric({
  label,
  value,
  foot,
  icon,
  children,
}: {
  label: string;
  value: string;
  foot?: ReactNode;
  icon?: ReactNode;
  accent?: "blue" | "indigo" | "green" | "teal";
  children?: ReactNode;
}) {
  return (
    <Card className="flex flex-col justify-between gap-1.5 rounded-xl border-border/80 bg-card px-4 py-3.5 shadow-xs">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-muted-foreground">{label}</span>
        {icon ? (
          <span className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-muted/70 text-muted-foreground">
            {icon}
          </span>
        ) : null}
      </div>
      <div className="text-2xl font-semibold tracking-tight leading-tight text-foreground tabular-nums">
        {value}
      </div>
      {children}
      {foot ? (
        <div className="mt-0.5 truncate font-mono text-[11.5px] text-muted-foreground">{foot}</div>
      ) : null}
    </Card>
  );
}

export function Meter({
  label,
  used,
  total,
  valueLabel,
}: {
  label: string;
  used: number;
  total: number;
  valueLabel?: string;
}) {
  return <CapacityMeter label={label} used={used} total={total} valueLabel={valueLabel} />;
}

export function timeAgo(iso?: string): string {
  if (!iso) {
    return "—";
  }
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) {
    return "—";
  }
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  if (seconds < 3600) {
    return `${Math.round(seconds / 60)}m`;
  }
  if (seconds < 86400) {
    return `${Math.round(seconds / 3600)}h`;
  }
  return `${Math.round(seconds / 86400)}d`;
}

export function PageHeader({
  title,
  breadcrumb,
  badges,
  subtitle,
  extra,
}: {
  title: string;
  breadcrumb?: { label: string; onClick?: () => void; hrefUrl?: string };
  badges?: ReactNode;
  subtitle?: string;
  extra?: ReactNode;
}) {
  const crumb = breadcrumb ? (
    <>
      {breadcrumb.hrefUrl ? (
        <a
          href={breadcrumb.hrefUrl}
          className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
        >
          {breadcrumb.label}
        </a>
      ) : (
        <button
          type="button"
          className="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          onClick={breadcrumb.onClick}
        >
          {breadcrumb.label}
        </button>
      )}
      <ChevronRightIcon className="h-3 w-3 text-muted-foreground/60" aria-hidden="true" />
    </>
  ) : null;

  return (
    <ShellPageHeader
      title={title}
      breadcrumb={crumb}
      badges={badges}
      description={subtitle}
      actions={extra}
    />
  );
}

export function CardSubTabs({
  ariaLabel,
  items,
  className,
}: {
  ariaLabel: string;
  items: Array<{
    id: string;
    label: string;
    hrefUrl?: string;
    onClick?: () => void;
    active: boolean;
  }>;
  className?: string;
}) {
  const activeId = items.find((item) => item.active)?.id ?? items[0]?.id ?? null;
  return (
    <div
      className={cn(
        "shrink-0 border-b border-border/80 bg-card px-6 py-2 max-md:px-4",
        className,
      )}
    >
      <Tabs
        value={activeId}
        onValueChange={(next) => {
          const matched = items.find((item) => item.id === next);
          matched?.onClick?.();
        }}
      >
        <TabsList aria-label={ariaLabel} className="overflow-x-auto max-w-full">
          {items.map((item) =>
            item.hrefUrl ? (
              <TabsTrigger key={item.id} value={item.id} render={<a href={item.hrefUrl} />}>
                {item.label}
              </TabsTrigger>
            ) : (
              <TabsTrigger key={item.id} value={item.id} onClick={item.onClick}>
                {item.label}
              </TabsTrigger>
            ),
          )}
        </TabsList>
      </Tabs>
    </div>
  );
}

export function InlineFilterTabs<T extends string>({
  value,
  options,
  onChange,
  ariaLabel = "Filter",
}: {
  value: T;
  options: Array<{ id: T; label: string; count?: number }>;
  onChange: (next: T) => void;
  ariaLabel?: string;
}) {
  return (
    <SegmentedControlRoot
      aria-label={ariaLabel}
      value={value}
      onValueChange={(next) => {
        if (next) onChange(next as T);
      }}
    >
      <SegmentedControlThumb />
      {options.map((opt) => (
        <SegmentedControlOption key={opt.id} value={opt.id}>
          <span>{opt.label}</span>
          {opt.count !== undefined && opt.count > 0 ? (
            <span className="text-[11px] text-muted-foreground tabular-nums">({opt.count})</span>
          ) : null}
        </SegmentedControlOption>
      ))}
    </SegmentedControlRoot>
  );
}

export function CompositeSearch({
  value,
  onChange,
  placeholder,
  ariaLabel,
  fieldLabel,
}: {
  value: string;
  onChange: (next: string) => void;
  placeholder?: string;
  ariaLabel?: string;
  fieldLabel?: string;
}) {
  const { t } = useI18n();
  const prefix = fieldLabel ?? t("common.name");
  return (
    <InputGroup className="inline-flex h-8 items-center rounded-md border border-input bg-background shadow-xs transition-[color,box-shadow] focus-within:border-ring focus-within:ring-[3px] focus-within:ring-ring/50 dark:bg-input/30">
      <span className="inline-flex h-full items-center border-r border-border px-2.5 text-xs font-medium text-muted-foreground select-none whitespace-nowrap">
        {prefix}
      </span>
      <SearchIcon className="ml-2.5 size-3.5 shrink-0 text-muted-foreground opacity-60" aria-hidden="true" />
      <Input
        type="text"
        value={value}
        placeholder={placeholder ?? t("common.search")}
        aria-label={ariaLabel ?? placeholder ?? t("common.search")}
        spellCheck={false}
        autoComplete="off"
        onValueChange={onChange}
        className="h-7 w-[200px] border-0 bg-transparent px-2 text-[13px] shadow-none focus-visible:border-transparent focus-visible:ring-0 dark:bg-transparent max-sm:w-[144px]"
      />
      <InputClear
        aria-label={t("common.clear")}
        className="mr-1.5 inline-flex size-5 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-accent-foreground cursor-pointer"
      >
        <XIcon className="size-3" aria-hidden="true" />
      </InputClear>
    </InputGroup>
  );
}

export function ActionFilterBar({
  left,
  right,
  onRefresh,
  refreshing,
}: {
  left?: ReactNode;
  right?: ReactNode;
  onRefresh?: () => void;
  refreshing?: boolean;
}) {
  const { t } = useI18n();
  return (
    <PageToolbar className="mb-3.5">
      <div className="flex flex-wrap items-center gap-2">{left}</div>
      <div className="flex flex-wrap items-center gap-2">
        {right}
        {onRefresh ? (
          <Button
            variant="outline"
            size="icon"
            className="bg-card"
            disabled={refreshing}
            onClick={onRefresh}
            title={t("common.refresh")}
            aria-label={t("common.refresh")}
          >
            <RefreshIcon spin={refreshing} />
          </Button>
        ) : null}
      </div>
    </PageToolbar>
  );
}

export function TablePagination({
  total,
  page,
  pageSize,
  onPageChange,
  onPageSizeChange,
}: {
  total: number;
  page: number;
  pageSize: number;
  onPageChange: (next: number) => void;
  onPageSizeChange: (next: number) => void;
}) {
  const { t } = useI18n();
  const sizeOptions = [10, 20, 50].map((sz) => ({
    value: String(sz),
    label: t("page.perPage", { n: sz }),
  }));

  return (
    <div className="flex flex-wrap items-center justify-end gap-3 text-xs text-muted-foreground select-none">
      <span className="tabular-nums">{t("page.total", { n: total })}</span>
      <Pagination
        aria-label="Pagination"
        total={Math.max(1, total)}
        pageSize={pageSize}
        page={page}
        onPageChange={onPageChange}
      >
        <PaginationList>
          {({ items }) => (
            <>
              <PaginationItem>
                <PaginationPrevious />
              </PaginationItem>
              {items.map((item) => (
                <PaginationItem key={item}>
                  {typeof item === "number" ? (
                    <PaginationLink page={item} />
                  ) : (
                    <PaginationEllipsis />
                  )}
                </PaginationItem>
              ))}
              <PaginationItem>
                <PaginationNext />
              </PaginationItem>
            </>
          )}
        </PaginationList>
      </Pagination>
      <div className="w-[116px] shrink-0">
        <Select
          items={sizeOptions}
          value={String(pageSize)}
          onValueChange={(next) => {
            if (!next) return;
            onPageSizeChange(Number(next));
            onPageChange(1);
          }}
        >
          <SelectTrigger aria-label="Items per page" className="h-7 bg-card text-xs">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {sizeOptions.map((opt) => (
              <SelectItem key={opt.value} value={opt.value}>
                {opt.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
    </div>
  );
}

export function SegmentedControl<T extends string>({
  value,
  options,
  onChange,
  ariaLabel = "Filter",
}: {
  value: T;
  options: Array<{ id: T; label: string; count?: number }>;
  onChange: (next: T) => void;
  ariaLabel?: string;
}) {
  return (
    <SegmentedControlRoot
      aria-label={ariaLabel}
      value={value}
      onValueChange={(next) => {
        if (next) onChange(next as T);
      }}
    >
      <SegmentedControlThumb />
      {options.map((opt) => (
        <SegmentedControlOption key={opt.id} value={opt.id}>
          <span>{opt.label}</span>
          {opt.count !== undefined && opt.count > 0 ? (
            <span className="text-[11px] text-muted-foreground tabular-nums">{opt.count}</span>
          ) : null}
        </SegmentedControlOption>
      ))}
    </SegmentedControlRoot>
  );
}
