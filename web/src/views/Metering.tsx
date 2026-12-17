import { useMemo, useState } from "react";
import { ActivityIcon, ExternalLinkIcon, RefreshCwIcon } from "lucide-react";
import { usageTotals, type MetricTotal, type UsageGroupBy } from "../api";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import { useI18n } from "../i18n";
import type { ViewProps } from "../viewprops";
import { Empty, Metric, Notice, PageHeader, Pill } from "../ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Page, PageBody, PageToolbar } from "@/components/console/page";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";

type RangePreset = "today" | "7d" | "30d" | "mtd" | "custom";

const METRIC_ORDER = [
  "cpu-core-hours",
  "memory-gib-hours",
  "gpu-hours",
  "rdma-hours",
  "storage-gib-hours",
  "running-hours",
  "estimated-cost",
];

function metricLabel(locale: string, metric: string): string {
  const zh = locale === "zh";
  switch (metric) {
    case "cpu-core-hours":
      return zh ? "CPU 核·时" : "CPU Core-Hours";
    case "memory-gib-hours":
      return zh ? "内存 GiB·时" : "Memory GiB·h";
    case "gpu-hours":
      return zh ? "GPU 卡·时" : "GPU Hours";
    case "rdma-hours":
      return zh ? "RDMA 卡·时" : "RDMA Hours";
    case "storage-gib-hours":
      return zh ? "存储 GiB·时" : "Storage GiB·h";
    case "running-hours":
      return zh ? "运行时长 (h)" : "Running Hours";
    case "estimated-cost":
      return zh ? "估算费用" : "Estimated Cost";
    default:
      return metric;
  }
}

function num(value: string | number | undefined): string {
  if (value === undefined || value === "") return "—";
  const n = Number(value);
  if (!Number.isFinite(n)) return String(value);
  return n.toLocaleString(undefined, { maximumFractionDigits: 2 });
}

function isoDate(d: Date): string {
  return d.toISOString().slice(0, 10);
}

function presetWindow(preset: RangePreset): { from: string; to: string } {
  const now = new Date();
  const end = now.toISOString();
  switch (preset) {
    case "today": {
      const start = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate()));
      return { from: start.toISOString(), to: end };
    }
    case "7d":
    case "30d": {
      const days = preset === "7d" ? 7 : 30;
      const start = new Date(now.getTime() - days * 24 * 3600 * 1000);
      return { from: start.toISOString(), to: end };
    }
    case "mtd": {
      const start = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1));
      return { from: start.toISOString(), to: end };
    }
    default:
      return { from: "", to: "" };
  }
}

