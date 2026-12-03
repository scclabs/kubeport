import { useEffect, useMemo, useState } from "react";
import { BookOpenIcon, CopyIcon, PlusIcon } from "lucide-react";
import {
  actKind,
  fetchFull,
  listFleetKind,
  listFleetResourcePools,
  type ProjectedObject,
} from "../api";
import { Page, PageBody, PageHeader } from "@/components/console/page";
import {
  DataTable,
  Table,
  TableActionCell,
  TableActionHead,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { NativeSelect } from "@/components/ui/native-select";
import { translateActionLabel, translateColumnLabel } from "../fieldLabels";
import { useI18n, type MessageKey } from "../i18n";
import { SortArrowsIcon } from "../icons";
import { canMutateResource, defaultClusterTab, isResourceTabVisible } from "../rbac";
import {
  findResource,
  findTabGroupForResource,
  getPath,
  metaOf,
  phaseOf,
  type ResourceDef,
} from "../resources/definitions";
import { ResourceCreatePage } from "../resources/ResourceCreatePage";
import { ResourceDetailPage } from "../resources/ResourceDetailPage";
import {
  LadderPanel,
  NetworkAccessPanel,
  PoolPanel,
  ResourcePoolPanel,
  RoleTopology,
  SandboxDrawer,
  type RowClusterMeta,
} from "../resources/ResourcePanels";
import { isFullPageWorkload, WorkloadCreatePage } from "../resources/WorkloadCreatePage";
import { href, navigate } from "../router";
import { copyText, notify } from "../toast";
import {
  ActionFilterBar,
  CardSubTabs,
  CompositeSearch,
  Empty,
  InlineFilterTabs,
  Notice,
  StatusBadge,
  TablePagination,
  phaseToneForObject,
  timeAgo,
} from "../ui";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import type { Fleet, ViewProps } from "../viewprops";
import { Builds } from "./ImageCenter";

type PhaseFilter = "all" | "active" | "pending" | "failed";
type SortDir = "asc" | "desc";

function classifyPhase(phase: string): Exclude<PhaseFilter, "all"> | "other" {
  const tone = phaseToneForObject(phase);
  if (tone === "ready") return "active";
  if (tone === "degraded") return "pending";
  if (tone === "failed") return "failed";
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
  const canMutate = canMutateResource(def, fleet.capabilities, workspace);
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
      .catch(() => {});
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
  const showClusterFilterSelect = (fleet.clusters?.length ?? 0) > 1 || Boolean(clusterFilter);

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
        .catch(() => {});
    }
  };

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
    <Page>
      <PageHeader
        title={pageTitle}
        badges={<Badge variant="secondary">{scopeLabel}</Badge>}
        actions={
          <Button
            variant="ghost"
            size="sm"
            onClick={() => void copyText(cliListCmd, `${t("common.copy")}: ${cliListCmd}`)}
            title={cliListCmd}
          >
            <BookOpenIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
            <span>{t("shell.helpDocs")}</span>
          </Button>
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

      <PageBody>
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
              <div className="flex flex-col gap-3">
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
                    <Button onClick={() => setCreating(true)}>
                      <PlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>
                        {t("cluster.newResource", { label: resTitle, kind: def.kind })}
                      </span>
                    </Button>
                  ) : (
                    <Badge variant="outline">{t("common.readOnly")}</Badge>
                  )}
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
                <div className="flex flex-wrap items-center gap-2">
                  {showClusterFilterSelect && (fleet.clusters?.length ?? 0) > 0 ? (
                    <NativeSelect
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
                    </NativeSelect>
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

          </>
        )}
      </PageBody>

      {debugging && canMutate ? (
        <SandboxDrawer
          workspace={debugging.ns || workspace}
          claim={debugging.name}
          cluster={debugging.cluster}
          onClose={() => setDebugging(null)}
          onChanged={changed}
        />
      ) : null}
    </Page>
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
    <TableHead>
      <button
        type="button"
        className={`th-sort ${active ? "sorted" : ""}`.trim()}
        onClick={() => onSort(id)}
      >
        <span>{label}</span>
        <SortArrowsIcon dir={active ? sortDir : undefined} />
      </button>
    </TableHead>
  );
}

