import { useEffect, useState } from "react";
import { ChevronLeftIcon, CopyIcon, RefreshCwIcon, Trash2Icon } from "lucide-react";
import { actKind, applyManifest, deleteKind, getKind } from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { CardSubTabs, Meter, Notice, Pill, StatusBadge, timeAgo } from "../ui";
import { ConfirmDialog } from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import {
  DetailBlock,
  DetailGrid,
  DetailItem,
} from "@/components/console/detail";
import {
  Page,
  PageBody,
  PageFooterBar,
  PageHeader,
  PageSection,
} from "@/components/console/page";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { copyText, notify } from "../toast";
import { useI18n } from "../i18n";
import { translateActionLabel, translateColumnLabel } from "../fieldLabels";
import {
  getPath,
  metaOf,
  phaseOf,
  poolMetrics,
  stripServerFields,
  type ActionModalKind,
  type ResourceDef,
} from "./definitions";
import { ActionForm, LogsPanel } from "./InspectDrawer";

type DetailTab = "overview" | "edit" | "logs";

export { stripServerFields };

export function ResourceDetailPage({
  def,
  object: initialObject,
  initialTab = "overview",
  workspace,
  cluster,
  readOnly = false,
  onBack,
  onChanged,
  onOpenSandboxDebug,
}: {
  def: ResourceDef;
  object: Record<string, unknown>;
  initialTab?: DetailTab;
  workspace: string;
  cluster?: string;
  readOnly?: boolean;
  onBack: () => void;
  onChanged: () => void;
  onOpenSandboxDebug?: (name: string, ns: string, cluster?: string) => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.label);
  const initMeta = metaOf(initialObject);
  const name = initMeta.name;
  const ns = def.namespaced ? initMeta.namespace || workspace || "" : "";

  const [tab, setTab] = useState<DetailTab>(readOnly && initialTab === "edit" ? "overview" : initialTab);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [activeModal, setActiveModal] = useState<ActionModalKind | null>(null);
  const [showRawJson, setShowRawJson] = useState(false);
  const [jsonText, setJsonText] = useState("");
  const [jsonDirty, setJsonDirty] = useState(false);
  const [jsonError, setJsonError] = useState("");

  const live = useAsync(
    () => getKind(def.id, name, ns || undefined, cluster),
    [def.id, name, ns, cluster],
  );
  const obj = live.data ?? initialObject;
  const phase = phaseOf(obj);
  const meta = metaOf(obj);
  const dispRaw = getPath(obj, "spec.displayName");
  const displayName =
    typeof dispRaw === "string" && dispRaw.trim() && dispRaw.trim() !== name ? dispRaw.trim() : "";

  useEffect(() => {
    if (!jsonDirty) {
      setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
    }
  }, [obj, jsonDirty]);

  const runAction = useMutation(
    async (req: { verb: string; body?: Record<string, unknown> }) =>
      actKind(def.id, name, req.verb, req.body ?? {}, ns || undefined, cluster),
    () => {
      notify(zh ? `已执行操作 (${name})` : `Action applied to ${def.kind} ${name}`, "success");
      setActiveModal(null);
      live.reload();
      onChanged();
    },
  );

  const saveEdit = useMutation(
    async (doc: Record<string, unknown>) => applyManifest(doc, ns || undefined, cluster),
    () => {
      notify(zh ? `已保存 ${name}` : `Saved ${def.kind} ${name}`, "success");
      setJsonDirty(false);
      live.reload();
      onChanged();
    },
  );

  const remove = useMutation(
    () => deleteKind(def.id, name, ns || undefined, cluster),
    () => {
      setConfirmDelete(false);
      notify(zh ? `已删除 ${name}` : `Deleted ${def.kind} ${name}`, "info");
      onChanged();
      onBack();
    },
  );

  const handleApply = () => {
    setJsonError("");
    let parsed: unknown;
    try {
      parsed = JSON.parse(jsonText);
    } catch (err) {
      setJsonError(
        zh
          ? `JSON 格式错误：${err instanceof Error ? err.message : String(err)}`
          : `Invalid JSON: ${err instanceof Error ? err.message : String(err)}`,
      );
      return;
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      setJsonError(zh ? "Manifest 必须为 JSON 对象。" : "Manifest must be a JSON object.");
      return;
    }
    const doc = parsed as Record<string, unknown>;
    if (!doc.apiVersion) doc.apiVersion = def.apiVersion;
    if (!doc.kind) doc.kind = def.kind;
    saveEdit.run(`updated ${name}`, doc);
  };

  const visibleActions = (def.actions ?? []).filter((a) => !a.show || a.show(obj));
  const conditions = Array.isArray(getPath(obj, "status.conditions"))
    ? (getPath(obj, "status.conditions") as Array<{
        type?: string;
        status?: string;
        reason?: string;
        message?: string;
        lastTransitionTime?: string;
      }>)
    : [];
  const cliCommand = `kpctl get ${def.singular} ${name}${ns ? ` -w ${ns}` : ""}`;

  const tabItems = [
    {
      id: "overview",
      label: zh ? "基本信息" : "Basic Info",
      active: tab === "overview",
      onClick: () => setTab("overview"),
    },
    ...(def.hasLogs
      ? [
          {
            id: "logs",
            label: t("drawer.tabLogs"),
            active: tab === "logs",
            onClick: () => setTab("logs"),
          },
        ]
      : []),
    ...(!readOnly
      ? [
          {
            id: "edit",
            label: t("drawer.tabEdit"),
            active: tab === "edit",
            onClick: () => setTab("edit"),
          },
        ]
      : []),
  ];

  const poolBoundSpecs = Array.isArray(getPath(obj, "spec.instanceTypes"))
    ? (getPath(obj, "spec.instanceTypes") as unknown[]).map(String).filter(Boolean)
    : [];
  const poolNodeSelector =
    getPath(obj, "spec.nodeSelector") && typeof getPath(obj, "spec.nodeSelector") === "object"
      ? (getPath(obj, "spec.nodeSelector") as Record<string, string>)
      : {};

  return (
    <Page>
      <PageHeader
        breadcrumb={
          <button
            type="button"
            onClick={onBack}
            className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{resTitle}</span>
          </button>
        }
        title={
          <span className="inline-flex items-center gap-1.5">
            <span className={displayName ? "" : "font-mono"}>{displayName || name}</span>
            {displayName ? (
              <span className="font-mono text-xs font-normal text-muted-foreground">{name}</span>
            ) : null}
            <button
              type="button"
              className="row-copy-btn opacity-100"
              title={`${t("common.copy")} "${name}"`}
              aria-label={`${t("common.copy")} ${name}`}
              onClick={() => void copyText(name, `${t("common.copy")}: "${name}"`)}
            >
              <CopyIcon className="h-3 w-3" aria-hidden="true" />
            </button>
          </span>
        }
        badges={
          <>
            {phase ? <StatusBadge phase={phase} /> : null}
            {cluster ? <Pill label={cluster} tone="live" /> : null}
          </>
        }
        actions={
          <>
            {!readOnly
              ? visibleActions.map((a) => (
                  <Button
                    key={a.id}
                    size="sm"
                    variant={
                      a.tone === "danger"
                        ? "destructive"
                        : a.tone === "primary"
                          ? "default"
                          : "outline"
                    }
                    disabled={runAction.pending}
                    onClick={() => {
                      if (a.modal) {
                        setTab("overview");
                        setActiveModal(activeModal === a.modal ? null : a.modal);
                      } else {
                        runAction.run(`${a.label.toLowerCase()} ${name}`, { verb: a.verb });
                      }
                    }}
                  >
                    {translateActionLabel(locale, a.label)}
                  </Button>
                ))
              : null}
            {!readOnly && def.hasSandboxDebug && onOpenSandboxDebug ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => onOpenSandboxDebug(name, ns, cluster)}
              >
                {t("common.debug")}
              </Button>
            ) : null}
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                void copyText(cliCommand, zh ? "已复制 kpctl 命令" : "Copied kpctl command")
              }
              title={cliCommand}
            >
              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>CLI</span>
            </Button>
            <Button
              variant="outline"
              size="icon-sm"
              onClick={() => live.reload()}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshCwIcon
                className={`h-3.5 w-3.5 ${live.pending ? "animate-spin" : ""}`.trim()}
                aria-hidden="true"
              />
            </Button>
            {!readOnly ? (
              <Button
                variant="destructive"
                size="sm"
                onClick={() => setConfirmDelete(true)}
              >
                <Trash2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{t("common.delete")}</span>
              </Button>
            ) : null}
          </>
        }
      />

      <CardSubTabs ariaLabel={`${def.kind} ${name}`} items={tabItems} />

      <PageBody className="mx-auto w-full max-w-6xl">
        {runAction.error ? (
          <Notice
            kind="error"
            message={zh ? "操作执行失败" : "Action failed."}
            hint={errorLine(runAction.error)}
          />
        ) : null}
        {remove.error ? (
          <Notice
            kind="error"
            message={zh ? "删除失败" : "Delete failed."}
            hint={errorLine(remove.error)}
          />
        ) : null}

        {tab === "overview" ? (
          <>
            {activeModal && !readOnly ? (
              <PageSection title={t("drawer.actionsTitle")}>
                <ActionForm
                  modal={activeModal}
                  obj={obj}
                  cluster={cluster}
                  busy={runAction.pending}
                  onCancel={() => setActiveModal(null)}
                  onSubmit={(verb, body, label) => runAction.run(label, { verb, body })}
                />
              </PageSection>
            ) : null}

            <PageSection
              title={zh ? "基本信息" : "Basic Information"}
              actions={
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() =>
                    void copyText(JSON.stringify(obj, null, 2), zh ? "已复制完整 JSON" : "Copied full JSON")
                  }
                >
                  <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>{t("drawer.copyJson")}</span>
                </Button>
              }
            >
              <DetailGrid columns={3}>
                <DetailItem label={t("common.name")} value={name} mono />
                <DetailItem
                  label={t("common.status")}
                  value={phase ? <StatusBadge phase={phase} /> : "—"}
                />
                <DetailItem
                  label={t("common.namespace")}
                  value={ns || t("cluster.scopeCluster")}
                  mono
                />
                {cluster ? (
                  <DetailItem label={zh ? "所属集群" : "Cluster"} value={cluster} mono />
                ) : null}
                <DetailItem
                  label={t("common.age")}
                  value={<span title={meta.creationTimestamp ?? ""}>{timeAgo(meta.creationTimestamp)}</span>}
                  mono
                />
                <DetailItem label={zh ? "API 版本" : "API Version"} value={def.apiVersion} mono />
                {def.columns.map((col) => (
                  <DetailItem
                    key={col.label}
                    label={translateColumnLabel(locale, col.label)}
                    value={col.value(obj)}
                    mono={col.mono}
                  />
                ))}
              </DetailGrid>
            </PageSection>

            {def.id === "resourcepools" ? (() => {
              const pm = poolMetrics(obj);
              const healthyNodes = Number(getPath(obj, "status.healthyNodes") ?? pm.totalNodes) || 0;
              const billing = String(getPath(obj, "spec.billingMode") ?? "subscription");
              const selectorEntries = Object.entries(poolNodeSelector);
              return (
                <PageSection title={zh ? "容量与规格治理" : "Capacity & Resource Spec Governance"}>
                  <DetailGrid columns={3} className="mb-4">
                    <DetailItem
                      label={zh ? "GPU 分配 / 总量" : "Allocated / Total GPU"}
                      value={`${pm.allocatedGPU} / ${pm.totalGPU} (${zh ? "空闲" : "free"} ${pm.freeGPU})`}
                      mono
                    />
                    <DetailItem
                      label={zh ? "健康节点 / 总节点" : "Healthy / Total Nodes"}
                      value={`${healthyNodes} / ${pm.totalNodes}`}
                      mono
                    />
                    <DetailItem label={zh ? "计费模式" : "Billing Mode"} value={billing} mono />
                  </DetailGrid>
                  {pm.totalGPU > 0 ? (
                    <div className="mb-4">
                      <Meter
                        label={zh ? "GPU 利用率" : "GPU Utilization"}
                        used={pm.allocatedGPU}
                        total={pm.totalGPU}
                      />
                    </div>
                  ) : null}
                  <DetailGrid columns={2}>
                    <DetailBlock label={zh ? "绑定资源规格" : "Bound ResourceSpecs"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {poolBoundSpecs.length > 0 ? (
                          poolBoundSpecs.map((s) => <Pill key={s} label={s} tone="live" />)
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "节点标签筛选" : "Node Selectors"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {selectorEntries.length > 0 ? (
                          selectorEntries.map(([k, v]) => (
                            <Pill key={k} label={`${k}=${v}`} />
                          ))
                        ) : (
                          <span className="text-muted-foreground">{zh ? "全部节点" : "All nodes"}</span>
                        )}
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                </PageSection>
              );
            })() : null}

            {def.id === "networkaccesspolicies" ? (() => {
              const mode = String(getPath(obj, "spec.mode") ?? "Allowlist");
              const direction = String(getPath(obj, "spec.direction") ?? "Egress") || "Egress";
              const scope = String(getPath(obj, "spec.scope") ?? "All") || "All";
              const engine = String(getPath(obj, "status.engine") ?? "NetworkPolicy") || "NetworkPolicy";
              const protocol = String(getPath(obj, "spec.protocol") ?? "TCP") || "TCP";
              const disabled = getPath(obj, "spec.disabled") === true;
              const description = String(getPath(obj, "spec.description") ?? "").trim();
              const cidrs = Array.isArray(getPath(obj, "spec.cidrs"))
                ? (getPath(obj, "spec.cidrs") as unknown[]).map(String).filter(Boolean)
                : [];
              const domains = Array.isArray(getPath(obj, "spec.domains"))
                ? (getPath(obj, "spec.domains") as unknown[]).map(String).filter(Boolean)
                : [];
              const ports = Array.isArray(getPath(obj, "spec.ports"))
                ? (getPath(obj, "spec.ports") as unknown[]).map(String).filter(Boolean)
                : [];
              const netpols = Array.isArray(getPath(obj, "status.networkPolicies"))
                ? (getPath(obj, "status.networkPolicies") as unknown[]).map(String).filter(Boolean)
                : [];
              const ciliumPols = Array.isArray(getPath(obj, "status.ciliumPolicies"))
                ? (getPath(obj, "status.ciliumPolicies") as unknown[]).map(String).filter(Boolean)
                : [];
              const targets = Array.isArray(getPath(obj, "status.enforcedTargets"))
                ? (getPath(obj, "status.enforcedTargets") as unknown[]).map(String).filter(Boolean)
                : [];
              const effDomains = Number(getPath(obj, "status.effectiveDomainCount") ?? 0) || 0;
              const compiled = ciliumPols.length > 0 ? ciliumPols : netpols;
              return (
                <PageSection title={zh ? "访问控制规则与分层执行结果" : "Access Control Rules & Multi-Target Enforcement"}>
                  <DetailGrid columns={3} className="mb-4">
                    <DetailBlock label={zh ? "策略模式 / 引擎" : "Mode & Engine"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={mode} tone={mode === "Blocklist" ? "degraded" : "ready"} />
                        <Pill label={engine} tone={engine === "Cilium" ? "live" : ""} />
                        {disabled ? <Pill label={zh ? "已停用" : "Disabled"} tone="degraded" /> : null}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "方向与生效范围" : "Direction & Scope"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={direction} />
                        <Pill label={scope} />
                      </div>
                    </DetailBlock>
                    <DetailItem
                      label={zh ? "端口与协议" : "Ports & Protocol"}
                      value={
                        ports.length > 0
                          ? `${protocol}: ${ports.join(", ")}`
                          : zh ? "全部端口" : "All ports"
                      }
                      mono
                    />
                    <DetailBlock label={zh ? "执行平面与编译策略" : "Enforced Targets & Policies"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {targets.map((tg) => (
                          <Pill key={tg} label={tg} tone="ready" />
                        ))}
                        {compiled.map((np) => (
                          <Pill key={np} label={np} tone="live" />
                        ))}
                        {targets.length === 0 && compiled.length === 0 ? (
                          <span className="text-muted-foreground">—</span>
                        ) : null}
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                  <DetailGrid columns={2}>
                    <DetailBlock label={zh ? "IP / CIDR 规则" : "IP / CIDR Entries"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {cidrs.length > 0 ? (
                          cidrs.map((c) => <Pill key={c} label={c} />)
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "域名列表 (FQDN)" : "Domains (FQDN)"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {domains.length > 0 ? (
                          domains.map((d) => <Pill key={d} label={d} tone={effDomains > 0 ? "ready" : "degraded"} />)
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </div>
                      {domains.length > 0 && effDomains === 0 ? (
                        <div className="mt-1.5 text-[11px] text-muted-foreground">
                          {zh
                            ? "当前集群未检测到 Cilium CRD，域名规则未在 Pod 层生效；安装 Cilium 后自动编译为 CiliumNetworkPolicy toFQDNs。"
                            : "Cilium CRD not detected; domain rules will enforce automatically via CiliumNetworkPolicy toFQDNs once Cilium is installed."}
                        </div>
                      ) : null}
                    </DetailBlock>
                  </DetailGrid>
                  {description ? (
                    <div className="mt-3">
                      <DetailItem label={zh ? "备注说明" : "Description"} value={description} />
                    </div>
                  ) : null}
                </PageSection>
              );
            })() : null}

            {def.id === "sshgateways" ? (() => {
              const tenancyMode = String(getPath(obj, "spec.tenancyMode") ?? "Shared") || "Shared";
              const dedicatedWs = String(getPath(obj, "spec.workspace") ?? "");
              const tier = String(getPath(obj, "spec.tier") ?? "");
              const billingMode = String(getPath(obj, "spec.billingMode") ?? "");
              const host = String(getPath(obj, "spec.host") ?? "");
              const listenPort = Number(getPath(obj, "spec.listenPort") ?? 22) || 22;
              const portRange = String(getPath(obj, "spec.portRange") ?? "30000-40000");
              const svcType = String(getPath(obj, "spec.serviceType") ?? "LoadBalancer");
              const trafficPolicy = String(getPath(obj, "spec.externalTrafficPolicy") ?? "Local");
              const proxyProto = getPath(obj, "spec.proxyProtocol") === true;
              const svcName = String(getPath(obj, "status.serviceName") ?? "");
              const aclCm = String(getPath(obj, "status.aclConfigMap") ?? "");
              const activeConns = Number(getPath(obj, "status.activeConnections") ?? 0) || 0;
              const allocatedPorts = Number(getPath(obj, "status.allocatedPorts") ?? 0) || 0;
              const effSrc = Array.isArray(getPath(obj, "status.effectiveSourceRanges"))
                ? (getPath(obj, "status.effectiveSourceRanges") as unknown[]).map(String).filter(Boolean)
                : [];
              return (
                <PageSection title={zh ? "SSH 网关配置与数据面状态" : "SSH Gateway Configuration & Data-Plane Status"}>
                  <DetailGrid columns={3} className="mb-3">
                    <DetailBlock label={zh ? "部署模式与计费" : "Tenancy & Billing"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill
                          label={tenancyMode === "Dedicated" ? (zh ? `独占 · ${dedicatedWs}` : `Dedicated · ${dedicatedWs}`) : (zh ? "共享网关" : "Shared")}
                          tone={tenancyMode === "Dedicated" ? "degraded" : "live"}
                        />
                        {tenancyMode === "Dedicated" ? (
                          <Pill label={`${tier || "dedicated-ssh"} · ${billingMode || "subscription"} (gateway-hour)`} />
                        ) : null}
                      </div>
                    </DetailBlock>
                    <DetailItem
                      label={zh ? "对外接入端点" : "Endpoint & Port Range"}
                      value={`${host ? `${host}:${listenPort}` : "—"} · ${portRange}`}
                      mono
                    />
                    <DetailBlock label={zh ? "Service / 流量策略" : "Service & Traffic Policy"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={`${svcType} · ${trafficPolicy}`} />
                        {proxyProto ? <Pill label="PROXY protocol v2" tone="live" /> : null}
                      </div>
                    </DetailBlock>
                    <DetailItem
                      label={zh ? "物化 Service / ACL ConfigMap" : "Materialized Service / ACL"}
                      value={`${svcName || "—"}${aclCm ? ` · ${aclCm}` : ""}`}
                      mono
                    />
                    <DetailItem
                      label={zh ? "已分配端口 / 活跃连接" : "Allocated Ports / Connections"}
                      value={`${allocatedPorts} · ${activeConns}`}
                      mono
                    />
                  </DetailGrid>
                  {effSrc.length > 0 ? (
                    <DetailBlock label={zh ? "生效入站源 IP 白名单" : "Effective Source IP Ranges"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {effSrc.map((c) => <Pill key={c} label={c} tone="live" />)}
                      </div>
                    </DetailBlock>
                  ) : null}
                </PageSection>
              );
            })() : null}

            {def.id === "sshroutes" ? (() => {
              const gwName = String(getPath(obj, "status.gatewayName") ?? getPath(obj, "spec.gatewayRef") ?? "") || "auto";
              const host = String(getPath(obj, "status.host") ?? getPath(obj, "spec.hostname") ?? "");
              const pubPort = getPath(obj, "status.port") ?? getPath(obj, "spec.publicPort");
              const url = String(getPath(obj, "status.url") ?? "") || (host ? (pubPort ? `${host}:${String(pubPort)}` : host) : "");
              const targetKind = String(getPath(obj, "spec.targetKind") ?? "devbox");
              const targetName = String(getPath(obj, "spec.targetName") ?? "");
              const targetPort = Number(getPath(obj, "spec.targetPort") ?? 22) || 22;
              const protocol = String(getPath(obj, "spec.protocol") ?? "tcp");
              const authMode = String(getPath(obj, "spec.authMode") ?? "public-key");
              const effAllow = Array.isArray(getPath(obj, "status.effectiveClientAllowCIDRs"))
                ? (getPath(obj, "status.effectiveClientAllowCIDRs") as unknown[]).map(String).filter(Boolean)
                : [];
              const effDeny = Array.isArray(getPath(obj, "status.effectiveClientDenyCIDRs"))
                ? (getPath(obj, "status.effectiveClientDenyCIDRs") as unknown[]).map(String).filter(Boolean)
                : [];
              return (
                <PageSection title={zh ? "SSH 路由接入地址与来源 IP 控制" : "SSH Route Endpoint & Client-IP ACL"}>
                  <DetailGrid columns={3} className="mb-4">
                    <DetailBlock label={zh ? "公网接入地址" : "Public Endpoint"}>
                      <div className="inline-flex items-center gap-1.5 font-mono text-xs">
                        <span>{url || "—"}</span>
                        {url ? (
                          <button
                            type="button"
                            className="row-copy-btn opacity-100"
                            title={t("common.copy")}
                            aria-label={t("common.copy")}
                            onClick={() => void copyText(url, `${t("common.copy")}: "${url}"`)}
                          >
                            <CopyIcon className="h-3 w-3" aria-hidden="true" />
                          </button>
                        ) : null}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "关联网关" : "Resolved Gateway"}>
                      <Pill label={gwName} tone="live" />
                    </DetailBlock>
                    <DetailItem
                      label={zh ? "后端目标" : "Backend Target"}
                      value={`${targetKind}/${targetName}:${targetPort}`}
                      mono
                    />
                    <DetailBlock label={zh ? "协议 / 认证" : "Protocol & Auth"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={protocol} />
                        <Pill label={authMode} tone="ready" />
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                  <DetailGrid columns={2}>
                    <DetailBlock label={zh ? "生效允许来源 IP" : "Effective Allow CIDRs"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {effAllow.length > 0 ? (
                          effAllow.map((c) => <Pill key={c} label={c} tone="ready" />)
                        ) : (
                          <span className="text-muted-foreground">{zh ? "不限（除黑名单外）" : "Any (except denied)"}</span>
                        )}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "生效拒绝来源 IP" : "Effective Deny CIDRs"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {effDeny.length > 0 ? (
                          effDeny.map((c) => <Pill key={c} label={c} tone="degraded" />)
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                </PageSection>
              );
            })() : null}

            {def.id === "httpgateways" ? (() => {
              const tenancyMode = String(getPath(obj, "spec.tenancyMode") ?? "Shared") || "Shared";
              const dedicatedWs = String(getPath(obj, "spec.workspace") ?? "");
              const tier = String(getPath(obj, "spec.tier") ?? "");
              const billingMode = String(getPath(obj, "spec.billingMode") ?? "");
              const className = String(getPath(obj, "spec.gatewayClassName") ?? "");
              const dialect = String(getPath(obj, "spec.policyDialect") ?? "Auto") || "Auto";
              const baseDomain = String(getPath(obj, "spec.baseDomain") ?? "");
              const gwNs = String(getPath(obj, "spec.namespace") ?? (tenancyMode === "Dedicated" && dedicatedWs ? dedicatedWs : "kubeport-system"));
              const dpNs = String(getPath(obj, "spec.dataPlaneNamespace") ?? "") || gwNs;
              const httpPort = Number(getPath(obj, "spec.httpPort") ?? 80) || 80;
              const httpsPort = Number(getPath(obj, "spec.httpsPort") ?? 443) || 443;
              const tlsSecret = String(getPath(obj, "spec.tlsSecretRef") ?? "");
              const allowedWs = Array.isArray(getPath(obj, "spec.allowedWorkspaces"))
                ? (getPath(obj, "spec.allowedWorkspaces") as unknown[]).map(String).filter(Boolean)
                : [];
              const materialized = String(getPath(obj, "status.materializedObject") ?? "");
              const ctpObj = String(getPath(obj, "status.clientTrafficPolicyObject") ?? "");
              const effSrc = Array.isArray(getPath(obj, "status.effectiveSourceRanges"))
                ? (getPath(obj, "status.effectiveSourceRanges") as unknown[]).map(String).filter(Boolean)
                : [];
              const attachedRoutes = Number(getPath(obj, "status.attachedRoutes") ?? 0) || 0;
              return (
                <PageSection title={zh ? "七层 Gateway API 网关配置与投影" : "L7 Gateway API Configuration & Projection"}>
                  <DetailGrid columns={3} className="mb-4">
                    <DetailBlock label={zh ? "部署模式与计费" : "Tenancy & Billing"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill
                          label={tenancyMode === "Dedicated" ? (zh ? `独占 · ${dedicatedWs}` : `Dedicated · ${dedicatedWs}`) : (zh ? "共享网关" : "Shared")}
                          tone={tenancyMode === "Dedicated" ? "degraded" : "live"}
                        />
                        {tenancyMode === "Dedicated" ? (
                          <Pill label={`${tier || "dedicated-http"} · ${billingMode || "subscription"} (gateway-hour)`} />
                        ) : null}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "GatewayClass / 策略引擎" : "GatewayClass & Dialect"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={className || "—"} tone="live" />
                        <Pill label={dialect} />
                      </div>
                    </DetailBlock>
                    <DetailItem label={zh ? "基础域名" : "Base Domain"} value={baseDomain || "—"} mono />
                    <DetailItem
                      label={zh ? "监听端口" : "Ports"}
                      value={`HTTP :${httpPort} · HTTPS :${httpsPort}`}
                      mono
                    />
                    <DetailItem label={zh ? "挂载路由数" : "Attached Routes"} value={String(attachedRoutes)} mono />
                    <DetailItem
                      label={zh ? "物化 Gateway / 流量策略" : "Materialized Gateway / CTP"}
                      value={`${materialized || "—"}${ctpObj ? ` · ${ctpObj}` : ""}`}
                      mono
                    />
                    <DetailItem
                      label={zh ? "网关 / 数据面命名空间" : "Gateway / Data-Plane NS"}
                      value={`${gwNs} → ${dpNs}${tlsSecret ? ` · ${tlsSecret}` : ""}`}
                      mono
                    />
                  </DetailGrid>
                  {effSrc.length > 0 ? (
                    <div className="mb-3">
                      <DetailBlock label={zh ? "生效入站源 IP 白名单" : "Effective Source IP Ranges"}>
                        <div className="flex flex-wrap items-center gap-1.5">
                          {effSrc.map((c) => <Pill key={c} label={c} tone="live" />)}
                        </div>
                      </DetailBlock>
                    </div>
                  ) : null}
                  <DetailBlock label={zh ? "允许的工作空间" : "Allowed Workspaces"}>
                    <div className="flex flex-wrap items-center gap-1.5">
                      {tenancyMode === "Dedicated" && dedicatedWs ? (
                        <Pill label={dedicatedWs} tone="live" />
                      ) : allowedWs.length > 0 ? (
                        allowedWs.map((w) => <Pill key={w} label={w} />)
                      ) : (
                        <span className="text-muted-foreground">{zh ? "全部工作空间" : "All workspaces"}</span>
                      )}
                    </div>
                  </DetailBlock>
                </PageSection>
              );
            })() : null}

            {def.id === "gatewayroutes" ? (() => {
              const resolvedHost = String(
                getPath(obj, "status.resolvedHost") ?? getPath(obj, "spec.host") ?? "",
              );
              const resolvedUrl = String(getPath(obj, "status.url") ?? "");
              const path = String(getPath(obj, "spec.path") ?? "/") || "/";
              const pathType = String(getPath(obj, "spec.pathType") ?? "Prefix") || "Prefix";
              const targetKind = String(getPath(obj, "spec.targetKind") ?? "infer") || "infer";
              const targetName = String(getPath(obj, "spec.targetName") ?? "");
              const targetPort = getPath(obj, "spec.targetPort");
              const authMode = String(getPath(obj, "spec.authMode") ?? "none") || "none";
              const tlsEnabled = getPath(obj, "spec.tlsEnabled") === true;
              const gwRef = String(getPath(obj, "spec.gatewayRef") ?? "") || "default";
              const sectionName = String(getPath(obj, "spec.sectionName") ?? "");
              const materialized = String(getPath(obj, "status.materializedObject") ?? "");
              const secPolicy = String(getPath(obj, "status.securityPolicyObject") ?? "");
              const effAllow = Array.isArray(getPath(obj, "status.effectiveClientAllowCIDRs"))
                ? (getPath(obj, "status.effectiveClientAllowCIDRs") as unknown[]).map(String).filter(Boolean)
                : [];
              const effDeny = Array.isArray(getPath(obj, "status.effectiveClientDenyCIDRs"))
                ? (getPath(obj, "status.effectiveClientDenyCIDRs") as unknown[]).map(String).filter(Boolean)
                : [];
              return (
                <PageSection title={zh ? "Gateway API 路由与边缘访问控制" : "Gateway API Route & Edge Access Control"}>
                  <DetailGrid columns={3} className="mb-4">
                    <DetailBlock label={zh ? "访问 URL" : "Resolved URL"}>
                      <div className="inline-flex items-center gap-1.5 font-mono text-xs">
                        <span>{resolvedUrl || resolvedHost || "—"}</span>
                        {resolvedUrl ? (
                          <button
                            type="button"
                            className="row-copy-btn opacity-100"
                            title={t("common.copy")}
                            aria-label={t("common.copy")}
                            onClick={() => void copyText(resolvedUrl, `${t("common.copy")}: "${resolvedUrl}"`)}
                          >
                            <CopyIcon className="h-3 w-3" aria-hidden="true" />
                          </button>
                        ) : null}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "绑定网关 / 监听段" : "Gateway / Section"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={gwRef} tone="live" />
                        {sectionName ? <Pill label={sectionName} /> : null}
                      </div>
                    </DetailBlock>
                    <DetailItem
                      label={zh ? "后端目标" : "Backend Target"}
                      value={`${targetKind}/${targetName}${targetPort ? `:${String(targetPort)}` : ""}`}
                      mono
                    />
                    <DetailItem
                      label={zh ? "路径匹配" : "Path Match"}
                      value={`${pathType} ${path}`}
                      mono
                    />
                    <DetailBlock label={zh ? "TLS 与边缘鉴权" : "TLS & Edge Auth"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Pill label={tlsEnabled ? "HTTPS" : "HTTP"} tone={tlsEnabled ? "ready" : ""} />
                        <Pill label={authMode} />
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "物化对象" : "Materialized Objects"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {materialized ? <Pill label={materialized} tone="live" /> : <span className="text-muted-foreground">—</span>}
                        {secPolicy ? <Pill label={secPolicy} tone="ready" /> : null}
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                  <DetailGrid columns={2}>
                    <DetailBlock label={zh ? "生效允许来源 IP" : "Effective Allow CIDRs"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {effAllow.length > 0 ? (
                          effAllow.map((c) => <Pill key={c} label={c} tone="ready" />)
                        ) : (
                          <span className="text-muted-foreground">{zh ? "不限（除黑名单外）" : "Any (except denied)"}</span>
                        )}
                      </div>
                    </DetailBlock>
                    <DetailBlock label={zh ? "生效拒绝来源 IP" : "Effective Deny CIDRs"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {effDeny.length > 0 ? (
                          effDeny.map((c) => <Pill key={c} label={c} tone="degraded" />)
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                </PageSection>
              );
            })() : null}

            {conditions.length > 0 ? (
              <PageSection title={t("drawer.conditionsTitle")} noPadding>
                <DataTable className="rounded-none border-0 shadow-none">
                  <Table>
                    <TableHeader>
                      <TableRow className="hover:bg-transparent">
                        <TableHead>{zh ? "类型" : "Type"}</TableHead>
                        <TableHead>{zh ? "状态" : "Status"}</TableHead>
                        <TableHead>{zh ? "原因 / 详情" : "Reason / Message"}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {conditions.map((c, idx) => (
                        <TableRow key={`${c.type ?? idx}`}>
                          <TableCell className="font-mono text-xs">{c.type ?? "—"}</TableCell>
                          <TableCell>
                            <Pill
                              label={c.status ?? "Unknown"}
                              tone={c.status === "True" ? "ready" : c.status === "False" ? "degraded" : ""}
                            />
                          </TableCell>
                          <TableCell className="whitespace-normal font-mono text-xs text-muted-foreground">
                            {c.reason ? <strong className="text-foreground">{c.reason}</strong> : null}
                            {c.message ? ` ${c.message}` : ""}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </DataTable>
              </PageSection>
            ) : null}

            <PageSection
              title={zh ? "声明式配置与状态 (Spec / Status)" : "Declarative Spec & Status"}
              actions={
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setShowRawJson((v) => !v)}
                >
                  {showRawJson
                    ? zh
                      ? "收起 JSON"
                      : "Hide JSON"
                    : zh
                      ? "展开完整 JSON"
                      : "Show Full JSON"}
                </Button>
              }
            >
              {showRawJson ? (
                <div className="flex flex-col gap-3">
                  <div>
                    <div className="eyebrow mb-1.5">spec</div>
                    <pre className="json-preview mono">{JSON.stringify(obj.spec ?? {}, null, 2)}</pre>
                  </div>
                  {obj.status ? (
                    <div>
                      <div className="eyebrow mb-1.5">status</div>
                      <pre className="json-preview mono">{JSON.stringify(obj.status, null, 2)}</pre>
                    </div>
                  ) : null}
                </div>
              ) : (
                <p className="text-xs text-muted-foreground">
                  {zh
                    ? "点击右上角「展开完整 JSON」查看对象的原始 Kubernetes Spec 与 Status 结构。"
                    : "Click Show Full JSON to inspect the raw Kubernetes Spec and Status fields."}
                </p>
              )}
            </PageSection>
          </>
        ) : tab === "logs" ? (
          <PageSection>
            <LogsPanel kind={def.id} name={name} workspace={ns} cluster={cluster} />
          </PageSection>
        ) : (
          <PageSection
            title={zh ? "声明式配置 JSON (Server-Side Apply)" : "Manifest JSON (Server-Side Apply)"}
            description={
              zh
                ? "修改后点击底部「保存变更」通过 Server-Side Apply 生效。"
                : "Click Save Changes below to apply via Kubernetes Server-Side Apply."
            }
          >
            <div className="flex flex-col gap-3">
              {jsonError ? <Notice kind="error" message={jsonError} /> : null}
              {saveEdit.error ? (
                <Notice
                  kind="error"
                  message={zh ? "保存应用失败" : "Apply failed."}
                  hint={errorLine(saveEdit.error)}
                />
              ) : null}
              <Textarea
                rows={24}
                spellCheck={false}
                className="min-h-[420px] font-mono text-xs leading-relaxed"
                value={jsonText}
                disabled={saveEdit.pending}
                onChange={(ev) => {
                  setJsonText(ev.target.value);
                  setJsonDirty(true);
                }}
              />
            </div>
          </PageSection>
        )}
      </PageBody>

      {tab === "edit" && !readOnly ? (
        <PageFooterBar>
          <Button
            variant="outline"
            disabled={saveEdit.pending}
            onClick={() => {
              setJsonDirty(false);
              setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
              setJsonError("");
            }}
          >
            {t("drawer.reset")}
          </Button>
          <div className="flex items-center gap-2.5">
            <Button variant="outline" disabled={saveEdit.pending} onClick={() => setTab("overview")}>
              {t("common.cancel")}
            </Button>
            <Button disabled={saveEdit.pending} onClick={handleApply}>
              {saveEdit.pending ? t("drawer.submitting") : t("drawer.saveChanges")}
            </Button>
          </div>
        </PageFooterBar>
      ) : null}

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={zh ? `确认删除 ${resTitle}` : `Delete ${def.kind}`}
        description={
          zh
            ? `确定删除「${name}」？此操作不可撤销。`
            : `Are you sure you want to delete "${name}"? This action cannot be undone.`
        }
        cancelLabel={t("common.cancel")}
        confirmLabel={remove.pending ? t("drawer.submitting") : t("common.delete")}
        destructive
        pending={remove.pending}
        onConfirm={() => remove.run(`deleted ${name}`, undefined)}
      />
    </Page>
  );
}
