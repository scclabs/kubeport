import { useState } from "react";
import {
  execSandbox,
  listFull,
  releaseSandboxClaim,
  type ExecResult,
} from "../api";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  ControlledSheet,
  SheetBody,
  SheetCloseButton,
  SheetHeader,
  SheetTitle,
} from "../components/ui/sheet";
import { useI18n } from "../i18n";
import { Meter, Notice, Pill, StatusBadge, timeAgo } from "../ui";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { getPath, metaOf, phaseOf, poolMetrics } from "./definitions";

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
        const mode = String(getPath(p, "spec.mode") ?? "");
        const rdma = Boolean(
          getPath(p, "spec.rdmaEnabled") ??
            getPath(p, "spec.rdma.enabled") ??
            getPath(p, "spec.rdma"),
        );
        const rawSlots = getPath(p, "status.startableCounts");
        const slots: Array<[string, number]> =
          rawSlots && typeof rawSlots === "object" && !Array.isArray(rawSlots)
            ? Object.entries(rawSlots as Record<string, unknown>)
                .map(([k, v]) => [k, Number(v ?? 0)] as [string, number])
                .filter(([, n]) => n > 0)
            : [];
        return (
          <Card key={`${cm?.cluster ?? ""}/${m.name}`} className="flex flex-col gap-2 px-4 py-3.5">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate font-semibold text-foreground">{disp}</span>
              <div className="flex flex-wrap items-center gap-1">
                {cm?.cluster ? (
                  <Pill label={cm.region ? `${cm.region} · ${cm.cluster}` : cm.cluster} tone="live" />
                ) : null}
                {mode ? <Pill label={mode} /> : null}
                {rdma ? <Pill label="RDMA" tone="ready" /> : null}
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
                    ? `GPU 已分配（空闲 ${pm.freeGPU} 卡）`
                    : `GPUs used (${pm.freeGPU} free)`
                }
                used={pm.allocatedGPU}
                total={pm.totalGPU}
              />
            ) : (
              <div className="font-mono text-[11px] text-muted-foreground">
                {locale === "zh" ? "纯 CPU" : "CPU-only"} · {m.name}
              </div>
            )}
            {slots.length > 0 ? (
              <div className="flex flex-wrap gap-1.5 pt-1">
                {slots.slice(0, 5).map(([flavor, count]) => (
                  <Badge key={flavor} variant="secondary" className="font-mono text-[11px]">
                    {flavor} × {count}
                  </Badge>
                ))}
              </div>
            ) : null}
          </Card>
        );
      })}
    </div>
  );
}

