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
  fetchFull,
  listFull,
  listUsers,
  workspaceOverview,
  type ManagedUser,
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
import { RESOURCE_BY_ID, getPath, metaOf, phaseOf } from "../resources/definitions";
import { CreateDrawer } from "../resources/CreateDrawer";
import { InspectDrawer } from "../resources/InspectDrawer";
import { PlusIcon } from "../icons";
import { useI18n } from "../i18n";

const ROLES = ["owner", "admin", "member", "viewer"] as const;
type Role = (typeof ROLES)[number];
type WsFilter = "all" | "active" | "suspended";

export function WorkspaceView({
  route,
  fleet,
  setWorkspace,
  workspace: scoped,
}: ViewProps) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const workspace = route.workspace ?? (scoped || undefined);
  const primaryCluster = fleet.clusters[0]?.name ?? "";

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
        cluster={primaryCluster}
        fleet={fleet}
        onOpen={(value) => {
          setWorkspace(value);
          navigate({ view: "workspace", workspace: value });
        }}
      />
    );
  }

  const goBackList = () => {
    if (caps.canViewAllScopes) {
      setWorkspace("");
    }
    navigate({ view: "workspace" });
  };

  return (
    <WorkspaceDetail
      workspace={workspace}
      primaryCluster={primaryCluster}
      fleet={fleet}
      overview={overview}
      onBack={caps.canManageWorkspaces || fleet.workspaces.length > 1 ? goBackList : undefined}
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

function WorkspaceIndex({
  cluster,
  fleet,
  onOpen,
}: {
  cluster: string;
  fleet: Fleet;
  onOpen: (workspace: string) => void;
}) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const wsDef = RESOURCE_BY_ID["workspaces"]!;
  const list = useAsync(
    () => (cluster ? listFull(cluster, "workspaces") : Promise.resolve([])),
    [cluster],
  );
  const [creating, setCreating] = useState(false);
  const [inspecting, setInspecting] = useState<Record<string, unknown> | null>(null);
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

  const allItems = useMemo(() => {
    const fetched = list.data ?? [];
    if (!caps.canManageWorkspaces && fetched.length === 0 && fleet.workspaces.length > 0) {
      return fleet.workspaces.map((wsName) => ({
        metadata: { name: wsName },
        spec: {},
        status: { phase: "Active" },
      })) as Array<Record<string, unknown>>;
    }
    return fetched;
  }, [list.data, caps.canManageWorkspaces, fleet.workspaces]);

  const counts = useMemo(() => {
    let active = 0;
    let suspended = 0;
    for (const w of allItems) {
      if (getPath(w, "spec.suspend") === true) suspended++;
      else active++;
    }
    return { active, suspended };
  }, [allItems]);

  const items = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allItems.filter((w) => {
      const susp = getPath(w, "spec.suspend") === true;
      if (wsFilter === "active" && susp) return false;
      if (wsFilter === "suspended" && !susp) return false;
      if (!q) return true;
      const m = metaOf(w);
      const disp = String(getPath(w, "spec.displayName") ?? "");
      const cohort = String(getPath(w, "spec.cohort") ?? "");
      return (
        m.name.toLowerCase().includes(q) ||
        disp.toLowerCase().includes(q) ||
        cohort.toLowerCase().includes(q)
      );
    });
  }, [allItems, search, wsFilter]);

  useEffect(() => {
    setPage(1);
  }, [search, wsFilter]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("ws.title")} · ${items.length}/${allItems.length} · ${cluster || "—"}`,
    );
  }, [items.length, allItems.length, cluster, fleet.shell, t]);

  return (
    <div className="pane-scroll">
      <PageHeader title={t("ws.title")} />

      <div className="ve-page-body">
        <ActionFilterBar
          left={
            <>
              {cluster && caps.canManageWorkspaces ? (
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
            <CompositeSearch
              value={search}
              onChange={setSearch}
              placeholder={t("ws.search")}
              ariaLabel={t("ws.search")}
            />
          }
          onRefresh={cluster ? () => list.reload() : undefined}
          refreshing={list.pending}
        />

        {list.error ? (
          <div className="stack">
            <Notice
              kind="warning"
              message="Could not list all workspaces (your key may be scoped to specific tenants)."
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
                      <td colSpan={7} style={{ padding: "28px 24px" }}>
                        <div className="stack">
                          <div className="skeleton" style={{ width: "35%" }} />
                          <div className="skeleton" style={{ width: "60%" }} />
                        </div>
                      </td>
                    </tr>
                  ) : pagedItems.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={7} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("empty.noData")}
                          tips={
                            allItems.length > 0
                              ? [
                                  <span key="clear">
                                    {t("empty.tipSwitchAll")}{" "}
                                    <button
                                      type="button"
                                      className="ve-link-action"
                                      onClick={() => {
                                        setSearch("");
                                        setWsFilter("all");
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
                    pagedItems.map((w) => {
                      const m = metaOf(w);
                      const phase = phaseOf(w) || "Active";
                      const dispRaw = String(getPath(w, "spec.displayName") ?? "");
                      const disp = dispRaw && dispRaw !== m.name ? dispRaw : "";
                      const cohortName = String(getPath(w, "spec.cohort") ?? "");
                      const pools = getPath(w, "spec.resourcePools");
                      const members = getPath(w, "spec.members");
                      const memberCount = Array.isArray(members) ? members.length : 0;
                      const suspended = getPath(w, "spec.suspend") === true;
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
                              {caps.canManageWorkspaces ? (
                                <button
                                  type="button"
                                  className="ve-link-action"
                                  onClick={() => setInspecting(w)}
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

      {creating && caps.canManageWorkspaces && cluster ? (
        <CreateDrawer
          cluster={cluster}
          def={wsDef}
          workspace=""
          workspaces={fleet.workspaces}
          onClose={() => setCreating(false)}
          onCreated={changed}
        />
      ) : null}

      {inspecting && caps.canManageWorkspaces && cluster ? (
        <InspectDrawer
          cluster={cluster}
          def={wsDef}
          object={inspecting}
          workspace=""
          onClose={() => setInspecting(null)}
          onChanged={changed}
        />
      ) : null}
    </div>
  );
}

interface WorkspaceMember {
  name: string;
  role: string;
  sshPublicKeys?: string[];
}

interface WorkspaceSpec {
  displayName?: string;
  cohort?: string;
  members?: WorkspaceMember[];
  resourcePools?: string[];
  storagePools?: string[];
  imageRegistry?: string;
  suspend?: boolean;
  quota?: {
    maxGPUHoursPerMonth?: number;
    maxStorageGiB?: number;
    maxConcurrentJobs?: number;
    maxSandboxConcurrency?: number;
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
  primaryCluster,
  fleet,
  overview,
  onBack,
  onDeleted,
  onUpdated,
}: {
  workspace: string;
  primaryCluster: string;
  fleet: Fleet;
  overview: AsyncState<WorkspaceOverview | undefined>;
  onBack?: () => void;
  onDeleted: () => void;
  onUpdated: () => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const caps = fleet.capabilities;
  const candidates = useMemo(() => {
    const list = (overview.data?.clusters ?? []).map((c) => c.cluster).filter(Boolean);
    if (list.length === 0 && primaryCluster) {
      return [primaryCluster];
    }
    return list;
  }, [overview.data, primaryCluster]);

  const [version, setVersion] = useState(0);
  const doc = useAsync(async (): Promise<WorkspaceDoc | undefined> => {
    void version;
    for (const cluster of candidates) {
      try {
        const manifest = await fetchFull(cluster, "workspaces", workspace, workspace);
        return { cluster, manifest, spec: (manifest.spec ?? {}) as WorkspaceSpec };
      } catch {
        continue;
      }
    }
    return undefined;
  }, [candidates.join(","), workspace, version]);

  const members = doc.data?.spec.members ?? [];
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
      applyManifest(doc.data?.cluster ?? primaryCluster, manifest, workspace),
    () => {
      setVersion((v) => v + 1);
      onUpdated();
    },
  );

  const toggleSuspend = useMutation(
    async (suspend: boolean) =>
      actKind(doc.data?.cluster ?? primaryCluster, "workspaces", workspace, suspend ? "suspend" : "resume", {}),
    () => {
      setVersion((v) => v + 1);
      onUpdated();
    },
  );

  const delWs = useMutation(
    async () => deleteKind(doc.data?.cluster ?? primaryCluster, "workspaces", workspace),
    () => {
      onDeleted();
    },
  );

  const applySpecPatch = (patch: Record<string, unknown>, label: string) => {
    const base = doc.data;
    if (!base) return;
    const updated: Record<string, unknown> = {
      ...base.manifest,
      spec: { ...(base.manifest.spec as Record<string, unknown> | undefined), ...patch },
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
  const cluster = doc.data?.cluster ?? primaryCluster;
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
    const parseCSV = (raw: string) =>
      raw
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
    const parseOptNum = (raw: string): number | undefined => {
      const trimmed = raw.trim();
      if (!trimmed) return undefined;
      const n = Number(trimmed);
      return Number.isNaN(n) ? undefined : n;
    };

    if (!canEditPlatformPolicy) {
      applySpecPatch(
        {
          displayName: displayName.trim() || workspace,
          imageRegistry: imageRegistry.trim() || undefined,
        },
        `updated profile for ${workspace}`,
      );
      return;
    }

    const quota: Record<string, number> = {};
    const gpuH = parseOptNum(maxGPUHours);
    if (gpuH !== undefined) quota.maxGPUHoursPerMonth = gpuH;
    const stor = parseOptNum(maxStorage);
    if (stor !== undefined) quota.maxStorageGiB = stor;
    const jobs = parseOptNum(maxJobs);
    if (jobs !== undefined) quota.maxConcurrentJobs = jobs;
    const sbx = parseOptNum(maxSandboxes);
    if (sbx !== undefined) quota.maxSandboxConcurrency = sbx;

    applySpecPatch(
      {
        displayName: displayName.trim() || workspace,
        resourcePools: parseCSV(resourcePools),
        storagePools: parseCSV(storagePools),
        imageRegistry: imageRegistry.trim() || undefined,
        quota,
      },
      `updated policy for ${workspace}`,
    );
  };

  const clusterOverview = overview.data?.clusters?.[0];
  const objectEntries = useMemo(
    () =>
      Object.entries(clusterOverview?.objects ?? {}).sort(([a], [b]) => a.localeCompare(b)),
    [clusterOverview],
  );
  const totalObjects = objectEntries.reduce((sum, [, n]) => sum + n, 0);
  const poolCount = spec?.resourcePools?.length ?? 0;
  const adminCount = members.filter((m) => m.role === "owner" || m.role === "admin").length;
  const quotaSummary = [
    spec?.quota?.maxGPUHoursPerMonth ? `${spec.quota.maxGPUHoursPerMonth} GPU·h` : "",
    spec?.quota?.maxConcurrentJobs ? `${spec.quota.maxConcurrentJobs} jobs` : "",
    spec?.quota?.maxStorageGiB ? `${spec.quota.maxStorageGiB} GiB` : "",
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
            foot={`${cluster || "local"} · ns/${overview.data?.namespace ?? workspace}`}
          />
          <Metric
            accent="green"
            label={t("ws.kpiPools")}
            value={poolCount > 0 ? String(poolCount) : t("common.all")}
            foot={(spec?.resourcePools ?? []).slice(0, 3).join(", ") || (zh ? "未限定资源组" : "All pools")}
          />
          <Metric
            accent="teal"
            label={t("ws.kpiQuota")}
            value={quotaSummary || t("ws.unlimited")}
            foot={spec?.cohort ? `Cohort: ${spec.cohort}` : spec?.imageRegistry || "—"}
          />
        </div>

        {/* Main 2-Column Workspace Detail Grid */}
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
                  {cluster}: {save.success}
                </div>
              ) : null}
            </section>

            {/* Namespace Resources Card */}
            <section className="card">
              <div className="spread" style={{ marginBottom: 12 }}>
                <div className="card-section-title" style={{ marginBottom: 0 }}>
                  {t("ws.resourcesCard")}
                </div>
                {cluster ? (
                  <a
                    className="link-inline"
                    href={href({ view: "cluster", cluster, tab: "devboxes", workspace })}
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
                      href={href({ view: "cluster", cluster, tab: kind, workspace })}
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
      </div>
    </div>
  );
}
