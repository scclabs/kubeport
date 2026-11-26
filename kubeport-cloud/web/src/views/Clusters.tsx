/**
 * Multi-Cluster Infrastructure Management View (`集群管理`):
 *   - Platform Admin (`platform_admin`): registers, configures, enables/disables,
 *     and monitors downstream single-cluster `kp-apiserver` instances, with
 *     direct links into each cluster's Resource Groups (`#/resourcepools?cluster=...`).
 *   - Regular User: redirected notice (403 enforced server-side on `POST/DELETE /api/v1/clusters`).
 */

import { useEffect, useMemo, useState } from "react";
import {
  deleteCluster,
  getFleetOverview,
  listClusters,
  listFleetResourcePools,
  upsertCluster,
  type ClusterOverviewItem,
  type ManagedCluster,
} from "../api";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { useI18n } from "../i18n";
import {
  ActionFilterBar,
  CompositeSearch,
  Empty,
  InlineFilterTabs,
  Metric,
  Notice,
  PageHeader,
  Pill,
  StatusBadge,
  TablePagination,
  timeAgo,
} from "../ui";
import { CopyIcon, PlusIcon } from "../icons";
import { copyText, notify } from "../toast";
import { poolMetrics, validateName } from "../resources/definitions";

type ClusterFilter = "all" | "online" | "unhealthy" | "disabled";

export function ClustersView({ fleet }: ViewProps) {
  const { tRole, locale } = useI18n();
  const zh = locale === "zh";
  const caps = fleet.capabilities;

  if (!caps.canManageClusters) {
    return (
      <div className="pane-scroll">
        <PageHeader
          title={zh ? "集群管理" : "Clusters"}
          subtitle={zh ? "仅平台管理员可管理多集群接入" : "Platform administrator access required"}
        />
        <div className="ve-page-body stack">
          <Notice
            kind="warning"
            message={zh ? "当前账号无权管理下游集群注册。" : "Your account cannot manage cluster registrations."}
            hint={
              zh
                ? `当前身份为「${tRole(caps.role)}」，如需切换集群请在资源组页面按集群筛选。`
                : `Current role is "${tRole(caps.role)}". Switch or filter clusters in Resource Groups.`
            }
          />
          <div>
            <button
              type="button"
              className="btn primary"
              onClick={() => navigate({ view: "resource", tab: "resourcepools" })}
            >
              {zh ? "前往资源组" : "Go to Resource Groups"}
            </button>
          </div>
        </div>
      </div>
    );
  }

  return <ManagedClustersPanel fleet={fleet} />;
}

