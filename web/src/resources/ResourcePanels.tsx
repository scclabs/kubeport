import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { useI18n } from "../i18n";
import { Meter, Pill } from "../ui";
import { getPath, metaOf, poolMetrics } from "./definitions";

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
