/**
 * Volcengine Machine Learning Platform (MLP) Full-Page Resource Detail View:
 *   - Top back-nav breadcrumb header (`‹ {资源类型} / {名称}` + StatusBadge +
 *     direct lifecycle actions + CLI copy + Refresh + Delete)
 *   - Arco CardSubTabs (`基本信息` / `运行日志` / `编辑配置`)
 *   - Clean 3-column KV summary card + ResourcePool capacity panel + Conditions table
 *   - Collapsible Spec / Status JSON inspector (secondary, clean by default)
 *   - Full-page Server-Side Apply JSON editor with sticky footer.
 */

import { useEffect, useState } from "react";
import { actKind, applyManifest, deleteKind, getKind } from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { Meter, Notice, Pill, StatusBadge, timeAgo } from "../ui";
import { copyText, notify } from "../toast";
import { CopyIcon, RefreshIcon } from "../icons";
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
    <div className="ve-create-page">
      {/* Top Breadcrumb & Quick Actions Bar */}
      <div className="ve-create-topbar">
        <div className="row" style={{ gap: 10, minWidth: 0, flexWrap: "wrap" }}>
          <button type="button" className="ve-create-back" onClick={onBack}>
            <span aria-hidden="true">‹</span>
            <span>{resTitle}</span>
          </button>
          <span className="ve-detail-breadcrumb-sep">/</span>
          <span style={{ fontWeight: 600, fontSize: 15 }} className={displayName ? "" : "mono"}>
            {displayName || name}
          </span>
          {displayName ? <span className="muted mono" style={{ fontSize: 12.5 }}>{name}</span> : null}
          <button
            type="button"
            className="row-copy-btn"
            title={`${t("common.copy")} "${name}"`}
            onClick={() => void copyText(name, `${t("common.copy")}: "${name}"`)}
          >
            <CopyIcon />
          </button>
          {phase ? <StatusBadge phase={phase} /> : null}
          {cluster ? <Pill label={cluster} tone="live" /> : null}
        </div>

        <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
          {!readOnly
            ? visibleActions.map((a) => (
                <button
                  key={a.id}
                  type="button"
                  className={`btn btn-sm ${a.tone === "danger" ? "danger" : a.tone === "primary" ? "primary" : ""}`.trim()}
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
                </button>
              ))
            : null}
          {!readOnly && def.hasSandboxDebug && onOpenSandboxDebug ? (
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => onOpenSandboxDebug(name, ns, cluster)}
            >
              {t("common.debug")}
            </button>
          ) : null}
          <button
            type="button"
            className="btn btn-sm"
            onClick={() =>
              void copyText(cliCommand, zh ? "已复制 kpctl 命令" : "Copied kpctl command")
            }
            title={cliCommand}
          >
            <CopyIcon />
            <span>CLI</span>
          </button>
          <button
            type="button"
            className="ve-refresh-btn"
            onClick={() => live.reload()}
            title={t("common.refresh")}
            aria-label={t("common.refresh")}
          >
            <RefreshIcon spin={live.pending} />
          </button>
          {!readOnly ? (
            !confirmDelete ? (
              <button
                type="button"
                className="btn btn-sm danger"
                onClick={() => setConfirmDelete(true)}
              >
                {t("common.delete")}
              </button>
            ) : (
              <>
                <button
                  type="button"
                  className="btn btn-sm danger"
                  disabled={remove.pending}
                  onClick={() => remove.run(`deleted ${name}`, undefined)}
                >
                  {remove.pending ? t("drawer.submitting") : t("common.confirm")}
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={remove.pending}
                  onClick={() => setConfirmDelete(false)}
                >
                  {t("common.cancel")}
                </button>
              </>
            )
          ) : null}
        </div>
      </div>

      {/* Arco Sub-Tabs */}
      <div className="ve-card-tabs" role="tablist" aria-label={`${def.kind} ${name}`}>
        {tabItems.map((item) => (
          <button
            key={item.id}
            type="button"
            role="tab"
            aria-selected={item.active}
            className={`ve-card-tab ${item.active ? "active" : ""}`.trim()}
            onClick={item.onClick}
          >
            {item.label}
          </button>
        ))}
      </div>

      {/* Body */}
      <div className="ve-create-scroll">
        <div className="ve-create-shell">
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
                <section className="ve-create-section">
                  <h3 className="ve-create-section-title">{t("drawer.actionsTitle")}</h3>
                  <ActionForm
                    modal={activeModal}
                    obj={obj}
                    cluster={cluster}
                    busy={runAction.pending}
                    onCancel={() => setActiveModal(null)}
                    onSubmit={(verb, body, label) => runAction.run(label, { verb, body })}
                  />
                </section>
              ) : null}

              {/* Basic Information 3-column KV Card */}
              <section className="ve-create-section">
                <div className="ve-create-section-head">
                  <h3 className="ve-create-section-title">{zh ? "基本信息" : "Basic Information"}</h3>
                  <button
                    type="button"
                    className="ve-link-action"
                    onClick={() =>
                      void copyText(JSON.stringify(obj, null, 2), zh ? "已复制完整 JSON" : "Copied full JSON")
                    }
                  >
                    <CopyIcon />
                    <span>{t("drawer.copyJson")}</span>
                  </button>
                </div>

                <div className="ve-detail-kv-grid">
                  <div className="ve-detail-kv-item">
                    <span className="ve-detail-kv-label">{t("common.name")}</span>
                    <span className="ve-detail-kv-value mono">{name}</span>
                  </div>
                  <div className="ve-detail-kv-item">
                    <span className="ve-detail-kv-label">{t("common.status")}</span>
                    <span className="ve-detail-kv-value">
                      {phase ? <StatusBadge phase={phase} /> : "—"}
                    </span>
                  </div>
                  <div className="ve-detail-kv-item">
                    <span className="ve-detail-kv-label">{t("common.namespace")}</span>
                    <span className="ve-detail-kv-value mono">{ns || t("cluster.scopeCluster")}</span>
                  </div>
                  {cluster ? (
                    <div className="ve-detail-kv-item">
                      <span className="ve-detail-kv-label">{zh ? "所属集群" : "Cluster"}</span>
                      <span className="ve-detail-kv-value mono">{cluster}</span>
                    </div>
                  ) : null}
                  <div className="ve-detail-kv-item">
                    <span className="ve-detail-kv-label">{t("common.age")}</span>
                    <span className="ve-detail-kv-value mono" title={meta.creationTimestamp ?? ""}>
                      {timeAgo(meta.creationTimestamp)}
                    </span>
                  </div>
                  <div className="ve-detail-kv-item">
                    <span className="ve-detail-kv-label">{zh ? "API 版本" : "API Version"}</span>
                    <span className="ve-detail-kv-value mono">{def.apiVersion}</span>
                  </div>
                  {def.columns.map((col) => (
                    <div key={col.label} className="ve-detail-kv-item">
                      <span className="ve-detail-kv-label">{translateColumnLabel(locale, col.label)}</span>
                      <span
                        className={`ve-detail-kv-value ${col.mono ? "mono" : ""}`.trim()}
                        title={col.value(obj)}
                      >
                        {col.value(obj)}
                      </span>
                    </div>
                  ))}
                </div>
              </section>

              {/* ResourcePool Dedicated Capacity & Binding Panel */}
              {def.id === "resourcepools" ? (() => {
                const pm = poolMetrics(obj);
                const healthyNodes = Number(getPath(obj, "status.healthyNodes") ?? pm.totalNodes) || 0;
                const billing = String(getPath(obj, "spec.billingMode") ?? "subscription");
                const selectorEntries = Object.entries(poolNodeSelector);
                return (
                  <section className="ve-create-section">
                    <h3 className="ve-create-section-title">
                      {zh ? "容量与规格治理" : "Capacity & Resource Spec Governance"}
                    </h3>
                    <div className="ve-detail-kv-grid" style={{ marginBottom: 14 }}>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "GPU 分配 / 总量" : "Allocated / Total GPU"}</span>
                        <span className="ve-detail-kv-value mono">
                          {pm.allocatedGPU} / {pm.totalGPU} ({zh ? "空闲" : "free"} {pm.freeGPU})
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "健康节点 / 总节点" : "Healthy / Total Nodes"}</span>
                        <span className="ve-detail-kv-value mono">
                          {healthyNodes} / {pm.totalNodes}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "计费模式" : "Billing Mode"}</span>
                        <span className="ve-detail-kv-value mono">{billing}</span>
                      </div>
                    </div>
                    {pm.totalGPU > 0 ? (
                      <div style={{ marginBottom: 14 }}>
                        <Meter
                          label={zh ? "GPU 利用率" : "GPU Utilization"}
                          used={pm.allocatedGPU}
                          total={pm.totalGPU}
                        />
                      </div>
                    ) : null}
                    <div className="ve-detail-kv-grid">
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "绑定资源规格" : "Bound ResourceSpecs"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {poolBoundSpecs.length > 0 ? (
                            poolBoundSpecs.map((s) => <Pill key={s} label={s} tone="live" />)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "节点标签筛选" : "Node Selectors"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {selectorEntries.length > 0 ? (
                            selectorEntries.map(([k, v]) => (
                              <Pill key={k} label={`${k}=${v}`} />
                            ))
                          ) : (
                            <span className="muted">{zh ? "全部节点" : "All nodes"}</span>
                          )}
                        </div>
                      </div>
                    </div>
                  </section>
                );
              })() : null}

              {/* NetworkAccessPolicy Rules & Multi-Target Enforcement Summary */}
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
                  <section className="ve-create-section">
                    <h3 className="ve-create-section-title">
                      {zh ? "访问控制规则与分层执行结果" : "Access Control Rules & Multi-Target Enforcement"}
                    </h3>
                    <div className="ve-detail-kv-grid" style={{ marginBottom: 14 }}>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "策略模式 / 引擎" : "Mode & Engine"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4, flexWrap: "wrap" }}>
                          <Pill label={mode} tone={mode === "Blocklist" ? "degraded" : "ready"} />
                          <Pill label={engine} tone={engine === "Cilium" ? "live" : ""} />
                          {disabled ? <Pill label={zh ? "已停用" : "Disabled"} tone="degraded" /> : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "方向与生效范围" : "Direction & Scope"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <Pill label={direction} />
                          <Pill label={scope} />
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "端口与协议" : "Ports & Protocol"}</span>
                        <span className="ve-detail-kv-value mono">
                          {ports.length > 0
                            ? `${protocol}: ${ports.join(", ")}`
                            : zh ? "全部端口" : "All ports"}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">
                          {zh ? "执行平面与编译策略" : "Enforced Targets & Policies"}
                        </span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {targets.map((tg) => (
                            <Pill key={tg} label={tg} tone="ready" />
                          ))}
                          {compiled.map((np) => (
                            <Pill key={np} label={np} tone="live" />
                          ))}
                          {targets.length === 0 && compiled.length === 0 ? <span className="muted">—</span> : null}
                        </div>
                      </div>
                    </div>
                    <div className="ve-detail-kv-grid">
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "IP / CIDR 规则" : "IP / CIDR Entries"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {cidrs.length > 0 ? (
                            cidrs.map((c) => <Pill key={c} label={c} />)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "域名列表 (FQDN)" : "Domains (FQDN)"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {domains.length > 0 ? (
                            domains.map((d) => <Pill key={d} label={d} tone={effDomains > 0 ? "ready" : "degraded"} />)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </div>
                        {domains.length > 0 && effDomains === 0 ? (
                          <div className="faint" style={{ fontSize: 11, marginTop: 6 }}>
                            {zh
                              ? "当前集群未检测到 Cilium CRD，域名规则未在 Pod 层生效；安装 Cilium 后自动编译为 CiliumNetworkPolicy toFQDNs。"
                              : "Cilium CRD not detected; domain rules will enforce automatically via CiliumNetworkPolicy toFQDNs once Cilium is installed."}
                          </div>
                        ) : null}
                      </div>
                    </div>
                    {description ? (
                      <div style={{ marginTop: 12 }}>
                        <span className="ve-detail-kv-label">{zh ? "备注说明" : "Description"}</span>
                        <div className="muted" style={{ marginTop: 4, fontSize: 13 }}>{description}</div>
                      </div>
                    ) : null}
                  </section>
                );
              })() : null}

              {/* SSHGateway Configuration, Service & Source-Range ACL Summary */}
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
                  <section className="ve-create-section">
                    <h3 className="ve-create-section-title">
                      {zh ? "SSH 网关配置与数据面状态" : "SSH Gateway Configuration & Data-Plane Status"}
                    </h3>
                    <div className="ve-detail-kv-grid" style={{ marginBottom: 14 }}>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "部署模式与计费" : "Tenancy & Billing"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          <Pill
                            label={tenancyMode === "Dedicated" ? (zh ? `独占 · ${dedicatedWs}` : `Dedicated · ${dedicatedWs}`) : (zh ? "共享网关" : "Shared")}
                            tone={tenancyMode === "Dedicated" ? "degraded" : "live"}
                          />
                          {tenancyMode === "Dedicated" ? (
                            <Pill label={`${tier || "dedicated-ssh"} · ${billingMode || "subscription"} (gateway-hour)`} />
                          ) : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "对外接入端点" : "Endpoint & Port Range"}</span>
                        <span className="ve-detail-kv-value mono">
                          {host ? `${host}:${listenPort}` : "—"} · {portRange}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "Service / 流量策略" : "Service & Traffic Policy"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          <Pill label={`${svcType} · ${trafficPolicy}`} />
                          {proxyProto ? <Pill label="PROXY protocol v2" tone="live" /> : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "物化 Service / ACL ConfigMap" : "Materialized Service / ACL"}</span>
                        <span className="ve-detail-kv-value mono">
                          {svcName || "—"}{aclCm ? ` · ${aclCm}` : ""}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "已分配端口 / 活跃连接" : "Allocated Ports / Connections"}</span>
                        <span className="ve-detail-kv-value mono">
                          {allocatedPorts} · {activeConns}
                        </span>
                      </div>
                    </div>
                    {effSrc.length > 0 ? (
                      <div>
                        <span className="ve-detail-kv-label">{zh ? "生效入站源 IP 白名单" : "Effective Source IP Ranges"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {effSrc.map((c) => <Pill key={c} label={c} tone="live" />)}
                        </div>
                      </div>
                    ) : null}
                  </section>
                );
              })() : null}

              {/* SSHRoute Public Address & Client-IP ACL Summary */}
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
                  <section className="ve-create-section">
                    <h3 className="ve-create-section-title">
                      {zh ? "SSH 路由接入地址与来源 IP 控制" : "SSH Route Endpoint & Client-IP ACL"}
                    </h3>
                    <div className="ve-detail-kv-grid" style={{ marginBottom: 14 }}>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "公网接入地址" : "Public Endpoint"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <span className="ve-detail-kv-value mono">{url || "—"}</span>
                          {url ? (
                            <button
                              type="button"
                              className="row-copy-btn"
                              title={t("common.copy")}
                              onClick={() => void copyText(url, `${t("common.copy")}: "${url}"`)}
                            >
                              <CopyIcon />
                            </button>
                          ) : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "关联网关" : "Resolved Gateway"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <Pill label={gwName} tone="live" />
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "后端目标" : "Backend Target"}</span>
                        <span className="ve-detail-kv-value mono">
                          {targetKind}/{targetName}:{targetPort}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "协议 / 认证" : "Protocol & Auth"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <Pill label={protocol} />
                          <Pill label={authMode} tone="ready" />
                        </div>
                      </div>
                    </div>
                    <div className="ve-detail-kv-grid">
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "生效允许来源 IP" : "Effective Allow CIDRs"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {effAllow.length > 0 ? (
                            effAllow.map((c) => <Pill key={c} label={c} tone="ready" />)
                          ) : (
                            <span className="muted">{zh ? "不限（除黑名单外）" : "Any (except denied)"}</span>
                          )}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "生效拒绝来源 IP" : "Effective Deny CIDRs"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {effDeny.length > 0 ? (
                            effDeny.map((c) => <Pill key={c} label={c} tone="degraded" />)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </div>
                      </div>
                    </div>
                  </section>
                );
              })() : null}

              {/* HTTPGateway Configuration & Gateway API Projection Summary */}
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
                  <section className="ve-create-section">
                    <h3 className="ve-create-section-title">
                      {zh ? "七层 Gateway API 网关配置与投影" : "L7 Gateway API Configuration & Projection"}
                    </h3>
                    <div className="ve-detail-kv-grid" style={{ marginBottom: 14 }}>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "部署模式与计费" : "Tenancy & Billing"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          <Pill
                            label={tenancyMode === "Dedicated" ? (zh ? `独占 · ${dedicatedWs}` : `Dedicated · ${dedicatedWs}`) : (zh ? "共享网关" : "Shared")}
                            tone={tenancyMode === "Dedicated" ? "degraded" : "live"}
                          />
                          {tenancyMode === "Dedicated" ? (
                            <Pill label={`${tier || "dedicated-http"} · ${billingMode || "subscription"} (gateway-hour)`} />
                          ) : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "GatewayClass / 策略引擎" : "GatewayClass & Dialect"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <Pill label={className || "—"} tone="live" />
                          <Pill label={dialect} />
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "基础域名" : "Base Domain"}</span>
                        <span className="ve-detail-kv-value mono">{baseDomain || "—"}</span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "监听端口" : "Ports"}</span>
                        <span className="ve-detail-kv-value mono">
                          HTTP :{httpPort} · HTTPS :{httpsPort}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "挂载路由数" : "Attached Routes"}</span>
                        <span className="ve-detail-kv-value mono">{attachedRoutes}</span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "物化 Gateway / 流量策略" : "Materialized Gateway / CTP"}</span>
                        <span className="ve-detail-kv-value mono">
                          {materialized || "—"}{ctpObj ? ` · ${ctpObj}` : ""}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "网关 / 数据面命名空间" : "Gateway / Data-Plane NS"}</span>
                        <span className="ve-detail-kv-value mono">
                          {gwNs} → {dpNs}{tlsSecret ? ` · ${tlsSecret}` : ""}
                        </span>
                      </div>
                    </div>
                    {effSrc.length > 0 ? (
                      <div style={{ marginBottom: 10 }}>
                        <span className="ve-detail-kv-label">{zh ? "生效入站源 IP 白名单" : "Effective Source IP Ranges"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {effSrc.map((c) => <Pill key={c} label={c} tone="live" />)}
                        </div>
                      </div>
                    ) : null}
                    <div>
                      <span className="ve-detail-kv-label">{zh ? "允许的工作空间" : "Allowed Workspaces"}</span>
                      <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                        {tenancyMode === "Dedicated" && dedicatedWs ? (
                          <Pill label={dedicatedWs} tone="live" />
                        ) : allowedWs.length > 0 ? (
                          allowedWs.map((w) => <Pill key={w} label={w} />)
                        ) : (
                          <span className="muted">{zh ? "全部工作空间" : "All workspaces"}</span>
                        )}
                      </div>
                    </div>
                  </section>
                );
              })() : null}

              {/* GatewayRoute Endpoint, HTTPRoute & Client-IP ACL Summary */}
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
                  <section className="ve-create-section">
                    <h3 className="ve-create-section-title">
                      {zh ? "Gateway API 路由与边缘访问控制" : "Gateway API Route & Edge Access Control"}
                    </h3>
                    <div className="ve-detail-kv-grid" style={{ marginBottom: 14 }}>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "访问 URL" : "Resolved URL"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <span className="ve-detail-kv-value mono">{resolvedUrl || resolvedHost || "—"}</span>
                          {resolvedUrl ? (
                            <button
                              type="button"
                              className="row-copy-btn"
                              title={t("common.copy")}
                              onClick={() => void copyText(resolvedUrl, `${t("common.copy")}: "${resolvedUrl}"`)}
                            >
                              <CopyIcon />
                            </button>
                          ) : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "绑定网关 / 监听段" : "Gateway / Section"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <Pill label={gwRef} tone="live" />
                          {sectionName ? <Pill label={sectionName} /> : null}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "后端目标" : "Backend Target"}</span>
                        <span className="ve-detail-kv-value mono">
                          {targetKind}/{targetName}
                          {targetPort ? `:${String(targetPort)}` : ""}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "路径匹配" : "Path Match"}</span>
                        <span className="ve-detail-kv-value mono">
                          {pathType} {path}
                        </span>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "TLS 与边缘鉴权" : "TLS & Edge Auth"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4 }}>
                          <Pill label={tlsEnabled ? "HTTPS" : "HTTP"} tone={tlsEnabled ? "ready" : ""} />
                          <Pill label={authMode} />
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "物化对象" : "Materialized Objects"}</span>
                        <div className="row" style={{ gap: 6, marginTop: 4, flexWrap: "wrap" }}>
                          {materialized ? <Pill label={materialized} tone="live" /> : <span className="muted">—</span>}
                          {secPolicy ? <Pill label={secPolicy} tone="ready" /> : null}
                        </div>
                      </div>
                    </div>
                    <div className="ve-detail-kv-grid">
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "生效允许来源 IP" : "Effective Allow CIDRs"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {effAllow.length > 0 ? (
                            effAllow.map((c) => <Pill key={c} label={c} tone="ready" />)
                          ) : (
                            <span className="muted">{zh ? "不限（除黑名单外）" : "Any (except denied)"}</span>
                          )}
                        </div>
                      </div>
                      <div className="ve-detail-kv-item">
                        <span className="ve-detail-kv-label">{zh ? "生效拒绝来源 IP" : "Effective Deny CIDRs"}</span>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap", marginTop: 4 }}>
                          {effDeny.length > 0 ? (
                            effDeny.map((c) => <Pill key={c} label={c} tone="degraded" />)
                          ) : (
                            <span className="muted">—</span>
                          )}
                        </div>
                      </div>
                    </div>
                  </section>
                );
              })() : null}

              {/* Conditions Table */}
              {conditions.length > 0 ? (
                <section className="ve-create-section">
                  <h3 className="ve-create-section-title">{t("drawer.conditionsTitle")}</h3>
                  <div className="ve-table-box">
                    <table className="mac-table">
                      <thead>
                        <tr>
                          <th>{zh ? "类型" : "Type"}</th>
                          <th>{zh ? "状态" : "Status"}</th>
                          <th>{zh ? "原因 / 详情" : "Reason / Message"}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {conditions.map((c, idx) => (
                          <tr key={`${c.type ?? idx}`}>
                            <td className="mono">{c.type ?? "—"}</td>
                            <td>
                              <Pill
                                label={c.status ?? "Unknown"}
                                tone={c.status === "True" ? "ready" : c.status === "False" ? "degraded" : ""}
                              />
                            </td>
                            <td className="mono muted" style={{ whiteSpace: "normal" }}>
                              {c.reason ? <strong>{c.reason}</strong> : null}
                              {c.message ? ` ${c.message}` : ""}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                </section>
              ) : null}

              {/* Collapsible Raw Spec / Status */}
              <section className="ve-create-section">
                <div className="ve-create-section-head" style={{ marginBottom: showRawJson ? 12 : 0 }}>
                  <div>
                    <h3 className="ve-create-section-title" style={{ marginBottom: 0 }}>
                      {zh ? "声明式配置与状态 (Spec / Status)" : "Declarative Spec & Status"}
                    </h3>
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setShowRawJson((v) => !v)}
                  >
                    {showRawJson
                      ? zh
                        ? "收起 JSON"
                        : "Hide JSON"
                      : zh
                        ? "展开完整 JSON"
                        : "Show Full JSON"}
                  </button>
                </div>

                {showRawJson ? (
                  <div className="stack" style={{ gap: 12 }}>
                    <div>
                      <div className="eyebrow" style={{ marginBottom: 6 }}>
                        spec
                      </div>
                      <pre className="json-preview mono">{JSON.stringify(obj.spec ?? {}, null, 2)}</pre>
                    </div>
                    {obj.status ? (
                      <div>
                        <div className="eyebrow" style={{ marginBottom: 6 }}>
                          status
                        </div>
                        <pre className="json-preview mono">{JSON.stringify(obj.status, null, 2)}</pre>
                      </div>
                    ) : null}
                  </div>
                ) : null}
              </section>
            </>
          ) : tab === "logs" ? (
            <section className="ve-create-section">
              <LogsPanel kind={def.id} name={name} workspace={ns} cluster={cluster} />
            </section>
          ) : (
            <section className="ve-create-section">
              <div className="ve-create-section-head">
                <div>
                  <h3 className="ve-create-section-title">
                    {zh ? "声明式配置 JSON (Server-Side Apply)" : "Manifest JSON (Server-Side Apply)"}
                  </h3>
                  <p className="ve-create-section-sub">
                    {zh
                      ? "修改后点击右下角「保存变更」通过 Server-Side Apply 生效。"
                      : "Click Save Changes below to apply via Kubernetes Server-Side Apply."}
                  </p>
                </div>
              </div>
              {jsonError ? <Notice kind="error" message={jsonError} /> : null}
              {saveEdit.error ? (
                <Notice
                  kind="error"
                  message={zh ? "保存应用失败" : "Apply failed."}
                  hint={errorLine(saveEdit.error)}
                />
              ) : null}
              <textarea
                className="code-area mono"
                rows={24}
                spellCheck={false}
                value={jsonText}
                disabled={saveEdit.pending}
                onChange={(ev) => {
                  setJsonText(ev.target.value);
                  setJsonDirty(true);
                }}
              />
            </section>
          )}
        </div>
      </div>

      {tab === "edit" && !readOnly ? (
        <footer className="ve-create-footer">
          <button
            type="button"
            className="btn"
            disabled={saveEdit.pending}
            onClick={() => {
              setJsonDirty(false);
              setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
              setJsonError("");
            }}
          >
            {t("drawer.reset")}
          </button>
          <div className="row" style={{ gap: 10 }}>
            <button type="button" className="btn" disabled={saveEdit.pending} onClick={() => setTab("overview")}>
              {t("common.cancel")}
            </button>
            <button type="button" className="btn primary" disabled={saveEdit.pending} onClick={handleApply}>
              {saveEdit.pending ? t("drawer.submitting") : t("drawer.saveChanges")}
            </button>
          </div>
        </footer>
      ) : null}
    </div>
  );
}
