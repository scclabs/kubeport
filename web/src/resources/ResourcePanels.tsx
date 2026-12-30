import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { listFull } from "../api";
import { useI18n } from "../i18n";
import { href } from "../router";
import { Meter, Pill } from "../ui";
import { useAsync } from "../useAsync";
import { getPath, metaOf, poolMetrics, summarizePvcInventory } from "./definitions";

export interface RowClusterMeta {
  cluster: string;
  region?: string;
  displayName?: string;
}

export function ResourcePoolPanel({
  full,
  clusterMetaOf,
}: {
  full: Array<Record<string, unknown>> | undefined;
  clusterMetaOf?: (obj: Record<string, unknown>) => RowClusterMeta | undefined;
}) {
  const { locale } = useI18n();
  const pools = full ?? [];
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {pools.map((p) => {
        const m = metaOf(p);
        const cm = clusterMetaOf?.(p);
        const pm = poolMetrics(p);
        const disp = String(getPath(p, "spec.displayName") ?? m.name);
        const gpuModel = String(getPath(p, "spec.gpuModel") ?? "");
        const rdma = Boolean(getPath(p, "spec.rdma"));
        const rawBuckets = getPath(p, "status.freeGPUBuckets");
        const buckets: Array<[string, number]> =
          rawBuckets && typeof rawBuckets === "object" && !Array.isArray(rawBuckets)
            ? Object.entries(rawBuckets as Record<string, unknown>)
                .map(([k, v]) => [k, Number(v ?? 0)] as [string, number])
                .filter(([, n]) => n > 0)
                .sort((a, b) => Number(b[0]) - Number(a[0]))
            : [];
        return (
          <Card key={`${cm?.cluster ?? ""}/${m.name}`} className="flex flex-col gap-2 px-4 py-3.5">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate font-semibold text-foreground">{disp}</span>
              <div className="flex flex-wrap items-center gap-1">
                {cm?.cluster ? (
                  <Pill label={cm.region ? `${cm.region} · ${cm.cluster}` : cm.cluster} tone="live" />
                ) : null}
                {gpuModel ? <Pill label={gpuModel} tone="ready" /> : null}
                {rdma ? <Badge variant="outline">RDMA</Badge> : null}
                <span className="font-mono text-[11px] text-muted-foreground">
                  {pm.totalNodes > 0
                    ? `${pm.totalNodes} ${locale === "zh" ? "节点" : "nodes"}`
                    : m.name}
                </span>
              </div>
            </div>
            {pm.totalGPU > 0 ? (
              <Meter
                label={
                  locale === "zh"
                    ? `GPU 已分配（空闲 ${pm.freeGPU} 卡${pm.hotSpareGPU > 0 ? ` · 热备 ${pm.hotSpareGPU}` : ""}）`
                    : `GPUs used (${pm.freeGPU} free${pm.hotSpareGPU > 0 ? ` · ${pm.hotSpareGPU} spare` : ""})`
                }
                used={pm.allocatedGPU}
                total={pm.totalGPU}
              />
            ) : (
              <div className="font-mono text-[11px] text-muted-foreground">
                {locale === "zh" ? "纯 CPU 池" : "CPU-only pool"} · {m.name}
              </div>
            )}
            {buckets.length > 0 || pm.unhealthyNodes > 0 ? (
              <div className="flex flex-wrap gap-1.5 pt-1">
                {buckets.slice(0, 5).map(([gpus, nodes]) => (
                  <Badge key={gpus} variant="secondary" className="font-mono text-[11px]">
                    {locale === "zh" ? `${gpus}卡空闲 × ${nodes}节点` : `${gpus}GPU free × ${nodes}n`}
                  </Badge>
                ))}
                {pm.unhealthyNodes > 0 ? (
                  <Pill
                    label={
                      locale === "zh"
                        ? `${pm.unhealthyNodes} 异常节点`
                        : `${pm.unhealthyNodes} unhealthy`
                    }
                    tone="failed"
                  />
                ) : null}
              </div>
            ) : null}
          </Card>
        );
      })}
    </div>
  );
}

