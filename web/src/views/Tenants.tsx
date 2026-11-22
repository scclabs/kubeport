/**
 * Tenants management view:
 *   - Super Admin (`platform_admin`): full lifecycle management of single-cluster
 *     Tenant CRDs — create, search/filter, inspect/edit admins, allowed resource &
 *     storage pools, aggregate quotas, suspend/resume, delete, and one-click jump
 *     into a tenant's Workspaces.
 *   - Tenant Admin (`tenant_admin`): read-only view of their own administered
 *     Tenant(s) with quick navigation to their Workspaces.
 *   - Regular User (`user`): clean access notice routing back to workloads.
 */

import { useEffect, useMemo, useState } from "react";
import { actKind, listFull } from "../api";
import { navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { ViewProps } from "../viewprops";
import { useI18n } from "../i18n";
import {
  Empty,
  Metric,
  Notice,
  Pill,
  SearchPill,
  SegmentedControl,
  ViewToolbar,
  phaseToneForObject,
  timeAgo,
} from "../ui";
import { RESOURCE_BY_ID, getPath, metaOf, phaseOf } from "../resources/definitions";
import { CreateDrawer } from "../resources/CreateDrawer";
import { InspectDrawer } from "../resources/InspectDrawer";
import { PlusIcon, RefreshIcon, RowGlyph } from "../icons";
import { notify } from "../toast";

type TenantFilter = "all" | "active" | "suspended";

export function TenantsView({ fleet, tenant, setTenant }: ViewProps) {
  const { t, tRole } = useI18n();
  const caps = fleet.capabilities;
  const primaryCluster = (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name ?? "";
  const tenantDef = RESOURCE_BY_ID["tenants"]!;

  const list = useAsync(
    () => (caps.canViewTenants && primaryCluster ? listFull(primaryCluster, "tenants") : Promise.resolve([])),
    [caps.canViewTenants, primaryCluster],
  );

  const [creating, setCreating] = useState(false);
  const [inspecting, setInspecting] = useState<Record<string, unknown> | null>(null);
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<TenantFilter>("all");
  const [selectedName, setSelectedName] = useState("");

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
    fleet.shell.setStatusText(
      `${caps.canManageTenants ? t("tenants.title") : t("tenants.myTitle")} · ${items.length}/${allItems.length} · ${primaryCluster || "—"}`,
    );
  }, [caps.canManageTenants, items.length, allItems.length, primaryCluster, fleet.shell, t]);

  if (!caps.canViewTenants) {
    return (
      <>
        <ViewToolbar title={t("tenants.title")} subtitle={t("tenants.noPermissionTitle")} fleet={fleet} />
        <div className="pane-scroll">
          <div className="pane-pad stack">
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
      </>
    );
  }

  const openTenantWorkspaces = (tenantName: string) => {
    setTenant(tenantName);
    notify(t("tenants.switchedToast", { name: tenantName }), "info");
    navigate({ view: "workspace", tenant: tenantName });
  };

  return (
    <>
      <ViewToolbar
        title={caps.canManageTenants ? t("tenants.title") : t("tenants.myTitle")}
        subtitle={
          caps.canManageTenants
            ? t("tenants.subtitle", { n: allItems.length })
            : t("tenants.readonlySub")
        }
        fleet={fleet}
        controls={
          <>
            <SearchPill
              value={search}
              onChange={setSearch}
              placeholder={t("tenants.search")}
              ariaLabel={t("tenants.search")}
            />
            <SegmentedControl<TenantFilter>
              value={filter}
              onChange={setFilter}
              ariaLabel={t("tenants.title")}
              options={[
                { id: "all", label: t("common.all") },
                { id: "active", label: t("common.active"), count: stats.active },
                { id: "suspended", label: t("common.suspended"), count: stats.suspended },
              ]}
            />
            <button
              type="button"
              className="icon-btn"
              disabled={list.pending}
              onClick={() => list.reload()}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={list.pending} />
            </button>
            {caps.canManageTenants && primaryCluster ? (
              <button
                type="button"
                className="btn primary pill-btn"
                onClick={() => setCreating(true)}
              >
                <PlusIcon />
                <span>{t("tenants.newBtn")}</span>
              </button>
            ) : null}
          </>
        }
      />

      <div className="pane-scroll">
        <div className="pane-pad stack" style={{ paddingBottom: 0 }}>
          <div className="grid metrics">
            <Metric label={t("tenants.metricTotal")} value={String(allItems.length)} />
            <Metric label={t("tenants.metricActive")} value={String(stats.active)} />
            <Metric label={t("tenants.metricSuspended")} value={String(stats.suspended)} />
            <Metric label={t("tenants.metricWorkspaces")} value={String(stats.workspaces)} />
          </div>
          {toggleSuspend.error ? (
            <Notice kind="error" message={errorLine(toggleSuspend.error)} />
          ) : null}
          {list.error ? (
            <Notice
              kind="warning"
              message={list.error.message}
              hint={list.error.hint ?? list.error.code}
            />
          ) : null}
        </div>

        <div className="mac-table-wrap" style={{ marginTop: 12 }}>
          {list.pending && !list.data ? (
            <div className="pane-pad stack">
              <div className="skeleton" style={{ width: "40%" }} />
              <div className="skeleton" style={{ width: "65%" }} />
            </div>
          ) : items.length === 0 ? (
            <div className="pane-pad">
              <Empty
                title={allItems.length > 0 ? t("tenants.emptyMatch") : t("tenants.emptyTitle")}
                body={allItems.length > 0 ? t("tenants.emptyMatchBody") : t("tenants.emptyBody")}
              />
            </div>
          ) : (
            <table className="mac-table">
              <thead>
                <tr>
                  <th>{t("common.name")}</th>
                  <th>{t("common.displayName")}</th>
                  <th>{t("tenants.colAdmins")}</th>
                  <th>{t("tenants.colPools")}</th>
                  <th>{t("tenants.colWorkspaces")}</th>
                  <th>{t("tenants.colGPUs")}</th>
                  <th>{t("tenants.colCohort")}</th>
                  <th>{t("common.status")}</th>
                  <th>{t("common.age")}</th>
                  <th style={{ textAlign: "right" }}>{t("common.actions")}</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => {
                  const m = metaOf(item);
                  const displayName = String(getPath(item, "spec.displayName") ?? "—");
                  const admins = getPath(item, "spec.admins");
                  const adminList = Array.isArray(admins) ? admins.map(String) : [];
                  const pools = getPath(item, "spec.allowedResourcePools");
                  const poolList = Array.isArray(pools) ? pools.map(String) : [];
                  const wsCount = Number(getPath(item, "status.workspaceCount") ?? 0);
                  const wsMax = Number(getPath(item, "spec.quota.maxWorkspaces") ?? 0);
                  const gpuAlloc = Number(getPath(item, "status.allocatedGPU") ?? 0);
                  const gpuMax = Number(getPath(item, "spec.quota.maxGPU") ?? 0);
                  const cohort = String(getPath(item, "status.cohort") ?? "—");
                  const suspended = getPath(item, "spec.suspend") === true;
                  const phase = phaseOf(item);
                  const isActiveScope = tenant === m.name;

                  return (
                    <tr
                      key={m.name}
                      className={selectedName === m.name || isActiveScope ? "is-selected" : undefined}
                      onClick={() => setSelectedName(m.name)}
                      onDoubleClick={() => setInspecting(item)}
                    >
                      <td>
                        <div className="name-cell">
                          <RowGlyph id="tenants" />
                          <button
                            type="button"
                            className="link-btn name"
                            onClick={(ev) => {
                              ev.stopPropagation();
                              openTenantWorkspaces(m.name);
                            }}
                          >
                            {m.name}
                          </button>
                          {isActiveScope ? <Pill label={t("common.active")} tone="live" /> : null}
                        </div>
                      </td>
                      <td className={displayName === "—" ? "cell-zero" : undefined}>{displayName}</td>
                      <td className={`mono ${adminList.length === 0 ? "cell-zero" : ""}`.trim()}>
                        {adminList.length > 0 ? adminList.join(", ") : "—"}
                      </td>
                      <td className={`mono ${poolList.length === 0 ? "cell-zero" : ""}`.trim()}>
                        {poolList.length > 0 ? poolList.join(", ") : t("common.all")}
                      </td>
                      <td className="mono">{wsMax > 0 ? `${wsCount}/${wsMax}` : String(wsCount)}</td>
                      <td className="mono">{gpuMax > 0 ? `${gpuAlloc}/${gpuMax}` : String(gpuAlloc)}</td>
                      <td className={`mono ${cohort === "—" ? "cell-zero" : ""}`.trim()}>{cohort}</td>
                      <td>
                        {suspended ? (
                          <Pill label={t("common.suspended")} tone="degraded" />
                        ) : phase ? (
                          <Pill label={phase} tone={phaseToneForObject(phase)} />
                        ) : (
                          <Pill label={t("common.active")} tone="ready" />
                        )}
                      </td>
                      <td className="mono muted">{timeAgo(m.creationTimestamp)}</td>
                      <td style={{ textAlign: "right" }} onClick={(ev) => ev.stopPropagation()}>
                        <div
                          className="row"
                          style={{ justifyContent: "flex-end", gap: 5, flexWrap: "nowrap" }}
                        >
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => openTenantWorkspaces(m.name)}
                          >
                            {t("tenants.viewWorkspaces")}
                          </button>
                          {caps.canManageTenants ? (
                            <button
                              type="button"
                              className="btn btn-sm"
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
                            className="btn btn-sm"
                            onClick={() => setInspecting(item)}
                          >
                            {caps.canManageTenants ? t("common.manage") : t("common.inspect")}
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          )}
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
    </>
  );
}
