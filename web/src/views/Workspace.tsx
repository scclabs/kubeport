/**
 * Volcengine Machine Learning Platform (MLP) Workspaces View (`工作空间列表` & Detail):
 *   - Index view: Volcengine PageHeader, ActionFilterBar (`+ 创建工作空间` + inline
 *     status tabs on left, composite search + refresh on right), persistent `<thead>`
 *     table with clickable blue names, `StatusBadge`, sticky-right `#1664ff` action
 *     links, and pagination.
 *   - Detail view: Breadcrumb back to `工作空间列表`, per-cluster live object counts,
 *     Layer 2 `RoutingQueuesPanel`, and bilingual Members & Quota Policy editors.
 */

import { useEffect, useMemo, useState } from "react";
import {
  actKind,
  applyManifest,
  deleteKind,
  fetchFull,
  listFull,
  workspaceOverview,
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
  Notice,
  PageHead,
  PageHeader,
  Pill,
  StatusBadge,
  TablePagination,
  timeAgo,
} from "../ui";
import { RESOURCE_BY_ID, getPath, metaOf, phaseOf } from "../resources/definitions";
import { CreateDrawer } from "../resources/CreateDrawer";
import { InspectDrawer } from "../resources/InspectDrawer";
import { RoutingQueuesPanel } from "./RoutingQueuesPanel";
import { PlusIcon } from "../icons";
import { useI18n } from "../i18n";

const ROLES = ["owner", "admin", "member", "viewer"] as const;
type Role = (typeof ROLES)[number];
type WsFilter = "all" | "active" | "suspended";

