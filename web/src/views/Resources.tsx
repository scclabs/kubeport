import { useEffect, useMemo, useState } from "react";
import { BookOpenIcon, CopyIcon, PlusIcon } from "lucide-react";
import {
  fetchFull,
  listFleetKind,
  listFleetResourcePools,
  patchKindMerge,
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
import { Skeleton } from "@/components/ui/skeleton";
import { translateColumnLabel } from "../fieldLabels";
import { useI18n, type MessageKey } from "../i18n";
import { SortArrowsIcon } from "../icons";
import {
  canMutateResource,
  defaultClusterTab,
  isClusterFeatureEnabled,
  isResourceAvailable,
} from "../rbac";
import {
  findResource,
  findTabGroupForResource,
  getPath,
  metaOf,
  phaseOf,
  type ResourceDef,
} from "../resources/definitions";
import { ResourceCreatePage } from "../resources/ResourceCreatePage";
import { PvcCreatePage } from "../resources/PvcCreatePage";
import { ResourceDetailPage, type DetailTab } from "../resources/ResourceDetailPage";
import {
  PvcSummaryPanel,
  ResourcePoolPanel,
  type RowClusterMeta,
} from "../resources/ResourcePanels";
import { isFullPageWorkload, WorkloadCreatePage } from "../resources/WorkloadCreatePage";
import type { WorkloadKindId } from "../resources/WorkloadFormParts";
import {
  consumePendingWorkloadDraft,
  extractWorkloadCloneDraft,
  parseSshEndpoint,
  type WorkloadCloneDraft,
} from "../mlPrefs";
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
import { Builds, HarborRegistryPanel } from "./ImageCenter";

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
  const imageBuildsEnabled = isClusterFeatureEnabled("imageBuilds", fleet.clusterCapabilities);
  const skipListFetch = def.id === "imagebuilds" && !imageBuildsEnabled;
  const canMutate =
    canMutateResource(def, fleet.capabilities, workspace) && !skipListFetch;
  const needsWorkspace = def.namespaced && !workspace && !fleet.capabilities.canViewAllScopes;
  const scope = def.namespaced ? workspace || undefined : undefined;

  const [clusterFilter, setClusterFilter] = useState<string>(() => routeCluster ?? "");

  const fleetList = useAsync(
    () =>
      needsWorkspace || skipListFetch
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
    [def.id, isPoolView, clusterFilter, scope, needsWorkspace, skipListFetch],
  );
  const [creating, setCreating] = useState(() => routeAction === "create" && canMutate);
  const [cloneDraft, setCloneDraft] = useState<WorkloadCloneDraft | undefined>(() =>
    routeAction === "create" && canMutate && isFullPageWorkload(def.id)
      ? consumePendingWorkloadDraft(def.id)
      : undefined,
  );
  const [inspecting, setInspecting] = useState<{
    object: Record<string, unknown>;
    tab: DetailTab;
    cluster?: string;
    expand?: boolean;
  } | null>(null);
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
      if (isFullPageWorkload(def.id)) {
        const pending = consumePendingWorkloadDraft(def.id);
        if (pending) setCloneDraft(pending);
      }
      setCreating(true);
    }
  }, [routeAction, canMutate, def.id]);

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
    if (matched) {
      setInspecting({ object: matched.object, tab: "overview", cluster: cl });
      return;
    }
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
  }, [filter, phaseFilter, clusterFilter, workspace]);

  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pagedItems = useMemo(() => {
    return items.slice((safePage - 1) * pageSize, safePage * pageSize);
  }, [items, safePage, pageSize]);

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
    () =>
      tabGroup
        ? tabGroup.tabs.filter((id) =>
            isResourceAvailable(id, fleet.capabilities, fleet.clusterCapabilities),
          )
        : [],
    [tabGroup, fleet.capabilities, fleet.clusterCapabilities],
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
    if (creating || inspecting) return;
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
  }, [creating, inspecting, pagedItems, selectedKey, clusterLookup]);

  const toggleSort = (colId: string) => {
    if (sortCol === colId) {
      setSortDir((d) => (d === "asc" ? "desc" : "asc"));
    } else {
      setSortCol(colId);
      setSortDir("asc");
    }
  };

  const showClusterColumn =
    (fleet.clusters?.length ?? 0) > 1 || (fleetList.data?.items ?? []).some((it) => Boolean(it.cluster));
  const showClusterFilterSelect = (fleet.clusters?.length ?? 0) > 1 || Boolean(clusterFilter);

  const hasInsetPanel =
    (isPoolView && allItems.length > 0) ||
    def.id === "imagebuilds" ||
    def.id === "persistentvolumeclaims";

  const cliListCmd = `kubectl get ${def.id}${def.namespaced && workspace ? ` -n ${workspace}` : ""}`;

  const closeCreate = () => {
    setCreating(false);
    setCloneDraft(undefined);
    if (routeAction) {
      navigate({
        view: "resource",
        tab: def.id,
        workspace: workspace || undefined,
        ...(clusterFilter ? { cluster: clusterFilter } : {}),
      });
    }
  };

  const startClone = (obj: Record<string, unknown>) => {
    if (!isFullPageWorkload(def.id)) return;
    setInspecting(null);
    setCloneDraft(extractWorkloadCloneDraft(def.id as WorkloadKindId, obj));
    setCreating(true);
  };

  const handleCreated = (
    created?: (ProjectedObject & Record<string, unknown>) | { name?: string },
    targetCluster?: string,
  ) => {
    setCreating(false);
    setCloneDraft(undefined);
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
        cloneFrom={cloneDraft}
        onCancel={closeCreate}
        onCreated={handleCreated}
      />
    );
  }

  if (creating && canMutate && def.id === "persistentvolumeclaims") {
    return (
      <PvcCreatePage
        def={def}
        workspace={workspace}
        workspaces={fleet.workspaces}
        clusters={fleet.clusters ?? []}
        initialCluster={clusterFilter || routeCluster || fleet.clusters?.[0]?.name || fleet.cluster?.name}
        workspaceSummary={fleet.workspaceSummary}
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
        isPlatformAdmin={fleet.capabilities.isPlatformAdmin}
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
      <ResourceDetailPage
        key={`${def.id}/${inspectNs}/${metaOf(inspecting.object).name}`}
        def={def}
        object={inspecting.object}
        initialTab={inspecting.tab}
        initialExpand={inspecting.expand}
        workspace={workspace}
        cluster={inspecting.cluster}
        readOnly={!inspectCanMutate}
        fileSessionEnabled={isClusterFeatureEnabled("fileSession", fleet.clusterCapabilities)}
        canManageFileServer={
          fleet.capabilities.isPlatformAdmin ||
          (fleet.capabilities.isWorkspaceAdmin && Boolean(inspectNs))
        }
        volumeTrashEnabled={isClusterFeatureEnabled("volumeTrash", fleet.clusterCapabilities)}
        devboxesEnabled={isClusterFeatureEnabled("devboxes", fleet.clusterCapabilities)}
        defaultRegistry={fleet.clusterCapabilities?.defaults?.registry}
        onClone={
          inspectCanMutate && isFullPageWorkload(def.id) ? startClone : undefined
        }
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
      />
    );
  }

  return (
    <Page>
      <PageHeader
        title={pageTitle}
        badges={<Badge variant="secondary">{scopeLabel}</Badge>}
        actions={
          <div className="flex items-center gap-1">
            <Button
              variant="ghost"
              size="sm"
              onClick={() => void copyText(cliListCmd, `${t("common.copy")}: ${cliListCmd}`)}
              title={cliListCmd}
            >
              <CopyIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
              <span className="font-mono text-xs">kubectl</span>
            </Button>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => navigate({ view: "docs", workspace: workspace || undefined })}
              title={t("nav.apiDocs")}
            >
              <BookOpenIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
              <span>{t("shell.helpDocs")}</span>
            </Button>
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
                {def.id === "persistentvolumeclaims" ? (
                  <PvcSummaryPanel
                    items={allItems}
                    workspace={workspace}
                    workspaceSummary={fleet.workspaceSummary}
                    volumeTrashEnabled={isClusterFeatureEnabled("volumeTrash", fleet.clusterCapabilities)}
                  />
                ) : null}
                {def.id === "imagebuilds" ? (
                  <HarborRegistryPanel
                    workspace={workspace}
                    canMutate={canMutateResource(def, fleet.capabilities, workspace)}
                    clusterCapabilities={fleet.clusterCapabilities}
                  />
                ) : null}
                {def.id === "imagebuilds" && canMutate && imageBuildsEnabled ? (
                  <Builds
                    workspace={workspace}
                    clusters={fleet.clusters ?? []}
                    initialCluster={clusterFilter || routeCluster}
                    defaultRegistry={fleet.clusterCapabilities?.defaults?.registry}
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
                    <Button
                      onClick={() => {
                        setCloneDraft(undefined);
                        setCreating(true);
                      }}
                    >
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
              totalCount={allItems.length}
              filteredTotal={items.length}
              page={safePage}
              pageSize={pageSize}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
              selectedKey={selectedKey}
              sortCol={sortCol}
              sortDir={sortDir}
              onSort={toggleSort}
              onSelect={setSelectedKey}
              onInspect={(object, tab, opts) =>
                setInspecting({
                  object,
                  tab,
                  cluster: clusterLookup.get(object)?.cluster,
                  expand: opts?.expand,
                })
              }
              onChanged={changed}
              onClone={canMutate && isFullPageWorkload(def.id) ? startClone : undefined}
              onCreate={() => {
                setCloneDraft(undefined);
                setCreating(true);
              }}
              onClearFilters={() => {
                setFilter("");
                setPhaseFilter("all");
                setClusterFilter("");
              }}
            />
          </>
        )}
      </PageBody>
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
  onChanged,
  onClone,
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
  onInspect: (obj: Record<string, unknown>, tab: DetailTab, opts?: { expand?: boolean }) => void;
  onChanged: () => void;
  onClone?: (obj: Record<string, unknown>) => void;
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
                  <div className="flex flex-col gap-3">
                    <Skeleton className="h-3.5 w-[35%]" />
                    <Skeleton className="h-3.5 w-[60%]" />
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
                const rowCanMutate = canMutateResource(def, capabilities, objNs);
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
                        {def.id === "devboxes" ? (() => {
                          const sshRaw = getPath(o, "status.endpoints.ssh");
                          const ssh =
                            typeof sshRaw === "string"
                              ? parseSshEndpoint(sshRaw, m.name, objNs || undefined)
                              : null;
                          return ssh ? (
                            <button
                              type="button"
                              className="ve-link-action font-mono"
                              title={ssh.sshCommand}
                              onClick={() =>
                                void copyText(
                                  ssh.sshCommand,
                                  zh ? `已复制 SSH 命令：${ssh.sshCommand}` : `Copied: ${ssh.sshCommand}`,
                                )
                              }
                            >
                              SSH
                            </button>
                          ) : null;
                        })() : null}
                        {(def.id === "devboxes" || def.id === "inferencedeployments") &&
                        rowCanMutate &&
                        objNs ? (
                          <WorkloadToggleAction
                            kind={def.id}
                            workspace={objNs}
                            name={m.name}
                            object={o}
                            phase={phase}
                            onChanged={onChanged}
                          />
                        ) : null}
                        {def.id === "traintasks" && rowCanMutate && objNs ? (
                          <TrainRerunAction
                            workspace={objNs}
                            name={m.name}
                            object={o}
                            onChanged={onChanged}
                          />
                        ) : null}
                        {def.id === "devboxes" && rowCanMutate && objNs && def.hasExec ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onInspect(o, "exec")}
                          >
                            Exec
                          </button>
                        ) : null}
                        {rowCanMutate && onClone ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onClone(o)}
                          >
                            {zh ? "克隆" : "Clone"}
                          </button>
                        ) : null}
                        {def.id === "trashedvolumes" &&
                        rowCanMutate &&
                        getPath(o, "spec.restore") !== true &&
                        getPath(o, "spec.purge") !== true ? (
                          <RestoreVolumeAction
                            workspace={objNs}
                            name={m.name}
                            onChanged={onChanged}
                          />
                        ) : null}
                        {def.id === "persistentvolumeclaims" &&
                        rowCanMutate &&
                        objNs &&
                        phase === "Bound" ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onInspect(o, "overview", { expand: true })}
                          >
                            {zh ? "扩容" : "Expand"}
                          </button>
                        ) : null}
                        {def.hasDiagnose && objNs ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onInspect(o, "diagnose")}
                          >
                            {zh ? "诊断" : "Diagnose"}
                          </button>
                        ) : null}
                        {def.hasLogs && objNs ? (
                          <button
                            type="button"
                            className="ve-link-action"
                            onClick={() => onInspect(o, "logs")}
                          >
                            {t("common.logs")}
                          </button>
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

function WorkloadToggleAction({
  kind,
  workspace,
  name,
  object,
  phase,
  onChanged,
}: {
  kind: "devboxes" | "inferencedeployments";
  workspace: string;
  name: string;
  object: Record<string, unknown>;
  phase: string;
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const usesSuspend = kind === "inferencedeployments";
  const isStopped = usesSuspend
    ? getPath(object, "spec.suspend") === true || phase.trim().toLowerCase() === "stopped"
    : (() => {
        const desired = String(getPath(object, "spec.desiredState") ?? "").trim().toLowerCase();
        return desired === "stopped" || (!desired && phase.trim().toLowerCase() === "stopped");
      })();
  const patchBody = usesSuspend
    ? { spec: { suspend: !isStopped } }
    : { spec: { desiredState: isStopped ? "Running" : "Stopped" } };

  const toggle = useMutation(
    () => patchKindMerge(kind, name, patchBody, workspace),
    () => {
      notify(
        isStopped
          ? zh
            ? `已启动 ${name}`
            : `Started ${name}`
          : zh
            ? `已停止 ${name}`
            : `Stopped ${name}`,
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
      onClick={() => toggle.run(`${isStopped ? "start" : "stop"} ${name}`, undefined)}
      title={toggle.error ? errorLine(toggle.error) : undefined}
    >
      {isStopped ? (zh ? "启动" : "Start") : zh ? "停止" : "Stop"}
    </button>
  );
}

function TrainRerunAction({
  workspace,
  name,
  object,
  onChanged,
}: {
  workspace: string;
  name: string;
  object: Record<string, unknown>;
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const currentRunID = Number(getPath(object, "spec.runID") ?? getPath(object, "status.runID") ?? 0);
  const nextRunID = (Number.isFinite(currentRunID) && currentRunID >= 0 ? Math.floor(currentRunID) : 0) + 1;

  const rerun = useMutation(
    () => patchKindMerge("traintasks", name, { spec: { runID: nextRunID } }, workspace),
    () => {
      notify(
        zh ? `已触发重跑 ${name} (Run #${nextRunID})` : `Re-running ${name} (Run #${nextRunID})`,
        "success",
      );
      onChanged();
    },
  );

  return (
    <button
      type="button"
      className="ve-link-action"
      disabled={rerun.pending}
      onClick={() => rerun.run(`rerun ${name}`, undefined)}
      title={
        rerun.error
          ? errorLine(rerun.error)
          : zh
            ? `递增 spec.runID → ${nextRunID} 重新调度训练`
            : `Increment spec.runID → ${nextRunID} to re-run`
      }
    >
      {zh ? "重跑" : "Re-run"}
    </button>
  );
}

function RestoreVolumeAction({
  workspace,
  name,
  onChanged,
}: {
  workspace: string;
  name: string;
  onChanged: () => void;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const restore = useMutation(
    () => patchKindMerge("trashedvolumes", name, { spec: { restore: true } }, workspace),
    () => {
      notify(zh ? `已触发恢复 ${name}` : `Restoring ${name}`, "success");
      onChanged();
    },
  );
  return (
    <button
      type="button"
      className="ve-link-action"
      disabled={restore.pending}
      onClick={() => restore.run(`restore ${name}`, undefined)}
      title={restore.error ? errorLine(restore.error) : undefined}
    >
      {zh ? "恢复" : "Restore"}
    </button>
  );
}
