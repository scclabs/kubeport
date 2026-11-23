/**
 * Volcengine Machine Learning Platform (MLP) Tenants Management View
 * across both Layer 1 (`standalone` Tenant CRD) and Layer 2 (`fleet` `/v1/tenants`):
 *   - Clean Volcengine PageHeader, soft-blue architecture notice, KPI strip,
 *     and ActionFilterBar (`+ 创建租户` + inline divider tabs + composite search)
 *   - Persistent `<thead>` Arco table with clickable `#1664ff` tenant links,
 *     `StatusBadge`, sticky-right text action links, and pagination.
 */

import { useEffect, useMemo, useState } from "react";
import {
  actKind,
  actV1Tenant,
  deleteV1Tenant,
  listFull,
  listV1Tenants,
  upsertV1Tenant,
  type FederatedTenant,
  type FederatedTenantType,
} from "../api";
import { navigate } from "../router";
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
import { RESOURCE_BY_ID, getPath, metaOf, phaseOf } from "../resources/definitions";
import { CreateDrawer } from "../resources/CreateDrawer";
import { InspectDrawer } from "../resources/InspectDrawer";
import { CloseIcon, PlusIcon } from "../icons";
import { notify } from "../toast";

type TenantFilter = "all" | "active" | "suspended";
type FleetTenantFilter = "all" | "active" | "suspended" | "WHOLESALE" | "SUB_TENANT";