function ResourceTable({
  def,
  workspace,
  canMutate,
  capabilities,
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
  const colSpan =
    4 + (def.namespaced ? 1 : 0) + (showClusterColumn ? 1 : 0) + def.columns.length;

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
    <div className="flex flex-col gap-3">
      <DataTable>
        <Table>
          <TableHeader>
            <TableRow className="hover:bg-transparent">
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
              <TableActionHead>{t("common.actions")}</TableActionHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {pending ? (
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={colSpan} className="px-6 py-7">
                  <div className="stack">
                    <div className="skeleton" style={{ width: "35%" }} />
                    <div className="skeleton" style={{ width: "60%" }} />
                  </div>
                </TableCell>
              </TableRow>
            ) : items.length === 0 ? (
              <TableEmpty colSpan={colSpan}>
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
              </TableEmpty>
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
                );
                const isSelected = selectedKey === rowKey;
                return (
                  <TableRow
                    key={rowKey}
                    data-state={isSelected ? "selected" : undefined}
                    onClick={() => onSelect(rowKey)}
                    onDoubleClick={() => onInspect(o, "overview")}
                  >
                    <TableCell>
                      <div className="flex flex-col gap-0.5">
                        <div className="flex items-center gap-1.5">
                          <button
                            type="button"
                            className="ve-table-link font-medium"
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
                            <CopyIcon className="h-3 w-3" aria-hidden="true" />
                          </button>
                        </div>
                        {disp ? <div className="font-mono text-[11.5px] text-muted-foreground">{m.name}</div> : null}
                      </div>
                    </TableCell>
                    <TableCell>
                      {phase ? (
                        <StatusBadge phase={phase} />
                      ) : (
                        <span className="text-muted-foreground">-</span>
                      )}
                    </TableCell>
                    {showClusterColumn ? (
                      <TableCell>
                        {cm?.cluster ? (
                          <div className="flex flex-col gap-0.5">
                            {onFilterCluster ? (
                              <button
                                type="button"
                                className="ve-link-action text-left font-mono"
                                title={zh ? `按集群 ${cm.cluster} 筛选` : `Filter by cluster ${cm.cluster}`}
                                onClick={(ev) => {
                                  ev.stopPropagation();
                                  onFilterCluster(cm.cluster);
                                }}
                              >
                                {cm.cluster}
                              </button>
                            ) : (
                              <span className="font-mono text-xs">{cm.cluster}</span>
                            )}
                            {cm.region ? (
                              <div className="font-mono text-[11px] text-muted-foreground">{cm.region}</div>
                            ) : null}
                          </div>
                        ) : (
                          <span className="text-muted-foreground">-</span>
                        )}
                      </TableCell>
                    ) : null}
                    {def.namespaced ? (
                      <TableCell className="font-mono text-xs text-muted-foreground">
                        {m.namespace || "-"}
                      </TableCell>
                    ) : null}
                    {def.columns.map((col) => {
                      const raw = col.value(o);
                      const zero = isZeroish(raw);
                      return (
                        <TableCell
                          key={col.label}
                          className={`${col.mono ? "font-mono text-xs" : ""} ${zero ? "text-muted-foreground" : ""}`.trim()}
                        >
                          <span className="cell-clip" title={raw}>
                            {raw === "—" ? "-" : raw}
                          </span>
                        </TableCell>
                      );
                    })}
                    <TableCell className="font-mono text-xs text-muted-foreground">
                      {timeAgo(m.creationTimestamp)}
                    </TableCell>
                    <TableActionCell onClick={(ev) => ev.stopPropagation()}>
                      <div className="inline-flex items-center justify-end gap-2.5">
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
                    </TableActionCell>
                  </TableRow>
                );
              })
            )}
          </TableBody>
        </Table>
      </DataTable>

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
