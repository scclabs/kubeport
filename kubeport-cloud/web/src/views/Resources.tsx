/**
 * Volcengine Machine Learning Platform (MLP) Resource List & Management View
 * for KubePort Kubernetes resources:
 *   - Clean Volcengine PageHeader (`18px` title + scope pill + right-side Cluster/CLI links)
 *   - Arco Card Sub-Tabs (`border-top: 2px solid #1664ff` on active tab) for grouped domains
 *   - ActionFilterBar: left `+ 创建...` primary button + inline divider status tabs,
 *     right `[名称 ▾ | 输入…以搜索 🔍]` composite search + square `#f6f8fa` refresh button
 *   - Volcengine Arco Data Table with persistent `<thead>`, two-line clickable blue name/ID
 *     cells, `StatusBadge`, sticky-right `#1664ff` text action links, `EMPTY` guide box,
 *     and client-side pagination (`10 / 20 / 50 条/页`).
 */

import { useEffect, useMemo, useState } from "react";
import {
  actKind,
  cancelPoolOrder,
  createPoolOrder,
  describe,
  execSandbox,
  fetchFull,
  listFleetKind,
  listFleetResourcePools,
  listFull,
  listPoolOrders,
  listSpecPrices,
  newIdempotencyKey,
  quotePoolOrder,
  releaseSandboxClaim,
  renewPoolOrder,
  type ExecResult,
  type PoolOrderQuote,
  type PoolOrderRequest,
  type ProjectedObject,
  type ResourcePoolOrder,
  type SpecPrice,
} from "../api";
import { href, navigate } from "../router";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet, ViewProps } from "../viewprops";
import {
  ActionFilterBar,
  CardSubTabs,
  CompositeSearch,
  Empty,
  InlineFilterTabs,
  Meter,
  Notice,
  PageHeader,
  Pill,
  StatusBadge,
  TablePagination,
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
import { ResourceCreatePage } from "../resources/ResourceCreatePage";
import { ResourceDetailPage } from "../resources/ResourceDetailPage";
import { ResourcePoolCreatePage } from "../resources/ResourcePoolCreatePage";
import { isFullPageWorkload, WorkloadCreatePage } from "../resources/WorkloadCreatePage";
import { Builds, SyncAction, buildTarget, peersOf, type RegistryPeer } from "./ImageCenter";
import { CloseIcon, CopyIcon, DocBookIcon, PlusIcon, SortArrowsIcon } from "../icons";
import { copyText, notify } from "../toast";
import { canMutateResource, defaultClusterTab, isResourceTabVisible } from "../rbac";
import { useI18n, type MessageKey } from "../i18n";
import { translateActionLabel, translateColumnLabel } from "../fieldLabels";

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

export function ResourceView({ route, fleet, workspace }: ViewProps) {
  const def = findResource(route.tab ?? defaultClusterTab(fleet.capabilities));

  return (
    <ResourceManager
      key={def.id}
      def={def}
      inspectName={route.inspect}
      routeCluster={route.cluster}
      routeAction={route.action}
      workspace={workspace}
      fleet={fleet}
    />
  );
}

interface RowClusterMeta {
  cluster: string;
  region?: string;
  displayName?: string;
}

function ResourceManager({
  def,
  inspectName,
  routeCluster,
  routeAction,
  workspace,
  fleet,
}: {
  def: ResourceDef;
  inspectName?: string;
  routeCluster?: string;
  routeAction?: string;
  workspace: string;
  fleet: Fleet;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const isPoolView = def.id === "resourcepools";
  const canMutate = canMutateResource(def, fleet.capabilities, workspace, fleet.whoami?.workspaceRoles);
  const needsWorkspace = def.namespaced && !workspace && !fleet.capabilities.canViewAllScopes;
  const scope = def.namespaced ? workspace || undefined : undefined;

  const [clusterFilter, setClusterFilter] = useState<string>(() => routeCluster ?? "");

  const fleetList = useAsync(
    () =>
      needsWorkspace
        ? Promise.resolve(null)
        : isPoolView
          ? listFleetResourcePools({
              cluster: clusterFilter || undefined,
              workspace: scope,
            })
          : listFleetKind(def.id, {
              cluster: clusterFilter || undefined,
              workspace: scope,
            }),
    [def.id, isPoolView, clusterFilter, scope, needsWorkspace],
  );
  const registries = useAsync(
    () => (def.id === "imagebuilds" ? listFleetKind("imageregistries") : Promise.resolve(null)),
    [def.id],
  );
  const poolOrders = useAsync(
    () =>
      isPoolView && workspace
        ? listPoolOrders(workspace).catch(() => ({ items: [] as ResourcePoolOrder[], total: 0 }))
        : Promise.resolve({ items: [] as ResourcePoolOrder[], total: 0 }),
    [isPoolView, workspace],
  );
  const specPrices = useAsync(
    () =>
      isPoolView
        ? listSpecPrices().catch(() => ({ items: [] as SpecPrice[], total: 0 }))
        : Promise.resolve({ items: [] as SpecPrice[], total: 0 }),
    [isPoolView],
  );

  const [purchaseOpen, setPurchaseOpen] = useState(false);
  const [creating, setCreating] = useState(() => routeAction === "create" && canMutate);
  const [inspecting, setInspecting] = useState<{
    object: Record<string, unknown>;
    tab: "overview" | "edit" | "logs";
    cluster?: string;
  } | null>(null);
  const [debugging, setDebugging] = useState<{ name: string; ns: string; cluster?: string } | null>(null);
  const [filter, setFilter] = useState("");
  const [phaseFilter, setPhaseFilter] = useState<PhaseFilter>("all");
  const [selectedKey, setSelectedKey] = useState<string>("");
  const [sortCol, setSortCol] = useState<string>("name");
  const [sortDir, setSortDir] = useState<SortDir>("asc");
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  useEffect(() => {
    if (routeCluster !== undefined) {
      setClusterFilter(routeCluster);
    }
  }, [routeCluster]);

  useEffect(() => {
    if (routeAction === "create" && canMutate) {
      setCreating(true);
    }
  }, [routeAction, canMutate]);

  const changed = () => {
    fleetList.reload();
    if (isPoolView) {
      poolOrders.reload();
    }
    if (def.id === "imagebuilds") {
      registries.reload();
    }
    if (def.id === "workspaces" || isPoolView) {
      fleet.reload();
    }
  };

  useEffect(() => {
    if (!inspectName || needsWorkspace) return;
    let live = true;
    const matched = !routeCluster
      ? (fleetList.data?.items ?? []).find((it) => {
          const m = metaOf(it.object);
          return (
            m.name === inspectName &&
            (!workspace || !def.namespaced || !m.namespace || m.namespace === workspace)
          );
        })
      : undefined;
    const cl = routeCluster || matched?.cluster || undefined;
    if (!cl && (fleet.clusters?.length ?? 0) > 1 && fleetList.pending) {
      return;
    }
    void fetchFull(def.id, inspectName, def.namespaced ? workspace || undefined : undefined, cl)
      .then((object) => {
        if (live) {
          setInspecting({ object, tab: "overview", cluster: cl });
        }
      })
      .catch(() => {
        /* ignore deep-link miss; table remains visible */
      });
    return () => {
      live = false;
    };
  }, [
    def.id,
    def.namespaced,
    inspectName,
    workspace,
    needsWorkspace,
    routeCluster,
    fleet.clusters?.length,
    fleetList.data,
    fleetList.pending,
  ]);

  const peersByCluster = useMemo(() => {
    const grouped = new Map<string, Array<Record<string, unknown>>>();
    for (const item of registries.data?.items ?? []) {
      const list = grouped.get(item.cluster) ?? [];
      list.push(item.object);
      grouped.set(item.cluster, list);
    }
    const out = new Map<string, RegistryPeer[]>();
    for (const [cl, objs] of grouped.entries()) {
      out.set(cl, peersOf(objs));
    }
    return out;
  }, [registries.data]);

  const allPeers = useMemo(
    () =>
      def.id === "imagebuilds"
        ? peersOf((registries.data?.items ?? []).map((x) => x.object))
        : [],
    [def.id, registries.data],
  );

  const clusterLookup = useMemo(() => {
    const m = new WeakMap<Record<string, unknown>, RowClusterMeta>();
    for (const item of fleetList.data?.items ?? []) {
      m.set(item.object, {
        cluster: item.cluster,
        region: item.region,
        displayName: item.clusterDisplayName,
      });
    }
    return m;
  }, [fleetList.data]);

  const allItems = useMemo(
    () => (fleetList.data?.items ?? []).map((it) => it.object),
    [fleetList.data],
  );
  const listPending = fleetList.pending && !fleetList.data;
  const listRefreshing = fleetList.pending;
  const listError = fleetList.error;
  const fleetErrors = fleetList.data?.errors;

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
      const cm = clusterLookup.get(item);
      if (
        m.name.toLowerCase().includes(q) ||
        (m.namespace ?? "").toLowerCase().includes(q) ||
        p.toLowerCase().includes(q) ||
        (cm?.cluster ?? "").toLowerCase().includes(q) ||
        (cm?.region ?? "").toLowerCase().includes(q)
      ) {
        return true;
      }
      return def.columns.some((col) => col.value(item).toLowerCase().includes(q));
    });

    const dir = sortDir === "asc" ? 1 : -1;
    return [...filtered].sort((a, b) => {
      const ma = metaOf(a);
      const mb = metaOf(b);
      if (sortCol === "cluster") {
        const ca = clusterLookup.get(a)?.cluster ?? "";
        const cb = clusterLookup.get(b)?.cluster ?? "";
        return ca.localeCompare(cb) * dir;
      }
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
  }, [allItems, filter, phaseFilter, sortCol, sortDir, def.columns, clusterLookup]);

  // Reset to page 1 when search or status filter changes
  useEffect(() => {
    setPage(1);
  }, [filter, phaseFilter, clusterFilter]);

  const pagedItems = useMemo(() => {
    const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
    const safe = Math.min(Math.max(1, page), totalPages);
    return items.slice((safe - 1) * pageSize, safe * pageSize);
  }, [items, page, pageSize]);

  const clusterScopePart = clusterFilter
    ? `${zh ? "集群" : "Cluster"}: ${clusterFilter}`
    : (fleet.clusters?.length ?? 0) > 1
      ? zh
        ? `全部集群 (${fleet.clusters?.length ?? 0})`
        : `All Clusters (${fleet.clusters?.length ?? 0})`
      : "";
  const wsScopePart = def.namespaced
    ? workspace
      ? t("cluster.scopeWs", { ws: workspace })
      : t("cluster.scopeAll")
    : isPoolView
      ? ""
      : t("cluster.scopeCluster");
  const scopeLabel = [clusterScopePart, wsScopePart].filter(Boolean).join(" · ") || t("cluster.scopeCluster");

  const resTitle = tRes(def.id, def.label);
  const tabGroup = findTabGroupForResource(def.id);
  const visibleGroupTabs = useMemo(
    () => (tabGroup ? tabGroup.tabs.filter((id) => isResourceTabVisible(id, fleet.capabilities)) : []),
    [tabGroup, fleet.capabilities],
  );
  const showSubTabs = visibleGroupTabs.length > 1;
  const pageTitle =
    showSubTabs && tabGroup ? t(`nav.group.${tabGroup.id}` as MessageKey) : resTitle;

  useEffect(() => {
    fleet.shell.setStatusText(
      `${t("cluster.statusShowing", { shown: items.length, total: allItems.length, label: resTitle })} · ${scopeLabel}`,
    );
  }, [items.length, allItems.length, resTitle, scopeLabel, fleet.shell, t]);

  // Keyboard table navigation (`↑`/`↓` select row, `Enter` inspect).
  useEffect(() => {
    if (creating || inspecting || debugging) return;
    const onKey = (ev: KeyboardEvent) => {
      const tag = (ev.target as HTMLElement | null)?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
      if (pagedItems.length === 0) return;
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
        ev.preventDefault();
        const keys = pagedItems.map((o) => {
          const m = metaOf(o);
          const cm = clusterLookup.get(o)?.cluster ?? "";
          return `${cm}/${m.namespace ?? ""}/${m.name}`;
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
        const picked = pagedItems.find((o) => {
          const m = metaOf(o);
          const cm = clusterLookup.get(o)?.cluster ?? "";
          return `${cm}/${m.namespace ?? ""}/${m.name}` === selectedKey;
        });
        if (picked) {
          ev.preventDefault();
          setInspecting({
            object: picked,
            tab: "overview",
            cluster: clusterLookup.get(picked)?.cluster,
          });
        }
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [creating, inspecting, debugging, pagedItems, selectedKey, clusterLookup]);

  const toggleSort = (colId: string) => {
    if (sortCol === colId) {
      setSortDir((d) => (d === "asc" ? "desc" : "asc"));
    } else {
      setSortCol(colId);
      setSortDir("asc");
    }
  };

  const showClusterColumn =
    (fleet.clusters?.length ?? 0) > 0 || (fleetList.data?.items ?? []).some((it) => Boolean(it.cluster));
  const showClusterFilterSelect =
    (fleet.clusters?.length ?? 0) > 1 || Boolean(clusterFilter) || isPoolView;

  const hasInsetPanel =
    (isPoolView && allItems.length > 0) ||
    (def.id === "sandboxpools" && allItems.length > 0) ||
    (def.id === "rljobs" && allItems.length > 0) ||
    (def.id === "benchmarksuites" && allItems.length > 0) ||
    (def.id === "networkaccesspolicies" && (allItems.length > 0 || Boolean(workspace))) ||
    def.id === "imagebuilds";

  const cliListCmd = `kpctl get ${def.id}${def.namespaced && workspace ? ` -w ${workspace}` : ""}`;

  const closeCreate = () => {
    setCreating(false);
    if (routeAction) {
      navigate({
        view: "resource",
        tab: def.id,
        workspace: workspace || undefined,
        ...(clusterFilter ? { cluster: clusterFilter } : {}),
      });
    }
  };

  const handleCreated = (
    created?: (ProjectedObject & Record<string, unknown>) | { name?: string },
    targetCluster?: string,
  ) => {
    changed();
    // Select the object the server named and open its detail view, the
    // way the MLP console does after a create. createKind returns the full
    // unstructured object (with metadata.name) or a projection (with name).
    const obj = created as Record<string, unknown> | undefined;
    const createdName = (obj ? metaOf(obj).name : "") || created?.name;
    const createdNs = (obj ? metaOf(obj).namespace : "") || (def.namespaced ? workspace : undefined);
    if (createdName) {
      setSelectedKey(`${targetCluster ?? ""}/${createdNs ?? ""}/${createdName}`);
      void fetchFull(
        def.id,
        createdName,
        def.namespaced ? createdNs || workspace : undefined,
        targetCluster,
      )
        .then((object) =>
          setInspecting({ object, tab: "overview", cluster: targetCluster }),
        )
        .catch(() => {
          // The list refresh above already shows the new row; a failed
          // read must not block the successful create.
        });
    }
  };

  if (creating && canMutate && isPoolView) {
    return (
      <ResourcePoolCreatePage
        fleet={fleet}
        initialCluster={clusterFilter || routeCluster || fleet.clusters?.[0]?.name || fleet.cluster?.name}
        onCancel={closeCreate}
        onCreated={handleCreated}
      />
    );
  }

  if (creating && canMutate && isFullPageWorkload(def.id)) {
    return (
      <WorkloadCreatePage
        def={def}
        workspace={workspace}
        fleet={fleet}
        onCancel={closeCreate}
        onCreated={handleCreated}
      />
    );
  }

  if (creating && canMutate) {
    return (
      <ResourceCreatePage
        def={def}
        workspace={workspace}
        workspaces={fleet.workspaces}
        clusters={fleet.clusters ?? []}
        initialCluster={clusterFilter || routeCluster || fleet.clusters?.[0]?.name || fleet.cluster?.name}
        onCancel={closeCreate}
        onCreated={handleCreated}
      />
    );
  }

  if (inspecting) {
    const inspectNs = def.namespaced
      ? metaOf(inspecting.object).namespace || workspace || ""
      : "";
    const inspectCanMutate = canMutateResource(
      def,
      fleet.capabilities,
      inspectNs,
      fleet.whoami?.workspaceRoles,
    );
    return (
      <>
        <ResourceDetailPage
          def={def}
          object={inspecting.object}
          initialTab={inspecting.tab}
          workspace={workspace}
          cluster={inspecting.cluster}
          readOnly={!inspectCanMutate}
          onBack={() => {
            setInspecting(null);
            if (inspectName) {
              navigate({
                view: "resource",
                tab: def.id,
                workspace: workspace || undefined,
                ...(clusterFilter ? { cluster: clusterFilter } : {}),
              });
            }
          }}
          onChanged={changed}
          onOpenSandboxDebug={(name, ns, cl) => setDebugging({ name, ns, cluster: cl })}
        />
        {debugging && inspectCanMutate ? (
          <SandboxDrawer
            workspace={debugging.ns || workspace}
            claim={debugging.name}
            cluster={debugging.cluster}
            onClose={() => setDebugging(null)}
            onChanged={changed}
          />
        ) : null}
      </>
    );
  }

  return (
    <div className="pane-scroll">
      <PageHeader
        title={pageTitle}
        badges={<Pill label={scopeLabel} />}
        extra={
          <div className="ve-header-links">
            <button
              type="button"
              className="ve-doc-link"
              onClick={() => void copyText(cliListCmd, `${t("common.copy")}: ${cliListCmd}`)}
              title={cliListCmd}
            >
              <DocBookIcon />
              <span>{t("shell.helpDocs")}</span>
            </button>
          </div>
        }
      />

      {showSubTabs ? (
        <CardSubTabs
          ariaLabel={pageTitle}
          items={visibleGroupTabs.map((tabId) => ({
            id: tabId,
            label: tRes(tabId, tabId),
            active: tabId === def.id,
            hrefUrl: href({
              view: "resource",
              tab: tabId,
              workspace: workspace || undefined,
            }),
          }))}
        />
      ) : null}

        <div className="ve-page-body">
          {needsWorkspace ? (
            <Empty
              title={t("cluster.wsRequiredTitle")}
              tips={[t("cluster.wsRequiredBody")]}
            />
          ) : (
            <>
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

              {hasInsetPanel ? (
                <div className="ve-inset-block">
                  {isPoolView ? (
                    <ResourcePoolPanel
                      full={allItems}
                      clusterMetaOf={(o) => clusterLookup.get(o)}
                    />
                  ) : null}
                  {def.id === "sandboxpools" ? (
                    <PoolPanel full={allItems} clusterMetaOf={(o) => clusterLookup.get(o)} />
                  ) : null}
                  {def.id === "rljobs" ? (
                    <RoleTopology full={allItems} clusterMetaOf={(o) => clusterLookup.get(o)} />
                  ) : null}
                  {def.id === "benchmarksuites" ? (
                    <LadderPanel full={allItems} clusterMetaOf={(o) => clusterLookup.get(o)} />
                  ) : null}
                  {def.id === "networkaccesspolicies" ? (
                    <NetworkAccessPanel full={allItems} workspace={workspace} />
                  ) : null}
                  {def.id === "imagebuilds" && canMutate ? (
                    <Builds
                      workspace={workspace}
                      clusters={fleet.clusters ?? []}
                      initialCluster={clusterFilter || routeCluster}
                      fleetRegistries={registries.data?.items ?? []}
                      list={
                        fleetList.data
                          ? {
                              total: allItems.length,
                              items: allItems.map((o) => ({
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

              <ActionFilterBar
                left={
                  <>
                    {canMutate ? (
                      <button
                        type="button"
                        className="btn primary"
                        onClick={() => setCreating(true)}
                      >
                        <PlusIcon />
                        <span>
                          {t("cluster.newResource", { label: resTitle, kind: def.kind })}
                        </span>
                      </button>
                    ) : (
                      <Pill label={t("common.readOnly")} />
                    )}
                    {isPoolView && workspace ? (
                      <button
                        type="button"
                        className={canMutate ? "btn outline-primary" : "btn primary"}
                        onClick={() => setPurchaseOpen(true)}
                      >
                        <PlusIcon />
                        <span>{locale === "zh" ? "购买独占资源组" : "Purchase Resource Group"}</span>
                      </button>
                    ) : null}
                    {isPoolView && fleet.capabilities.canManageClusters ? (
                      <a className="btn" href={href({ view: "clusters" })}>
                        {zh ? "集群管理" : "Manage Clusters"}
                      </a>
                    ) : null}
                    <InlineFilterTabs<PhaseFilter>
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
                  </>
                }
                right={
                  <div className="row" style={{ gap: 8 }}>
                    {showClusterFilterSelect && (fleet.clusters?.length ?? 0) > 0 ? (
                      <select
                        aria-label={zh ? "筛选集群" : "Filter cluster"}
                        value={clusterFilter}
                        onChange={(e) => setClusterFilter(e.target.value)}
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
                      value={filter}
                      onChange={setFilter}
                      placeholder={t("cluster.searchPlaceholder", { label: resTitle })}
                      ariaLabel={t("cluster.searchPlaceholder", { label: resTitle })}
                    />
                  </div>
                }
                onRefresh={() => changed()}
                refreshing={listRefreshing}
              />

              <ResourceTable
                def={def}
                workspace={workspace}
                canMutate={canMutate}
                capabilities={fleet.capabilities}
                workspaceRoles={fleet.whoami?.workspaceRoles}
                showClusterColumn={showClusterColumn}
                clusterMetaOf={(o) => clusterLookup.get(o)}
                onFilterCluster={
                  showClusterFilterSelect ? (cl) => setClusterFilter(cl) : undefined
                }
                pending={listPending}
                error={listError}
                items={pagedItems}
                filteredTotal={items.length}
                totalCount={allItems.length}
                page={page}
                pageSize={pageSize}
                onPageChange={setPage}
                onPageSizeChange={setPageSize}
                peersByCluster={peersByCluster}
                fallbackPeers={allPeers}
                selectedKey={selectedKey}
                sortCol={sortCol}
                sortDir={sortDir}
                onSort={toggleSort}
                onSelect={setSelectedKey}
                onInspect={(object, tab) =>
                  setInspecting({
                    object,
                    tab,
                    cluster: clusterLookup.get(object)?.cluster,
                  })
                }
                onDebug={(name, ns, cl) => setDebugging({ name, ns, cluster: cl })}
                onChanged={changed}
                onCreate={() => setCreating(true)}
                onClearFilters={() => {
                  setFilter("");
                  setPhaseFilter("all");
                  setClusterFilter("");
                }}
              />

              {isPoolView && workspace ? (
                <ResourcePoolOrdersSection
                  workspace={workspace}
                  orders={(poolOrders.data?.items ?? []).filter(
                    (ord) => !clusterFilter || ord.cluster === clusterFilter,
                  )}
                  pending={poolOrders.pending}
                  onChanged={changed}
                />
              ) : null}
            </>
          )}
        </div>

        {purchaseOpen && isPoolView && workspace ? (
          <PurchasePoolOrderDrawer
            workspace={workspace}
            fleet={fleet}
            initialCluster={clusterFilter || routeCluster || fleet.clusters?.[0]?.name || fleet.cluster?.name}
            prices={specPrices.data?.items ?? []}
            onClose={() => setPurchaseOpen(false)}
            onDone={() => {
              setPurchaseOpen(false);
              changed();
            }}
          />
        ) : null}

      {debugging && canMutate ? (
        <SandboxDrawer
          workspace={debugging.ns || workspace}
          claim={debugging.name}
          cluster={debugging.cluster}
          onClose={() => setDebugging(null)}
          onChanged={changed}
        />
      ) : null}
    </div>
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
        <SortArrowsIcon dir={active ? sortDir : undefined} />
      </button>
    </th>
  );
}

function ResourceTable({
  def,
  workspace,
  canMutate,
  capabilities,
  workspaceRoles,
  showClusterColumn = false,
  clusterMetaOf,
  onFilterCluster,
  pending,
  error,
  items,
  filteredTotal,
  totalCount,
  page,
  pageSize,
  onPageChange,
  onPageSizeChange,
  peersByCluster,
  fallbackPeers,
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
  def: ResourceDef;
  workspace: string;
  canMutate: boolean;
  capabilities: Fleet["capabilities"];
  workspaceRoles?: Record<string, string>;
  showClusterColumn?: boolean;
  clusterMetaOf?: (obj: Record<string, unknown>) => RowClusterMeta | undefined;
  onFilterCluster?: (cluster: string) => void;
  pending: boolean;
  error: { code: string; message: string; hint?: string } | undefined;
  items: Array<Record<string, unknown>>;
  filteredTotal: number;
  totalCount: number;
  page: number;
  pageSize: number;
  onPageChange: (next: number) => void;
  onPageSizeChange: (next: number) => void;
  peersByCluster: Map<string, RegistryPeer[]>;
  fallbackPeers: RegistryPeer[];
  selectedKey: string;
  sortCol: string;
  sortDir: SortDir;
  onSort: (col: string) => void;
  onSelect: (key: string) => void;
  onInspect: (obj: Record<string, unknown>, tab: "overview" | "edit" | "logs") => void;
  onDebug: (name: string, ns: string, cluster?: string) => void;
  onChanged: () => void;
  onCreate: () => void;
  onClearFilters: () => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.label);
  const colSpan = 3 + (def.namespaced ? 1 : 0) + (showClusterColumn ? 1 : 0) + def.columns.length;

  if (error) {
    return (
      <Notice
        kind="error"
        message={
          error.code === "FORBIDDEN"
            ? zh
              ? `当前身份无权查看 ${resTitle} 列表`
              : `Your identity may not list ${resTitle} here.`
            : zh
              ? `无法加载 ${resTitle} 列表`
              : `Could not list ${resTitle}.`
        }
        hint={error.hint ?? error.message}
      />
    );
  }

  return (
    <div className="ve-table-section">
      <div className="ve-table-box">
        <table className="mac-table">
          <thead>
            <tr>
              <SortHeader
                id="name"
                label={t("common.name")}
                sortCol={sortCol}
                sortDir={sortDir}
                onSort={onSort}
              />
              <SortHeader
                id="phase"
                label={t("common.status")}
                sortCol={sortCol}
                sortDir={sortDir}
                onSort={onSort}
              />
              {showClusterColumn ? (
                <SortHeader
                  id="cluster"
                  label={zh ? "所属集群" : "Cluster"}
                  sortCol={sortCol}
                  sortDir={sortDir}
                  onSort={onSort}
                />
              ) : null}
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
                  label={translateColumnLabel(locale, col.label)}
                  sortCol={sortCol}
                  sortDir={sortDir}
                  onSort={onSort}
                />
              ))}
              <SortHeader
                id="age"
                label={t("common.age")}
                sortCol={sortCol}
                sortDir={sortDir}
                onSort={onSort}
              />
              <th className="ve-col-actions">{t("common.actions")}</th>
            </tr>
          </thead>
          <tbody>
            {pending ? (
              <tr>
                <td colSpan={colSpan} style={{ padding: "28px 24px" }}>
                  <div className="stack">
                    <div className="skeleton" style={{ width: "35%" }} />
                    <div className="skeleton" style={{ width: "60%" }} />
                  </div>
                </td>
              </tr>
            ) : items.length === 0 ? (
              <tr className="ve-empty-row">
                <td colSpan={colSpan} className="ve-empty-cell">
                  <Empty
                    flat
                    title={t("empty.noData")}
                    tips={
                      totalCount > 0
                        ? [
                            <span key="all">
                              {t("empty.tipSwitchAll")}{" "}
                              <button type="button" className="ve-link-action" onClick={onClearFilters}>
                                {t("common.clear")}
                              </button>
                            </span>,
                            t("empty.tipCheckScope"),
                          ]
                        : [
                            t("empty.tipCheckScope"),
                            canMutate ? (
                              <span key="new">
                                {t("empty.tipCreateFirst", { label: resTitle })}{" "}
                                <button type="button" className="ve-link-action" onClick={onCreate}>
                                  +{resTitle}
                                </button>
                              </span>
                            ) : null,
                          ].filter(Boolean)
                    }
                  />
                </td>
              </tr>
            ) : (
              items.map((o) => {
                const m = metaOf(o);
                const cm = clusterMetaOf?.(o);
                const rowKey = `${cm?.cluster ?? ""}/${m.namespace ?? ""}/${m.name}`;
                const phase = phaseOf(o);
                const dispRaw = getPath(o, "spec.displayName");
                const disp =
                  typeof dispRaw === "string" && dispRaw.trim() && dispRaw.trim() !== m.name
                    ? dispRaw.trim()
                    : "";
                const objNs = def.namespaced ? m.namespace || workspace || "" : "";
                const rowCanMutate = canMutateResource(
                  def,
                  capabilities,
                  objNs,
                  workspaceRoles,
                );
                const targetImg =
                  def.id === "imagebuilds"
                    ? buildTarget({ ...o, kind: "ImageBuild", name: m.name } as ProjectedObject)
                    : "";
                const rowPeers =
                  (cm?.cluster ? peersByCluster.get(cm.cluster) : undefined) ?? fallbackPeers;
                const isSelected = selectedKey === rowKey;
                return (
                  <tr
                    key={rowKey}
                    className={isSelected ? "is-selected" : undefined}
                    onClick={() => onSelect(rowKey)}
                    onDoubleClick={() => onInspect(o, "overview")}
                  >
                    <td>
                      <div className="ve-name-stack">
                        <div className="ve-name-line">
                          <button
                            type="button"
                            className="ve-table-link"
                            onClick={(ev) => {
                              ev.stopPropagation();
                              onSelect(rowKey);
                              onInspect(o, "overview");
                            }}
                            title={`${t("common.manage")} ${m.name}`}
                          >
                            {disp || m.name}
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
                        {disp ? <div className="ve-cell-sub mono">{m.name}</div> : null}
                      </div>
                    </td>
                    <td>
                      {phase ? (
                        <StatusBadge phase={phase} />
                      ) : (
                        <span className="cell-zero">-</span>
                      )}
                    </td>
                    {showClusterColumn ? (
                      <td>
                        {cm?.cluster ? (
                          <div className="ve-name-stack">
                            {onFilterCluster ? (
                              <button
                                type="button"
                                className="ve-link-action mono"
                                style={{ textAlign: "left", padding: 0 }}
                                title={zh ? `按集群 ${cm.cluster} 筛选` : `Filter by cluster ${cm.cluster}`}
                                onClick={(ev) => {
                                  ev.stopPropagation();
                                  onFilterCluster(cm.cluster);
                                }}
                              >
                                {cm.cluster}
                              </button>
                            ) : (
                              <span className="mono">{cm.cluster}</span>
                            )}
                            {cm.region ? <div className="ve-cell-sub mono">{cm.region}</div> : null}
                          </div>
                        ) : (
                          <span className="cell-zero">-</span>
                        )}
                      </td>
                    ) : null}
                    {def.namespaced ? (
                      <td className={`mono ${m.namespace ? "muted" : "cell-zero"}`.trim()}>
                        {m.namespace || "-"}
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
                            {raw === "—" ? "-" : raw}
                          </span>
                        </td>
                      );
                    })}
                    <td className="mono muted">{timeAgo(m.creationTimestamp)}</td>
                    <td className="ve-col-actions" onClick={(ev) => ev.stopPropagation()}>
                      <div className="ve-op-links">
                        {def.hasSandboxDebug && rowCanMutate ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onDebug(m.name, objNs, cm?.cluster)}
                          >
                            {t("common.debug")}
                          </button>
                        ) : null}
                        {def.hasLogs ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onInspect(o, "logs")}
                          >
                            {t("common.logs")}
                          </button>
                        ) : null}
                        {def.id === "imagebuilds" && rowCanMutate && targetImg && rowPeers.length > 0 ? (
                          <SyncAction
                            workspace={objNs}
                            cluster={cm?.cluster}
                            targetImage={targetImg}
                            peers={rowPeers}
                            onChanged={onChanged}
                          />
                        ) : null}
                        {rowCanMutate && (def.id === "networkaccesspolicies" || def.id === "gatewayroutes") ? (
                          <DisabledToggleAction
                            kindId={def.id}
                            workspace={objNs}
                            cluster={cm?.cluster}
                            name={m.name}
                            disabled={getPath(o, "spec.disabled") === true}
                            onChanged={onChanged}
                          />
                        ) : null}
                        <button
                          type="button"
                          className="ve-link-action"
                          onClick={() => onInspect(o, "overview")}
                        >
                          {t("common.manage")}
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
        total={filteredTotal}
        page={page}
        pageSize={pageSize}
        onPageChange={onPageChange}
        onPageSizeChange={onPageSizeChange}
      />
    </div>
  );
}

/** GPU, node capacity, and discrete startable flavor strip above the ResourcePools table. */
function ResourcePoolPanel({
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
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(240px, 1fr))", gap: 12 }}>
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
          <div key={`${cm?.cluster ?? ""}/${m.name}`} className="card" style={{ padding: "12px 14px" }}>
            <div className="spread" style={{ marginBottom: 4 }}>
              <span style={{ fontWeight: 600, color: "var(--ink)" }}>{disp}</span>
              <div className="row" style={{ gap: 4, flexWrap: "wrap" }}>
                {cm?.cluster ? <Pill label={cm.region ? `${cm.region} · ${cm.cluster}` : cm.cluster} tone="live" /> : null}
                {mode ? <Pill label={mode} /> : null}
                {rdma ? <Pill label="RDMA" tone="ready" /> : null}
                <span className="mono muted" style={{ fontSize: 11 }}>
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
              <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
                {locale === "zh" ? "纯 CPU" : "CPU-only"} · {m.name}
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
function PoolPanel({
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
      status?: { phase?: string; warm?: number; claimed?: number; total?: number; claimsPerSecond?: string };
    }
  >;
  if (pools.length === 0) {
    return null;
  }
  return (
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(240px, 1fr))", gap: 12 }}>
      {pools.map((p) => {
        const name = p.metadata?.name ?? "—";
        const cm = clusterMetaOf?.(p);
        const st = p.status ?? {};
        const warm = st.warm ?? 0;
        const total = st.total ?? 0;
        return (
          <div key={`${cm?.cluster ?? ""}/${p.metadata?.namespace ?? ""}/${name}`} className="card" style={{ padding: "10px 13px" }}>
            <div className="spread">
              <div className="row" style={{ gap: 6 }}>
                <span style={{ fontWeight: 600 }}>{name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="mono muted" style={{ fontSize: 11 }}>
                {st.phase ?? "—"}
                {st.claimsPerSecond ? ` · ${st.claimsPerSecond}/s` : ""}
              </span>
            </div>
            <Meter label={zh ? "预热 / 总量" : "warm / total"} used={warm} total={total} />
            <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
              {zh ? `预热 ${warm} · 已申领 ${st.claimed ?? 0} · 总计 ${total}` : `warm ${warm} · claimed ${st.claimed ?? 0} · total ${total}`}
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** RoleTopology draws an RLJob as the three roles it is: rollout, environment and trainer. */
function RoleTopology({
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
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(280px, 1fr))", gap: 12 }}>
      {jobs.map((j) => {
        const name = j.metadata?.name ?? "—";
        const cm = clusterMetaOf?.(j);
        const st = j.status ?? {};
        const step = st.step ?? 0;
        const total = st.totalSteps ?? 0;
        return (
          <div key={`${cm?.cluster ?? ""}/${j.metadata?.namespace ?? ""}/${name}`} className="card" style={{ padding: "10px 13px" }}>
            <div className="spread" style={{ marginBottom: 8 }}>
              <div className="row" style={{ gap: 6 }}>
                <span style={{ fontWeight: 600 }}>{name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="mono muted" style={{ fontSize: 11 }}>
                {st.phase ?? "—"}
              </span>
            </div>
            <div className="row" style={{ gap: 5 }}>
              {role(zh ? "推理采样" : "rollout", st.rolloutReady, Boolean(j.spec?.rollout), j.spec?.rollout?.replicas)}
              {role(zh ? "沙箱环境" : "env", st.envReady, Boolean(j.spec?.environment), j.spec?.environment?.concurrency)}
              {role(zh ? "训练器" : "trainer", st.trainerReady, Boolean(j.spec?.trainer), j.spec?.trainer?.nodes)}
            </div>
            {total > 0 ? <Meter label={zh ? "训练步数" : "optimization step"} used={step} total={total} /> : null}
            <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
              {zh ? "权重同步" : "weights synced"} {timeAgo(st.lastWeightSyncTime)}
              {st.latestCheckpoint ? ` · ${st.latestCheckpoint}` : ""}
            </div>
          </div>
        );
      })}
    </div>
  );
}

/** BenchmarkResultRow is one ladder step's outcome as the API returns it. */
interface BenchmarkResultRow {
  workers?: number;
  metric?: { name?: string; value?: number; unit?: string };
  passed?: boolean;
}

/**
 * fmtMetric renders a reported measurement as "190.66 GB/s".
 *
 * A measurement that is not a number renders as nothing: the API types value as
 * a number, and printing "undefined GB/s" would look like a measurement.
 */
function fmtMetric(metric: BenchmarkResultRow["metric"]): string {
  if (typeof metric?.value !== "number") {
    return "";
  }
  return `${metric.value}${metric.unit ? ` ${metric.unit}` : ""}`;
}

/** LadderPanel draws a BenchmarkSuite as the sweep it is. */
function LadderPanel({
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
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))", gap: 12 }}>
      {suites.map((s) => {
        const name = s.metadata?.name ?? "—";
        const cm = clusterMetaOf?.(s);
        const st = s.status ?? {};
        const ladder = s.spec?.ladder ?? [];
        const at = st.currentStep ?? 0;
        const best = st.bestMetric;
        const bestText = fmtMetric(best?.metric);
        return (
          <div key={`${cm?.cluster ?? ""}/${s.metadata?.namespace ?? ""}/${name}`} className="card" style={{ padding: "10px 13px" }}>
            <div className="spread">
              <div className="row" style={{ gap: 6 }}>
                <span style={{ fontWeight: 600 }}>{name}</span>
                {cm?.cluster ? <Pill label={cm.cluster} tone="live" /> : null}
              </div>
              <span className="mono muted" style={{ fontSize: 11 }}>
                {s.spec?.pattern ?? "—"} · {st.phase ?? "—"}
              </span>
            </div>
            {ladder.length > 0 ? <Meter label={zh ? "阶梯压测步数" : "ladder step"} used={at} total={ladder.length} /> : null}
            <div className="mono faint" style={{ marginTop: 6, fontSize: 11 }}>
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
          (inner.startsWith("'") && inner.endsWith("'")) || (inner.startsWith('"') && inner.endsWith('"'))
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
            <div className="eyebrow">
              SandboxClaim · {workspace || "—"}
              {cluster ? ` · ${cluster}` : ""}
            </div>
            <h2 className="mono">{name}</h2>
            <div className="card-meta">
              {zh ? "沙箱池" : "pool"} {info.pool || "—"} · {zh ? "沙箱实例" : "sandbox"} {info.sandboxName || "—"}
              {info.expiresAt ? ` · ${zh ? "过期时间" : "expires"} ${info.expiresAt}` : ""}
            </div>
          </div>
          <div className="row">
            {info.phase ? <StatusBadge phase={info.phase} /> : null}
            <button className="icon-btn ghost" onClick={onClose} aria-label={t("common.close")}>
              <CloseIcon />
            </button>
          </div>
        </header>

        <div className="drawer-body">
          <div className="field">
            <label htmlFor="sandbox-command">{zh ? "执行命令" : "Command"}</label>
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
                {run.pending ? (zh ? "执行中…" : "Running…") : zh ? "执行" : "Exec"}
              </button>
            </div>
            <div className="row">
              <input
                type="text"
                aria-label={zh ? "容器名称（可选）" : "Container (optional)"}
                placeholder={zh ? "容器名称（可选）" : "container (optional)"}
                value={container}
                spellCheck={false}
                disabled={run.pending || released}
                style={{ flex: "1 1 200px" }}
                onChange={(ev) => setContainer(ev.target.value)}
              />
              <button
                className="btn danger"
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
              </button>
            </div>
          </div>

          {formError ? (
            <div className="mono" style={{ color: "var(--warning-deep)" }}>
              {formError}
            </div>
          ) : null}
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

          <div>
            <div className="eyebrow" style={{ marginBottom: 6 }}>
              {zh ? "输出日志" : "output"}
            </div>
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
              <button className="btn" style={{ marginTop: 8 }} onClick={() => setCommands([])}>
                {t("common.clear")}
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

function DisabledToggleAction({
  kindId,
  workspace,
  cluster,
  name,
  disabled,
  onChanged,
}: {
  kindId: "networkaccesspolicies" | "gatewayroutes";
  workspace: string;
  cluster?: string;
  name: string;
  disabled: boolean;
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const verb = disabled ? "enable" : "disable";
  const toggle = useMutation(
    () => actKind(kindId, name, verb, {}, workspace || undefined, cluster),
    () => {
      notify(
        zh ? `${disabled ? "已启用" : "已停用"} ${name}` : `${disabled ? "Enabled" : "Disabled"} ${name}`,
        "success",
      );
      onChanged();
    },
  );
  return (
    <button
      type="button"
      className="ve-link-action"
      disabled={toggle.pending}
      onClick={() => toggle.run(`${verb} ${name}`, undefined)}
      title={toggle.error ? errorLine(toggle.error) : undefined}
    >
      {translateActionLabel(locale, disabled ? "Enable" : "Disable")}
    </button>
  );
}

/** Workspace-scoped NetworkAccessPolicy summary strip showing effective Egress/Ingress posture. */
function NetworkAccessPanel({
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
    <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(290px, 1fr))", gap: 12 }}>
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
          <div key={ws} className="card" style={{ padding: "12px 14px" }}>
            <div className="spread" style={{ marginBottom: 8 }}>
              <span className="mono" style={{ fontWeight: 600, color: "var(--ink)" }}>
                {ws}
              </span>
              <Pill
                label={zh ? `${activeCount} 条生效规则` : `${activeCount} active`}
                tone={activeCount > 0 ? "live" : ""}
              />
            </div>
            <div className="stack" style={{ gap: 6 }}>
              <div className="spread">
                <span className="muted" style={{ fontSize: 12 }}>
                  {zh ? "出站 (Egress)" : "Egress"}
                </span>
                <div className="row" style={{ gap: 6 }}>
                  <Pill label={eg.label} tone={eg.tone} />
                  <span className="mono faint" style={{ fontSize: 11 }}>
                    {zh
                      ? `${egressAllow} 白 / ${egressDeny} 黑`
                      : `${egressAllow} allow / ${egressDeny} deny`}
                  </span>
                </div>
              </div>
              <div className="spread">
                <span className="muted" style={{ fontSize: 12 }}>
                  {zh ? "入站 (Ingress)" : "Ingress"}
                </span>
                <div className="row" style={{ gap: 6 }}>
                  <Pill label={ig.label} tone={ig.tone} />
                  <span className="mono faint" style={{ fontSize: 11 }}>
                    {zh
                      ? `${ingressAllow} 白 / ${ingressDeny} 黑`
                      : `${ingressAllow} allow / ${ingressDeny} deny`}
                  </span>
                </div>
              </div>
            </div>
            <div className="faint" style={{ marginTop: 8, fontSize: 11 }}>
              {zh
                ? "黑名单优先于白名单 · 保留同空间通信、CoreDNS 与控制面流量（出站排除 AI 沙箱）"
                : "Blocklist overrides allowlist · Intra-workspace, CoreDNS & control-plane preserved (sandboxes isolated separately)"}
            </div>
          </div>
        );
      })}
    </div>
  );
}

function ResourcePoolOrdersSection({
  workspace,
  orders,
  pending,
  onChanged,
}: {
  workspace: string;
  orders: ResourcePoolOrder[];
  pending: boolean;
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";

  return (
    <section className="card" style={{ marginTop: 16 }}>
      <div className="spread" style={{ marginBottom: 10 }}>
        <div className="row" style={{ gap: 8 }}>
          <div className="card-section-title" style={{ marginBottom: 0 }}>
            {zh ? `工作空间资源组订单 (${workspace})` : `Workspace Pool Orders (${workspace})`}
          </div>
          <Pill label={String(orders.length)} />
        </div>
        <button type="button" className="btn btn-sm" onClick={onChanged}>
          {zh ? "刷新" : "Refresh"}
        </button>
      </div>
      <div className="ve-table-box">
        <table className="mac-table">
          <thead>
            <tr>
              <th>{zh ? "资源组 / 订单" : "Pool / Order"}</th>
              <th>{zh ? "集群" : "Cluster"}</th>
              <th>{zh ? "模式" : "Mode"}</th>
              <th>{zh ? "整机规格 × 节点" : "Flavor × Nodes"}</th>
              <th>{zh ? "已分配节点" : "Allocated Nodes"}</th>
              <th>{zh ? "金额" : "Amount"}</th>
              <th>{zh ? "状态" : "Phase"}</th>
              <th>{zh ? "到期" : "Expires"}</th>
              <th className="ve-col-actions">{zh ? "操作" : "Actions"}</th>
            </tr>
          </thead>
          <tbody>
            {pending && orders.length === 0 ? (
              <tr>
                <td colSpan={9} className="ve-empty-cell">
                  <div className="skeleton" style={{ width: "50%" }} />
                </td>
              </tr>
            ) : orders.length === 0 ? (
              <tr>
                <td colSpan={9} className="ve-empty-cell">
                  <div className="ve-empty-row">
                    {zh ? "当前工作空间暂无资源组包节点订单。" : "No pool reservations in this workspace yet."}
                  </div>
                </td>
              </tr>
            ) : (
              orders.map((ord) => (
                <PoolOrderRow key={ord.id} workspace={workspace} order={ord} zh={zh} onChanged={onChanged} />
              ))
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function PoolOrderRow({
  workspace,
  order,
  zh,
  onChanged,
}: {
  workspace: string;
  order: ResourcePoolOrder;
  zh: boolean;
  onChanged: () => void;
}) {
  const terminal = ["Cancelled", "Expired", "Failed"].includes(order.phase);
  const renewMut = useMutation(
    (addDays: number) => renewPoolOrder(workspace, order.id, addDays, newIdempotencyKey()),
    () => {
      notify(zh ? "续费已提交" : "Renewal submitted", "success");
      onChanged();
    },
  );
  const cancelMut = useMutation(
    () => cancelPoolOrder(workspace, order.id, "user requested release"),
    () => {
      notify(zh ? "退订释放已提交，剩余整小时将自动退回钱包" : "Cancelled; unused whole hours refunded", "info");
      onChanged();
    },
  );
  return (
    <tr>
      <td>
        <div className="mono" style={{ fontWeight: 500 }}>
          {order.displayName || order.poolName}
        </div>
        <div className="ve-cell-sub mono">
          {order.poolName} · {order.id}
        </div>
      </td>
      <td className="mono">{order.cluster}</td>
      <td>
        <Pill label={order.mode} tone={order.mode === "Dedicated" ? "live" : ""} />
      </td>
      <td className="mono">
        {order.instanceType} × {order.nodeCount} ({order.durationDays}d)
      </td>
      <td className="mono muted">
        {order.allocatedNodes && order.allocatedNodes.length > 0 ? order.allocatedNodes.join(", ") : "—"}
      </td>
      <td className="mono">
        {order.totalPrice} {order.currency}
      </td>
      <td>
        <StatusBadge phase={order.phase} />
        {order.reason ? <div className="ve-cell-sub">{order.reason}</div> : null}
      </td>
      <td className="mono muted">{order.expiresAt ? timeAgo(order.expiresAt) : "—"}</td>
      <td className="ve-col-actions">
        {!terminal ? (
          <div className="ve-op-links">
            <button
              type="button"
              className="ve-link-action"
              disabled={renewMut.pending || cancelMut.pending}
              onClick={() => renewMut.run("renew +7d", 7)}
            >
              {zh ? "续期 7 天" : "+7d"}
            </button>
            <button
              type="button"
              className="ve-link-action danger"
              disabled={renewMut.pending || cancelMut.pending}
              onClick={() => cancelMut.run("cancel order", undefined)}
            >
              {zh ? "退订释放" : "Release"}
            </button>
          </div>
        ) : (
          <span className="muted">—</span>
        )}
        {renewMut.error ? <div className="field-hint">{errorLine(renewMut.error)}</div> : null}
        {cancelMut.error ? <div className="field-hint">{errorLine(cancelMut.error)}</div> : null}
      </td>
    </tr>
  );
}

function PurchasePoolOrderDrawer({
  workspace,
  fleet,
  initialCluster,
  flavors = [],
  prices,
  onClose,
  onDone,
}: {
  workspace: string;
  fleet: Fleet;
  initialCluster?: string;
  flavors?: Array<Record<string, unknown>>;
  prices: SpecPrice[];
  onClose: () => void;
  onDone: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const clusterOptions = fleet.clusters ?? [];
  const [cluster, setCluster] = useState(
    initialCluster || clusterOptions[0]?.name || fleet.cluster?.name || "",
  );
  const [mode, setMode] = useState<"Dedicated" | "SharedDevBox">("Dedicated");
  const [drawerFlavors, setDrawerFlavors] = useState<Array<Record<string, unknown>>>(flavors);
  const [drawerPrices, setDrawerPrices] = useState<SpecPrice[]>(prices);
  const [loadingFlavors, setLoadingFlavors] = useState(false);

  useEffect(() => {
    let live = true;
    setLoadingFlavors(true);
    Promise.all([
      listFull("instancetypes", undefined, undefined, cluster || undefined).catch(() => []),
      listSpecPrices().catch(() => ({ items: [] as SpecPrice[], total: 0 })),
    ])
      .then(([fl, pr]) => {
        if (!live) return;
        setDrawerFlavors(fl);
        setDrawerPrices(pr.items ?? []);
      })
      .finally(() => {
        if (live) setLoadingFlavors(false);
      });
    return () => {
      live = false;
    };
  }, [cluster]);

  const wholeNodeFlavors = useMemo(
    () =>
      drawerFlavors
        .filter((f) => getPath(f, "spec.isResourceSpec") === true)
        .map((f) => {
          const fname = String(getPath(f, "metadata.name") ?? "");
          const matching = drawerPrices.filter(
            (p) => p.instanceType === fname && (!p.cluster || !cluster || p.cluster === cluster),
          );
          const picked = matching.find((p) => p.cluster && p.cluster === cluster) ?? matching[0];
          return {
            name: fname,
            displayName: String(getPath(f, "spec.displayName") ?? fname),
            price: picked,
          };
        })
        .filter((x) => Boolean(x.name))
        .sort((a, b) => a.name.localeCompare(b.name)),
    [drawerFlavors, drawerPrices, cluster],
  );
  const [instanceType, setInstanceType] = useState(wholeNodeFlavors[0]?.name ?? "");
  const [nodeCount, setNodeCount] = useState(1);
  const [durationDays, setDurationDays] = useState(7);
  const [payer, setPayer] = useState<"workspace" | "member">("workspace");
  const [quote, setQuote] = useState<PoolOrderQuote | null>(null);
  const [quoteError, setQuoteError] = useState<string | null>(null);
  const [quoting, setQuoting] = useState(false);

  useEffect(() => {
    if (wholeNodeFlavors.length === 0) {
      if (instanceType) setInstanceType("");
      return;
    }
    if (!instanceType || !wholeNodeFlavors.some((x) => x.name === instanceType)) {
      setInstanceType(wholeNodeFlavors[0].name);
    }
  }, [instanceType, wholeNodeFlavors]);

  const reqPayload: PoolOrderRequest = useMemo(
    () => ({
      cluster: cluster || undefined,
      mode,
      instanceType,
      nodeCount,
      durationDays,
      payer,
    }),
    [cluster, mode, instanceType, nodeCount, durationDays, payer],
  );

  useEffect(() => {
    if (!instanceType) return;
    let alive = true;
    setQuoting(true);
    setQuoteError(null);
    quotePoolOrder(workspace, reqPayload)
      .then((q) => {
        if (alive) setQuote(q);
      })
      .catch((err: unknown) => {
        if (alive) {
          const d = describe(err);
          setQuote(null);
          setQuoteError(d.hint ? `${d.message} — ${d.hint}` : d.message);
        }
      })
      .finally(() => {
        if (alive) setQuoting(false);
      });
    return () => {
      alive = false;
    };
  }, [workspace, reqPayload, instanceType]);

  const buyMut = useMutation(
    (payload: PoolOrderRequest) => createPoolOrder(workspace, payload, newIdempotencyKey()),
    () => {
      notify(zh ? "已购买资源组，控制面正在自动纳管空闲节点" : "Order created; provisioning AutoAllocate pool", "success");
      onDone();
    },
  );

  const sufficientBalance =
    quote !== null &&
    quote.walletBalance !== undefined &&
    Number(quote.walletBalance) >= Number(quote.totalPrice);
  const enoughSellable = quote !== null && (quote.sellableNodes ?? 0) >= nodeCount;

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <div className="drawer" role="dialog" aria-modal="true" onClick={(ev) => ev.stopPropagation()}>
        <div className="drawer-head">
          <div>
            <div className="eyebrow">{zh ? `购买独占资源组 · ${workspace}` : `Purchase Resource Group · ${workspace}`}</div>
            <h2>{zh ? "按天包节点购买资源组" : "Reserve Whole-Node Resource Group"}</h2>
          </div>
          <button type="button" className="icon-btn ghost" onClick={onClose}>
            ×
          </button>
        </div>
        <div className="drawer-body stack">
          {clusterOptions.length > 0 ? (
            <label className="field">
              <span>{zh ? "目标集群" : "Target Cluster"}</span>
              <select value={cluster} onChange={(e) => setCluster(e.target.value)}>
                {clusterOptions.map((c) => (
                  <option key={c.name} value={c.name}>
                    {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                  </option>
                ))}
              </select>
            </label>
          ) : null}

          <label className="field">
            <span>{zh ? "资源组模式" : "Pool Mode"}</span>
            <select value={mode} onChange={(e) => setMode(e.target.value as "Dedicated" | "SharedDevBox")}>
              <option value="Dedicated">{zh ? "Dedicated（全负载独占：DevBox + Train + Infer + RL）" : "Dedicated (all workloads)"}</option>
              <option value="SharedDevBox">{zh ? "SharedDevBox（高密度交互开发机共享池）" : "SharedDevBox (dense interactive DevBoxes)"}</option>
            </select>
          </label>

          <label className="field">
            <span>
              {zh ? "整机资源规格 (isResourceSpec=true)" : "Whole-Node Flavor"}
              {loadingFlavors ? (zh ? " · 加载中…" : " · loading…") : ""}
            </span>
            <select
              value={instanceType}
              disabled={loadingFlavors || wholeNodeFlavors.length === 0}
              onChange={(e) => setInstanceType(e.target.value)}
            >
              {wholeNodeFlavors.length === 0 ? (
                <option value="">
                  {zh ? "该集群暂无整机规格" : "No whole-node flavors on cluster"}
                </option>
              ) : (
                wholeNodeFlavors.map((o) => (
                  <option key={o.name} value={o.name}>
                    {o.displayName} ({o.name}) {o.price ? `· ${o.price.unitPrice} ${o.price.currency}` : ""}
                  </option>
                ))
              )}
            </select>
          </label>

          <div className="form-grid">
            <label className="field">
              <span>{zh ? "包节点数量 (1-64)" : "Nodes (1-64)"}</span>
              <input
                type="number"
                min={1}
                max={64}
                value={nodeCount}
                onChange={(e) => setNodeCount(Math.max(1, Math.min(64, Number(e.target.value) || 1)))}
              />
            </label>
            <label className="field">
              <span>{zh ? "购买天数 (1-365)" : "Duration Days (1-365)"}</span>
              <input
                type="number"
                min={1}
                max={365}
                value={durationDays}
                onChange={(e) => setDurationDays(Math.max(1, Math.min(365, Number(e.target.value) || 1)))}
              />
            </label>
          </div>

          <label className="field">
            <span>{zh ? "扣费钱包" : "Payer Wallet"}</span>
            <select value={payer} onChange={(e) => setPayer(e.target.value as "workspace" | "member")}>
              <option value="workspace">{zh ? `工作空间主钱包 (${workspace})` : `Workspace wallet (${workspace})`}</option>
              <option value="member">{zh ? "个人子钱包 (member)" : "Member sub-wallet"}</option>
            </select>
          </label>

          <div className="metric">
            <div className="eyebrow">{zh ? "实时报价与可售库存" : "Quote & Live Sellable Capacity"}</div>
            <div className="metric-value">
              {quote ? quote.totalPrice : quoting ? "…" : "—"}{" "}
              <span className="muted">{quote?.currency ?? ""}</span>
            </div>
            {quote ? (
              <>
                <div className="metric-foot mono muted">
                  {quote.unitPrice}/{quote.metric} × {quote.unitsPerNode} × {quote.hoursPerDay}h × {quote.durationDays}d × {quote.nodeCount}
                </div>
                <div className="metric-foot row" style={{ gap: 8, flexWrap: "wrap", marginTop: 4 }}>
                  <Pill
                    label={zh ? `可售空闲整机: ${quote.sellableNodes ?? 0} 台` : `Sellable nodes: ${quote.sellableNodes ?? 0}`}
                    tone={enoughSellable ? "ready" : "failed"}
                  />
                  <Pill
                    label={zh ? `钱包余额: ${quote.walletBalance ?? "0.00"} ${quote.currency}` : `Balance: ${quote.walletBalance ?? "0.00"} ${quote.currency}`}
                    tone={sufficientBalance ? "ready" : "failed"}
                  />
                </div>
              </>
            ) : null}
            {quoteError ? <div className="field-hint error">{quoteError}</div> : null}
          </div>
        </div>
        <footer className="drawer-foot">
          {buyMut.error ? <div className="field-hint error">{errorLine(buyMut.error)}</div> : null}
          <button type="button" className="btn" onClick={onClose}>
            {zh ? "取消" : "Cancel"}
          </button>
          <button
            type="button"
            className="btn primary"
            disabled={!quote || !sufficientBalance || !enoughSellable || buyMut.pending}
            onClick={() => buyMut.run("create pool order", reqPayload)}
          >
            {buyMut.pending ? (zh ? "提交中…" : "Submitting…") : (zh ? "确认购买" : "Confirm Purchase")}
          </button>
        </footer>
      </div>
    </div>
  );
}