export function LadderPanel({
  full,
  clusterMetaOf,
}: {
  full: Array<Record<string, unknown>> | undefined;
  clusterMetaOf?: (obj: Record<string, unknown>) => RowClusterMeta | undefined;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const suites = full ?? [];
  if (suites.length === 0) {
    return null;
  }
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {suites.map((s) => {
        const m = metaOf(s);
        const cm = clusterMetaOf?.(s);
        const rawWorkerCounts = getPath(s, "spec.workerCounts");
        const ladder = Array.isArray(rawWorkerCounts)
          ? rawWorkerCounts.map((n) => Number(n)).filter((n) => Number.isFinite(n))
          : [];
        const rawResults = getPath(s, "status.results");
        const resultsArr = Array.isArray(rawResults)
          ? (rawResults as Array<Record<string, unknown>>)
          : [];
        const completed = resultsArr.filter(
          (r) => String(r?.phase ?? "").toLowerCase() === "succeeded",
        ).length || resultsArr.length;
        const total = ladder.length;
        const phase = String(getPath(s, "status.phase") ?? "Pending");
        const currentWorkers = getPath(s, "status.currentWorkers");
        const bestMetric = getPath(s, "status.bestMetric");
        return (
          <Card
            key={`${cm?.cluster ?? ""}/${m.namespace ?? ""}/${m.name}`}
            className="flex flex-col gap-1.5 px-4 py-3"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="font-semibold text-foreground">{m.name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="font-mono text-[11px] text-muted-foreground">{phase}</span>
            </div>
            {total > 0 ? (
              <Meter
                label={zh ? "阶梯评测进度" : "Benchmark steps"}
                used={completed}
                total={total}
              />
            ) : null}
            <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-muted-foreground">
              <span>
                {ladder.length > 0
                  ? `${zh ? "规模梯度" : "Worker counts"}: [${ladder.join(", ")}]`
                  : zh
                    ? "未配置梯度"
                    : "no worker counts"}
              </span>
              {currentWorkers ? (
                <span>· {zh ? `当前 ${String(currentWorkers)}w` : `cur ${String(currentWorkers)}w`}</span>
              ) : null}
              {bestMetric !== undefined && bestMetric !== null && bestMetric !== "" ? (
                <span>· best={String(bestMetric)}</span>
              ) : null}
            </div>
          </Card>
        );
      })}
    </div>
  );
}

export function PvcSummaryPanel({
  items,
  workspace,
  workspaceSummary,
  volumeTrashEnabled = false,
}: {
  items: Array<Record<string, unknown>>;
  workspace: string;
  workspaceSummary?: Record<string, unknown>;
  volumeTrashEnabled?: boolean;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const summary = summarizePvcInventory(items, workspaceSummary);

  const trashAsync = useAsync(
    () =>
      volumeTrashEnabled
        ? listFull("trashedvolumes", workspace || undefined).catch(() => [])
        : Promise.resolve([]),
    [volumeTrashEnabled, workspace, items.length],
  );
  const trashedCount = (trashAsync.data ?? []).length;

  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      <Card className="flex flex-col gap-2 px-4 py-3.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted-foreground">
            {zh ? "持久卷概览" : "Volume Count"}
          </span>
          <span className="font-mono text-lg font-semibold text-foreground">{summary.total}</span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Pill label={zh ? `已绑定 ${summary.bound}` : `${summary.bound} Bound`} tone="ready" />
          {summary.pending > 0 ? (
            <Pill label={zh ? `等待中 ${summary.pending}` : `${summary.pending} Pending`} tone="degraded" />
          ) : null}
          {summary.resizing > 0 ? (
            <Pill label={zh ? `扩容中 ${summary.resizing}` : `${summary.resizing} Resizing`} tone="live" />
          ) : null}
          {summary.terminating > 0 ? (
            <Pill
              label={zh ? `删除中 ${summary.terminating}` : `${summary.terminating} Terminating`}
              tone="failed"
            />
          ) : null}
        </div>
      </Card>

      <Card className="flex flex-col gap-2 px-4 py-3.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-xs font-medium text-muted-foreground">
            {zh ? "已申请存储容量" : "Allocated Storage"}
          </span>
          <span className="font-mono text-lg font-semibold text-foreground">
            {summary.totalLabel}
            {summary.quotaMaxLabel ? (
              <span className="ml-1 text-xs font-normal text-muted-foreground">
                / {summary.quotaMaxLabel}
              </span>
            ) : null}
          </span>
        </div>
        {summary.quotaMaxBytes && summary.quotaMaxBytes > 0 ? (() => {
          const rawPct = (summary.totalBytes / summary.quotaMaxBytes) * 100;
          const pctLabel =
            summary.totalBytes > 0 && rawPct < 1
              ? "<1%"
              : `${Math.min(999, Math.round(rawPct))}%`;
          return (
            <Meter
              label={zh ? "工作空间存储配额使用率" : "Workspace Storage Quota"}
              used={summary.totalBytes}
              total={summary.quotaMaxBytes}
              valueLabel={pctLabel}
            />
          );
        })() : (
          <span className="text-xs text-muted-foreground">
            {zh ? "按已绑定及申请中的持久卷汇总容量" : "Sum across Bound & requested PVCs in scope"}
          </span>
        )}
      </Card>

      {volumeTrashEnabled ? (
        <Card className="flex flex-col justify-between gap-2 px-4 py-3.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-muted-foreground">
              {zh ? "存储回收站 (voltrash)" : "Recycle Bin (voltrash)"}
            </span>
            <Badge variant={trashedCount > 0 ? "info" : "secondary"} className="font-mono">
              {trashedCount}
            </Badge>
          </div>
          <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
            <span>
              {trashedCount > 0
                ? zh
                  ? `有 ${trashedCount} 个已删除卷待过期，可随时恢复`
                  : `${trashedCount} deleted volume(s) restorable`
                : zh
                  ? "删除 PVC 后会暂存回收站防止误删"
                  : "Deleted PVCs land here before reclamation"}
            </span>
            <a
              href={href({
                view: "resource",
                tab: "trashedvolumes",
                workspace: workspace || undefined,
              })}
              className="ve-link-action shrink-0"
            >
              {zh ? "查看回收站" : "Open"}
            </a>
          </div>
        </Card>
      ) : null}
    </div>
  );
}
