/**
 * Volcengine Machine Learning Platform (MLP) Workspaces View (`工作空间列表` & Detail):
 *   - Index view: Volcengine PageHeader, ActionFilterBar (`+ 创建工作空间` + inline
 *     status tabs on left, composite search + refresh on right), persistent `<thead>`
 *     table with clickable blue names, `StatusBadge`, sticky-right `#1664ff` action
 *     links, and pagination.
 *   - Detail view: Breadcrumb back to `工作空间列表`, cluster live object counts,
 *     and bilingual Members & Quota Policy editors.
 */

import { useEffect, useMemo, useState } from "react";
import {
  actKind,
  applyManifest,
  deleteKind,
  getWorkspaceWallet,
  listFleetKind,
  listUsers,
  listWallets,
  listWalletTransactions,
  mutateWallet,
  newIdempotencyKey,
  transferWallet,
  workspaceOverview,
  type ManagedUser,
  type Money,
  type WalletRecord,
  type WalletTransaction,
  type WorkspaceOverview,
} from "../api";
import { href, navigate } from "../router";
import { useAsync, type AsyncState } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet, ViewProps } from "../viewprops";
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
import { RESOURCE_BY_ID, getPath, metaOf, phaseOf, stripServerFields } from "../resources/definitions";
import { ResourceCreatePage } from "../resources/ResourceCreatePage";
import { ResourceDetailPage } from "../resources/ResourceDetailPage";
import { PlusIcon } from "../icons";
import { useI18n } from "../i18n";

const ROLES = ["owner", "admin", "member", "viewer"] as const;
type Role = (typeof ROLES)[number];
type WsFilter = "all" | "active" | "suspended";

export function WorkspaceView({
  route,
  fleet,
  setWorkspace,
}: ViewProps) {
  const { t } = useI18n();
  const workspace = route.workspace;

  const overview = useAsync(
    () => (workspace ? workspaceOverview(workspace) : Promise.resolve(undefined)),
    [workspace],
  );

  useEffect(() => {
    if (workspace) {
      fleet.shell.setStatusText(`${t("shell.workspaceFull")}: ${workspace}`);
    }
  }, [workspace, fleet.shell, t]);

  if (!workspace) {
    return (
      <WorkspaceIndex
        fleet={fleet}
        onOpen={(value) => {
          setWorkspace(value);
          navigate({ view: "workspace", workspace: value });
        }}
      />
    );
  }

  const goBackList = () => {
    navigate({ view: "workspace" });
  };

  return (
    <WorkspaceDetail
      workspace={workspace}
      fleet={fleet}
      overview={overview}
      onBack={goBackList}
      onDeleted={() => {
        setWorkspace("");
        fleet.reload();
        navigate({ view: "workspace" });
      }}
      onUpdated={() => {
        overview.reload();
        fleet.reload();
      }}
    />
  );
}

interface GroupedWorkspace {
  name: string;
  instances: Array<{ cluster: string; region?: string; object: Record<string, unknown> }>;
  primary: Record<string, unknown>;
}