function ManagedClustersPanel({ fleet }: { fleet: ViewProps["fleet"] }) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";

  const list = useAsync(() => listClusters(), []);
  const overview = useAsync(() => getFleetOverview().catch(() => null), []);
  const fleetPools = useAsync(() => listFleetResourcePools().catch(() => null), []);

  const [editing, setEditing] = useState<ManagedCluster | null>(null);
  const [creating, setCreating] = useState(false);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<ClusterFilter>("all");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  const reloadAll = () => {
    list.reload();
    overview.reload();
    fleetPools.reload();
    fleet.reload();
  };

  const toggleMut = useMutation(
    async (c: ManagedCluster) =>
      upsertCluster({
        name: c.name,
        displayName: c.displayName,
        apiUrl: c.apiUrl,
        region: c.region,
        caPem: c.caPem,
        enabled: !c.enabled,
      }),
    (saved) => {
      notify(
        zh
          ? `${saved.enabled ? "已启用" : "已停用"}集群 ${saved.name}`
          : `${saved.enabled ? "Enabled" : "Disabled"} cluster ${saved.name}`,
        saved.enabled ? "success" : "info",
      );
      reloadAll();
    },
  );

  const removeMut = useMutation(
    async (name: string) => {
      await deleteCluster(name);
      return name;
    },
    (name) => {
      notify(zh ? `已移除集群 ${name}` : `Removed cluster ${name}`, "info");
      reloadAll();
    },
  );

  const overviewByCluster = useMemo(() => {
    const map = new Map<string, ClusterOverviewItem>();
    for (const item of overview.data?.clusters ?? []) {
      map.set(item.cluster, item);
    }
    return map;
  }, [overview.data]);

  const poolsByCluster = useMemo(() => {
    const map = new Map<string, { poolCount: number; totalGPU: number; allocatedGPU: number; totalNodes: number }>();
    for (const item of fleetPools.data?.items ?? []) {
      const cur = map.get(item.cluster) ?? { poolCount: 0, totalGPU: 0, allocatedGPU: 0, totalNodes: 0 };
      const pm = poolMetrics(item.object);
      cur.poolCount += 1;
      cur.totalGPU += pm.totalGPU;
      cur.allocatedGPU += pm.allocatedGPU;
      cur.totalNodes += pm.totalNodes;
      map.set(item.cluster, cur);
    }
    return map;
  }, [fleetPools.data]);

  const allItems = list.data?.items ?? [];

  const stats = useMemo(() => {
    let online = 0;
    let unhealthy = 0;
    let disabled = 0;
    let totalPools = 0;
    let totalGPUs = 0;
    for (const c of allItems) {
      if (!c.enabled) {
        disabled++;
      } else {
        const ov = overviewByCluster.get(c.name);
        if (ov?.reachable) online++;
        else unhealthy++;
      }
      const ps = poolsByCluster.get(c.name);
      if (ps) {
        totalPools += ps.poolCount;
        totalGPUs += ps.totalGPU;
      }
    }
    return { online, unhealthy, disabled, totalPools, totalGPUs };
  }, [allItems, overviewByCluster, poolsByCluster]);

  const items = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allItems.filter((c) => {
      const ov = overviewByCluster.get(c.name);
      if (filter === "disabled" && c.enabled) return false;
      if (filter === "online" && (!c.enabled || !ov?.reachable)) return false;
      if (filter === "unhealthy" && (!c.enabled || Boolean(ov?.reachable))) return false;
      if (!q) return true;
      return (
        c.name.toLowerCase().includes(q) ||
        (c.displayName ?? "").toLowerCase().includes(q) ||
        (c.region ?? "").toLowerCase().includes(q) ||
        c.apiUrl.toLowerCase().includes(q)
      );
    });
  }, [allItems, overviewByCluster, search, filter]);

  useEffect(() => {
    setPage(1);
  }, [search, filter]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${zh ? "集群管理" : "Clusters"} · ${items.length}/${allItems.length}`,
    );
  }, [items.length, allItems.length, fleet.shell, zh]);

  if (creating) {
    return (
      <ClusterFormPage
        fleet={fleet}
        initial={editing}
        onCancel={() => {
          setCreating(false);
          setEditing(null);
        }}
        onSaved={() => {
          setCreating(false);
          setEditing(null);
          reloadAll();
        }}
      />
    );
  }

  return (
    <div className="pane-scroll">
      <PageHeader
        title={zh ? "集群管理" : "Clusters"}
        badges={<Pill label={zh ? "多集群控制面" : "Multi-Cluster Control Plane"} tone="live" />}
      />

      <div className="ve-page-body stack">
        <Notice
          kind="info"
          message={
            zh
              ? "集群注册面向基础设施运维与认证委派；资源组、队列与工作负载依然以各集群 kp-apiserver 为唯一事实源。"
              : "Cluster registration governs infrastructure endpoints & JWKS delegation; workloads and pools remain SSOT inside each cluster."
          }
        />

        <div className="grid metrics">
          <Metric accent="blue" label={zh ? "已注册集群" : "Registered Clusters"} value={String(allItems.length)} />
          <Metric accent="green" label={zh ? "在线可达" : "Online"} value={String(stats.online)} />
          <Metric
            accent="indigo"
            label={zh ? "异常 / 已停用" : "Unhealthy / Disabled"}
            value={`${stats.unhealthy} / ${stats.disabled}`}
          />
          <Metric
            accent="teal"
            label={zh ? "纳管资源组 / GPU" : "Pools / GPUs"}
            value={`${stats.totalPools} / ${stats.totalGPUs}`}
          />
        </div>

        {toggleMut.error ? <Notice kind="error" message={errorLine(toggleMut.error)} /> : null}
        {removeMut.error ? <Notice kind="error" message={errorLine(removeMut.error)} /> : null}
        {list.error ? (
          <Notice kind="warning" message={list.error.message} hint={list.error.hint ?? list.error.code} />
        ) : null}

        <div>
          <ActionFilterBar
            left={
              <>
                <button
                  type="button"
                  className="btn primary"
                  onClick={() => {
                    setEditing(null);
                    setCreating(true);
                  }}
                >
                  <PlusIcon />
                  <span>{zh ? "接入集群" : "Register Cluster"}</span>
                </button>
                <InlineFilterTabs<ClusterFilter>
                  value={filter}
                  onChange={setFilter}
                  ariaLabel={zh ? "集群状态" : "Cluster Status"}
                  options={[
                    { id: "all", label: t("common.all") },
                    { id: "online", label: zh ? "在线" : "Online", count: stats.online },
                    { id: "unhealthy", label: zh ? "异常" : "Unhealthy", count: stats.unhealthy },
                    { id: "disabled", label: zh ? "已停用" : "Disabled", count: stats.disabled },
                  ]}
                />
              </>
            }
            right={
              <CompositeSearch
                value={search}
                onChange={setSearch}
                placeholder={zh ? "搜索集群名、地域或 API URL" : "Search cluster, region, or URL"}
                ariaLabel={zh ? "搜索集群" : "Search clusters"}
              />
            }
            onRefresh={reloadAll}
            refreshing={list.pending || overview.pending}
          />

          <div className="ve-table-section">
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{zh ? "集群名称 / 端点" : "Cluster / API URL"}</th>
                    <th>{zh ? "地域" : "Region"}</th>
                    <th>{zh ? "状态与版本" : "Status & Version"}</th>
                    <th>{zh ? "资源组与算力" : "Resource Groups & GPUs"}</th>
                    <th>{t("common.age")}</th>
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {list.pending && !list.data ? (
                    <tr>
                      <td colSpan={6} style={{ padding: "28px 24px" }}>
                        <div className="stack">
                          <div className="skeleton" style={{ width: "40%" }} />
                          <div className="skeleton" style={{ width: "65%" }} />
                        </div>
                      </td>
                    </tr>
                  ) : pagedItems.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={6} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("empty.noData")}
                          tips={[
                            allItems.length > 0
                              ? zh
                                ? "没有匹配当前筛选条件的集群。"
                                : "No clusters match the current filter."
                              : zh
                                ? "尚未注册任何单集群，点击「接入集群」添加第一个 kp-apiserver。"
                                : "No clusters registered yet. Click Register Cluster to connect a kp-apiserver.",
                          ]}
                        />
                      </td>
                    </tr>
                  ) : (
                    pagedItems.map((c) => {
                      const ov = overviewByCluster.get(c.name);
                      const k8sVer = ov?.overview?.cluster?.kubernetesVersion;
                      const pods = ov?.overview?.pods;
                      const ps = poolsByCluster.get(c.name);
                      const isActive = fleet.activeCluster === c.name;
                      const statusPhase = !c.enabled
                        ? "Suspended"
                        : ov?.reachable
                          ? "Ready"
                          : overview.pending
                            ? "Pending"
                            : "Failed";
                      const statusLabel = !c.enabled
                        ? zh
                          ? "已停用"
                          : "Disabled"
                        : ov?.reachable
                          ? zh
                            ? "在线"
                            : "Online"
                          : overview.pending
                            ? zh
                              ? "探测中"
                              : "Checking"
                            : zh
                              ? "不可达"
                              : "Unreachable";

                      return (
                        <tr key={c.name}>
                          <td>
                            <div className="ve-name-stack">
                              <div className="ve-name-line">
                                <span style={{ fontWeight: 500 }}>{c.displayName || c.name}</span>
                                <button
                                  type="button"
                                  className="row-copy-btn"
                                  title={`${t("common.copy")} "${c.name}"`}
                                  onClick={() => void copyText(c.name, `${t("common.copy")}: "${c.name}"`)}
                                >
                                  <CopyIcon />
                                </button>
                                {isActive ? <Pill label={zh ? "当前默认" : "Default"} tone="live" /> : null}
                              </div>
                              <div className="ve-cell-sub mono">
                                {c.name} · {c.apiUrl}
                              </div>
                            </div>
                          </td>
                          <td>{c.region ? <Pill label={c.region} /> : <span className="muted">—</span>}</td>
                          <td>
                            <div className="stack" style={{ gap: 4 }}>
                              <StatusBadge phase={statusPhase} label={statusLabel} />
                              {ov?.reachable ? (
                                <span className="ve-cell-sub mono">
                                  {k8sVer ? `${k8sVer}` : ""}
                                  {pods ? `${k8sVer ? " · " : ""}${pods.running}/${pods.total} Pods` : ""}
                                </span>
                              ) : ov?.error && c.enabled ? (
                                <span className="ve-cell-sub" title={ov.error}>
                                  {ov.error.length > 48 ? `${ov.error.slice(0, 48)}…` : ov.error}
                                </span>
                              ) : null}
                            </div>
                          </td>
                          <td>
                            {ps ? (
                              <div className="stack" style={{ gap: 2 }}>
                                <span className="mono" style={{ fontWeight: 500 }}>
                                  {zh ? `${ps.poolCount} 个资源组` : `${ps.poolCount} pools`}
                                </span>
                                <span className="ve-cell-sub mono">
                                  {ps.totalGPU > 0
                                    ? `GPU ${ps.allocatedGPU}/${ps.totalGPU} · ${ps.totalNodes} ${zh ? "节点" : "nodes"}`
                                    : `${ps.totalNodes} ${zh ? "节点" : "nodes"}`}
                                </span>
                              </div>
                            ) : (
                              <span className="muted">—</span>
                            )}
                          </td>
                          <td className="mono muted">{timeAgo(c.createdAt)}</td>
                          <td className="ve-col-actions">
                            <div className="ve-op-links">
                              <a
                                className="ve-link-action"
                                href={href({ view: "resource", tab: "resourcepools", cluster: c.name })}
                              >
                                {zh ? "查看资源组" : "Pools"}
                              </a>
                              <a
                                className="ve-link-action"
                                href={href({
                                  view: "resource",
                                  tab: "resourcepools",
                                  cluster: c.name,
                                  action: "create",
                                })}
                              >
                                {zh ? "创建资源组" : "+ Pool"}
                              </a>
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => {
                                  setEditing(c);
                                  setCreating(true);
                                }}
                              >
                                {t("common.edit")}
                              </button>
                              <button
                                type="button"
                                className="ve-link-action"
                                disabled={toggleMut.pending}
                                onClick={() => toggleMut.run(c.name, c)}
                              >
                                {c.enabled ? (zh ? "停用" : "Disable") : zh ? "启用" : "Enable"}
                              </button>
                              <button
                                type="button"
                                className="ve-link-action danger"
                                disabled={removeMut.pending}
                                onClick={() => {
                                  if (
                                    window.confirm(
                                      zh
                                        ? `确定要从控制面注销集群 "${c.name}" 吗？不会删除集群内现有负载。`
                                        : `Unregister cluster "${c.name}" from kubeport-cloud? Cluster workloads remain untouched.`,
                                    )
                                  ) {
                                    removeMut.run(c.name, c.name);
                                  }
                                }}
                              >
                                {t("common.delete")}
                              </button>
                            </div>
                          </td>
                        </tr>
                      );
                    })
                  )}
                </tbody>
              </table>
            </div>

            <TablePagination
              total={items.length}
              page={page}
              pageSize={pageSize}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
            />
          </div>
        </div>
      </div>
    </div>
  );
}

function ClusterFormPage({
  fleet,
  initial,
  onCancel,
  onSaved,
}: {
  fleet: ViewProps["fleet"];
  initial: ManagedCluster | null;
  onCancel: () => void;
  onSaved: () => void;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";

  const [name, setName] = useState(initial?.name ?? "");
  const [nameTouched, setNameTouched] = useState(false);
  const [displayName, setDisplayName] = useState(initial?.displayName ?? "");
  const [region, setRegion] = useState(initial?.region ?? "");
  const [apiUrl, setApiUrl] = useState(initial?.apiUrl ?? "");
  const [caPem, setCaPem] = useState(initial?.caPem ?? "");
  const [enabled, setEnabled] = useState(initial?.enabled ?? true);
  const [formError, setFormError] = useState("");

  const origin = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:8090";
  const issuer = fleet.version?.issuer || origin;
  const jwksFlags = `--trusted-jwks-url ${origin}/.well-known/jwks.json --trusted-jwt-issuer ${issuer}`;

  const saveMut = useMutation(
    async () => {
      const trimmedName = name.trim();
      const trimmedURL = apiUrl.trim();
      return upsertCluster({
        name: trimmedName,
        displayName: displayName.trim() || undefined,
        region: region.trim() || undefined,
        apiUrl: trimmedURL,
        caPem: caPem.trim(),
        enabled,
      });
    },
    (saved) => {
      notify(
        zh ? `已保存集群 ${saved.name}` : `Saved cluster ${saved.name}`,
        "success",
      );
      onSaved();
    },
  );

  const handleSubmit = () => {
    setFormError("");
    setNameTouched(true);
    if (!initial) {
      const nErr = validateName(name, locale);
      if (nErr) {
        setFormError(nErr);
        return;
      }
    }
    const u = apiUrl.trim();
    if (!u || (!u.startsWith("http://") && !u.startsWith("https://"))) {
      setFormError(
        zh
          ? "请输入有效的 kp-apiserver 地址（需以 http:// 或 https:// 开头）。"
          : "Enter a valid kp-apiserver URL starting with http:// or https://.",
      );
      return;
    }
    saveMut.run(`save cluster ${name.trim()}`, undefined);
  };

  const nameErr = !initial && nameTouched ? validateName(name, locale) : undefined;
  const titleLabel = initial
    ? `${zh ? "编辑集群" : "Edit Cluster"} · ${initial.name}`
    : zh
      ? "接入新集群"
      : "Register Cluster";

  return (
    <div className="ve-create-page">
      <div className="ve-create-topbar">
        <div className="row" style={{ gap: 12 }}>
          <button type="button" className="ve-create-back" onClick={onCancel}>
            <span aria-hidden="true">‹</span>
            <span>{titleLabel}</span>
          </button>
          <span className="ve-endpoint-pill mono">POST /v1/clusters</span>
        </div>
      </div>

      <div className="ve-create-scroll">
        <div className="ve-create-shell">
          <section className="ve-create-section">
            <div className="ve-create-section-head">
              <div>
                <h3 className="ve-create-section-title">{zh ? "集群基础信息" : "Cluster Identity & Endpoint"}</h3>
                <p className="ve-create-section-sub">
                  {zh
                    ? "注册下游单集群 kp-apiserver 地址；控制面将通过 60 秒 Ed25519 JWKS 委派身份直接转发请求。"
                    : "Register a downstream kp-apiserver endpoint. kubeport-cloud authenticates requests with 60s Ed25519 delegated JWTs."}
                </p>
              </div>
            </div>

            <div className="ve-form-row">
              <div className="ve-form-label">
                {zh ? "集群标识 (Name)" : "Cluster Name"}
                <span className="req-star">*</span>
              </div>
              <div className="ve-form-control">
                <input
                  type="text"
                  className="ve-input-md mono"
                  placeholder="bj-h20-01"
                  spellCheck={false}
                  autoComplete="off"
                  value={name}
                  disabled={Boolean(initial) || saveMut.pending}
                  onChange={(ev) => {
                    setName(ev.target.value);
                    if (!nameTouched) setNameTouched(true);
                  }}
                />
                {nameErr ? (
                  <div className="field-error">{nameErr}</div>
                ) : (
                  <span className="field-hint">
                    {zh
                      ? "唯一集群标识符，用于 X-Kubeport-Cluster 路由与定价规则匹配。"
                      : "Unique cluster key used for X-Kubeport-Cluster routing and pricing rules."}
                  </span>
                )}
              </div>
            </div>

            <div className="ve-form-row">
              <div className="ve-form-label">{zh ? "显示名称" : "Display Name"}</div>
              <div className="ve-form-control">
                <input
                  type="text"
                  className="ve-input-md"
                  placeholder={zh ? "例如：北京 1 号智算集群" : "e.g. Beijing GPU Cluster 1"}
                  value={displayName}
                  disabled={saveMut.pending}
                  onChange={(ev) => setDisplayName(ev.target.value)}
                />
              </div>
            </div>

            <div className="ve-form-row">
              <div className="ve-form-label">{zh ? "所属地域 (Region)" : "Region"}</div>
              <div className="ve-form-control">
                <input
                  type="text"
                  className="ve-input-md mono"
                  placeholder="cn-beijing"
                  value={region}
                  disabled={saveMut.pending}
                  onChange={(ev) => setRegion(ev.target.value)}
                />
              </div>
            </div>

            <div className="ve-form-row">
              <div className="ve-form-label">
                {zh ? "API 地址 (apiUrl)" : "kp-apiserver URL"}
                <span className="req-star">*</span>
              </div>
              <div className="ve-form-control">
                <input
                  type="url"
                  className="ve-input-wide mono"
                  placeholder="https://kp-apiserver.bj-1.internal:8080"
                  value={apiUrl}
                  disabled={saveMut.pending}
                  onChange={(ev) => setApiUrl(ev.target.value)}
                />
              </div>
            </div>

            <div className="ve-form-row">
              <div className="ve-form-label">{zh ? "启用状态" : "Enabled"}</div>
              <div className="ve-form-control">
                <label style={{ display: "inline-flex", alignItems: "center", gap: 8, cursor: "pointer" }}>
                  <input
                    type="checkbox"
                    checked={enabled}
                    disabled={saveMut.pending}
                    onChange={(ev) => setEnabled(ev.target.checked)}
                  />
                  <span>
                    {zh
                      ? "参与多集群概览聚合、资源组扇出与定时计量拉取"
                      : "Include cluster in fleet overview, ResourcePool fan-out, and metering pulls"}
                  </span>
                </label>
              </div>
            </div>
          </section>

          <section className="ve-create-section">
            <h3 className="ve-create-section-title">{zh ? "TLS 证书与 JWKS 委派接入指引" : "TLS & JWKS Onboarding"}</h3>

            <div className="ve-form-row">
              <div className="ve-form-label">{zh ? "自定义 CA PEM" : "CA Certificate PEM"}</div>
              <div className="ve-form-control">
                <textarea
                  className="code-area mono"
                  rows={5}
                  spellCheck={false}
                  placeholder="-----BEGIN CERTIFICATE-----&#10;...&#10;-----END CERTIFICATE-----"
                  value={caPem}
                  disabled={saveMut.pending}
                  onChange={(ev) => setCaPem(ev.target.value)}
                />
                <span className="field-hint">
                  {zh ? "可选：使用自签名 HTTPS 证书时填写根 CA。" : "Optional root CA PEM when connecting via self-signed HTTPS."}
                </span>
              </div>
            </div>

            <div className="ve-form-row">
              <div className="ve-form-label">{zh ? "下游启动参数" : "Downstream Flags"}</div>
              <div className="ve-form-control">
                <div className="ve-inline-alert row" style={{ justifyContent: "space-between", gap: 10 }}>
                  <code className="mono" style={{ fontSize: 12, wordBreak: "break-all" }}>
                    kp-apiserver {jwksFlags}
                  </code>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void copyText(jwksFlags, zh ? "已复制 JWKS 启动参数" : "Copied JWKS flags")}
                  >
                    <CopyIcon />
                    <span>{t("common.copy")}</span>
                  </button>
                </div>
              </div>
            </div>
          </section>

          {formError ? <Notice kind="error" message={formError} /> : null}
          {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}
        </div>
      </div>

      <footer className="ve-create-footer">
        <div className="ve-create-summary">
          <span className="ve-summary-chip">
            <span className="faint">{zh ? "集群:" : "Cluster:"}</span>{" "}
            <strong className="mono">{name.trim() || "—"}</strong>
          </span>
          {region.trim() ? (
            <span className="ve-summary-chip">
              <span className="faint">{zh ? "地域:" : "Region:"}</span>{" "}
              <strong className="mono">{region.trim()}</strong>
            </span>
          ) : null}
        </div>
        <div className="row" style={{ gap: 10 }}>
          <button type="button" className="btn" disabled={saveMut.pending} onClick={onCancel}>
            {t("common.cancel")}
          </button>
          <button type="button" className="btn primary" disabled={saveMut.pending} onClick={handleSubmit}>
            {saveMut.pending ? t("drawer.submitting") : initial ? t("drawer.saveChanges") : t("drawer.submitCreate")}
          </button>
        </div>
      </footer>
    </div>
  );
}