export function TenantsView(props: ViewProps) {
  const { t, tRole } = useI18n();
  const { fleet } = props;
  const caps = fleet.capabilities;
  const primaryCluster = (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name ?? "";

  if (!caps.canViewTenants) {
    return (
      <div className="pane-scroll">
        <PageHeader title={t("tenants.title")} subtitle={t("tenants.noPermissionTitle")} />
        <div className="ve-page-body stack">
          <Notice
            kind="warning"
            message={t("tenants.noPermissionTitle")}
            hint={t("tenants.noPermissionBody", { role: tRole(caps.role) })}
          />
          <div>
            <button
              type="button"
              className="btn primary"
              onClick={() =>
                navigate(
                  primaryCluster
                    ? { view: "cluster", cluster: primaryCluster, tab: "devboxes" }
                    : { view: "overview" },
                )
              }
            >
              {t("tenants.backToWorkloads")}
            </button>
          </div>
        </div>
      </div>
    );
  }

  const isFleet = fleet.version?.mode === "fleet";
  if (isFleet) {
    return <FleetTenantsView {...props} />;
  }
  return <StandaloneTenantsView {...props} />;
}

/* ---- Layer 1: Single-Cluster Tenant CRD View ----------------------------- */

function StandaloneTenantsView({ fleet, tenant, setTenant }: ViewProps) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const primaryCluster = (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name ?? "";
  const tenantDef = RESOURCE_BY_ID["tenants"]!;

  const list = useAsync(
    () => (primaryCluster ? listFull(primaryCluster, "tenants") : Promise.resolve([])),
    [primaryCluster],
  );

  const [creating, setCreating] = useState(false);
  const [inspecting, setInspecting] = useState<Record<string, unknown> | null>(null);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<TenantFilter>("all");
  const [selectedName, setSelectedName] = useState("");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  const changed = () => {
    list.reload();
    fleet.reload();
  };

  const toggleSuspend = useMutation(
    async (req: { name: string; suspend: boolean }) => {
      if (!primaryCluster) return;
      await actKind(primaryCluster, "tenants", req.name, req.suspend ? "suspend" : "resume");
      return req;
    },
    (req) => {
      if (req) {
        notify(
          t(req.suspend ? "tenants.suspendedToast" : "tenants.resumedToast", { name: req.name }),
          req.suspend ? "info" : "success",
        );
      }
      changed();
    },
  );

  const allItems = list.data ?? [];

  const stats = useMemo(() => {
    let active = 0;
    let suspended = 0;
    let workspaces = 0;
    for (const item of allItems) {
      if (getPath(item, "spec.suspend") === true) suspended++;
      else active++;
      workspaces += Number(getPath(item, "status.workspaceCount") ?? 0);
    }
    return { active, suspended, workspaces };
  }, [allItems]);

  const items = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allItems.filter((item) => {
      const susp = getPath(item, "spec.suspend") === true;
      if (filter === "active" && susp) return false;
      if (filter === "suspended" && !susp) return false;
      if (!q) return true;
      const m = metaOf(item);
      const disp = String(getPath(item, "spec.displayName") ?? "");
      const cohort = String(getPath(item, "status.cohort") ?? "");
      const admins = getPath(item, "spec.admins");
      const adminsStr = Array.isArray(admins) ? admins.join(" ") : "";
      return (
        m.name.toLowerCase().includes(q) ||
        disp.toLowerCase().includes(q) ||
        cohort.toLowerCase().includes(q) ||
        adminsStr.toLowerCase().includes(q)
      );
    });
  }, [allItems, search, filter]);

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
      `${caps.canManageTenants ? t("tenants.title") : t("tenants.myTitle")} · ${items.length}/${allItems.length} · ${primaryCluster || "—"}`,
    );
  }, [caps.canManageTenants, items.length, allItems.length, primaryCluster, fleet.shell, t]);

  const openTenantWorkspaces = (tenantName: string) => {
    setTenant(tenantName);
    notify(t("tenants.switchedToast", { name: tenantName }), "info");
    navigate({ view: "workspace", tenant: tenantName });
  };

  return (
    <div className="pane-scroll">
      <PageHeader
        title={caps.canManageTenants ? t("tenants.title") : t("tenants.myTitle")}
        badges={<Pill label={t("layer.l1Short")} />}
      />

      <div className="ve-page-body stack">
        <Notice kind="info" message={t("tenants.l1Hint")} />

        <div className="grid metrics">
          <Metric accent="blue" label={t("tenants.metricTotal")} value={String(allItems.length)} />
          <Metric accent="green" label={t("tenants.metricActive")} value={String(stats.active)} />
          <Metric accent="indigo" label={t("tenants.metricSuspended")} value={String(stats.suspended)} />
          <Metric accent="teal" label={t("tenants.metricWorkspaces")} value={String(stats.workspaces)} />
        </div>

        {toggleSuspend.error ? <Notice kind="error" message={errorLine(toggleSuspend.error)} /> : null}
        {list.error ? (
          <Notice
            kind="warning"
            message={list.error.message}
            hint={list.error.hint ?? list.error.code}
          />
        ) : null}

        <div>
          <ActionFilterBar
            left={
              <>
                {caps.canManageTenants && primaryCluster ? (
                  <button
                    type="button"
                    className="btn primary"
                    onClick={() => setCreating(true)}
                  >
                    <PlusIcon />
                    <span>{t("tenants.newBtn")}</span>
                  </button>
                ) : (
                  <Pill label={t("common.readOnly")} />
                )}
                <InlineFilterTabs<TenantFilter>
                  value={filter}
                  onChange={setFilter}
                  ariaLabel={t("tenants.title")}
                  options={[
                    { id: "all", label: t("common.all") },
                    { id: "active", label: t("common.active"), count: stats.active },
                    { id: "suspended", label: t("common.suspended"), count: stats.suspended },
                  ]}
                />
              </>
            }
            right={
              <CompositeSearch
                value={search}
                onChange={setSearch}
                placeholder={t("tenants.search")}
                ariaLabel={t("tenants.search")}
              />
            }
            onRefresh={() => list.reload()}
            refreshing={list.pending}
          />

          <div className="ve-table-section">
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{t("common.name")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("tenants.colAdmins")}</th>
                    <th>{t("tenants.colPools")}</th>
                    <th>{t("tenants.colWorkspaces")}</th>
                    <th>{t("tenants.colGPUs")}</th>
                    <th>{t("tenants.colCohort")}</th>
                    <th>{t("common.age")}</th>
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {list.pending && !list.data ? (
                    <tr>
                      <td colSpan={9} style={{ padding: "28px 24px" }}>
                        <div className="stack">
                          <div className="skeleton" style={{ width: "40%" }} />
                          <div className="skeleton" style={{ width: "65%" }} />
                        </div>
                      </td>
                    </tr>
                  ) : pagedItems.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={9} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("empty.noData")}
                          tips={[
                            allItems.length > 0 ? t("tenants.emptyMatchBody") : t("tenants.emptyBody"),
                          ]}
                        />
                      </td>
                    </tr>
                  ) : (
                    pagedItems.map((item) => {
                      const m = metaOf(item);
                      const dispRaw = String(getPath(item, "spec.displayName") ?? "");
                      const disp = dispRaw && dispRaw !== m.name ? dispRaw : "";
                      const admins = getPath(item, "spec.admins");
                      const adminList = Array.isArray(admins) ? admins.map(String) : [];
                      const pools = getPath(item, "spec.allowedResourcePools");
                      const poolList = Array.isArray(pools) ? pools.map(String) : [];
                      const wsCount = Number(getPath(item, "status.workspaceCount") ?? 0);
                      const wsMax = Number(getPath(item, "spec.quota.maxWorkspaces") ?? 0);
                      const gpuAlloc = Number(getPath(item, "status.allocatedGPU") ?? 0);
                      const gpuMax = Number(getPath(item, "spec.quota.maxGPU") ?? 0);
                      const cohort = String(getPath(item, "status.cohort") ?? "-");
                      const suspended = getPath(item, "spec.suspend") === true;
                      const phase = phaseOf(item) || "Active";
                      const isActiveScope = tenant === m.name;

                      return (
                        <tr
                          key={m.name}
                          className={selectedName === m.name || isActiveScope ? "is-selected" : undefined}
                          onClick={() => setSelectedName(m.name)}
                          onDoubleClick={() => setInspecting(item)}
                        >
                          <td>
                            <div className="ve-name-stack">
                              <div className="ve-name-line">
                                <button
                                  type="button"
                                  className="ve-table-link"
                                  onClick={(ev) => {
                                    ev.stopPropagation();
                                    openTenantWorkspaces(m.name);
                                  }}
                                >
                                  {disp || m.name}
                                </button>
                                {isActiveScope ? <Pill label={t("common.active")} tone="live" /> : null}
                              </div>
                              {disp ? <div className="ve-cell-sub mono">{m.name}</div> : null}
                            </div>
                          </td>
                          <td>
                            <StatusBadge phase={suspended ? "Suspended" : phase} />
                          </td>
                          <td className={`mono ${adminList.length === 0 ? "cell-zero" : ""}`.trim()}>
                            {adminList.length > 0 ? adminList.join(", ") : "-"}
                          </td>
                          <td className="mono">
                            {poolList.length > 0 ? poolList.join(", ") : t("common.all")}
                          </td>
                          <td className="mono">{wsMax > 0 ? `${wsCount}/${wsMax}` : String(wsCount)}</td>
                          <td className="mono">{gpuMax > 0 ? `${gpuAlloc}/${gpuMax}` : String(gpuAlloc)}</td>
                          <td className={`mono ${cohort === "-" ? "cell-zero" : ""}`.trim()}>{cohort}</td>
                          <td className="mono muted">{timeAgo(m.creationTimestamp)}</td>
                          <td className="ve-col-actions" onClick={(ev) => ev.stopPropagation()}>
                            <div className="ve-op-links">
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => openTenantWorkspaces(m.name)}
                              >
                                {t("tenants.viewWorkspaces")}
                              </button>
                              {caps.canManageTenants ? (
                                <button
                                  type="button"
                                  className="ve-link-action"
                                  disabled={toggleSuspend.pending}
                                  onClick={() =>
                                    toggleSuspend.run(suspended ? "resume" : "suspend", {
                                      name: m.name,
                                      suspend: !suspended,
                                    })
                                  }
                                >
                                  {suspended ? t("common.resume") : t("common.suspend")}
                                </button>
                              ) : null}
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => setInspecting(item)}
                              >
                                {caps.canManageTenants ? t("common.manage") : t("common.inspect")}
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

      {creating && caps.canManageTenants && primaryCluster ? (
        <CreateDrawer
          cluster={primaryCluster}
          def={tenantDef}
          workspace=""
          workspaces={fleet.workspaces}
          onClose={() => setCreating(false)}
          onCreated={changed}
        />
      ) : null}

      {inspecting && primaryCluster ? (
        <InspectDrawer
          cluster={primaryCluster}
          def={tenantDef}
          object={inspecting}
          workspace=""
          readOnly={!caps.canManageTenants}
          onClose={() => setInspecting(null)}
          onChanged={changed}
        />
      ) : null}
    </div>
  );
}

