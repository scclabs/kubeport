/**
 * Cluster resource monitor: full-width macOS-style resource management for
 * every Layer 1 KubePort CRD (all 31 kinds across compute, sandbox, catalog,
 * images, storage, tenancy, and gateway/metering).
 */

import { useEffect, useMemo, useState } from "react";
import {
  clusterOverview,
  execSandbox,
  listFull,
  releaseSandboxClaim,
  type Cluster,
  type ExecResult,
  type ProjectedObject,
} from "../api";
import { href } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet, ViewProps } from "../viewprops";
import {
  ClusterPill,
  Empty,
  Meter,
  Notice,
  Pill,
  SearchPill,
  SegmentedControl,
  ViewToolbar,
  phaseToneForObject,
  timeAgo,
} from "../ui";
import {
  findResource,
  findTabGroupForResource,
  getPath,
  metaOf,
  phaseOf,
  poolMetrics,
  type ResourceDef,
} from "../resources/definitions";
import { CreateDrawer } from "../resources/CreateDrawer";
import { InspectDrawer } from "../resources/InspectDrawer";
import { Builds, SyncAction, buildTarget, peersOf, type RegistryPeer } from "./ImageCenter";
import { RoutingQueuesPanel } from "./RoutingQueuesPanel";
import { CopyIcon, InfoIcon, PlusIcon, RefreshIcon, RowGlyph } from "../icons";
import { copyText } from "../toast";
import { canMutateResource, defaultClusterTab, isResourceTabVisible } from "../rbac";
import { useI18n, type MessageKey } from "../i18n";

type PhaseFilter = "all" | "active" | "pending" | "failed";
type SortDir = "asc" | "desc";

function classifyPhase(phase: string): Exclude<PhaseFilter, "all"> | "other" {
  const tone = phaseToneForObject(phase);
  if (tone === "ready") {
    return "active";
  }
  if (tone === "degraded") {
    return "pending";
  }
  if (tone === "failed") {
    return "failed";
  }
  return "other";
}

function isZeroish(val: string): boolean {
  const s = val.trim();
  return s === "" || s === "—" || s === "-" || s === "0" || s === "0/0" || s === "0.0";
}

export function ClusterView({ route, fleet, workspace }: ViewProps) {
  const cluster =
    fleet.clusters.find((c) => c.name === route.cluster) ??
    (fleet.version?.mode === "standalone" ? fleet.clusters[0] : undefined);

  if (!cluster) {
    return (
      <>
        <ViewToolbar
          title="Unknown cluster"
          subtitle="This cluster is not registered with the hub"
          fleet={fleet}
        />
        <div className="pane-scroll">
          <div className="pane-pad">
            <Notice
              kind="error"
              message={`No ManagedCluster named ${route.cluster ?? "—"}.`}
              hint="Run `kpctl cluster list` to see what is registered."
            />
            <div style={{ marginTop: 16 }}>
              <a className="btn" href={href({ view: "overview" })}>
                Back to fleet
              </a>
            </div>
          </div>
        </div>
      </>
    );
  }

  const def = findResource(route.tab ?? defaultClusterTab(fleet.capabilities));

  return (
    <ResourceManager
      key={`${cluster.name}:${def.id}`}
      cluster={cluster}
      def={def}
      workspace={workspace}
      fleet={fleet}
    />
  );
}