/** Local datetime-local string -> RFC3339. */
function rfc3339(local: string): string | undefined {
  if (!local) return undefined;
  const d = new Date(local);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

export function MeteringView({ fleet, workspace }: ViewProps) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [preset, setPreset] = useState<RangePreset>("30d");
  const [groupBy, setGroupBy] = useState<UsageGroupBy>("instanceType");
  const [refreshTick, setRefreshTick] = useState(0);
  const [customFrom, setCustomFrom] = useState("");
  const [customTo, setCustomTo] = useState("");

  const scope = workspace || "";
  const window = useMemo(() => {
    void refreshTick;
    if (preset === "custom") {
      return { from: rfc3339(customFrom), to: rfc3339(customTo) };
    }
    const p = presetWindow(preset);
    return { from: p.from, to: p.to };
  }, [preset, customFrom, customTo, refreshTick]);

  const usage = useAsync(
    () => (scope ? usageTotals(scope, window.from, window.to, groupBy) : Promise.resolve(undefined)),
    [scope, window.from, window.to, groupBy],
  );

  const handleRefresh = () => {
    if (preset !== "custom") {
      setRefreshTick((n) => n + 1);
    } else {
      usage.reload();
    }
  };

  const totals = useMemo(() => {
    const map = new Map<string, MetricTotal>();
    for (const total of usage.data?.totals ?? []) {
      map.set(total.metric, total);
    }
    return map;
  }, [usage.data]);

  const metricRows = useMemo(() => {
    const known = METRIC_ORDER.filter((m) => totals.has(m));
    const extra = [...totals.keys()].filter((m) => !METRIC_ORDER.includes(m));
    return [...known, ...extra];
  }, [totals]);

  const byInstanceType = usage.data?.byInstanceType ?? [];
  const recordCount = usage.data?.clusters.reduce((acc, c) => acc + c.recordCount, 0) ?? 0;

  const presets: Array<{ id: RangePreset; label: string }> = [
    { id: "today", label: t("metering.today") },
    { id: "7d", label: t("metering.7d") },
    { id: "30d", label: t("metering.30d") },
    { id: "mtd", label: t("metering.mtd") },
    { id: "custom", label: zh ? "自定义" : "Custom" },
  ];

  const rawRecordsHref = href({
    view: "resource",
    tab: "resourceusages",
    workspace: scope || undefined,
  });

  return (
    <Page>
      <PageHeader
        title={t("metering.title")}
        badges={
          <>
            <Pill label={scope ? `${t("shell.workspaceFull")}: ${scope}` : t("cluster.allWsTag")} />
            {usage.data ? <Badge variant="secondary">{zh ? `${recordCount} 条记录` : `${recordCount} records`}</Badge> : null}
          </>
        }
        extra={
          <div className="flex items-center gap-2">
            <Button
              variant="outline"
              size="sm"
              onClick={() => navigate({ view: "resource", tab: "resourceusages", workspace: scope || undefined })}
            >
              <ExternalLinkIcon className="h-3.5 w-3.5" aria-hidden="true" />
              {t("metering.records")}
            </Button>
            <Button variant="outline" size="sm" disabled={usage.pending} onClick={handleRefresh}>
              <RefreshCwIcon className={usage.pending ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
          </div>
        }
      />
      <PageBody>
        <PageToolbar>
          <div className="flex flex-wrap items-end gap-3">
            <div className="flex flex-wrap items-center gap-1.5">
              {presets.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  className={`ve-pill-btn ${preset === p.id ? "active" : ""}`.trim()}
                  onClick={() => setPreset(p.id)}
                >
                  <span>{p.label}</span>
                </button>
              ))}
            </div>
            {preset === "custom" ? (
              <>
                <div className="flex flex-col gap-1">
                  <Label htmlFor="kp-usage-from" className="text-[11.5px]">
                    {t("metering.from")}
                  </Label>
                  <Input
                    id="kp-usage-from"
                    type="datetime-local"
                    className="h-8 w-[200px] text-xs"
                    value={customFrom}
                    onChange={(event) => setCustomFrom(event.target.value)}
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <Label htmlFor="kp-usage-to" className="text-[11.5px]">
                    {t("metering.to")}
                  </Label>
                  <Input
                    id="kp-usage-to"
                    type="datetime-local"
                    className="h-8 w-[200px] text-xs"
                    value={customTo}
                    onChange={(event) => setCustomTo(event.target.value)}
                  />
                </div>
              </>
            ) : (
              <span className="font-mono text-[11.5px] text-muted-foreground">
                {window.from && window.to ? `${isoDate(new Date(window.from))} → ${isoDate(new Date(window.to))}` : "—"}
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[11.5px] text-muted-foreground">
              {zh ? "分组维度：" : "Group by:"}
            </span>
            {(
              [
                { id: "instanceType", label: zh ? "实例规格" : "Instance Type" },
                { id: "workload", label: zh ? "工作负载" : "Workload" },
                { id: "kind", label: zh ? "资源类型" : "Kind" },
              ] as const
            ).map((g) => (
              <button
                key={g.id}
                type="button"
                className={`ve-pill-btn ${groupBy === g.id ? "active" : ""}`.trim()}
                onClick={() => setGroupBy(g.id)}
              >
                <span>{g.label}</span>
              </button>
            ))}
          </div>
        </PageToolbar>

        {scope === "" ? (
          <Empty
            title={t("metering.needNamespaceTitle")}
            body={t("metering.needNamespaceBody")}
            action={
              fleet.allWorkspaces.length > 0 ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => navigate({ view: "metering", workspace: fleet.allWorkspaces[0].name })}
                >
                  {t("common.open")}
                </Button>
              ) : undefined
            }
          />
        ) : (
          <>
            {usage.error ? <Notice kind="error" message={usage.error.message} hint={usage.error.hint} /> : null}

            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-3">
              {usage.pending && !usage.data
                ? Array.from({ length: 6 }).map((_, idx) => (
                    <Metric key={idx} label="…" value="—" />
                  ))
                : metricRows.length === 0
                  ? <Metric label={zh ? "用量" : "Usage"} value="0" icon={<ActivityIcon className="h-3.5 w-3.5" />} />
                  : metricRows.map((metric) => (
                      <Metric
                        key={metric}
                        label={metricLabel(locale, metric)}
                        value={num(totals.get(metric)?.quantity)}
                        foot={metric}
                        icon={<ActivityIcon className="h-3.5 w-3.5" />}
                      />
                    ))}
            </div>

            <div className="flex flex-col gap-2">
              <h2 className="text-[13px] font-semibold text-foreground">
                {groupBy === "workload"
                  ? zh
                    ? "按工作负载聚合明细"
                    : "Usage Breakdown by Workload"
                  : groupBy === "kind"
                    ? zh
                      ? "按资源类型聚合明细"
                      : "Usage Breakdown by Kind"
                    : t("metering.bySpecTitle")}
              </h2>
              <DataTable>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>
                        {groupBy === "workload"
                          ? zh
                            ? "工作负载"
                            : "Workload"
                          : groupBy === "kind"
                            ? zh
                              ? "资源类型"
                              : "Kind"
                            : t("metering.colInstanceType")}
                      </TableHead>
                      <TableHead>{t("metering.metric")}</TableHead>
                      <TableHead className="text-right">{t("metering.colQuantity")}</TableHead>
                      <TableHead className="text-right">{t("metering.colRecords")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {usage.pending && !usage.data ? (
                      <TableEmpty colSpan={4}>
                        <div className="py-8 text-center text-xs text-muted-foreground">…</div>
                      </TableEmpty>
                    ) : byInstanceType.length === 0 ? (
                      <TableEmpty colSpan={4}>
                        <Empty flat title={t("metering.noRecordsTitle")} body={t("metering.noRecordsBody")} />
                      </TableEmpty>
                    ) : (
                      byInstanceType.map((row, idx) => (
                        <TableRow key={`${row.instanceType}-${row.kind ?? ""}-${row.metric}-${idx}`}>
                          <TableCell className="font-mono text-xs">
                            <span>{row.instanceType || "—"}</span>
                            {row.kind ? (
                              <Badge variant="outline" className="ml-2 font-mono text-[10.5px]">
                                {row.kind}
                              </Badge>
                            ) : null}
                          </TableCell>
                          <TableCell className="font-mono text-xs text-muted-foreground">
                            {row.metric ? metricLabel(locale, row.metric) : "—"}
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums">
                            {num(row.quantity)}
                          </TableCell>
                          <TableCell className="text-right font-mono text-xs tabular-nums text-muted-foreground">
                            {row.records}
                          </TableCell>
                        </TableRow>
                      ))
                    )}
                  </TableBody>
                </Table>
              </DataTable>
            </div>

            <p className="text-xs text-muted-foreground">
              {zh ? (
                <>
                  原始计量流水可在 <a className="underline" href={rawRecordsHref}>计量记录</a> 中查看；当集群计量器配置了单价估算时同步展示估算费用。
                </>
              ) : (
                <>
                  Raw records live under <a className="underline" href={rawRecordsHref}>Metering records</a>. Estimated cost is shown when metering records carry cost fields.
                </>
              )}
            </p>
          </>
        )}
      </PageBody>
    </Page>
  );
}