/* ---- Layer 2: Federated Multi-Tenant Store View (/v1/tenants) ------------ */

function FleetTenantsView({ fleet, tenant, setTenant }: ViewProps) {
  const { t } = useI18n();
  const caps = fleet.capabilities;

  const list = useAsync(() => listV1Tenants(), []);
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<FederatedTenant | null>(null);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<FleetTenantFilter>("all");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  const changed = () => {
    list.reload();
    fleet.reload();
  };

  const toggleStatus = useMutation(
    async (req: { id: string; action: "suspend" | "resume" }) => {
      const res = await actV1Tenant(req.id, req.action);
      return { req, res };
    },
    ({ req, res }) => {
      const affected = res.affectedWorkspaces ?? [];
      if (affected.length > 0) {
        notify(
          t("tenants.affectedWsToast", {
            action: req.action === "suspend" ? t("common.suspend") : t("common.resume"),
            name: req.id,
            ws: affected.join(", "),
          }),
          req.action === "suspend" ? "info" : "success",
        );
      } else {
        notify(
          t(req.action === "suspend" ? "tenants.suspendedToast" : "tenants.resumedToast", {
            name: req.id,
          }),
          req.action === "suspend" ? "info" : "success",
        );
      }
      changed();
    },
  );

  const removeTenant = useMutation(
    async (id: string) => {
      await deleteV1Tenant(id);
      return id;
    },
    (id) => {
      notify(t("tenants.deletedToast", { name: id }), "info");
      changed();
    },
  );

  const allItems = list.data?.items ?? [];

  const stats = useMemo(() => {
    let active = 0;
    let suspended = 0;
    let wholesale = 0;
    let sub = 0;
    for (const item of allItems) {
      if (item.status === "SUSPENDED") suspended++;
      else active++;
      if (item.tenantType === "WHOLESALE") wholesale++;
      else if (item.tenantType === "SUB_TENANT") sub++;
    }
    return { active, suspended, wholesale, sub };
  }, [allItems]);

  const items = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allItems.filter((item) => {
      const isSusp = item.status === "SUSPENDED";
      if (filter === "active" && isSusp) return false;
      if (filter === "suspended" && !isSusp) return false;
      if (filter === "WHOLESALE" && item.tenantType !== "WHOLESALE") return false;
      if (filter === "SUB_TENANT" && item.tenantType !== "SUB_TENANT") return false;
      if (!q) return true;
      return (
        item.id.toLowerCase().includes(q) ||
        item.slug.toLowerCase().includes(q) ||
        (item.displayName ?? "").toLowerCase().includes(q) ||
        (item.parentTenantId ?? "").toLowerCase().includes(q) ||
        (item.customDomain ?? "").toLowerCase().includes(q) ||
        item.tenantType.toLowerCase().includes(q)
      );
    });
  }, [allItems, search, filter]);

  useEffect(() => {
    setPage(1);
  }, [search, filter]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  const topLevelParents = useMemo(
    () => allItems.filter((x) => x.tenantType !== "SUB_TENANT"),
    [allItems],
  );

  useEffect(() => {
    fleet.shell.setStatusText(
      `${caps.canManageTenants ? t("tenants.title") : t("tenants.myTitle")} · ${items.length}/${allItems.length} · ${t("layer.l2Short")}`,
    );
  }, [caps.canManageTenants, items.length, allItems.length, fleet.shell, t]);

  const openTenantWorkspaces = (tenantName: string) => {
    setTenant(tenantName);
    notify(t("tenants.switchedToast", { name: tenantName }), "info");
    navigate({ view: "workspace", tenant: tenantName });
  };

  return (
    <div className="pane-scroll">
      <PageHeader
        title={caps.canManageTenants ? t("tenants.title") : t("tenants.myTitle")}
        badges={<Pill label={t("layer.l2Short")} tone="live" />}
      />

      <div className="ve-page-body stack">
        <div className="grid metrics">
          <Metric accent="blue" label={t("tenants.metricTotal")} value={String(allItems.length)} />
          <Metric accent="green" label={t("tenants.metricActive")} value={String(stats.active)} />
          <Metric accent="indigo" label={t("tenants.metricSuspended")} value={String(stats.suspended)} />
          <Metric
            accent="teal"
            label={t("tenants.metricWholesale")}
            value={`${stats.wholesale} / ${stats.sub}`}
          />
        </div>

        {toggleStatus.error ? <Notice kind="error" message={errorLine(toggleStatus.error)} /> : null}
        {removeTenant.error ? <Notice kind="error" message={errorLine(removeTenant.error)} /> : null}
        {list.error ? (
          <Notice
            kind="warning"
            message={list.error.message}
            hint={list.error.hint ?? list.error.code}
          />
        ) : null}

        <div>
          <ActionFilterBar
            left={
              <>
                {caps.canManageTenants ? (
                  <button
                    type="button"
                    className="btn primary"
                    onClick={() => {
                      setEditing(null);
                      setCreating(true);
                    }}
                  >
                    <PlusIcon />
                    <span>{t("tenants.newBtn")}</span>
                  </button>
                ) : (
                  <Pill label={t("common.readOnly")} />
                )}
                <InlineFilterTabs<FleetTenantFilter>
                  value={filter}
                  onChange={setFilter}
                  ariaLabel={t("tenants.title")}
                  options={[
                    { id: "all", label: t("common.all") },
                    { id: "active", label: t("common.active"), count: stats.active },
                    { id: "suspended", label: t("common.suspended"), count: stats.suspended },
                    { id: "WHOLESALE", label: "WHOLESALE", count: stats.wholesale },
                    { id: "SUB_TENANT", label: "SUB_TENANT", count: stats.sub },
                  ]}
                />
              </>
            }
            right={
              <CompositeSearch
                value={search}
                onChange={setSearch}
                placeholder={t("tenants.searchFleet")}
                ariaLabel={t("tenants.searchFleet")}
              />
            }
            onRefresh={() => list.reload()}
            refreshing={list.pending}
          />

          <div className="ve-table-section">
            <div className="ve-table-box">
              <table className="mac-table">
                <thead>
                  <tr>
                    <th>{t("common.name")}</th>
                    <th>{t("common.status")}</th>
                    <th>{t("tenants.colType")}</th>
                    <th>{t("tenants.colParent")}</th>
                    <th>{t("tenants.colDomain")}</th>
                    <th>{t("common.age")}</th>
                    <th className="ve-col-actions">{t("common.actions")}</th>
                  </tr>
                </thead>
                <tbody>
                  {list.pending && !list.data ? (
                    <tr>
                      <td colSpan={7} style={{ padding: "28px 24px" }}>
                        <div className="stack">
                          <div className="skeleton" style={{ width: "40%" }} />
                          <div className="skeleton" style={{ width: "65%" }} />
                        </div>
                      </td>
                    </tr>
                  ) : pagedItems.length === 0 ? (
                    <tr className="ve-empty-row">
                      <td colSpan={7} className="ve-empty-cell">
                        <Empty
                          flat
                          title={t("empty.noData")}
                          tips={[
                            allItems.length > 0 ? t("tenants.emptyMatchBody") : t("tenants.emptyBody"),
                          ]}
                        />
                      </td>
                    </tr>
                  ) : (
                    pagedItems.map((item) => {
                      const key = item.slug || item.id;
                      const isSusp = item.status === "SUSPENDED";
                      const isActiveScope = tenant === key || tenant === item.id;
                      const typeTone =
                        item.tenantType === "WHOLESALE"
                          ? "live"
                          : item.tenantType === "SUB_TENANT"
                            ? "degraded"
                            : undefined;
                      return (
                        <tr key={item.id} className={isActiveScope ? "is-selected" : undefined}>
                          <td>
                            <div className="ve-name-stack">
                              <div className="ve-name-line">
                                <button
                                  type="button"
                                  className="ve-table-link"
                                  onClick={() => openTenantWorkspaces(key)}
                                >
                                  {item.displayName || key}
                                </button>
                                {isActiveScope ? <Pill label={t("common.active")} tone="live" /> : null}
                              </div>
                              {item.displayName ? <div className="ve-cell-sub mono">{key}</div> : null}
                            </div>
                          </td>
                          <td>
                            <StatusBadge
                              phase={isSusp ? "Suspended" : "Active"}
                              label={
                                isSusp && item.suspendReason
                                  ? `${t("common.suspended")} (${item.suspendReason})`
                                  : undefined
                              }
                            />
                          </td>
                          <td>
                            <Pill label={item.tenantType || "DIRECT"} tone={typeTone} />
                          </td>
                          <td className={`mono ${!item.parentTenantId ? "cell-zero" : ""}`.trim()}>
                            {item.parentTenantId || "-"}
                          </td>
                          <td className={`mono ${!item.customDomain ? "cell-zero" : ""}`.trim()}>
                            {item.customDomain || "-"}
                          </td>
                          <td className="mono muted">{timeAgo(item.createdAt)}</td>
                          <td className="ve-col-actions">
                            <div className="ve-op-links">
                              <button
                                type="button"
                                className="ve-link-action"
                                onClick={() => openTenantWorkspaces(key)}
                              >
                                {t("tenants.viewWorkspaces")}
                              </button>
                              {caps.canManageTenants ? (
                                <>
                                  <button
                                    type="button"
                                    className="ve-link-action"
                                    onClick={() => {
                                      setEditing(item);
                                      setCreating(true);
                                    }}
                                  >
                                    {t("common.edit")}
                                  </button>
                                  <button
                                    type="button"
                                    className="ve-link-action"
                                    disabled={toggleStatus.pending}
                                    onClick={() =>
                                      toggleStatus.run(item.id, {
                                        id: item.id,
                                        action: isSusp ? "resume" : "suspend",
                                      })
                                    }
                                  >
                                    {isSusp ? t("common.resume") : t("common.suspend")}
                                  </button>
                                  <button
                                    type="button"
                                    className="ve-link-action danger"
                                    disabled={removeTenant.pending}
                                    onClick={() => {
                                      if (window.confirm(t("tenants.confirmDelete", { name: key }))) {
                                        removeTenant.run(item.id, item.id);
                                      }
                                    }}
                                  >
                                    {t("common.delete")}
                                  </button>
                                </>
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
        </div>
      </div>

      {creating && caps.canManageTenants ? (
        <FleetTenantDrawer
          initial={editing}
          parents={topLevelParents}
          onClose={() => {
            setCreating(false);
            setEditing(null);
          }}
          onSaved={changed}
        />
      ) : null}
    </div>
  );
}

function FleetTenantDrawer({
  initial,
  parents,
  onClose,
  onSaved,
}: {
  initial: FederatedTenant | null;
  parents: FederatedTenant[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useI18n();
  const [slug, setSlug] = useState(initial?.slug ?? "");
  const [displayName, setDisplayName] = useState(initial?.displayName ?? "");
  const [tenantType, setTenantType] = useState<FederatedTenantType>(
    (initial?.tenantType as FederatedTenantType) || "DIRECT",
  );
  const [parentTenantId, setParentTenantId] = useState(initial?.parentTenantId ?? "");
  const [customDomain, setCustomDomain] = useState(initial?.customDomain ?? "");

  const saveMut = useMutation(
    async () => {
      const cleanedSlug = slug.trim();
      if (!cleanedSlug) {
        throw new Error("slug is required");
      }
      return upsertV1Tenant({
        id: initial?.id || cleanedSlug,
        slug: cleanedSlug,
        displayName: displayName.trim() || undefined,
        tenantType,
        parentTenantId: tenantType === "SUB_TENANT" ? parentTenantId.trim() || undefined : undefined,
        customDomain: customDomain.trim() || undefined,
      });
    },
    (created) => {
      notify(t("tenants.createdToast", { name: created.slug || created.id }), "success");
      onSaved();
      onClose();
    },
  );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{t("layer.l2Short")}</div>
            <h2>{initial ? `${t("common.edit")} ${initial.slug}` : t("tenants.createFleetTitle")}</h2>
            <div className="card-meta">{t("tenants.createFleetSub")}</div>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose} aria-label={t("common.close")}>
            <CloseIcon />
          </button>
        </div>

        <div className="drawer-body">
          {saveMut.error ? <Notice kind="error" message={errorLine(saveMut.error)} /> : null}

          <div className="field">
            <label>{t("tenants.slugLabel")}</label>
            <input
              type="text"
              placeholder="acme-ai"
              value={slug}
              disabled={Boolean(initial)}
              onChange={(ev) => setSlug(ev.target.value)}
            />
          </div>

          <div className="field">
            <label>{t("common.displayName")}</label>
            <input
              type="text"
              placeholder="Acme AI Labs"
              value={displayName}
              onChange={(ev) => setDisplayName(ev.target.value)}
            />
          </div>

          <div className="field">
            <label>{t("tenants.colType")}</label>
            <select
              value={tenantType}
              onChange={(ev) => setTenantType(ev.target.value as FederatedTenantType)}
            >
              <option value="DIRECT">{t("tenants.typeDirect")}</option>
              <option value="WHOLESALE">{t("tenants.typeWholesale")}</option>
              <option value="SUB_TENANT">{t("tenants.typeSub")}</option>
            </select>
          </div>

          {tenantType === "SUB_TENANT" ? (
            <div className="field">
              <label>{t("tenants.parentLabel")}</label>
              <select
                value={parentTenantId}
                onChange={(ev) => setParentTenantId(ev.target.value)}
              >
                <option value="">—</option>
                {parents
                  .filter((p) => p.id !== initial?.id)
                  .map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.displayName ? `${p.displayName} (${p.slug})` : p.slug} [{p.tenantType}]
                    </option>
                  ))}
              </select>
            </div>
          ) : null}

          <div className="field">
            <label>{t("tenants.domainLabel")}</label>
            <input
              type="text"
              placeholder="console.partner-ai.com"
              value={customDomain}
              onChange={(ev) => setCustomDomain(ev.target.value)}
            />
          </div>
        </div>

        <footer className="drawer-foot">
          <button type="button" className="btn" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={saveMut.pending}
            onClick={() => saveMut.run("save", undefined)}
          >
            {saveMut.pending ? t("drawer.submitting") : t("common.save")}
          </button>
        </footer>
      </div>
    </div>
  );
}