function WorkspaceIndex({
  fleet,
  onOpen,
}: {
  fleet: Fleet;
  onOpen: (workspace: string) => void;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const caps = fleet.capabilities;
  const clusterReady = Boolean(fleet.cluster);
  const wsDef = RESOURCE_BY_ID["workspaces"]!;
  const list = useAsync(
    () => (clusterReady ? listFleetKind("workspaces") : Promise.resolve(null)),
    [clusterReady],
  );
  const wallets = useAsync(
    () => listWallets().catch(() => ({ items: [] as WalletRecord[], total: 0 })),
    [clusterReady],
  );
  const walletByWs = useMemo(() => {
    const map = new Map<string, WalletRecord>();
    for (const w of wallets.data?.items ?? []) {
      if (!w.owner) {
        map.set(w.workspace, w);
      }
    }
    return map;
  }, [wallets.data]);
  const [wsClusterFilter, setWsClusterFilter] = useState("");
  const [creating, setCreating] = useState(false);
  const [inspecting, setInspecting] = useState<{
    object: Record<string, unknown>;
    cluster?: string;
  } | null>(null);
  const [search, setSearch] = useState("");
  const [wsFilter, setWsFilter] = useState<WsFilter>("all");
  const [selectedName, setSelectedName] = useState("");
  const [manual, setManual] = useState("");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  const changed = () => {
    list.reload();
    fleet.reload();
  };

  const openManual = () => {
    const trimmed = manual.trim();
    if (trimmed) {
      onOpen(trimmed);
    }
  };

  const allGroups = useMemo<GroupedWorkspace[]>(() => {
    const fetched = list.data?.items ?? [];
    if (!caps.canManageWorkspaces && fetched.length === 0 && fleet.workspaces.length > 0) {
      return fleet.workspaces.map((wsName) => {
        const stub = {
          metadata: { name: wsName },
          spec: {},
          status: { phase: "Active" },
        } as Record<string, unknown>;
        return {
          name: wsName,
          instances: [],
          primary: stub,
        };
      });
    }
    const byName = new Map<string, GroupedWorkspace>();
    for (const entry of fetched) {
      const m = metaOf(entry.object);
      if (!m.name) continue;
      let grp = byName.get(m.name);
      if (!grp) {
        grp = { name: m.name, instances: [], primary: entry.object };
        byName.set(m.name, grp);
      }
      grp.instances.push({
        cluster: entry.cluster,
        region: entry.region,
        object: entry.object,
      });
    }
    return [...byName.values()]
      .map((g) => ({
        ...g,
        instances: [...g.instances].sort((a, b) => a.cluster.localeCompare(b.cluster)),
      }))
      .sort((a, b) => a.name.localeCompare(b.name));
  }, [list.data, caps.canManageWorkspaces, fleet.workspaces]);

  const counts = useMemo(() => {
    let active = 0;
    let suspended = 0;
    for (const g of allGroups) {
      if (wsClusterFilter && !g.instances.some((i) => i.cluster === wsClusterFilter)) continue;
      const target =
        (wsClusterFilter
          ? g.instances.find((i) => i.cluster === wsClusterFilter)?.object
          : undefined) ?? g.primary;
      if (getPath(target, "spec.suspend") === true) suspended++;
      else active++;
    }
    return { active, suspended };
  }, [allGroups, wsClusterFilter]);

  const items = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allGroups.filter((g) => {
      if (wsClusterFilter && !g.instances.some((i) => i.cluster === wsClusterFilter)) {
        return false;
      }
      const w =
        (wsClusterFilter
          ? g.instances.find((i) => i.cluster === wsClusterFilter)?.object
          : undefined) ?? g.primary;
      const susp = getPath(w, "spec.suspend") === true;
      if (wsFilter === "active" && susp) return false;
      if (wsFilter === "suspended" && !susp) return false;
      if (!q) return true;
      const m = metaOf(w);
      const disp = String(getPath(w, "spec.displayName") ?? "");
      const cohort = String(getPath(w, "spec.cohort") ?? "");
      const clusterMatch = g.instances.some((i) => i.cluster.toLowerCase().includes(q));
      return (
        m.name.toLowerCase().includes(q) ||
        disp.toLowerCase().includes(q) ||
        cohort.toLowerCase().includes(q) ||
        clusterMatch
      );
    });
  }, [allGroups, wsClusterFilter, search, wsFilter]);

  useEffect(() => {
    setPage(1);
  }, [search, wsFilter, wsClusterFilter]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("ws.title")} · ${items.length}/${allGroups.length}`,
    );
  }, [items.length, allGroups.length, fleet.shell, t]);

  if (creating && caps.canManageWorkspaces && clusterReady) {
    return (
      <ResourceCreatePage
        def={wsDef}
        workspace=""
        workspaces={fleet.workspaces}
        clusters={fleet.clusters ?? []}
        initialCluster={wsClusterFilter || undefined}
        onCancel={() => setCreating(false)}
        onCreated={changed}
      />
    );
  }

  if (inspecting && caps.canManageWorkspaces && clusterReady) {
    return (
      <ResourceDetailPage
        def={wsDef}
        object={inspecting.object}
        workspace=""
        cluster={inspecting.cluster}
        readOnly={!caps.canManageWorkspaces}
        onBack={() => setInspecting(null)}
        onChanged={changed}
      />
    );
  }

  const showClusterCol =
    (fleet.clusters?.length ?? 0) > 0 || allGroups.some((g) => g.instances.length > 0);
  const fleetErrors = list.data?.errors;

  return (
    <div className="pane-scroll">
      <PageHeader title={t("ws.title")} />

      <div className="ve-page-body">
        {fleetErrors && Object.keys(fleetErrors).length > 0 ? (
          <Notice
            kind="warning"
            message={
              zh
                ? `部分集群暂不可达：${Object.keys(fleetErrors).join(", ")}`
                : `Some clusters failed to respond: ${Object.keys(fleetErrors).join(", ")}`
            }
            hint={Object.entries(fleetErrors)
              .map(([k, v]) => `${k}: ${v}`)
              .join(" · ")}
          />
        ) : null}

        <ActionFilterBar
          left={
            <>
              {clusterReady && caps.canManageWorkspaces ? (
                <button
                  type="button"
                  className="btn primary"
                  onClick={() => setCreating(true)}
                >
                  <PlusIcon />
                  <span>{t("ws.newBtn")}</span>
                </button>
              ) : null}
              <InlineFilterTabs<WsFilter>
                value={wsFilter}
                onChange={setWsFilter}
                ariaLabel={t("ws.title")}
                options={[
                  { id: "all", label: t("common.all") },
                  { id: "active", label: t("common.active"), count: counts.active },
                  { id: "suspended", label: t("common.suspended"), count: counts.suspended },
                ]}
              />
            </>
          }
          right={
            <div className="row" style={{ gap: 8 }}>
              {(fleet.clusters?.length ?? 0) > 1 || Boolean(wsClusterFilter) ? (
                <select
                  aria-label={zh ? "筛选集群" : "Filter cluster"}
                  value={wsClusterFilter}
                  onChange={(e) => setWsClusterFilter(e.target.value)}
                >
                  <option value="">
                    {zh
                      ? `全部集群 (${fleet.clusters?.length ?? 0})`
                      : `All Clusters (${fleet.clusters?.length ?? 0})`}
                  </option>
                  {(fleet.clusters ?? []).map((c) => (
                    <option key={c.name} value={c.name}>
                      {c.region ? `[${c.region}] ` : ""}
                      {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                    </option>
                  ))}
                </select>
              ) : null}
              <CompositeSearch
                value={search}
                onChange={setSearch}
                placeholder={t("ws.search")}
                ariaLabel={t("ws.search")}
              />
            </div>
          }
          onRefresh={clusterReady ? () => list.reload() : undefined}
          refreshing={list.pending}
        />

        {list.error ? (
          <div className="stack">
            <Notice
              kind="warning"
              message={
                locale === "zh"
                  ? "无法列出全部工作空间（当前凭证仅授权访问指定工作空间）。"
                  : "Could not list all workspaces (your credential may be scoped to specific workspaces)."
              }
              hint={list.error.hint ?? list.error.message}
            />
            <div className="card" style={{ maxWidth: 480 }}>
              <div className="eyebrow" style={{ marginBottom: 8 }}>
                {t("common.open")}
              </div>
              <div className="row">
                <input
                  type="text"
                  placeholder="workspace name"
                  aria-label="Workspace name"
                  value={manual}
                  spellCheck={false}
                  autoComplete="off"
                  style={{ width: 240 }}
                  onChange={(ev) => setManual(ev.target.value)}
                  onKeyDown={(ev) => {
                    if (ev.key === "Enter") {
                      openManual();
                    }
                  }}
                />
                <button className="btn primary" onClick={openManual}>
                  {t("common.open")}
                </button>
              </div>
            </div>
          </div>
        ) : (
          <div className="ve-table-section">
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{t("common.name")}</th>
                    <th>{t("common.status")}</th>
                    {showClusterCol ? <th>{zh ? "所属集群" : "Clusters"}</th> : null}
                    <th>{locale === "zh" ? "钱包余额" : "Wallet"}</th>
                    <th>{t("ws.colTenant")}</th>
                    <th>{t("ws.colPools")}</th>
                    <th>{t("ws.colMembers")}</th>
                    <th>{t("common.age")}</th>
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {list.pending && !list.data ? (
                    <tr>
                      <td colSpan={showClusterCol ? 9 : 8} style={{ padding: "28px 24px" }}>
                        <div className="stack">
                          <div className="skeleton" style={{ width: "35%" }} />
                          <div className="skeleton" style={{ width: "60%" }} />
                        </div>
                      </td>
                    </tr>
                  ) : pagedItems.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={showClusterCol ? 9 : 8} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("empty.noData")}
                          tips={
                            allGroups.length > 0
                              ? [
                                  <span key="clear">
                                    {t("empty.tipSwitchAll")}{" "}
                                    <button
                                      type="button"
                                      className="ve-link-action"
                                      onClick={() => {
                                        setSearch("");
                                        setWsFilter("all");
                                        setWsClusterFilter("");
                                      }}
                                    >
                                      {t("common.clear")}
                                    </button>
                                  </span>,
                                ]
                              : [
                                  caps.canManageWorkspaces
                                    ? t("ws.emptyBodyAdmin")
                                    : t("ws.emptyBodyUser"),
                                ]
                          }
                        />
                      </td>
                    </tr>
                  ) : (
                    pagedItems.map((g) => {
                      const pickedInst =
                        (wsClusterFilter
                          ? g.instances.find((i) => i.cluster === wsClusterFilter)
                          : undefined) ?? g.instances[0];
                      const w = pickedInst?.object ?? g.primary;
                      const m = metaOf(w);
                      const phase = phaseOf(w) || "Active";
                      const dispRaw = String(getPath(w, "spec.displayName") ?? "");
                      const disp = dispRaw && dispRaw !== m.name ? dispRaw : "";
                      const cohortName = String(getPath(w, "spec.cohort") ?? "");
                      const pools = getPath(w, "spec.resourcePools");
                      const members = getPath(w, "spec.members");
                      const memberCount = Array.isArray(members) ? members.length : 0;
                      const suspended = getPath(w, "spec.suspend") === true;
                      const wsWallet = walletByWs.get(m.name);
                      return (
                        <tr
                          key={m.name}
                          className={selectedName === m.name ? "is-selected" : undefined}
                          onClick={() => setSelectedName(m.name)}
                          onDoubleClick={() => onOpen(m.name)}
                        >
                          <td>
                            <div className="ve-name-stack">
                              <button
                                type="button"
                                className="ve-table-link"
                                onClick={(ev) => {
                                  ev.stopPropagation();
                                  onOpen(m.name);
                                }}
                              >
                                {disp || m.name}
                              </button>
                              {disp ? <div className="ve-cell-sub mono">{m.name}</div> : null}
                            </div>
                          </td>
                          <td>
                            <StatusBadge phase={suspended ? "Suspended" : phase} />
                          </td>
                          {showClusterCol ? (
                            <td>
                              {g.instances.length > 0 ? (
                                <div className="row" style={{ gap: 4, flexWrap: "wrap" }}>
                                  {g.instances.map((inst) => (
                                    <Pill key={inst.cluster} label={inst.cluster} tone="live" />
                                  ))}
                                </div>
                              ) : (
                                <span className="cell-zero">—</span>
                              )}
                            </td>
                          ) : null}
                          <td className="mono">
                            {wsWallet ? (
                              <span style={{ color: wsWallet.suspended ? "var(--danger-deep, #f53f3f)" : undefined }}>
                                {wsWallet.balance} {wsWallet.currency}
                              </span>
                            ) : (
                              <span className="cell-zero">—</span>
                            )}
                          </td>
                          <td className={`mono ${cohortName ? "" : "cell-zero"}`.trim()}>
                            {cohortName || "-"}
                          </td>
                          <td className={`mono ${Array.isArray(pools) && pools.length > 0 ? "" : "cell-zero"}`.trim()}>
                            {Array.isArray(pools) && pools.length > 0 ? pools.join(", ") : "-"}
                          </td>
                          <td className={`mono ${memberCount === 0 ? "cell-zero" : ""}`.trim()}>
                            {memberCount}
                          </td>
                          <td className="mono muted">{timeAgo(m.creationTimestamp)}</td>
                          <td className="ve-col-actions" onClick={(ev) => ev.stopPropagation()}>
                            <div className="ve-op-links">
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => onOpen(m.name)}
                              >
                                {t("common.open")}
                              </button>
                              {caps.canManageWorkspaces && pickedInst ? (
                                <button
                                  type="button"
                                  className="ve-link-action"
                                  onClick={() =>
                                    setInspecting({
                                      object: pickedInst.object,
                                      cluster: pickedInst.cluster,
                                    })
                                  }
                                >
                                  {t("common.manage")}
                                </button>
                              ) : null}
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
        )}
      </div>
    </div>
  );
}

interface WorkspaceMember {
  name: string;
  role: string;
  sshPublicKeys?: string[];
}

interface WorkspaceNetworkSpec {
  egressMode?: "AllowAll" | "Allowlist" | "Blocklist" | "DenyAll";
  egressAllowCIDRs?: string[];
  egressAllowDomains?: string[];
  egressDenyCIDRs?: string[];
  isolateCrossWorkspace?: boolean;
  ingressAllowCIDRs?: string[];
  ingressDenyCIDRs?: string[];
  gatewayAccessMode?: "Shared" | "Dedicated";
}

interface WorkspaceSpec {
  displayName?: string;
  cohort?: string;
  members?: WorkspaceMember[];
  resourcePools?: string[];
  storagePools?: string[];
  imageRegistry?: string;
  suspend?: boolean;
  network?: WorkspaceNetworkSpec;
  quota?: {
    maxGPUHoursPerMonth?: number;
    maxStorageGiB?: number;
    maxConcurrentJobs?: number;
    maxSandboxConcurrency?: number;
    maxDedicatedGateways?: number;
  };
}

interface WorkspaceDoc {
  cluster: string;
  manifest: Record<string, unknown>;
  spec: WorkspaceSpec;
}

const MANUAL_USER_SENTINEL = "__manual__";

function resolveCallerMemberRole(
  members: WorkspaceMember[],
  fleet: Fleet,
  workspace: string,
): Role | undefined {
  const fromWhoami = fleet.whoami?.workspaceRoles?.[workspace]?.toLowerCase();
  if (fromWhoami === "owner" || fromWhoami === "admin" || fromWhoami === "member" || fromWhoami === "viewer") {
    return fromWhoami;
  }
  const cands = [fleet.whoami?.user, fleet.whoami?.principal]
    .map((v) => (v ?? "").trim().toLowerCase())
    .filter(Boolean);
  for (const m of members) {
    if (cands.includes(m.name.trim().toLowerCase())) {
      const r = m.role.trim().toLowerCase();
      if (r === "owner" || r === "admin" || r === "member" || r === "viewer") {
        return r;
      }
    }
  }
  return undefined;
}

function WorkspaceDetail({
  workspace,
  fleet,
  overview,
  onBack,
  onDeleted,
  onUpdated,
}: {
  workspace: string;
  fleet: Fleet;
  overview: AsyncState<WorkspaceOverview | undefined>;
  onBack?: () => void;
  onDeleted: () => void;
  onUpdated: () => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const caps = fleet.capabilities;
  const clusterReady = Boolean(fleet.cluster);

  const [version, setVersion] = useState(0);
  const [selectedCluster, setSelectedCluster] = useState("");
  const fleetDocs = useAsync(async () => {
    void version;
    if (!clusterReady) return [];
    const res = await listFleetKind("workspaces", { workspace });
    return (res.items ?? []).filter((it) => metaOf(it.object).name === workspace);
  }, [clusterReady, workspace, version]);

  const clusterEntries = useMemo(() => fleetDocs.data ?? [], [fleetDocs.data]);
  const activeEntry = useMemo(
    () => clusterEntries.find((e) => e.cluster === selectedCluster) ?? clusterEntries[0],
    [clusterEntries, selectedCluster],
  );
  const activeClusterName =
    activeEntry?.cluster || selectedCluster || fleet.clusters?.[0]?.name || "";

  const docData = useMemo<WorkspaceDoc | undefined>(() => {
    if (!activeEntry) return undefined;
    return {
      cluster: activeEntry.cluster,
      manifest: activeEntry.object,
      spec: (activeEntry.object.spec ?? {}) as WorkspaceSpec,
    };
  }, [activeEntry]);
  const doc = {
    data: docData,
    pending: fleetDocs.pending,
    error: fleetDocs.error,
  };

  const [detailTab, setDetailTab] = useState<"members" | "wallet">("members");
  const wsWallet = useAsync(() => getWorkspaceWallet(workspace), [workspace, version]);
  const wsWallets = useAsync(() => listWallets(workspace), [workspace, version]);

  const members = useMemo(() => doc.data?.spec.members ?? [], [doc.data]);
  const myRole = useMemo(
    () => resolveCallerMemberRole(members, fleet, workspace),
    [members, fleet, workspace],
  );
  const canEditPlatformPolicy = caps.canManageWorkspaces;
  const canManageMembers =
    canEditPlatformPolicy || myRole === "owner" || myRole === "admin";
  const canEditOwners = canEditPlatformPolicy || myRole === "owner";

  // Fetch existing system users so platform & workspace admins can pick from a dropdown.
  const systemUsers = useAsync<ManagedUser[]>(
    async () => {
      if (!canManageMembers) return [];
      try {
        const res = await listUsers();
        return res.items ?? [];
      } catch {
        return [];
      }
    },
    [canManageMembers, workspace],
  );

  const [selectedUser, setSelectedUser] = useState("");
  const [manualName, setManualName] = useState("");
  const [role, setRole] = useState<Role>("member");
  const [formError, setFormError] = useState("");
  const [confirmDelete, setConfirmDelete] = useState(false);

  const [displayName, setDisplayName] = useState("");
  const [resourcePools, setResourcePools] = useState("");
  const [storagePools, setStoragePools] = useState("");
  const [imageRegistry, setImageRegistry] = useState("");
  const [maxGPUHours, setMaxGPUHours] = useState("");
  const [maxStorage, setMaxStorage] = useState("");
  const [maxJobs, setMaxJobs] = useState("");
  const [maxSandboxes, setMaxSandboxes] = useState("");
  const [maxDedicatedGateways, setMaxDedicatedGateways] = useState("");
  const [egressMode, setEgressMode] = useState<"AllowAll" | "Allowlist" | "Blocklist" | "DenyAll">("AllowAll");
  const [egressAllowCIDRs, setEgressAllowCIDRs] = useState("");
  const [egressAllowDomains, setEgressAllowDomains] = useState("");
  const [egressDenyCIDRs, setEgressDenyCIDRs] = useState("");
  const [isolateCrossWorkspace, setIsolateCrossWorkspace] = useState(true);
  const [gatewayAccessMode, setGatewayAccessMode] = useState<"Shared" | "Dedicated">("Shared");
  const [ingressAllowCIDRs, setIngressAllowCIDRs] = useState("");
  const [ingressDenyCIDRs, setIngressDenyCIDRs] = useState("");

  useEffect(() => {
    const s = doc.data?.spec;
    if (!s) return;
    setDisplayName(s.displayName ?? "");
    setResourcePools((s.resourcePools ?? []).join(", "));
    setStoragePools((s.storagePools ?? []).join(", "));
    setImageRegistry(s.imageRegistry ?? "");
    setMaxGPUHours(s.quota?.maxGPUHoursPerMonth ? String(s.quota.maxGPUHoursPerMonth) : "");
    setMaxStorage(s.quota?.maxStorageGiB ? String(s.quota.maxStorageGiB) : "");
    setMaxJobs(s.quota?.maxConcurrentJobs ? String(s.quota.maxConcurrentJobs) : "");
    setMaxSandboxes(s.quota?.maxSandboxConcurrency ? String(s.quota.maxSandboxConcurrency) : "");
    setMaxDedicatedGateways(s.quota?.maxDedicatedGateways ? String(s.quota.maxDedicatedGateways) : "");
    setEgressMode(s.network?.egressMode ?? "AllowAll");
    setEgressAllowCIDRs((s.network?.egressAllowCIDRs ?? []).join(", "));
    setEgressAllowDomains((s.network?.egressAllowDomains ?? []).join(", "));
    setEgressDenyCIDRs((s.network?.egressDenyCIDRs ?? []).join(", "));
    setIsolateCrossWorkspace(s.network?.isolateCrossWorkspace !== false);
    setGatewayAccessMode(s.network?.gatewayAccessMode ?? "Shared");
    setIngressAllowCIDRs((s.network?.ingressAllowCIDRs ?? []).join(", "));
    setIngressDenyCIDRs((s.network?.ingressDenyCIDRs ?? []).join(", "));
  }, [doc.data]);

  const owners = members.filter((m) => m.role === "owner").length;
  const memberNamesLower = useMemo(
    () => new Set(members.map((m) => m.name.trim().toLowerCase())),
    [members],
  );
  const candidateUsers = useMemo(
    () =>
      (systemUsers.data ?? []).filter(
        (u) => !u.disabled && !memberNamesLower.has(u.username.trim().toLowerCase()),
      ),
    [systemUsers.data, memberNamesLower],
  );

  const save = useMutation(
    async (manifest: Record<string, unknown>) =>
      applyManifest(manifest, workspace, activeClusterName || undefined),
    () => {
      setVersion((v) => v + 1);
      onUpdated();
    },
  );

  const toggleSuspend = useMutation(
    async (suspend: boolean) =>
      actKind(
        "workspaces",
        workspace,
        suspend ? "suspend" : "resume",
        {},
        undefined,
        activeClusterName || undefined,
      ),
    () => {
      setVersion((v) => v + 1);
      onUpdated();
    },
  );

  const delWs = useMutation(
    async () => deleteKind("workspaces", workspace, undefined, activeClusterName || undefined),
    () => {
      onDeleted();
    },
  );

  const applySpecPatch = (patch: Record<string, unknown>, label: string) => {
    const base = doc.data;
    if (!base) return;
    const clean = stripServerFields(base.manifest);
    const updated: Record<string, unknown> = {
      ...clean,
      spec: { ...(clean.spec as Record<string, unknown> | undefined), ...patch },
    };
    save.run(label, updated);
  };

  const roleLabel = (r: string) => {
    switch (r) {
      case "owner":
        return t("ws.roleOwner");
      case "admin":
        return t("ws.roleAdmin");
      case "member":
        return t("ws.roleMember");
      case "viewer":
        return t("ws.roleViewer");
      default:
        return r;
    }
  };

  const spec = doc.data?.spec;
  const busy = save.pending || toggleSuspend.pending || delWs.pending;

  const isManualMode = selectedUser === MANUAL_USER_SENTINEL || candidateUsers.length === 0;
  const effectiveInviteName = isManualMode ? manualName.trim() : selectedUser.trim();

  const invite = () => {
    const who = effectiveInviteName;
    if (!who) {
      setFormError(
        zh ? "请选择系统已有用户或输入成员登录账号" : "Select an existing user or enter a username",
      );
      return;
    }
    if (!/^[a-z0-9][a-z0-9._@-]*$/i.test(who)) {
      setFormError(
        zh
          ? "账号仅支持字母、数字及 . _ @ -"
          : "Username may only contain letters, digits, and . _ @ -",
      );
      return;
    }
    if (memberNamesLower.has(who.toLowerCase())) {
      setFormError(
        zh
          ? `${who} 已是当前工作空间成员，可在上方调整角色`
          : `${who} is already a member; change their role above`,
      );
      return;
    }
    if (role === "owner" && !canEditOwners) {
      setFormError(
        zh
          ? "仅工作空间所有者或平台管理员可授予 owner 角色"
          : "Only workspace owners or platform admins can grant the owner role",
      );
      return;
    }
    setFormError("");
    setSelectedUser("");
    setManualName("");
    applySpecPatch({ members: [...members, { name: who, role }] }, `added ${who} as ${role}`);
  };

  const changeRole = (member: WorkspaceMember, next: Role) => {
    if (member.role === next) return;
    if ((member.role === "owner" || next === "owner") && !canEditOwners) {
      setFormError(
        zh
          ? "仅工作空间所有者或平台管理员可修改 owner 权限"
          : "Only workspace owners or platform admins can modify owner permissions",
      );
      return;
    }
    setFormError("");
    applySpecPatch(
      { members: members.map((m) => (m.name === member.name ? { ...m, role: next } : m)) },
      `set ${member.name} to ${next}`,
    );
  };

  const remove = (member: WorkspaceMember) => {
    if (member.role === "owner" && owners <= 1) {
      setFormError(
        zh
          ? "不能移除最后一位所有者，请先将其他成员设为 owner"
          : "Cannot remove the last owner: promote another member first",
      );
      return;
    }
    if (member.role === "owner" && !canEditOwners) {
      setFormError(
        zh
          ? "仅工作空间所有者或平台管理员可移除 owner"
          : "Only workspace owners or platform admins can remove an owner",
      );
      return;
    }
    setFormError("");
    applySpecPatch(
      { members: members.filter((m) => m.name !== member.name) },
      `removed ${member.name}`,
    );
  };

  const saveLimits = () => {
    setFormError("");
    const parseCSV = (raw: string) =>
      raw
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
    const parseIntQuota = (
      raw: string,
      labelZh: string,
      labelEn: string,
      min = 0,
    ): { val?: number; err?: string } => {
      const trimmed = raw.trim();
      if (!trimmed) return { val: undefined };
      const n = Number(trimmed);
      if (!Number.isInteger(n) || n < min) {
        return {
          err: zh ? `${labelZh} 必须为 >= ${min} 的整数` : `${labelEn} must be an integer >= ${min}`,
        };
      }
      return { val: n };
    };

    const network: WorkspaceNetworkSpec = {
      egressMode,
      egressAllowCIDRs: parseCSV(egressAllowCIDRs),
      egressAllowDomains: parseCSV(egressAllowDomains),
      egressDenyCIDRs: parseCSV(egressDenyCIDRs),
      isolateCrossWorkspace: canEditPlatformPolicy
        ? isolateCrossWorkspace
        : spec?.network?.isolateCrossWorkspace !== false,
      gatewayAccessMode: canEditPlatformPolicy
        ? gatewayAccessMode
        : spec?.network?.gatewayAccessMode ?? "Shared",
      ingressAllowCIDRs: parseCSV(ingressAllowCIDRs),
      ingressDenyCIDRs: parseCSV(ingressDenyCIDRs),
    };

    const nextReg = imageRegistry.trim();
    const regPatch = nextReg ? nextReg : spec?.imageRegistry ? null : undefined;

    if (!canEditPlatformPolicy) {
      applySpecPatch(
        {
          displayName: displayName.trim() || workspace,
          ...(regPatch !== undefined ? { imageRegistry: regPatch } : {}),
          network,
        },
        `updated profile and network policy for ${workspace}`,
      );
      return;
    }

    const gpuHRes = parseIntQuota(maxGPUHours, "月度 GPU 时长上限", "Max GPU hours / mo", 0);
    const storRes = parseIntQuota(maxStorage, "存储容量上限 (GiB)", "Max storage GiB", 0);
    const jobsRes = parseIntQuota(maxJobs, "最大并发任务数", "Max concurrent jobs", 0);
    const sbxRes = parseIntQuota(maxSandboxes, "最大沙箱并发数", "Max sandboxes", 0);
    const dedGwRes = parseIntQuota(maxDedicatedGateways, "独占网关数量上限", "Max dedicated gateways", -1);
    const firstErr = gpuHRes.err || storRes.err || jobsRes.err || sbxRes.err || dedGwRes.err;
    if (firstErr) {
      setFormError(firstErr);
      return;
    }

    const quota: Record<string, number | null> = {};
    const prevQuota = spec?.quota;
    const setQuotaField = (key: keyof NonNullable<WorkspaceSpec["quota"]>, val: number | undefined) => {
      if (val !== undefined) {
        quota[key] = val;
      } else if (prevQuota?.[key] !== undefined && prevQuota?.[key] !== 0) {
        // Explicit null clears fields previously owned by kp-apiserver under SSA.
        quota[key] = null;
      }
    };
    setQuotaField("maxGPUHoursPerMonth", gpuHRes.val);
    setQuotaField("maxStorageGiB", storRes.val);
    setQuotaField("maxConcurrentJobs", jobsRes.val);
    setQuotaField("maxSandboxConcurrency", sbxRes.val);
    setQuotaField("maxDedicatedGateways", dedGwRes.val);

    applySpecPatch(
      {
        displayName: displayName.trim() || workspace,
        resourcePools: parseCSV(resourcePools),
        storagePools: parseCSV(storagePools),
        ...(regPatch !== undefined ? { imageRegistry: regPatch } : {}),
        network,
        quota,
      },
      `updated policy for ${workspace}`,
    );
  };

  const { objectEntries, totalObjects } = useMemo(() => {
    const totals = new Map<string, number>();
    for (const clOv of overview.data?.clusters ?? []) {
      for (const [kind, n] of Object.entries(clOv.objects ?? {})) {
        totals.set(kind, (totals.get(kind) ?? 0) + (Number(n) || 0));
      }
    }
    const entries = [...totals.entries()].sort(([a], [b]) => a.localeCompare(b));
    const sum = entries.reduce((acc, [, n]) => acc + n, 0);
    return { objectEntries: entries, totalObjects: sum };
  }, [overview.data]);
  const poolCount = spec?.resourcePools?.length ?? 0;
  const adminCount = members.filter((m) => m.role === "owner" || m.role === "admin").length;
  const quotaSummary = [
    spec?.quota?.maxGPUHoursPerMonth ? `${spec.quota.maxGPUHoursPerMonth} GPU·h` : "",
    spec?.quota?.maxConcurrentJobs ? `${spec.quota.maxConcurrentJobs} jobs` : "",
    spec?.quota?.maxStorageGiB ? `${spec.quota.maxStorageGiB} GiB` : "",
    spec?.quota?.maxSandboxConcurrency ? `${spec.quota.maxSandboxConcurrency} sbx` : "",
    spec?.quota?.maxDedicatedGateways ? `${spec.quota.maxDedicatedGateways} gw` : "",
  ]
    .filter(Boolean)
    .join(" · ");

  const availableRolesForInvite = canEditOwners ? ROLES : (["admin", "member", "viewer"] as const);
  const headerSubtitle = canEditPlatformPolicy
    ? t("ws.detailSub")
    : canManageMembers
      ? t("ws.detailSubAdmin")
      : t("ws.detailSubReadonly");

  return (
    <div className="pane-scroll">
      <PageHeader
        title={spec?.displayName && spec.displayName !== workspace ? spec.displayName : workspace}
        breadcrumb={onBack ? { label: t("ws.allBtn"), onClick: onBack } : undefined}
        subtitle={headerSubtitle}
        badges={
          <>
            <Pill label={workspace} />
            <StatusBadge phase={spec?.suspend ? "Suspended" : "Active"} />
            {clusterEntries.map((e) => (
              <Pill
                key={e.cluster}
                label={e.cluster}
                tone={e.cluster === activeClusterName ? "live" : ""}
              />
            ))}
            {myRole ? <Pill label={roleLabel(myRole)} tone={myRole === "owner" || myRole === "admin" ? "live" : ""} /> : null}
          </>
        }
        extra={
          canEditPlatformPolicy && doc.data ? (
            <div className="row" style={{ gap: 8 }}>
              <button
                type="button"
                className="btn"
                disabled={busy}
                onClick={() =>
                  toggleSuspend.run(
                    spec?.suspend ? `resumed ${workspace}` : `suspended ${workspace}`,
                    !spec?.suspend,
                  )
                }
              >
                {spec?.suspend ? t("ws.resumeBtn") : t("ws.suspendBtn")}
              </button>
              {!confirmDelete ? (
                <button
                  type="button"
                  className="btn danger"
                  disabled={busy}
                  onClick={() => setConfirmDelete(true)}
                >
                  {t("ws.deleteBtn")}
                </button>
              ) : (
                <>
                  <button
                    type="button"
                    className="btn danger"
                    disabled={busy}
                    onClick={() => delWs.run(`deleted ${workspace}`, undefined)}
                  >
                    {delWs.pending ? t("drawer.submitting") : `${t("common.confirm")} (${workspace})`}
                  </button>
                  <button
                    type="button"
                    className="btn"
                    disabled={busy}
                    onClick={() => setConfirmDelete(false)}
                  >
                    {t("common.cancel")}
                  </button>
                </>
              )}
            </div>
          ) : undefined
        }
      />

      <div className="ve-page-body stack" style={{ gap: 16 }}>
        {toggleSuspend.error ? (
          <Notice kind="error" message={errorLine(toggleSuspend.error)} />
        ) : null}
        {delWs.error ? <Notice kind="error" message={errorLine(delWs.error)} /> : null}
        {overview.error ? (
          <Notice
            kind="error"
            message={overview.error.message}
            hint={overview.error.hint ?? overview.error.code}
          />
        ) : null}
        {doc.error && !doc.data ? (
          <Notice
            kind="warning"
            message={doc.error.message}
            hint={doc.error.hint ?? doc.error.code}
          />
        ) : null}

        {/* Top KPI Strip */}
        <div className="grid metrics">
          <Metric
            accent="green"
            label={zh ? "空间钱包余额" : "Wallet Balance"}
            value={wsWallet.data ? `${wsWallet.data.balance} ${wsWallet.data.currency}` : "—"}
            foot={
              wsWallet.data?.suspended
                ? zh
                  ? "已冻结（余额不足或手动暂停）"
                  : "Suspended"
                : zh
                  ? `${(wsWallets.data?.items ?? []).filter((x) => Boolean(x.owner)).length} 个成员子钱包`
                  : `${(wsWallets.data?.items ?? []).filter((x) => Boolean(x.owner)).length} member sub-wallets`
            }
          />
          <Metric
            accent="blue"
            label={t("ws.kpiMembers")}
            value={String(members.length)}
            foot={
              zh
                ? `含 ${adminCount} 位管理员 / 所有者`
                : `${adminCount} owner/admin${adminCount === 1 ? "" : "s"}`
            }
          />
          <Metric
            accent="indigo"
            label={t("ws.kpiResources")}
            value={String(totalObjects)}
            foot={`ns/${overview.data?.namespace ?? workspace}`}
          />
          <Metric
            accent="teal"
            label={t("ws.kpiPools")}
            value={poolCount > 0 ? String(poolCount) : t("common.all")}
            foot={
              (spec?.resourcePools ?? []).slice(0, 2).join(", ") ||
              quotaSummary ||
              (zh ? "未限定资源组" : "All pools")
            }
          />
        </div>

        <InlineFilterTabs<"members" | "wallet">
          value={detailTab}
          onChange={setDetailTab}
          ariaLabel={workspace}
          options={[
            { id: "members", label: zh ? "成员、资源与配额策略" : "Members & Policy" },
            { id: "wallet", label: zh ? "空间钱包与账目流水" : "Wallet & Ledger" },
          ]}
        />

        {detailTab === "members" && clusterEntries.length > 1 ? (
          <div className="card" style={{ padding: "10px 14px" }}>
            <div className="row" style={{ gap: 10, alignItems: "center", flexWrap: "wrap" }}>
              <span className="muted" style={{ fontSize: 13 }}>
                {zh
                  ? `当前编辑集群（该工作空间已开通 ${clusterEntries.length} 个集群）：`
                  : `Editing cluster policy (${clusterEntries.length} provisioned clusters):`}
              </span>
              <select
                aria-label={zh ? "当前编辑集群" : "Cluster policy"}
                value={activeClusterName}
                onChange={(ev) => setSelectedCluster(ev.target.value)}
              >
                {clusterEntries.map((e) => (
                  <option key={e.cluster} value={e.cluster}>
                    {e.region ? `[${e.region}] ` : ""}
                    {e.clusterDisplayName ? `${e.clusterDisplayName} (${e.cluster})` : e.cluster}
                  </option>
                ))}
              </select>
            </div>
          </div>
        ) : null}

        {detailTab === "wallet" ? (
          <WorkspaceWalletSection
            workspace={workspace}
            members={members}
            wallets={wsWallets}
            canFund={caps.canFundWallets}
            canTransfer={canManageMembers}
            zh={zh}
            onChanged={() => {
              setVersion((v) => v + 1);
              wsWallet.reload();
              wsWallets.reload();
            }}
          />
        ) : (
        <div className="ws-detail-grid">
          {/* Left Column: Members + Namespace Resources */}
          <div className="stack" style={{ gap: 16 }}>
            <section className="card">
              <div className="spread" style={{ marginBottom: 12 }}>
                <div className="row" style={{ gap: 8 }}>
                  <div className="card-section-title" style={{ marginBottom: 0 }}>
                    {t("ws.membersCard")}
                  </div>
                  <Pill label={String(members.length)} />
                </div>
                {busy ? <Pill label={t("drawer.submitting")} tone="degraded" /> : null}
              </div>

              {doc.pending && !doc.data ? (
                <div className="stack">
                  <div className="skeleton" style={{ width: "45%" }} />
                  <div className="skeleton" style={{ width: "70%" }} />
                </div>
              ) : members.length === 0 ? (
                <p className="muted" style={{ margin: "0 0 12px" }}>
                  {t("empty.noData")}
                </p>
              ) : (
                <div className="ve-table-box">
                  <table className="mac-table">
                    <thead>
                      <tr>
                        <th>{t("auth.account")}</th>
                        <th>{t("ws.memberRole")}</th>
                        <th>SSH</th>
                        {canManageMembers ? (
                          <th className="ve-col-actions">{t("common.actions")}</th>
                        ) : null}
                      </tr>
                    </thead>
                    <tbody>
                      {members.map((m) => {
                        const ownerLocked =
                          (m.role === "owner" && owners <= 1) ||
                          (m.role === "owner" && !canEditOwners);
                        return (
                          <tr key={m.name}>
                            <td>
                              <div className="ws-member-cell">
                                <span className="avatar-circle" aria-hidden="true">
                                  {(m.name.charAt(0) || "U").toUpperCase()}
                                </span>
                                <span className="mono">{m.name}</span>
                              </div>
                            </td>
                            <td>
                              {canManageMembers ? (
                                <select
                                  aria-label={`Role for ${m.name}`}
                                  value={m.role}
                                  disabled={busy || ownerLocked}
                                  onChange={(ev) => changeRole(m, ev.target.value as Role)}
                                >
                                  {ROLES.map((r) => (
                                    <option
                                      key={r}
                                      value={r}
                                      disabled={r === "owner" && !canEditOwners}
                                    >
                                      {roleLabel(r)}
                                    </option>
                                  ))}
                                </select>
                              ) : (
                                <Pill
                                  label={roleLabel(m.role)}
                                  tone={m.role === "owner" || m.role === "admin" ? "live" : ""}
                                />
                              )}
                            </td>
                            <td className="mono muted">{(m.sshPublicKeys ?? []).length || "-"}</td>
                            {canManageMembers ? (
                              <td className="ve-col-actions">
                                <button
                                  type="button"
                                  className="ve-link-action danger"
                                  disabled={busy || ownerLocked}
                                  onClick={() => remove(m)}
                                >
                                  {t("common.remove")}
                                </button>
                              </td>
                            ) : null}
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}

              {canManageMembers && doc.data ? (
                <div className="ws-invite-bar">
                  <div className="field">
                    <label htmlFor="member-name">{t("ws.addMember")}</label>
                    {candidateUsers.length > 0 ? (
                      <div className="stack" style={{ gap: 6 }}>
                        <select
                          id="member-name"
                          value={selectedUser}
                          disabled={busy}
                          onChange={(ev) => {
                            setSelectedUser(ev.target.value);
                            setFormError("");
                          }}
                        >
                          <option value="">{t("ws.pickUserOption")}</option>
                          {candidateUsers.map((u) => (
                            <option key={u.username} value={u.username}>
                              {u.displayName ? `${u.displayName} (${u.username})` : u.username}
                            </option>
                          ))}
                          <option value={MANUAL_USER_SENTINEL}>{t("ws.manualUserOption")}</option>
                        </select>
                        {selectedUser === MANUAL_USER_SENTINEL ? (
                          <input
                            type="text"
                            placeholder="alice"
                            autoComplete="off"
                            spellCheck={false}
                            value={manualName}
                            disabled={busy}
                            onChange={(ev) => setManualName(ev.target.value)}
                            onKeyDown={(ev) => {
                              if (ev.key === "Enter") invite();
                            }}
                          />
                        ) : null}
                      </div>
                    ) : (
                      <input
                        id="member-name"
                        type="text"
                        placeholder="alice"
                        autoComplete="off"
                        spellCheck={false}
                        value={manualName}
                        disabled={busy}
                        onChange={(ev) => setManualName(ev.target.value)}
                        onKeyDown={(ev) => {
                          if (ev.key === "Enter") invite();
                        }}
                      />
                    )}
                  </div>

                  <div className="field">
                    <label htmlFor="member-role">{t("ws.memberRole")}</label>
                    <select
                      id="member-role"
                      value={role}
                      disabled={busy}
                      onChange={(ev) => setRole(ev.target.value as Role)}
                    >
                      {availableRolesForInvite.map((r) => (
                        <option key={r} value={r}>
                          {roleLabel(r)}
                        </option>
                      ))}
                    </select>
                  </div>

                  <button
                    type="button"
                    className="btn primary"
                    disabled={busy || !effectiveInviteName}
                    onClick={invite}
                  >
                    {busy ? t("drawer.submitting") : t("ws.inviteBtn")}
                  </button>
                </div>
              ) : null}

              {formError ? (
                <div className="field-hint error" style={{ marginTop: 10 }}>
                  {formError}
                </div>
              ) : null}
              {save.error ? (
                <div style={{ marginTop: 12 }}>
                  <Notice kind="error" message={errorLine(save.error)} />
                </div>
              ) : null}
              {save.success ? (
                <div className="mutation-ok mono" style={{ marginTop: 10 }}>
                  {save.success}
                </div>
              ) : null}
            </section>

            {/* Namespace Resources Card */}
            <section className="card">
              <div className="spread" style={{ marginBottom: 12 }}>
                <div className="card-section-title" style={{ marginBottom: 0 }}>
                  {t("ws.resourcesCard")}
                </div>
                {clusterReady ? (
                  <a
                    className="link-inline"
                    href={href({ view: "resource", tab: "devboxes", workspace })}
                  >
                    {t("overview.viewAll")} →
                  </a>
                ) : null}
              </div>

              {overview.pending && !overview.data ? (
                <div className="skeleton" style={{ width: "60%" }} />
              ) : objectEntries.length === 0 ? (
                <p className="muted" style={{ margin: 0 }}>
                  {t("ws.resourcesEmpty")}
                </p>
              ) : (
                <div className="ws-resource-tiles">
                  {objectEntries.map(([kind, count]) => (
                    <a
                      key={kind}
                      className="ws-resource-tile"
                      href={href({ view: "resource", tab: kind, workspace })}
                    >
                      <span className="ws-resource-tile-label">{tRes(kind, kind)}</span>
                      <span className="ws-resource-tile-count">{count}</span>
                    </a>
                  ))}
                </div>
              )}
            </section>
          </div>

          {/* Right Column: Profile & Quota Policy */}
          <section className="card">
            <div className="spread" style={{ marginBottom: 12 }}>
              <div className="card-section-title" style={{ marginBottom: 0 }}>
                {t("ws.quotasCard")}
              </div>
              <StatusBadge phase={spec?.suspend ? "Suspended" : "Active"} />
            </div>

            {!canEditPlatformPolicy && canManageMembers ? (
              <p className="muted settings-help" style={{ marginTop: 0, marginBottom: 12 }}>
                {t("ws.quotaPlatformNote")}
              </p>
            ) : null}

            <div className="form-grid">
              <div className="field">
                <label htmlFor="ws-disp">{t("common.displayName")}</label>
                <input
                  id="ws-disp"
                  type="text"
                  value={displayName}
                  disabled={busy || !canManageMembers}
                  onChange={(ev) => setDisplayName(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-reg">{t("ws.colImageRegistry")}</label>
                <input
                  id="ws-reg"
                  type="text"
                  value={imageRegistry}
                  disabled={busy || !canManageMembers}
                  spellCheck={false}
                  placeholder="default"
                  onChange={(ev) => setImageRegistry(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-pools">{t("ws.colPools")}</label>
                <input
                  id="ws-pools"
                  type="text"
                  value={resourcePools}
                  disabled={busy || !canEditPlatformPolicy}
                  spellCheck={false}
                  placeholder="rtx5090-gpu, cpu-shared"
                  onChange={(ev) => setResourcePools(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-spools">{t("ws.colStoragePools")}</label>
                <input
                  id="ws-spools"
                  type="text"
                  value={storagePools}
                  disabled={busy || !canEditPlatformPolicy}
                  spellCheck={false}
                  placeholder="lustre-fast"
                  onChange={(ev) => setStoragePools(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-gpu-h">{t("ws.colMaxGPUHours")}</label>
                <input
                  id="ws-gpu-h"
                  type="number"
                  value={maxGPUHours}
                  disabled={busy || !canEditPlatformPolicy}
                  placeholder={t("ws.unlimited")}
                  onChange={(ev) => setMaxGPUHours(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-storage">{t("ws.colMaxStorage")}</label>
                <input
                  id="ws-storage"
                  type="number"
                  value={maxStorage}
                  disabled={busy || !canEditPlatformPolicy}
                  placeholder={t("ws.unlimited")}
                  onChange={(ev) => setMaxStorage(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-jobs">{t("ws.colMaxJobs")}</label>
                <input
                  id="ws-jobs"
                  type="number"
                  value={maxJobs}
                  disabled={busy || !canEditPlatformPolicy}
                  placeholder={t("ws.unlimited")}
                  onChange={(ev) => setMaxJobs(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-sbx">{t("ws.colMaxSandboxes")}</label>
                <input
                  id="ws-sbx"
                  type="number"
                  value={maxSandboxes}
                  disabled={busy || !canEditPlatformPolicy}
                  placeholder={t("ws.unlimited")}
                  onChange={(ev) => setMaxSandboxes(ev.target.value)}
                />
              </div>
              <div className="field">
                <label htmlFor="ws-ded-gw">{zh ? "独占网关数量上限" : "Max dedicated gateways"}</label>
                <input
                  id="ws-ded-gw"
                  type="number"
                  value={maxDedicatedGateways}
                  disabled={busy || !canEditPlatformPolicy}
                  placeholder={t("ws.unlimited")}
                  onChange={(ev) => setMaxDedicatedGateways(ev.target.value)}
                />
              </div>
            </div>

            <div style={{ marginTop: 18, paddingTop: 14, borderTop: "1px solid var(--border)" }}>
              <div className="card-section-title" style={{ marginBottom: 10 }}>
                {zh ? "工作空间网络访问控制（出站 / 跨空间隔离 / 网关源 IP）" : "Workspace Network Security (Egress / Cross-Workspace / Gateway ACL)"}
              </div>
              <div className="form-grid">
                <div className="field">
                  <label htmlFor="ws-egress-mode">{zh ? "出站流量模式" : "Outbound (Egress) mode"}</label>
                  <select
                    id="ws-egress-mode"
                    value={egressMode}
                    disabled={busy || !canManageMembers}
                    onChange={(ev) => setEgressMode(ev.target.value as "AllowAll" | "Allowlist" | "Blocklist" | "DenyAll")}
                  >
                    <option value="AllowAll">{zh ? "AllowAll（缺省允许所有外部访问）" : "AllowAll (default allow external)"}</option>
                    <option value="Allowlist">{zh ? "Allowlist（仅允许白名单网段/域名）" : "Allowlist (allow listed CIDRs/domains only)"}</option>
                    <option value="Blocklist">{zh ? "Blocklist（默认允许，拒绝黑名单网段）" : "Blocklist (deny listed CIDRs)"}</option>
                    <option value="DenyAll">{zh ? "DenyAll（完全禁止外网访问）" : "DenyAll (air-gapped)"}</option>
                  </select>
                </div>
                <div className="field">
                  <label htmlFor="ws-gw-mode">{zh ? "网关接入模式" : "Gateway access mode"}</label>
                  <select
                    id="ws-gw-mode"
                    value={gatewayAccessMode}
                    disabled={busy || !canEditPlatformPolicy}
                    onChange={(ev) => setGatewayAccessMode(ev.target.value as "Shared" | "Dedicated")}
                  >
                    <option value="Shared">{zh ? "Shared（允许共享网关 + 独占网关）" : "Shared (shared + dedicated gateways)"}</option>
                    <option value="Dedicated">{zh ? "Dedicated（仅允许本空间独占网关，计费）" : "Dedicated (dedicated gateways only, billed)"}</option>
                  </select>
                </div>
                {egressMode === "Allowlist" ? (
                  <>
                    <div className="field">
                      <label htmlFor="ws-egress-allow-cidrs">{zh ? "出站允许 CIDR（逗号分隔）" : "Egress allow CIDRs (CSV)"}</label>
                      <input
                        id="ws-egress-allow-cidrs"
                        type="text"
                        value={egressAllowCIDRs}
                        disabled={busy || !canManageMembers}
                        spellCheck={false}
                        placeholder="10.0.0.0/8, 203.0.113.0/24"
                        onChange={(ev) => setEgressAllowCIDRs(ev.target.value)}
                      />
                    </div>
                    <div className="field">
                      <label htmlFor="ws-egress-allow-domains">{zh ? "出站允许域名（Cilium toFQDNs）" : "Egress allow domains (Cilium)"}</label>
                      <input
                        id="ws-egress-allow-domains"
                        type="text"
                        value={egressAllowDomains}
                        disabled={busy || !canManageMembers}
                        spellCheck={false}
                        placeholder="pypi.org, *.huggingface.co"
                        onChange={(ev) => setEgressAllowDomains(ev.target.value)}
                      />
                    </div>
                  </>
                ) : null}
                {egressMode !== "DenyAll" ? (
                  <div className="field">
                    <label htmlFor="ws-egress-deny-cidrs">{zh ? "出站黑名单 CIDR（逗号分隔）" : "Egress deny CIDRs (CSV)"}</label>
                    <input
                      id="ws-egress-deny-cidrs"
                      type="text"
                      value={egressDenyCIDRs}
                      disabled={busy || !canManageMembers}
                      spellCheck={false}
                      placeholder="198.51.100.0/24"
                      onChange={(ev) => setEgressDenyCIDRs(ev.target.value)}
                    />
                  </div>
                ) : null}
                <div className="field">
                  <label htmlFor="ws-ingress-allow-cidrs">{zh ? "网关入站允许源 IP（HTTP / SSH）" : "Gateway ingress allow CIDRs"}</label>
                  <input
                    id="ws-ingress-allow-cidrs"
                    type="text"
                    value={ingressAllowCIDRs}
                    disabled={busy || !canManageMembers}
                    spellCheck={false}
                    placeholder="203.0.113.0/24"
                    onChange={(ev) => setIngressAllowCIDRs(ev.target.value)}
                  />
                </div>
                <div className="field">
                  <label htmlFor="ws-ingress-deny-cidrs">{zh ? "网关入站拒绝源 IP（黑名单优先）" : "Gateway ingress deny CIDRs"}</label>
                  <input
                    id="ws-ingress-deny-cidrs"
                    type="text"
                    value={ingressDenyCIDRs}
                    disabled={busy || !canManageMembers}
                    spellCheck={false}
                    placeholder="203.0.113.99/32"
                    onChange={(ev) => setIngressDenyCIDRs(ev.target.value)}
                  />
                </div>
                <div className="field" style={{ justifyContent: "center" }}>
                  <label className="row" style={{ gap: 8, cursor: canEditPlatformPolicy ? "pointer" : "default" }}>
                    <input
                      type="checkbox"
                      checked={isolateCrossWorkspace}
                      disabled={busy || !canEditPlatformPolicy}
                      onChange={(ev) => setIsolateCrossWorkspace(ev.target.checked)}
                    />
                    <span>{zh ? "缺省限制跨工作空间网络访问（双向隔离）" : "Isolate cross-workspace traffic (default on)"}</span>
                  </label>
                </div>
              </div>
            </div>

            {canManageMembers && doc.data ? (
              <div style={{ marginTop: 14 }}>
                <button type="button" className="btn primary" disabled={busy} onClick={saveLimits}>
                  {busy
                    ? t("drawer.submitting")
                    : canEditPlatformPolicy
                      ? t("ws.saveQuotasBtn")
                      : t("ws.saveProfileBtn")}
                </button>
              </div>
            ) : null}
          </section>
        </div>
        )}
      </div>
    </div>
  );
}

function WorkspaceWalletSection({
  workspace,
  members,
  wallets,
  canFund,
  canTransfer,
  zh,
  onChanged,
}: {
  workspace: string;
  members: WorkspaceMember[];
  wallets: AsyncState<import("../api").ListResponse<WalletRecord>>;
  canFund: boolean;
  canTransfer: boolean;
  zh: boolean;
  onChanged: () => void;
}) {
  const [ownerFilter, setOwnerFilter] = useState("");
  const ledger = useAsync(
    () => listWalletTransactions(workspace, ownerFilter || undefined, 100),
    [workspace, ownerFilter],
  );
  const [fundTarget, setFundTarget] = useState<WalletRecord | null>(null);
  const [fundAction, setFundAction] = useState<"credit" | "debit" | "set">("credit");
  const [fundAmount, setFundAmount] = useState<Money>("1000.00");
  const [fundReason, setFundReason] = useState("");

  const [toOwner, setToOwner] = useState(members[0]?.name ?? "");
  const [xferAmount, setXferAmount] = useState("200.00");
  const [xferReason, setXferReason] = useState("");

  const walletItems = wallets.data?.items ?? [];
  const mainWallet = walletItems.find((w) => !w.owner);

  const fundMut = useMutation(
    () =>
      mutateWallet(
        workspace,
        fundAction,
        {
          amount: fundAmount.trim(),
          reason: fundReason.trim() || undefined,
          owner: fundTarget?.owner || undefined,
        },
        newIdempotencyKey(),
      ),
    () => {
      setFundTarget(null);
      setFundReason("");
      onChanged();
      ledger.reload();
    },
  );

  const xferMut = useMutation(
    () =>
      transferWallet(
        workspace,
        {
          toOwner: toOwner.trim(),
          amount: xferAmount.trim(),
          reason: xferReason.trim() || undefined,
        },
        newIdempotencyKey(),
      ),
    () => {
      setXferReason("");
      onChanged();
      ledger.reload();
    },
  );

  return (
    <div className="stack" style={{ gap: 16 }}>
      {wallets.error ? (
        <Notice kind="error" message={wallets.error.message} hint={wallets.error.hint} />
      ) : null}

      <div className="grid metrics">
        {walletItems.map((w) => (
          <div key={w.id} className="metric">
            <div className="eyebrow">
              {w.owner ? (zh ? `成员子钱包 · ${w.owner}` : `Member wallet · ${w.owner}`) : zh ? "空间主钱包" : "Workspace wallet"}
            </div>
            <div className="metric-value">
              {w.balance} <span className="muted">{w.currency}</span>
            </div>
            <div className="metric-foot row" style={{ gap: 8 }}>
              <Pill label={w.suspended ? (zh ? "已冻结" : "Suspended") : (zh ? "正常" : "Active")} tone={w.suspended ? "failed" : "ready"} />
              {w.purchaseLimit ? <span className="mono muted">{zh ? `限额 ${w.purchaseLimit}` : `limit ${w.purchaseLimit}`}</span> : null}
              {canFund ? (
                <button
                  type="button"
                  className="ve-link-action"
                  onClick={() => {
                    setFundTarget(w);
                    setFundAction("credit");
                  }}
                >
                  {zh ? "充值 / 调账" : "Fund / Adjust"}
                </button>
              ) : null}
            </div>
          </div>
        ))}
      </div>

      {canTransfer && mainWallet ? (
        <section className="card">
          <div className="card-section-title" style={{ marginBottom: 10 }}>
            {zh ? "向工作空间成员划拨子钱包预算" : "Allocate Sub-Wallet Budget to Member"}
          </div>
          {xferMut.error ? <Notice kind="error" message={errorLine(xferMut.error)} /> : null}
          <div className="row" style={{ gap: 8, flexWrap: "wrap", alignItems: "flex-end" }}>
            <div className="field" style={{ minWidth: 160 }}>
              <label>{zh ? "目标成员账号" : "Member Username"}</label>
              {members.length > 0 ? (
                <select value={toOwner} onChange={(e) => setToOwner(e.target.value)}>
                  {members.map((m) => (
                    <option key={m.name} value={m.name}>
                      {m.name} ({m.role})
                    </option>
                  ))}
                </select>
              ) : (
                <input type="text" value={toOwner} onChange={(e) => setToOwner(e.target.value)} placeholder="wutz" />
              )}
            </div>
            <div className="field" style={{ width: 140 }}>
              <label>{zh ? `划拨金额 (${mainWallet.currency})` : `Amount (${mainWallet.currency})`}</label>
              <input type="text" className="mono" value={xferAmount} onChange={(e) => setXferAmount(e.target.value)} />
            </div>
            <div className="field" style={{ flex: "1 1 200px" }}>
              <label>{zh ? "备注" : "Reason"}</label>
              <input type="text" value={xferReason} onChange={(e) => setXferReason(e.target.value)} placeholder={zh ? "月度研发预算" : "Monthly R&D budget"} />
            </div>
            <button
              type="button"
              className="btn primary"
              disabled={xferMut.pending || !toOwner.trim()}
              onClick={() => xferMut.run("transfer", undefined)}
            >
              {xferMut.pending ? (zh ? "划拨中…" : "Transferring…") : (zh ? "确认划拨" : "Transfer")}
            </button>
          </div>
        </section>
      ) : null}

      <section className="card">
        <div className="spread" style={{ marginBottom: 10 }}>
          <div className="card-section-title" style={{ marginBottom: 0 }}>
            {zh ? "账目流水 (Ledger)" : "Wallet Ledger"}
          </div>
          <div className="row" style={{ gap: 8 }}>
            <select value={ownerFilter} onChange={(e) => setOwnerFilter(e.target.value)}>
              <option value="">{zh ? "全部（主钱包 + 子钱包）" : "All workspace entries"}</option>
              {walletItems
                .filter((w) => w.owner)
                .map((w) => (
                  <option key={w.id} value={w.owner}>
                    {w.owner}
                  </option>
                ))}
            </select>
            <button type="button" className="btn btn-sm" onClick={() => ledger.reload()}>
              {zh ? "刷新" : "Refresh"}
            </button>
          </div>
        </div>
        <div className="ve-table-box">
          <table className="mac-table">
            <thead>
              <tr>
                <th>{zh ? "时间" : "Time"}</th>
                <th>{zh ? "子钱包" : "Owner"}</th>
                <th>{zh ? "类型" : "Type"}</th>
                <th>{zh ? "金额" : "Amount"}</th>
                <th>{zh ? "变更后余额" : "After"}</th>
                <th>{zh ? "说明" : "Reason"}</th>
                <th>{zh ? "操作人" : "Operator"}</th>
              </tr>
            </thead>
            <tbody>
              {(ledger.data?.items ?? []).length === 0 ? (
                <tr>
                  <td colSpan={7} className="ve-empty-cell">
                    <div className="ve-empty-row">{zh ? "暂无账目流水。" : "No transactions yet."}</div>
                  </td>
                </tr>
              ) : (
                (ledger.data?.items ?? []).map((txn: WalletTransaction) => (
                  <tr key={txn.id}>
                    <td className="mono muted">{timeAgo(txn.createdAt)}</td>
                    <td className="mono">{txn.owner || (zh ? "空间主钱包" : "workspace")}</td>
                    <td>
                      <Pill label={txn.type} tone={txn.type === "debit" ? "degraded" : "ready"} />
                    </td>
                    <td className="mono">
                      {txn.amount} {txn.currency}
                    </td>
                    <td className="mono muted">{txn.balanceAfter}</td>
                    <td>{txn.reason || "—"}</td>
                    <td className="mono muted">{txn.operator || "system"}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {fundTarget ? (
        <div className="drawer-scrim" role="presentation" onClick={() => setFundTarget(null)}>
          <div className="drawer" role="dialog" aria-modal="true" onClick={(e) => e.stopPropagation()}>
            <div className="drawer-head">
              <div>
                <div className="eyebrow">{zh ? "平台管理员钱包调账" : "Admin Wallet Adjustment"}</div>
                <h2>{fundTarget.owner ? `${workspace} / ${fundTarget.owner}` : workspace}</h2>
              </div>
              <button type="button" className="icon-btn ghost" onClick={() => setFundTarget(null)}>
                ×
              </button>
            </div>
            <div className="drawer-body stack">
              {fundMut.error ? <Notice kind="error" message={errorLine(fundMut.error)} /> : null}
              <div className="muted">
                {zh ? "当前余额：" : "Balance: "}
                <strong className="mono">
                  {fundTarget.balance} {fundTarget.currency}
                </strong>
              </div>
              <label className="field">
                <span>{zh ? "操作类型" : "Action"}</span>
                <select value={fundAction} onChange={(e) => setFundAction(e.target.value as "credit" | "debit" | "set")}>
                  <option value="credit">{zh ? "充值 (Credit)" : "Credit (add)"}</option>
                  <option value="debit">{zh ? "扣减 (Debit)" : "Debit (subtract)"}</option>
                  <option value="set">{zh ? "重置指定余额 (Set)" : "Set exact balance"}</option>
                </select>
              </label>
              <label className="field">
                <span>{zh ? "金额" : "Amount"}</span>
                <input type="text" className="mono" value={fundAmount} onChange={(e) => setFundAmount(e.target.value)} />
              </label>
              <label className="field">
                <span>{zh ? "原因备注" : "Reason"}</span>
                <input type="text" value={fundReason} onChange={(e) => setFundReason(e.target.value)} placeholder={zh ? "线下对公充值" : "Enterprise wire top-up"} />
              </label>
            </div>
            <footer className="drawer-foot">
              <button type="button" className="btn" onClick={() => setFundTarget(null)}>
                {zh ? "取消" : "Cancel"}
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={fundMut.pending}
                onClick={() => fundMut.run(fundAction, undefined)}
              >
                {fundMut.pending ? (zh ? "提交中…" : "Submitting…") : (zh ? "确认" : "Apply")}
              </button>
            </footer>
          </div>
        </div>
      ) : null}
    </div>
  );
}