export function WorkspaceView({
  route,
  fleet,
  tenant,
  setTenant,
  setWorkspace,
  workspace: scoped,
}: ViewProps) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const workspace = route.workspace ?? (scoped || undefined);
  const primaryCluster = (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name ?? "";

  const overview = useAsync(
    () => (workspace ? workspaceOverview(workspace) : Promise.resolve(undefined)),
    [workspace],
  );

  useEffect(() => {
    if (workspace) {
      fleet.shell.setStatusText(
        `${t("shell.workspaceFull")}: ${workspace}${tenant ? ` · ${t("shell.tenant")}: ${tenant}` : ""}`,
      );
    }
  }, [workspace, tenant, fleet.shell, t]);

  if (!workspace) {
    return (
      <WorkspaceIndex
        cluster={primaryCluster}
        fleet={fleet}
        tenant={tenant}
        setTenant={setTenant}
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
    <div className="pane-scroll">
      <PageHeader
        title={workspace}
        breadcrumb={
          caps.canManageWorkspaces || fleet.workspaces.length > 1
            ? { label: t("ws.allBtn"), onClick: goBackList }
            : undefined
        }
        subtitle={caps.canManageWorkspaces ? t("ws.detailSub") : t("ws.detailSubReadonly")}
      />
      <div className="ve-page-body stack">
        <Overview workspace={workspace} overview={overview} />
        {fleet.version?.mode === "fleet" ? (
          <RoutingQueuesPanel
            fleet={fleet}
            workspace={workspace}
            defaultCluster={primaryCluster}
          />
        ) : null}
        {caps.canManageWorkspaces ? (
          <Policy
            workspace={workspace}
            candidates={(overview.data?.clusters ?? []).map((c) => c.cluster)}
            onDeleted={() => {
              setWorkspace("");
              fleet.reload();
              navigate({ view: "workspace" });
            }}
            onUpdated={fleet.reload}
          />
        ) : null}
      </div>
    </div>
  );
}

function WorkspaceIndex({
  cluster,
  fleet,
  tenant,
  setTenant,
  onOpen,
}: {
  cluster: string;
  fleet: Fleet;
  tenant: string;
  setTenant: (tenant: string) => void;
  onOpen: (workspace: string) => void;
}) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const wsDef = RESOURCE_BY_ID["workspaces"]!;
  const list = useAsync(
    () => (cluster && caps.canManageWorkspaces ? listFull(cluster, "workspaces") : Promise.resolve([])),
    [cluster, caps.canManageWorkspaces],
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
        spec: { tenant: caps.homeTenant || undefined },
        status: { phase: "Active" },
      })) as Array<Record<string, unknown>>;
    }
    if (!tenant) {
      return fetched;
    }
    return fetched.filter((w) => String(getPath(w, "spec.tenant") ?? "") === tenant);
  }, [list.data, caps.canManageWorkspaces, caps.homeTenant, fleet.workspaces, tenant]);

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
      const tName = String(getPath(w, "spec.tenant") ?? "");
      return (
        m.name.toLowerCase().includes(q) ||
        disp.toLowerCase().includes(q) ||
        tName.toLowerCase().includes(q)
      );
    });
  }, [allItems, search, wsFilter]);

  useEffect(() => {
    setPage(1);
  }, [search, wsFilter, tenant]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("ws.title")} · ${items.length}/${allItems.length}${tenant ? ` · ${t("shell.tenant")}: ${tenant}` : ""} · ${cluster || "—"}`,
    );
  }, [items.length, allItems.length, tenant, cluster, fleet.shell, t]);

  const createDefaults = tenant
    ? { tenant }
    : caps.isTenantAdmin && caps.adminTenants[0]
      ? { tenant: caps.adminTenants[0] }
      : undefined;
  const lockedCreateFields = caps.isTenantAdmin && caps.adminTenants.length === 1 ? ["tenant"] : undefined;

  return (
    <div className="pane-scroll">
      <PageHeader
        title={t("ws.title")}
        badges={
          tenant && caps.canViewAllScopes ? (
            <span className="row" style={{ gap: 6 }}>
              <Pill label={t("ws.filteredByTenant", { tenant })} tone="live" />
              <button type="button" className="ve-link-action" onClick={() => setTenant("")}>
                {t("ws.clearTenantFilter")}
              </button>
            </span>
          ) : undefined
        }
      />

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
          onRefresh={cluster && caps.canManageWorkspaces ? () => list.reload() : undefined}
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
                      const tenantName = String(getPath(w, "spec.tenant") ?? "");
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
                          <td className={`mono ${tenantName ? "" : "cell-zero"}`.trim()}>
                            {tenantName || "-"}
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
          defaultValues={createDefaults}
          lockedFields={lockedCreateFields}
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

function Overview({
  workspace,
  overview,
}: {
  workspace: string;
  overview: AsyncState<WorkspaceOverview | undefined>;
}) {
  if (overview.pending && !overview.data) {
    return (
      <div className="grid clusters">
        <div className="card">
          <div className="skeleton" style={{ width: "60%" }} />
        </div>
      </div>
    );
  }
  if (overview.error) {
    return (
      <Notice
        kind="error"
        message={overview.error.message}
        hint={overview.error.hint ?? overview.error.code}
      />
    );
  }
  const o = overview.data;
  if (!o || o.clusters.length === 0) {
    return (
      <Empty
        title="No clusters registered"
        body="A workspace can only be read once the hub knows at least one cluster."
      />
    );
  }
  return (
    <div className="grid clusters">
      {o.clusters.map((c) => {
        const entries = Object.entries(c.objects ?? {}).sort(([a], [b]) => a.localeCompare(b));
        const total = entries.reduce((sum, [, n]) => sum + n, 0);
        return (
          <a
            key={c.cluster}
            className="card interactive"
            href={href({ view: "cluster", cluster: c.cluster, workspace })}
            style={{ display: "block", color: "inherit" }}
          >
            <div className="card-head">
              <div>
                <span className="card-title" style={{ color: "var(--ve-blue)" }}>
                  {c.cluster}
                </span>
                <div className="card-meta">namespace {o.namespace}</div>
              </div>
              {c.ready ? (
                <Pill label={`${total} objects`} tone="ready" />
              ) : (
                <Pill label="not ready" tone="degraded" />
              )}
            </div>
            {c.error ? (
              <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 8 }}>
                {c.error}
              </div>
            ) : entries.length === 0 ? (
              <div className="mono muted" style={{ marginTop: 8 }}>
                0 objects in this namespace
              </div>
            ) : (
              <div className="grid" style={{ gridTemplateColumns: "repeat(2,minmax(0,1fr))", gap: 8 }}>
                {entries.map(([kind, n]) => (
                  <div
                    key={kind}
                    className="spread"
                    style={{ padding: "6px 0", borderBottom: "1px solid var(--hairline-soft)" }}
                  >
                    <span className="mono muted">{kind}</span>
                    <span className="mono">{n}</span>
                  </div>
                ))}
              </div>
            )}
          </a>
        );
      })}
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

function Policy({
  workspace,
  candidates,
  onDeleted,
  onUpdated,
}: {
  workspace: string;
  candidates: string[];
  onDeleted: () => void;
  onUpdated: () => void;
}) {
  const { t } = useI18n();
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

  const [name, setName] = useState("");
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
    if (!s) {
      return;
    }
    setDisplayName(s.displayName ?? "");
    setResourcePools((s.resourcePools ?? []).join(", "));
    setStoragePools((s.storagePools ?? []).join(", "));
    setImageRegistry(s.imageRegistry ?? "");
    setMaxGPUHours(s.quota?.maxGPUHoursPerMonth ? String(s.quota.maxGPUHoursPerMonth) : "");
    setMaxStorage(s.quota?.maxStorageGiB ? String(s.quota.maxStorageGiB) : "");
    setMaxJobs(s.quota?.maxConcurrentJobs ? String(s.quota.maxConcurrentJobs) : "");
    setMaxSandboxes(s.quota?.maxSandboxConcurrency ? String(s.quota.maxSandboxConcurrency) : "");
  }, [doc.data]);

  const members = doc.data?.spec.members ?? [];
  const owners = members.filter((m) => m.role === "owner").length;

  const save = useMutation(
    async (manifest: Record<string, unknown>) =>
      applyManifest(doc.data?.cluster ?? "", manifest, workspace),
    () => {
      setVersion((v) => v + 1);
      onUpdated();
    },
  );

  const toggleSuspend = useMutation(
    async (suspend: boolean) =>
      actKind(doc.data?.cluster ?? "", "workspaces", workspace, suspend ? "suspend" : "resume", {}),
    () => {
      setVersion((v) => v + 1);
      onUpdated();
    },
  );

  const delWs = useMutation(
    async () => deleteKind(doc.data?.cluster ?? "", "workspaces", workspace),
    () => {
      onDeleted();
    },
  );

  const applySpecPatch = (patch: Record<string, unknown>, label: string) => {
    const base = doc.data;
    if (!base) {
      return;
    }
    const updated: Record<string, unknown> = {
      ...base.manifest,
      spec: { ...(base.manifest.spec as Record<string, unknown> | undefined), ...patch },
    };
    save.run(label, updated);
  };

  if (doc.pending && !doc.data) {
    return (
      <div className="stack" style={{ marginTop: 12 }}>
        <div className="card">
          <div className="skeleton" style={{ width: "50%" }} />
        </div>
      </div>
    );
  }
  if (!doc.data) {
    return (
      <div className="stack" style={{ marginTop: 12 }}>
        <Notice
          kind="error"
          message={doc.error?.message ?? `No cluster returned a Workspace named ${workspace}.`}
          hint={doc.error?.hint ?? "the Workspace CRD lives on the cluster that administers this tenant"}
        />
      </div>
    );
  }

  const { cluster, spec } = doc.data;
  const busy = save.pending || toggleSuspend.pending || delWs.pending;

  const invite = () => {
    const who = name.trim();
    if (!who) {
      setFormError("enter the member's login identity (name@tenant)");
      return;
    }
    if (!/^[a-z0-9][a-z0-9._@-]*$/i.test(who)) {
      setFormError("a member name is a login identity: letters, digits and . _ @ - only");
      return;
    }
    if (members.some((m) => m.name === who)) {
      setFormError(`${who} is already a member; change their role below`);
      return;
    }
    setFormError("");
    setName("");
    applySpecPatch({ members: [...members, { name: who, role }] }, `added ${who} as ${role}`);
  };

  const changeRole = (member: WorkspaceMember, next: Role) => {
    if (member.role === next) {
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
      setFormError("the last owner cannot be removed: promote another member first");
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
      if (!trimmed) {
        return undefined;
      }
      const n = Number(trimmed);
      return Number.isNaN(n) ? undefined : n;
    };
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

  return (
    <div className="stack" style={{ marginTop: 12 }}>
      <PageHead
        title={t("ws.policyTitle")}
        lede={t("ws.policyLede", { cluster })}
        actions={
          <>
            <button
              className="btn"
              disabled={busy}
              onClick={() =>
                toggleSuspend.run(
                  spec.suspend ? `resumed ${workspace}` : `suspended ${workspace}`,
                  !spec.suspend,
                )
              }
            >
              {spec.suspend ? t("ws.resumeBtn") : t("ws.suspendBtn")}
            </button>
            {!confirmDelete ? (
              <button className="btn danger" disabled={busy} onClick={() => setConfirmDelete(true)}>
                {t("ws.deleteBtn")}
              </button>
            ) : (
              <>
                <button
                  className="btn danger"
                  disabled={busy}
                  onClick={() => delWs.run(`deleted ${workspace}`, undefined)}
                >
                  {delWs.pending ? "Deleting…" : `${t("common.confirm")} (${workspace})`}
                </button>
                <button className="btn" disabled={busy} onClick={() => setConfirmDelete(false)}>
                  {t("common.cancel")}
                </button>
              </>
            )}
          </>
        }
      />

      {toggleSuspend.error ? (
        <Notice kind="error" message="Suspend/resume failed." hint={errorLine(toggleSuspend.error)} />
      ) : null}
      {delWs.error ? (
        <Notice kind="error" message="Delete failed." hint={errorLine(delWs.error)} />
      ) : null}

      <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(340px, 1fr))", gap: 16 }}>
        <div className="card">
          <div className="spread" style={{ marginBottom: 12 }}>
            <div className="card-section-title" style={{ marginBottom: 0 }}>
              {t("ws.membersCard")}
            </div>
            {busy ? <Pill label={t("drawer.submitting")} tone="degraded" /> : null}
          </div>
          {members.length === 0 ? (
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
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {members.map((m) => {
                    const ownerLocked = m.role === "owner" && owners <= 1;
                    return (
                      <tr key={m.name}>
                        <td className="mono">{m.name}</td>
                        <td>
                          <select
                            aria-label={`Role for ${m.name}`}
                            value={m.role}
                            disabled={busy || ownerLocked}
                            onChange={(ev) => changeRole(m, ev.target.value as Role)}
                          >
                            {ROLES.map((r) => (
                              <option key={r} value={r}>
                                {r}
                              </option>
                            ))}
                          </select>
                        </td>
                        <td className="mono muted">{(m.sshPublicKeys ?? []).length || "-"}</td>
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
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          <div className="form-grid" style={{ marginTop: 14 }}>
            <div className="field">
              <label htmlFor="member-name">{t("ws.addMember")}</label>
              <input
                id="member-name"
                type="text"
                placeholder="name@tenant"
                autoComplete="off"
                spellCheck={false}
                value={name}
                disabled={busy}
                onChange={(ev) => setName(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    invite();
                  }
                }}
              />
            </div>
            <div className="field">
              <label htmlFor="member-role">{t("ws.memberRole")}</label>
              <select
                id="member-role"
                value={role}
                disabled={busy}
                onChange={(ev) => setRole(ev.target.value as Role)}
              >
                {ROLES.map((r) => (
                  <option key={r} value={r}>
                    {r}
                  </option>
                ))}
              </select>
            </div>
            <div className="form-action">
              <button className="btn primary" disabled={busy} onClick={invite}>
                {busy ? t("drawer.submitting") : t("ws.inviteBtn")}
              </button>
            </div>
          </div>

          {formError ? (
            <div className="mono" style={{ color: "var(--warning-deep)", marginTop: 10 }}>
              {formError}
            </div>
          ) : null}
          {save.error ? (
            <div style={{ marginTop: 12 }}>
              <Notice kind="error" message="The change was not applied." hint={errorLine(save.error)} />
            </div>
          ) : null}
          {save.success ? (
            <div className="mutation-ok mono">
              confirmed by {cluster}: {save.success}
            </div>
          ) : null}
        </div>

        <div className="card">
          <div className="spread" style={{ marginBottom: 12 }}>
            <div className="card-section-title" style={{ marginBottom: 0 }}>
              {t("ws.quotasCard")}
            </div>
            <StatusBadge phase={spec.suspend ? "Suspended" : "Active"} />
          </div>
          <div className="form-grid">
            <div className="field">
              <label htmlFor="ws-disp">{t("common.displayName")}</label>
              <input
                id="ws-disp"
                type="text"
                value={displayName}
                disabled={busy}
                onChange={(ev) => setDisplayName(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-reg">Image registry</label>
              <input
                id="ws-reg"
                type="text"
                value={imageRegistry}
                disabled={busy}
                spellCheck={false}
                placeholder="default"
                onChange={(ev) => setImageRegistry(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-pools">Resource pools (CSV)</label>
              <input
                id="ws-pools"
                type="text"
                value={resourcePools}
                disabled={busy}
                spellCheck={false}
                placeholder="rtx5090-gpu, cpu-shared"
                onChange={(ev) => setResourcePools(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-spools">Storage pools (CSV)</label>
              <input
                id="ws-spools"
                type="text"
                value={storagePools}
                disabled={busy}
                spellCheck={false}
                placeholder="lustre-fast"
                onChange={(ev) => setStoragePools(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-gpu-h">Max GPU hrs / mo</label>
              <input
                id="ws-gpu-h"
                type="number"
                value={maxGPUHours}
                disabled={busy}
                placeholder="unlimited"
                onChange={(ev) => setMaxGPUHours(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-storage">Max storage GiB</label>
              <input
                id="ws-storage"
                type="number"
                value={maxStorage}
                disabled={busy}
                placeholder="unlimited"
                onChange={(ev) => setMaxStorage(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-jobs">Max concurrent jobs</label>
              <input
                id="ws-jobs"
                type="number"
                value={maxJobs}
                disabled={busy}
                placeholder="unlimited"
                onChange={(ev) => setMaxJobs(ev.target.value)}
              />
            </div>
            <div className="field">
              <label htmlFor="ws-sbx">Max sandboxes</label>
              <input
                id="ws-sbx"
                type="number"
                value={maxSandboxes}
                disabled={busy}
                placeholder="unlimited"
                onChange={(ev) => setMaxSandboxes(ev.target.value)}
              />
            </div>
          </div>
          <div style={{ marginTop: 14 }}>
            <button className="btn primary" disabled={busy} onClick={saveLimits}>
              {busy ? t("drawer.submitting") : t("ws.saveQuotasBtn")}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