export function PoolPanel({
  full,
  clusterMetaOf,
}: {
  full: Array<Record<string, unknown>> | undefined;
  clusterMetaOf?: (obj: Record<string, unknown>) => RowClusterMeta | undefined;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const pools = (full ?? []) as Array<
    Record<string, unknown> & {
      metadata?: { name?: string; namespace?: string };
      status?: { phase?: string; warm?: number; claimed?: number; total?: number };
    }
  >;
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {pools.map((p) => {
        const name = p.metadata?.name ?? "—";
        const cm = clusterMetaOf?.(p);
        const st = p.status ?? {};
        const warm = st.warm ?? 0;
        const total = st.total ?? 0;
        return (
          <Card
            key={`${cm?.cluster ?? ""}/${p.metadata?.namespace ?? ""}/${name}`}
            className="flex flex-col gap-1.5 px-4 py-3"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="font-semibold text-foreground">{name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="font-mono text-[11px] text-muted-foreground">{st.phase ?? "—"}</span>
            </div>
            <Meter label={zh ? "预热 / 总量" : "warm / total"} used={warm} total={total} />
            <div className="font-mono text-[11px] text-muted-foreground">
              {zh
                ? `预热 ${warm} · 已申领 ${st.claimed ?? 0} · 总计 ${total}`
                : `warm ${warm} · claimed ${st.claimed ?? 0} · total ${total}`}
            </div>
          </Card>
        );
      })}
    </div>
  );
}

export function RoleTopology({
  full,
  clusterMetaOf,
}: {
  full: Array<Record<string, unknown>> | undefined;
  clusterMetaOf?: (obj: Record<string, unknown>) => RowClusterMeta | undefined;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const jobs = (full ?? []) as Array<
    Record<string, unknown> & {
      metadata?: { name?: string; namespace?: string };
      spec?: {
        rollout?: { replicas?: number };
        environment?: { concurrency?: number } | null;
        trainer?: { nodes?: number };
      };
      status?: {
        phase?: string;
        step?: number;
        totalSteps?: number;
        rolloutReady?: boolean;
        envReady?: boolean;
        trainerReady?: boolean;
        lastWeightSyncTime?: string;
        latestCheckpoint?: string;
      };
    }
  >;
  if (jobs.length === 0) {
    return null;
  }
  const role = (label: string, ready: boolean | undefined, present: boolean, count?: number) =>
    present ? (
      <Pill
        label={`${label} ${count ? `${count}× ` : ""}${ready ? (zh ? "就绪" : "ready") : zh ? "启动中" : "starting"}`}
        tone={ready ? "ready" : "degraded"}
      />
    ) : null;
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {jobs.map((j) => {
        const name = j.metadata?.name ?? "—";
        const cm = clusterMetaOf?.(j);
        const st = j.status ?? {};
        const step = st.step ?? 0;
        const total = st.totalSteps ?? 0;
        return (
          <Card
            key={`${cm?.cluster ?? ""}/${j.metadata?.namespace ?? ""}/${name}`}
            className="flex flex-col gap-2 px-4 py-3"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="font-semibold text-foreground">{name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="font-mono text-[11px] text-muted-foreground">{st.phase ?? "—"}</span>
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {role(zh ? "推理采样" : "rollout", st.rolloutReady, Boolean(j.spec?.rollout), j.spec?.rollout?.replicas)}
              {role(zh ? "沙箱环境" : "env", st.envReady, Boolean(j.spec?.environment), j.spec?.environment?.concurrency)}
              {role(zh ? "训练器" : "trainer", st.trainerReady, Boolean(j.spec?.trainer), j.spec?.trainer?.nodes)}
            </div>
            {total > 0 ? <Meter label={zh ? "训练步数" : "optimization step"} used={step} total={total} /> : null}
            <div className="font-mono text-[11px] text-muted-foreground">
              {zh ? "权重同步" : "weights synced"} {timeAgo(st.lastWeightSyncTime)}
              {st.latestCheckpoint ? ` · ${st.latestCheckpoint}` : ""}
            </div>
          </Card>
        );
      })}
    </div>
  );
}

interface BenchmarkResultRow {
  workers?: number;
  metric?: { name?: string; value?: number; unit?: string };
  passed?: boolean;
}

function fmtMetric(metric: BenchmarkResultRow["metric"]): string {
  if (typeof metric?.value !== "number") {
    return "";
  }
  return `${metric.value}${metric.unit ? ` ${metric.unit}` : ""}`;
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
  const suites = (full ?? []) as Array<
    Record<string, unknown> & {
      metadata?: { name?: string; namespace?: string };
      spec?: { pattern?: string; ladder?: number[]; rdma?: boolean };
      status?: { phase?: string; currentStep?: number; bestMetric?: BenchmarkResultRow; results?: unknown[] };
    }
  >;
  if (suites.length === 0) {
    return null;
  }
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {suites.map((s) => {
        const name = s.metadata?.name ?? "—";
        const cm = clusterMetaOf?.(s);
        const st = s.status ?? {};
        const ladder = s.spec?.ladder ?? [];
        const at = st.currentStep ?? 0;
        const best = st.bestMetric;
        const bestText = fmtMetric(best?.metric);
        return (
          <Card
            key={`${cm?.cluster ?? ""}/${s.metadata?.namespace ?? ""}/${name}`}
            className="flex flex-col gap-1.5 px-4 py-3"
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="font-semibold text-foreground">{name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="font-mono text-[11px] text-muted-foreground">
                {s.spec?.pattern ?? "—"} · {st.phase ?? "—"}
              </span>
            </div>
            {ladder.length > 0 ? <Meter label={zh ? "阶梯压测步数" : "ladder step"} used={at} total={ladder.length} /> : null}
            <div className="font-mono text-[11px] text-muted-foreground">
              {ladder.length > 0
                ? zh
                  ? `当前 ${ladder[Math.min(at, ladder.length - 1)] ?? "—"} workers`
                  : `at ${ladder[Math.min(at, ladder.length - 1)] ?? "—"} workers`
                : zh
                  ? "未配置梯度"
                  : "no ladder"}
              {bestText
                ? ` · ${zh ? "最优" : "best"} ${bestText}${best?.workers ? ` @ ${best.workers} workers` : ""}`
                : ""}
            </div>
          </Card>
        );
      })}
    </div>
  );
}

export function NetworkAccessPanel({
  full,
  workspace,
}: {
  full: Array<Record<string, unknown>> | undefined;
  workspace: string;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const items = full ?? [];

  const grouped = new Map<string, Array<Record<string, unknown>>>();
  for (const obj of items) {
    const m = metaOf(obj);
    const ws = String(getPath(obj, "spec.workspace") ?? m.namespace ?? workspace ?? "").trim();
    if (!ws) continue;
    const list = grouped.get(ws) ?? [];
    list.push(obj);
    grouped.set(ws, list);
  }
  if (workspace && !grouped.has(workspace)) {
    grouped.set(workspace, []);
  }
  const entries = [...grouped.entries()].sort(([a], [b]) => a.localeCompare(b));
  if (entries.length === 0) {
    return null;
  }

  const postureFor = (allow: number, deny: number) => {
    if (allow > 0 && deny > 0) {
      return {
        label: zh ? "白名单 + 黑名单" : "Allowlist + Blocklist",
        tone: "ready" as const,
      };
    }
    if (allow > 0) {
      return {
        label: zh ? "白名单限制" : "Allowlist",
        tone: "ready" as const,
      };
    }
    if (deny > 0) {
      return {
        label: zh ? "黑名单拦截" : "Blocklist",
        tone: "degraded" as const,
      };
    }
    return {
      label: zh ? "默认放行" : "Default Open",
      tone: "" as const,
    };
  };

  return (
    <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
      {entries.map(([ws, list]) => {
        let activeCount = 0;
        let egressAllow = 0;
        let egressDeny = 0;
        let ingressAllow = 0;
        let ingressDeny = 0;
        for (const obj of list) {
          if (getPath(obj, "spec.disabled") === true) continue;
          if (phaseOf(obj).toLowerCase() === "invalid") continue;
          const cidrs = Array.isArray(getPath(obj, "spec.cidrs"))
            ? (getPath(obj, "spec.cidrs") as unknown[]).filter(Boolean)
            : [];
          activeCount++;
          if (cidrs.length === 0) continue;
          const mode = String(getPath(obj, "spec.mode") ?? "Allowlist");
          const dir = String(getPath(obj, "spec.direction") ?? "Egress") || "Egress";
          const isDeny = mode === "Blocklist";
          if (dir === "Egress" || dir === "Both") {
            if (isDeny) egressDeny++;
            else egressAllow++;
          }
          if (dir === "Ingress" || dir === "Both") {
            if (isDeny) ingressDeny++;
            else ingressAllow++;
          }
        }
        const eg = postureFor(egressAllow, egressDeny);
        const ig = postureFor(ingressAllow, ingressDeny);
        return (
          <Card key={ws} className="flex flex-col gap-2.5 px-4 py-3.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-mono font-semibold text-foreground">{ws}</span>
              <Pill
                label={zh ? `${activeCount} 条生效规则` : `${activeCount} active`}
                tone={activeCount > 0 ? "live" : ""}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs text-muted-foreground">
                  {zh ? "出站 (Egress)" : "Egress"}
                </span>
                <div className="flex items-center gap-1.5">
                  <Pill label={eg.label} tone={eg.tone} />
                  <span className="font-mono text-[11px] text-muted-foreground">
                    {zh
                      ? `${egressAllow} 白 / ${egressDeny} 黑`
                      : `${egressAllow} allow / ${egressDeny} deny`}
                  </span>
                </div>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs text-muted-foreground">
                  {zh ? "入站 (Ingress)" : "Ingress"}
                </span>
                <div className="flex items-center gap-1.5">
                  <Pill label={ig.label} tone={ig.tone} />
                  <span className="font-mono text-[11px] text-muted-foreground">
                    {zh
                      ? `${ingressAllow} 白 / ${ingressDeny} 黑`
                      : `${ingressAllow} allow / ${ingressDeny} deny`}
                  </span>
                </div>
              </div>
            </div>
            <div className="text-[11px] text-muted-foreground">
              {zh
                ? "黑名单优先于白名单 · 保留同空间通信、CoreDNS 与控制面流量（出站排除 AI 沙箱）"
                : "Blocklist overrides allowlist · Intra-workspace, CoreDNS & control-plane preserved (sandboxes isolated separately)"}
            </div>
          </Card>
        );
      })}
    </div>
  );
}

interface ClaimDetail {
  pool?: string;
  phase?: string;
  sandboxName?: string;
  expiresAt?: string;
}

function detailOf(full: Array<Record<string, unknown>> | undefined, name: string): ClaimDetail {
  const found = (full ?? []).find(
    (obj) => (obj.metadata as { name?: string } | undefined)?.name === name,
  );
  if (!found) {
    return {};
  }
  const spec = (found.spec ?? {}) as { pool?: string };
  const status = (found.status ?? {}) as ClaimDetail;
  return { pool: spec.pool, ...status };
}

function formatExchange(command: string, result: ExecResult): string {
  const parts = [`$ ${command}`];
  if (result.stdout) {
    parts.push(result.stdout.replace(/\s+$/, ""));
  }
  if (result.stderr) {
    parts.push(`[stderr] ${result.stderr.replace(/\s+$/, "")}`);
  }
  if (result.exitCode !== 0) {
    parts.push(`[exit ${result.exitCode}]`);
  }
  return parts.join("\n");
}

export function SandboxDrawer({
  workspace,
  claim,
  cluster,
  onClose,
  onChanged,
}: {
  workspace: string;
  claim: string;
  cluster?: string;
  onClose: () => void;
  onChanged: () => void;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const name = claim;
  const [command, setCommand] = useState("echo hello from $(hostname)");
  const [container, setContainer] = useState("");
  const [commands, setCommands] = useState<string[]>([]);
  const [formError, setFormError] = useState("");
  const detail = useAsync(
    () => (workspace ? listFull("sandboxclaims", workspace, undefined, cluster) : Promise.resolve([])),
    [workspace, cluster],
  );
  const info = detailOf(detail.data, name);

  const run = useMutation(
    async (): Promise<ExecResult> => {
      const trimmed = command.trim();
      const shellMatch = /^(?:\/bin\/)?sh\s+-c\s+(.+)$/.exec(trimmed);
      let argv: string[];
      if (shellMatch) {
        const inner = (shellMatch[1] ?? "").trim();
        const unwrapped =
          (inner.startsWith("'") && inner.endsWith("'")) ||
          (inner.startsWith('"') && inner.endsWith('"'))
            ? inner.slice(1, -1)
            : inner;
        argv = ["sh", "-c", unwrapped];
      } else if (/[|&;<>()$`'"\\]/.test(trimmed)) {
        argv = ["sh", "-c", trimmed];
      } else {
        argv = trimmed.split(/\s+/);
      }
      return execSandbox(name, argv, workspace || undefined, container.trim() || undefined, cluster);
    },
    (result) => {
      setCommands((prev) => [...prev, formatExchange(command.trim(), result)]);
      detail.reload();
    },
  );

  const release = useMutation(
    () => releaseSandboxClaim(name, workspace || undefined, cluster),
    () => {
      onChanged();
      onClose();
    },
  );

  const submit = () => {
    if (!workspace) {
      setFormError(
        zh
          ? "请先在左侧边栏选择工作空间，才能定位沙箱所属命名空间。"
          : "select a workspace in the sidebar: kp-apiserver resolves the sandbox in that namespace",
      );
      return;
    }
    if (!command.trim()) {
      setFormError(zh ? "请输入要执行的命令。" : "enter a command to run");
      return;
    }
    setFormError("");
    run.run(`ran on ${name}`, undefined);
  };

  const released = (info.phase ?? "").toLowerCase() === "released";
  const output = commands.join("\n\n");

  return (
    <ControlledSheet open onClose={onClose} ariaLabel={`Sandbox ${name}`}>
      <SheetHeader>
        <div>
          <div className="eyebrow">
            SandboxClaim · {workspace || "—"}
            {cluster ? ` · ${cluster}` : ""}
          </div>
          <SheetTitle className="font-mono">{name}</SheetTitle>
          <div className="text-xs text-muted-foreground">
            {zh ? "沙箱池" : "pool"} {info.pool || "—"} · {zh ? "沙箱实例" : "sandbox"} {info.sandboxName || "—"}
            {info.expiresAt ? ` · ${zh ? "过期时间" : "expires"} ${info.expiresAt}` : ""}
          </div>
        </div>
        <div className="flex items-center gap-2">
          {info.phase ? <StatusBadge phase={info.phase} /> : null}
          <SheetCloseButton label={t("common.close")} />
        </div>
      </SheetHeader>

      <SheetBody>
        <div className="flex flex-col gap-2">
          <Label htmlFor="sandbox-command">{zh ? "执行命令" : "Command"}</Label>
          <div className="flex items-center gap-2">
            <Input
              id="sandbox-command"
              value={command}
              spellCheck={false}
              autoComplete="off"
              disabled={run.pending || released}
              className="flex-1 font-mono"
              onChange={(ev) => setCommand(ev.target.value)}
              onKeyDown={(ev) => {
                if (ev.key === "Enter") {
                  submit();
                }
              }}
            />
            <Button disabled={run.pending || released} onClick={submit}>
              {run.pending ? (zh ? "执行中…" : "Running…") : zh ? "执行" : "Exec"}
            </Button>
          </div>
          <div className="flex items-center gap-2">
            <Input
              aria-label={zh ? "容器名称（可选）" : "Container (optional)"}
              placeholder={zh ? "容器名称（可选）" : "container (optional)"}
              value={container}
              spellCheck={false}
              disabled={run.pending || released}
              className="flex-1 font-mono"
              onChange={(ev) => setContainer(ev.target.value)}
            />
            <Button
              variant="destructive"
              disabled={run.pending || released}
              onClick={() => {
                if (!workspace) {
                  setFormError(
                    zh
                      ? "请先选择工作空间，释放沙箱需要定位所属命名空间。"
                      : "select a workspace first: release needs the claim's namespace",
                  );
                  return;
                }
                setFormError("");
                release.run(`released ${name}`, undefined);
              }}
              title={zh ? "立即将此申领的沙箱归还给沙箱池" : "Return this claim's sandbox to its pool now"}
            >
              {release.pending ? (zh ? "释放中…" : "Releasing…") : zh ? "释放沙箱" : "Release"}
            </Button>
          </div>
        </div>

        {formError ? <div className="text-xs text-destructive">{formError}</div> : null}
        {run.error ? (
          <Notice
            kind="error"
            message={
              run.error.code === "NOT_BOUND"
                ? zh
                  ? "该申领尚未绑定沙箱实例。"
                  : "The claim has no sandbox yet."
                : zh
                  ? "命令执行失败。"
                  : "The command did not run."
            }
            hint={errorLine(run.error)}
          />
        ) : null}
        {release.error ? (
          <Notice
            kind="error"
            message={zh ? "释放失败。" : "Release failed."}
            hint={errorLine(release.error)}
          />
        ) : null}
        {released ? (
          <Pill
            label={zh ? "已释放 · 命令执行已禁用" : "released · commands disabled"}
            tone="degraded"
          />
        ) : null}

        <div className="flex flex-col gap-1.5">
          <div className="eyebrow">{zh ? "输出日志" : "output"}</div>
          <pre
            className="log-screen mono"
            style={{ margin: 0, whiteSpace: "pre-wrap", wordBreak: "break-word", overflow: "auto", maxHeight: 360 }}
          >
            {output || (
              <span className="muted">
                {zh
                  ? "尚未执行命令。运行 `echo hello` 可验证命令执行是否到达沙箱 Pod。"
                  : "Nothing run yet. `echo hello` proves exec reaches the pod."}
              </span>
            )}
          </pre>
          {commands.length > 0 ? (
            <div>
              <Button variant="outline" size="sm" onClick={() => setCommands([])}>
                {t("common.clear")}
              </Button>
            </div>
          ) : null}
        </div>
      </SheetBody>
    </ControlledSheet>
  );
}