function ResourceManager({
  cluster,
  def,
  workspace,
  fleet,
}: {
  cluster: Cluster;
  def: ResourceDef;
  workspace: string;
  fleet: Fleet;
}) {
  const { t, tRes } = useI18n();
  const canMutate = canMutateResource(def, fleet.capabilities);
  const needsWorkspace = def.namespaced && !workspace && !fleet.capabilities.canViewAllScopes;
  const scope = def.namespaced ? workspace || undefined : undefined;
  const full = useAsync(
    () => (needsWorkspace ? Promise.resolve([]) : listFull(cluster.name, def.id, scope)),
    [cluster.name, def.id, scope, needsWorkspace],
  );
  const registries = useAsync(
    () => (def.id === "imagebuilds" ? listFull(cluster.name, "imageregistries") : Promise.resolve([])),
    [cluster.name, def.id],
  );

  const [creating, setCreating] = useState(false);
  const [inspecting, setInspecting] = useState<{
    object: Record<string, unknown>;
    tab: "overview" | "edit" | "logs";
  } | null>(null);
  const [debugging, setDebugging] = useState<{ name: string; ns: string } | null>(null);
  const [filter, setFilter] = useState("");
  const [phaseFilter, setPhaseFilter] = useState<PhaseFilter>("all");
  const [selectedKey, setSelectedKey] = useState<string>("");
  const [sortCol, setSortCol] = useState<string>("name");
  const [sortDir, setSortDir] = useState<SortDir>("asc");
  const [factsOpen, setFactsOpen] = useState(false);

  const changed = () => {
    full.reload();
    if (def.id === "imagebuilds") {
      registries.reload();
    }
    if (def.id === "workspaces" || def.id === "resourcepools") {
      fleet.reload();
    }
  };

  const peers = def.id === "imagebuilds" ? peersOf(registries.data) : [];
  const allItems = full.data ?? [];

  // Phase bucket counts for segmented control
  const phaseCounts = useMemo(() => {
    let active = 0;
    let pending = 0;
    let failed = 0;
    for (const item of allItems) {
      const bucket = classifyPhase(phaseOf(item));
      if (bucket === "active") active++;
      else if (bucket === "pending") pending++;
      else if (bucket === "failed") failed++;
    }
    return { active, pending, failed };
  }, [allItems]);

  const items = useMemo(() => {
    const q = filter.trim().toLowerCase();
    const filtered = allItems.filter((item) => {
      if (phaseFilter !== "all" && classifyPhase(phaseOf(item)) !== phaseFilter) {
        return false;
      }
      if (!q) {
        return true;
      }
      const m = metaOf(item);
      const p = phaseOf(item);
      if (
        m.name.toLowerCase().includes(q) ||
        (m.namespace ?? "").toLowerCase().includes(q) ||
        p.toLowerCase().includes(q)
      ) {
        return true;
      }
      return def.columns.some((col) => col.value(item).toLowerCase().includes(q));
    });

    const dir = sortDir === "asc" ? 1 : -1;
    return [...filtered].sort((a, b) => {
      const ma = metaOf(a);
      const mb = metaOf(b);
      if (sortCol === "name") {
        return ma.name.localeCompare(mb.name) * dir;
      }
      if (sortCol === "namespace") {
        return (ma.namespace ?? "").localeCompare(mb.namespace ?? "") * dir;
      }
      if (sortCol === "phase") {
        return phaseOf(a).localeCompare(phaseOf(b)) * dir;
      }
      if (sortCol === "age") {
        const ta = ma.creationTimestamp ? new Date(ma.creationTimestamp).getTime() : 0;
        const tb = mb.creationTimestamp ? new Date(mb.creationTimestamp).getTime() : 0;
        return (ta - tb) * dir;
      }
      const col = def.columns.find((c) => c.label === sortCol);
      if (col) {
        return col.value(a).localeCompare(col.value(b), undefined, { numeric: true }) * dir;
      }
      return 0;
    });
  }, [allItems, filter, phaseFilter, sortCol, sortDir, def.columns]);

  const scopeLabel = def.namespaced
    ? workspace
      ? t("cluster.scopeWs", { ws: workspace })
      : t("cluster.scopeAll")
    : t("cluster.scopeCluster");

  const resTitle = tRes(def.id, def.label);
  const tabGroup = findTabGroupForResource(def.id);
  const visibleGroupTabs = useMemo(
    () => (tabGroup ? tabGroup.tabs.filter((id) => isResourceTabVisible(id, fleet.capabilities)) : []),
    [tabGroup, fleet.capabilities],
  );
  const showSubTabs = visibleGroupTabs.length > 1;
  const pageTitle =
    showSubTabs && tabGroup ? t(`nav.group.${tabGroup.id}` as MessageKey) : resTitle;

  // Keep bottom status bar synced with current view's exact object count.
  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("cluster.statusShowing", { shown: items.length, total: allItems.length, label: resTitle })} · ${scopeLabel} · ${cluster.name}`,
    );
  }, [items.length, allItems.length, resTitle, scopeLabel, cluster.name, fleet.shell, t]);

  // Keyboard table navigation (`↑`/`↓` select row, `Enter` inspect, `Esc` close info popover).
  useEffect(() => {
    if (creating || inspecting || debugging) return;
    const onKey = (ev: KeyboardEvent) => {
      const tag = (ev.target as HTMLElement | null)?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
      if (ev.key === "Escape" && factsOpen) {
        setFactsOpen(false);
        return;
      }
      if (items.length === 0) return;
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        ev.preventDefault();
        const keys = items.map((o) => {
          const m = metaOf(o);
          return `${m.namespace ?? ""}/${m.name}`;
        });
        const curIdx = keys.indexOf(selectedKey);
        const nextIdx =
          ev.key === "ArrowDown"
            ? curIdx < 0
              ? 0
              : Math.min(keys.length - 1, curIdx + 1)
            : curIdx <= 0
              ? 0
              : curIdx - 1;
        setSelectedKey(keys[nextIdx] ?? "");
      } else if (ev.key === "Enter" && selectedKey) {
        const picked = items.find((o) => {
          const m = metaOf(o);
          return `${m.namespace ?? ""}/${m.name}` === selectedKey;
        });
        if (picked) {
          ev.preventDefault();
          setInspecting({ object: picked, tab: "overview" });
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [creating, inspecting, debugging, factsOpen, items, selectedKey]);

  const toggleSort = (colId: string) => {
    if (sortCol === colId) {
      setSortDir((d) => (d === "asc" ? "desc" : "asc"));
    } else {
      setSortCol(colId);
      setSortDir("asc");
    }
  };

  const hasInsetPanel =
    (def.id === "resourcepools" && (full.data?.length ?? 0) > 0) ||
    (def.id === "sandboxpools" && (full.data?.length ?? 0) > 0) ||
    (def.id === "rljobs" && (full.data?.length ?? 0) > 0) ||
    (def.id === "benchmarksuites" && (full.data?.length ?? 0) > 0) ||
    def.id === "queues" ||
    def.id === "imagebuilds";

  const subtitle = showSubTabs
    ? `${resTitle} · ${allItems.length} · ${scopeLabel}`
    : `${allItems.length} · ${scopeLabel}`;

  return (
    <>
      <ViewToolbar
        title={pageTitle}
        subtitle={subtitle}
        fleet={fleet}
        controls={
          <>
            <SearchPill
              value={filter}
              onChange={setFilter}
              placeholder={t("cluster.searchPlaceholder", { label: resTitle })}
              ariaLabel={t("cluster.searchPlaceholder", { label: resTitle })}
            />
            <SegmentedControl<PhaseFilter>
              value={phaseFilter}
              onChange={setPhaseFilter}
              ariaLabel={t("common.status")}
              options={[
                { id: "all", label: t("common.all") },
                { id: "active", label: t("common.active"), count: phaseCounts.active },
                { id: "pending", label: t("common.pending"), count: phaseCounts.pending },
                { id: "failed", label: t("common.failed"), count: phaseCounts.failed },
              ]}
            />
            <button
              type="button"
              className={`icon-btn ${factsOpen ? "active" : ""}`.trim()}
              onClick={() => setFactsOpen((v) => !v)}
              title={t("cluster.infoTip")}
              aria-label={t("cluster.infoTip")}
            >
              <InfoIcon />
            </button>
            <button
              type="button"
              className="icon-btn"
              disabled={full.pending}
              onClick={() => full.reload()}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshIcon spin={full.pending} />
            </button>
            {canMutate ? (
              <button
                type="button"
                className="btn primary pill-btn"
                disabled={needsWorkspace}
                onClick={() => setCreating(true)}
              >
                <PlusIcon />
                <span>{t("cluster.newResource", { kind: def.kind })}</span>
              </button>
            ) : (
              <Pill label={t("common.readOnly")} />
            )}
          </>
        }
      />

      {showSubTabs ? (
        <nav className="subtabs" role="tablist" aria-label={pageTitle}>
          {visibleGroupTabs.map((tabId) => {
            const active = tabId === def.id;
            return (
              <a
                key={tabId}
                role="tab"
                aria-selected={active}
                className={`subtab-item ${active ? "active" : ""}`.trim()}
                href={href({
                  view: "cluster",
                  cluster: cluster.name,
                  tab: tabId,
                  workspace: workspace || undefined,
                })}
              >
                {tRes(tabId, tabId)}
              </a>
            );
          })}
        </nav>
      ) : null}

      {factsOpen ? <ClusterInfoPopover cluster={cluster} onClose={() => setFactsOpen(false)} /> : null}

      <div className="pane-scroll">
        {needsWorkspace ? (
          <div className="pane-pad">
            <Empty title={t("cluster.wsRequiredTitle")} body={t("cluster.wsRequiredBody")} />
          </div>
        ) : (
          <>
            {hasInsetPanel ? (
              <div className="pane-inset-strip">
                {def.id === "resourcepools" ? <ResourcePoolPanel full={full.data} /> : null}
                {def.id === "queues" ? (
                  <RoutingQueuesPanel
                    fleet={fleet}
                    workspace={workspace}
                    defaultCluster={cluster.name}
                  />
                ) : null}
                {def.id === "sandboxpools" ? <PoolPanel full={full.data} /> : null}
                {def.id === "rljobs" ? <RoleTopology full={full.data} /> : null}
                {def.id === "benchmarksuites" ? <LadderPanel full={full.data} /> : null}
                {def.id === "imagebuilds" ? (
                  <Builds
                    cluster={cluster.name}
                    workspace={workspace}
                    registries={registries.data}
                    list={
                      full.data
                        ? {
                            total: full.data.length,
                            items: full.data.map((o) => ({
                              kind: "ImageBuild",
                              name: metaOf(o).name,
                              namespace: metaOf(o).namespace,
                              phase: phaseOf(o),
                              createdAt: metaOf(o).creationTimestamp,
                            })),
                          }
                        : undefined
                    }
                    onChanged={changed}
                  />
                ) : null}
              </div>
            ) : null}

            <div className="mac-table-wrap">
              <ResourceTable
                cluster={cluster.name}
                def={def}
                workspace={workspace}
                canMutate={canMutate}
                pending={full.pending && !full.data}
                error={full.error}
                items={items}
                totalCount={allItems.length}
                peers={peers}
                selectedKey={selectedKey}
                sortCol={sortCol}
                sortDir={sortDir}
                onSort={toggleSort}
                onSelect={setSelectedKey}
                onInspect={(object, tab) => setInspecting({ object, tab })}
                onDebug={(name, ns) => setDebugging({ name, ns })}
                onChanged={changed}
                onCreate={() => setCreating(true)}
                onClearFilters={() => {
                  setFilter("");
                  setPhaseFilter("all");
                }}
              />
            </div>
          </>
        )}
      </div>

      {creating && canMutate ? (
        <CreateDrawer
          cluster={cluster.name}
          def={def}
          workspace={workspace}
          workspaces={fleet.workspaces}
          onClose={() => setCreating(false)}
          onCreated={changed}
        />
      ) : null}

      {inspecting ? (
        <InspectDrawer
          cluster={cluster.name}
          def={def}
          object={inspecting.object}
          initialTab={inspecting.tab}
          workspace={workspace}
          readOnly={!canMutate}
          onClose={() => setInspecting(null)}
          onChanged={changed}
          onOpenSandboxDebug={(name, ns) => setDebugging({ name, ns })}
        />
      ) : null}

      {debugging ? (
        <SandboxDrawer
          cluster={cluster.name}
          workspace={debugging.ns || workspace}
          claim={debugging.name}
          onClose={() => setDebugging(null)}
          onChanged={changed}
        />
      ) : null}
    </>
  );
}

function SortHeader({
  id,
  label,
  sortCol,
  sortDir,
  onSort,
}: {
  id: string;
  label: string;
  sortCol: string;
  sortDir: SortDir;
  onSort: (id: string) => void;
}) {
  const active = sortCol === id;
  return (
    <th>
      <button
        type="button"
        className={`th-sort ${active ? "sorted" : ""}`.trim()}
        onClick={() => onSort(id)}
      >
        <span>{label}</span>
        {active ? <span className="th-chevron">{sortDir === "asc" ? "⌃" : "⌄"}</span> : null}
      </button>
    </th>
  );
}

function ResourceTable({
  cluster,
  def,
  workspace,
  canMutate,
  pending,
  error,
  items,
  totalCount,
  peers,
  selectedKey,
  sortCol,
  sortDir,
  onSort,
  onSelect,
  onInspect,
  onDebug,
  onChanged,
  onCreate,
  onClearFilters,
}: {
  cluster: string;
  def: ResourceDef;
  workspace: string;
  canMutate: boolean;
  pending: boolean;
  error: { code: string; message: string; hint?: string } | undefined;
  items: Array<Record<string, unknown>>;
  totalCount: number;
  peers: RegistryPeer[];
  selectedKey: string;
  sortCol: string;
  sortDir: SortDir;
  onSort: (col: string) => void;
  onSelect: (key: string) => void;
  onInspect: (obj: Record<string, unknown>, tab: "overview" | "edit" | "logs") => void;
  onDebug: (name: string, ns: string) => void;
  onChanged: () => void;
  onCreate: () => void;
  onClearFilters: () => void;
}) {
  const { t, tRes } = useI18n();
  const resTitle = tRes(def.id, def.label);
  if (pending) {
    return (
      <div className="pane-pad">
        <div className="stack">
          <div className="skeleton" style={{ width: "35%" }} />
          <div className="skeleton" style={{ width: "60%" }} />
          <div className="skeleton" style={{ width: "50%" }} />
        </div>
      </div>
    );
  }
  if (error) {
    return (
      <div className="pane-pad">
        <Notice
          kind="error"
          message={
            error.code === "FORBIDDEN"
              ? `Your identity may not list ${resTitle} here.`
              : `Could not list ${resTitle}.`
          }
          hint={error.hint ?? error.message}
        />
      </div>
    );
  }
  if (items.length === 0) {
    return (
      <div className="pane-pad">
        <Empty
          title={
            totalCount > 0
              ? t("cluster.emptyMatch", { label: resTitle })
              : t("cluster.emptyTitle", { label: resTitle })
          }
          body={
            totalCount > 0
              ? t("tenants.emptyMatchBody")
              : def.namespaced && workspace
                ? t("cluster.emptyScopeHint", { ws: workspace })
                : canMutate
                  ? t("cluster.emptyClusterHint")
                  : undefined
          }
          action={
            totalCount > 0 ? (
              <button className="btn" onClick={onClearFilters}>
                {t("common.clear")}
              </button>
            ) : canMutate ? (
              <button className="btn primary pill-btn" onClick={onCreate}>
                <PlusIcon />
                <span>{t("cluster.newResource", { kind: def.kind })}</span>
              </button>
            ) : undefined
          }
        />
      </div>
    );
  }

  return (
    <table className="mac-table">
      <thead>
        <tr>
          <SortHeader id="name" label={t("common.name")} sortCol={sortCol} sortDir={sortDir} onSort={onSort} />
          {def.namespaced ? (
            <SortHeader
              id="namespace"
              label={t("common.namespace")}
              sortCol={sortCol}
              sortDir={sortDir}
              onSort={onSort}
            />
          ) : null}
          {def.columns.map((col) => (
            <SortHeader
              key={col.label}
              id={col.label}
              label={col.label}
              sortCol={sortCol}
              sortDir={sortDir}
              onSort={onSort}
            />
          ))}
          <SortHeader id="phase" label={t("common.status")} sortCol={sortCol} sortDir={sortDir} onSort={onSort} />
          <SortHeader id="age" label={t("common.age")} sortCol={sortCol} sortDir={sortDir} onSort={onSort} />
          <th style={{ textAlign: "right" }}>{t("common.actions")}</th>
        </tr>
      </thead>
      <tbody>
        {items.map((o) => {
          const m = metaOf(o);
          const rowKey = `${m.namespace ?? ""}/${m.name}`;
          const phase = phaseOf(o);
          const objNs = def.namespaced ? m.namespace || workspace || "" : "";
          const targetImg =
            def.id === "imagebuilds"
              ? buildTarget({ ...o, kind: "ImageBuild", name: m.name } as ProjectedObject)
              : "";
          const isSelected = selectedKey === rowKey;
          return (
            <tr
              key={rowKey}
              className={isSelected ? "is-selected" : undefined}
              onClick={() => onSelect(rowKey)}
              onDoubleClick={() => onInspect(o, "overview")}
            >
              <td>
                <div className="name-cell">
                  <RowGlyph id={def.id} />
                  <button
                    type="button"
                    className="link-btn name"
                    onClick={(ev) => {
                      ev.stopPropagation();
                      onSelect(rowKey);
                      onInspect(o, "overview");
                    }}
                    title={`${t("common.manage")} ${m.name}`}
                  >
                    {m.name}
                  </button>
                  <button
                    type="button"
                    className="row-copy-btn"
                    title={`${t("common.copy")} "${m.name}"`}
                    aria-label={`${t("common.copy")} ${m.name}`}
                    onClick={(ev) => {
                      ev.stopPropagation();
                      void copyText(m.name, `${t("common.copy")}: "${m.name}"`);
                    }}
                  >
                    <CopyIcon />
                  </button>
                </div>
              </td>
              {def.namespaced ? (
                <td className={`mono ${m.namespace ? "muted" : "cell-zero"}`.trim()}>
                  {m.namespace || "—"}
                </td>
              ) : null}
              {def.columns.map((col) => {
                const raw = col.value(o);
                const zero = isZeroish(raw);
                return (
                  <td
                    key={col.label}
                    className={`${col.mono ? "mono" : ""} ${zero ? "cell-zero" : ""}`.trim()}
                  >
                    <span className="cell-clip" title={raw}>
                      {raw}
                    </span>
                  </td>
                );
              })}
              <td>
                {phase ? (
                  <Pill label={phase} tone={phaseToneForObject(phase)} />
                ) : (
                  <span className="cell-zero">—</span>
                )}
              </td>
              <td className="mono muted">{timeAgo(m.creationTimestamp)}</td>
              <td style={{ textAlign: "right" }} onClick={(ev) => ev.stopPropagation()}>
                <div className="row" style={{ justifyContent: "flex-end", gap: 5, flexWrap: "nowrap" }}>
                  {def.hasSandboxDebug ? (
                    <button
                      className="btn btn-sm"
                      title={`Run commands in ${m.name}`}
                      onClick={() => onDebug(m.name, objNs)}
                    >
                      {t("common.debug")}
                    </button>
                  ) : null}
                  {def.hasLogs ? (
                    <button
                      className="btn btn-sm"
                      title={`View pod logs for ${m.name}`}
                      onClick={() => onInspect(o, "logs")}
                    >
                      {t("common.logs")}
                    </button>
                  ) : null}
                  {def.id === "imagebuilds" && targetImg && peers.length > 0 ? (
                    <SyncAction
                      cluster={cluster}
                      workspace={objNs}
                      targetImage={targetImg}
                      peers={peers}
                      onChanged={onChanged}
                    />
                  ) : null}
                  <button
                    className="btn btn-sm"
                    title={`${t("common.manage")} ${m.name}`}
                    onClick={() => onInspect(o, "overview")}
                  >
                    {t("common.manage")}
                  </button>
                </div>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

/** ClusterInfoPopover displays connection & pod facts without stealing table width. */
function ClusterInfoPopover({ cluster, onClose }: { cluster: Cluster; onClose: () => void }) {
  const overview = useAsync(() => clusterOverview(cluster.name), [cluster.name]);
  const caps = cluster.enabledCapabilities ?? [];
  const agentStatus =
    cluster.connectMode === "Tunnel"
      ? cluster.agentConnected
        ? cluster.agentSilent
          ? "connected (silent)"
          : "connected"
        : "disconnected"
      : cluster.connectMode === "Local"
        ? "local"
        : "direct";
  const rows: Array<[string, string]> = [
    ["Cluster", cluster.name],
    ["Mode", cluster.connectMode],
    ["Phase", cluster.phase || "Unknown"],
    ["Kubernetes", cluster.kubernetesVersion || "—"],
    ["Region", cluster.region || "—"],
    ["Agent", agentStatus],
  ];

  return (
    <div className="popover-card" role="dialog" aria-label="Cluster connection info">
      <div className="spread" style={{ marginBottom: 10 }}>
        <div>
          <div style={{ fontWeight: 600, fontSize: 13.5 }}>{cluster.displayName || cluster.name}</div>
          <div className="muted" style={{ fontSize: 11 }}>
            Cluster connection & capacity
          </div>
        </div>
        <div className="row" style={{ gap: 6 }}>
          <ClusterPill cluster={cluster} />
          <button type="button" className="btn btn-sm" onClick={onClose}>
            Done
          </button>
        </div>
      </div>

      {rows.map(([k, v]) => (
        <div
          key={k}
          className="spread"
          style={{ padding: "5px 0", borderBottom: "1px solid var(--hairline-soft)", fontSize: 12 }}
        >
          <span className="muted">{k}</span>
          <span className="mono">{v}</span>
        </div>
      ))}

      <div style={{ marginTop: 10 }}>
        {overview.pending && !overview.data ? (
          <div className="skeleton" style={{ width: "60%" }} />
        ) : overview.data?.pods ? (
          <Meter
            label="Running pods"
            used={overview.data.pods.running}
            total={overview.data.pods.total}
          />
        ) : null}
      </div>

      {caps.length > 0 ? (
        <div className="row" style={{ marginTop: 10, gap: 5 }}>
          {caps.map((cap) => (
            <Pill key={cap} label={cap} />
          ))}
        </div>
      ) : null}
    </div>
  );
}

/** GPU, node capacity, and discrete startable flavor strip above the ResourcePools table. */
function ResourcePoolPanel({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const { locale } = useI18n();
  const pools = full ?? [];
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(240px, 1fr))", gap: 12 }}>
      {pools.map((p) => {
        const m = metaOf(p);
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
          <div key={m.name} className="card" style={{ padding: "12px 14px" }}>
            <div className="spread" style={{ marginBottom: 4 }}>
              <span className="name" style={{ fontWeight: 600 }}>
                {m.name}
              </span>
              <div className="row" style={{ gap: 4 }}>
                {mode ? <Pill label={mode} /> : null}
                {rdma ? <Pill label="RDMA" tone="ready" /> : null}
                <span className="mono muted" style={{ fontSize: 11 }}>
                  {pm.totalNodes > 0
                    ? `${pm.totalNodes} ${locale === "zh" ? "节点" : "nodes"}`
                    : disp}
                </span>
              </div>
            </div>
            {pm.totalGPU > 0 ? (
              <Meter
                label={
                  locale === "zh"
                    ? `GPU 已分配（空闲 ${pm.freeGPU}）`
                    : `GPUs used (${pm.freeGPU} free)`
                }
                used={pm.allocatedGPU}
                total={pm.totalGPU}
              />
            ) : (
              <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
                CPU-only · {disp}
              </div>
            )}
            {slots.length > 0 ? (
              <div className="flavor-chips">
                {slots.slice(0, 5).map(([flavor, count]) => (
                  <span key={flavor} className="flavor-chip mono">
                    {flavor} × {count}
                  </span>
                ))}
              </div>
            ) : null}
          </div>
        );
      })}
    </div>
  );
}

/** PoolPanel is the sandbox hot-pool readout. */
function PoolPanel({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const pools = (full ?? []) as Array<{
    metadata?: { name?: string; namespace?: string };
    status?: { phase?: string; warm?: number; claimed?: number; total?: number; claimsPerSecond?: string };
  }>;
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(240px, 1fr))", gap: 12 }}>
      {pools.map((p) => {
        const name = p.metadata?.name ?? "—";
        const st = p.status ?? {};
        const warm = st.warm ?? 0;
        const total = st.total ?? 0;
        return (
          <div key={`${p.metadata?.namespace ?? ""}/${name}`} className="card" style={{ padding: "10px 13px" }}>
            <div className="spread">
              <span className="name" style={{ fontWeight: 600 }}>
                {name}
              </span>
              <span className="mono muted" style={{ fontSize: 11 }}>
                {st.phase ?? "—"}
                {st.claimsPerSecond ? ` · ${st.claimsPerSecond}/s` : ""}
              </span>
            </div>
            <Meter label="warm / total" used={warm} total={total} />
            <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
              warm {warm} · claimed {st.claimed ?? 0} · total {total}
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** RoleTopology draws an RLJob as the three roles it is: rollout, environment and trainer. */
function RoleTopology({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const jobs = (full ?? []) as Array<{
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
  }>;
  if (jobs.length === 0) {
    return null;
  }
  const role = (label: string, ready: boolean | undefined, present: boolean, count?: number) =>
    present ? (
      <Pill
        label={`${label} ${count ? `${count}× ` : ""}${ready ? "ready" : "starting"}`}
        tone={ready ? "ready" : "degraded"}
      />
    ) : null;
  return (
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(280px, 1fr))", gap: 12 }}>
      {jobs.map((j) => {
        const name = j.metadata?.name ?? "—";
        const st = j.status ?? {};
        const step = st.step ?? 0;
        const total = st.totalSteps ?? 0;
        return (
          <div key={`${j.metadata?.namespace ?? ""}/${name}`} className="card" style={{ padding: "10px 13px" }}>
            <div className="spread" style={{ marginBottom: 8 }}>
              <span className="name" style={{ fontWeight: 600 }}>
                {name}
              </span>
              <span className="mono muted" style={{ fontSize: 11 }}>
                {st.phase ?? "—"}
              </span>
            </div>
            <div className="row" style={{ gap: 5 }}>
              {role("rollout", st.rolloutReady, Boolean(j.spec?.rollout), j.spec?.rollout?.replicas)}
              {role("env", st.envReady, Boolean(j.spec?.environment), j.spec?.environment?.concurrency)}
              {role("trainer", st.trainerReady, Boolean(j.spec?.trainer), j.spec?.trainer?.nodes)}
            </div>
            {total > 0 ? <Meter label="optimization step" used={step} total={total} /> : null}
            <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
              weights synced {timeAgo(st.lastWeightSyncTime)}
              {st.latestCheckpoint ? ` · ${st.latestCheckpoint}` : ""}
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** LadderPanel draws a BenchmarkSuite as the sweep it is. */
function LadderPanel({ full }: { full: Array<Record<string, unknown>> | undefined }) {
  const suites = (full ?? []) as Array<{
    metadata?: { name?: string; namespace?: string };
    spec?: { pattern?: string; ladder?: number[]; rdma?: boolean };
    status?: { phase?: string; currentStep?: number; bestThroughput?: string; results?: unknown[] };
  }>;
  if (suites.length === 0) {
    return null;
  }
  return (
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))", gap: 12 }}>
      {suites.map((s) => {
        const name = s.metadata?.name ?? "—";
        const st = s.status ?? {};
        const ladder = s.spec?.ladder ?? [];
        const at = st.currentStep ?? 0;
        return (
          <div key={`${s.metadata?.namespace ?? ""}/${name}`} className="card" style={{ padding: "10px 13px" }}>
            <div className="spread">
              <span className="name" style={{ fontWeight: 600 }}>
                {name}
              </span>
              <span className="mono muted" style={{ fontSize: 11 }}>
                {s.spec?.pattern ?? "—"} · {st.phase ?? "—"}
              </span>
            </div>
            {ladder.length > 0 ? <Meter label="ladder step" used={at} total={ladder.length} /> : null}
            <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
              {ladder.length > 0 ? `at ${ladder[Math.min(at, ladder.length - 1)] ?? "—"} workers` : "no ladder"}
              {st.bestThroughput ? ` · best ${st.bestThroughput}` : ""}
            </div>
          </div>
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
  podName?: string;
}

function detailOf(full: Array<Record<string, unknown>> | undefined, name: string): ClaimDetail {
  const found = (full ?? []).find((obj) => (obj.metadata as { name?: string } | undefined)?.name === name);
  if (!found) {
    return {};
  }
  const spec = (found.spec ?? {}) as { pool?: string };
  const status = (found.status ?? {}) as ClaimDetail;
  return { pool: spec.pool, ...status };
}

/** SandboxDrawer is the sandbox debug control (`POST …/{claim}:exec` + `:release`). */
function SandboxDrawer({
  cluster,
  workspace,
  claim,
  onClose,
  onChanged,
}: {
  cluster: string;
  workspace: string;
  claim: string;
  onClose: () => void;
  onChanged: () => void;
}) {
  const name = claim;
  const [command, setCommand] = useState("echo hello from $(hostname)");
  const [container, setContainer] = useState("");
  const [commands, setCommands] = useState<string[]>([]);
  const [formError, setFormError] = useState("");
  const detail = useAsync(
    () => (workspace ? listFull(cluster, "sandboxclaims", workspace) : Promise.resolve([])),
    [cluster, workspace],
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
          (inner.startsWith("'") && inner.endsWith("'")) || (inner.startsWith('"') && inner.endsWith('"'))
            ? inner.slice(1, -1)
            : inner;
        argv = ["sh", "-c", unwrapped];
      } else if (/[|&;<>()$`'"\\]/.test(trimmed)) {
        argv = ["sh", "-c", trimmed];
      } else {
        argv = trimmed.split(/\s+/);
      }
      return execSandbox(cluster, name, argv, workspace || undefined, container.trim() || undefined);
    },
    (result) => {
      setCommands((prev) => [...prev, formatExchange(command.trim(), result)]);
      detail.reload();
    },
  );

  const release = useMutation(
    () => releaseSandboxClaim(cluster, name, workspace || undefined),
    () => {
      onChanged();
      onClose();
    },
  );

  const submit = () => {
    if (!workspace) {
      setFormError("select a workspace in the sidebar: the hub resolves the sandbox in that namespace");
      return;
    }
    if (!command.trim()) {
      setFormError("enter a command to run");
      return;
    }
    setFormError("");
    run.run(`ran on ${name}`, undefined);
  };

  const released = (info.phase ?? "").toLowerCase() === "released";
  const output = commands.join("\n\n");

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <aside
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-label={`Sandbox ${name}`}
        onClick={(ev) => ev.stopPropagation()}
      >
        <header className="drawer-head">
          <div>
            <div className="eyebrow">sandbox · debug · {workspace || "—"}</div>
            <h2 className="mono">{name}</h2>
            <div className="card-meta">
              pool {info.pool || "—"} · sandbox {info.sandboxName || "—"}
              {info.expiresAt ? ` · expires ${info.expiresAt}` : ""}
            </div>
          </div>
          <div className="row">
            {info.phase ? <Pill label={info.phase} tone={phaseToneForObject(info.phase)} /> : null}
            <button className="btn" onClick={onClose} aria-label="Close sandbox debug">
              Close
            </button>
          </div>
        </header>

        <div className="drawer-body">
          <div className="field">
            <label htmlFor="sandbox-command">Run a command</label>
            <div className="row">
              <input
                id="sandbox-command"
                type="text"
                value={command}
                spellCheck={false}
                autoComplete="off"
                disabled={run.pending || released}
                style={{ flex: "1 1 240px" }}
                onChange={(ev) => setCommand(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    submit();
                  }
                }}
              />
              <button className="btn primary" disabled={run.pending || released} onClick={submit}>
                {run.pending ? "Running…" : "Exec"}
              </button>
            </div>
            <div className="row">
              <input
                type="text"
                aria-label="Container (optional)"
                placeholder="container (optional)"
                value={container}
                spellCheck={false}
                disabled={run.pending || released}
                style={{ flex: "1 1 200px" }}
                onChange={(ev) => setContainer(ev.target.value)}
              />
              <button
                className="btn"
                disabled={run.pending || released}
                onClick={() => {
                  if (!workspace) {
                    setFormError("select a workspace first: release needs the claim's namespace");
                    return;
                  }
                  setFormError("");
                  release.run(`released ${name}`, undefined);
                }}
                title="Return this claim's sandbox to its pool now"
              >
                {release.pending ? "Releasing…" : "Release"}
              </button>
            </div>
            <p className="mono muted" style={{ margin: "4px 0 0" }}>
              One command per call; stdout, stderr and the exit code come back separately.
            </p>
          </div>

          {formError ? (
            <div className="mono" style={{ color: "var(--warning-deep)" }}>
              {formError}
            </div>
          ) : null}
          {run.error ? (
            <Notice
              kind="error"
              message={run.error.code === "NOT_BOUND" ? "The claim has no sandbox yet." : "The command did not run."}
              hint={errorLine(run.error)}
            />
          ) : null}
          {release.error ? <Notice kind="error" message="Release failed." hint={errorLine(release.error)} /> : null}
          {released ? <Pill label="released · commands disabled" tone="degraded" /> : null}

          <div>
            <div className="eyebrow" style={{ marginBottom: 6 }}>
              output
            </div>
            <pre
              className="terminal-screen mono"
              style={{ margin: 0, whiteSpace: "pre-wrap", wordBreak: "break-word", overflow: "auto", maxHeight: 360 }}
            >
              {output || (
                <span className="muted">
                  Nothing run yet. `echo hello` is the safe first command: it proves exec reaches the pod without
                  assuming anything about the image.
                </span>
              )}
            </pre>
            {commands.length > 0 ? (
              <button className="btn" style={{ marginTop: 8 }} onClick={() => setCommands([])}>
                Clear
              </button>
            ) : null}
          </div>
        </div>
      </aside>
    </div>
  );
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
