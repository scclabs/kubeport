/**
 * The modern macOS-inspired KubePort hub console shell:
 *   - Left frosted sidebar with quick-jump ⌘K trigger, compact cluster &
 *     workspace scope selectors, colorful squircle icons, categorized platform
 *     navigation, and a pinned footer with theme switcher, terminal, & settings.
 *   - Right workspace pane hosting each view's unified toolbar, full-width
 *     scrollable surface, and a fixed bottom telemetry status bar.
 *   - Global Spotlight-style ⌘K Command Palette and glassmorphic ToastHost.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import {
  APIError,
  clusterOverview,
  hubVersion,
  listClusters,
  listFull,
  listV1Tenants,
  storedKey,
  subscribeKey,
  whoami as fetchWhoami,
  type Cluster,
  type VersionInfo,
  type Whoami,
} from "./api";
import { href, navigate, type Route } from "./router";
import {
  storedTenant,
  storeTenant,
  subscribeTenant,
  storedWorkspace,
  storeWorkspace,
  subscribeWorkspace,
} from "./workspace";
import { TerminalDrawer } from "./terminal";
import { CommandPalette } from "./CommandPalette";
import { ToastHost, notify } from "./toast";
import { nextThemeMode, useTheme, type ThemeMode } from "./theme";
import { nextLangMode, useI18n, type LangMode, type MessageKey } from "./i18n";
import { defaultClusterTab, getRoleCapabilities, isResourceTabVisible } from "./rbac";
import { Notice, ViewToolbar } from "./ui";
import type { Fleet, Telemetry, TenantSummary, WorkspaceSummary } from "./viewprops";
import { OverviewView } from "./views/Overview";
import { ClusterView } from "./views/Cluster";
import { TenantsView } from "./views/Tenants";
import { WorkspaceView } from "./views/Workspace";
import { SettingsView } from "./views/Settings";
import { MeteringView } from "./views/Metering";
import {
  RESOURCE_TAB_GROUPS,
  getPath,
  poolMetrics,
  type ResourceCategory,
} from "./resources/definitions";
import {
  GearGlyph,
  HomeIcon,
  MonitorIcon,
  MoonIcon,
  NavBadge,
  ProductEmblem,
  SearchIcon,
  SidebarToggleIcon,
  SunIcon,
  TerminalIcon,
  resourceVisual,
} from "./icons";

export type { Fleet, ViewProps } from "./viewprops";

const REFRESH_MS = 30_000;

export function App({ route }: { route: Route }) {
  const { t, tRole, langMode, locale, setLangMode } = useI18n();
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [version, setVersion] = useState<VersionInfo | undefined>(undefined);
  const [identity, setIdentity] = useState<Whoami | undefined>(undefined);
  const [tenants, setTenants] = useState<TenantSummary[]>([]);
  const [allWorkspaces, setAllWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [error, setError] = useState<string | undefined>(undefined);
  const [authRejected, setAuthRejected] = useState<boolean>(false);
  const [initialized, setInitialized] = useState<boolean>(false);
  const [hasKey, setHasKey] = useState<boolean>(() => Boolean(storedKey()));
  const [tenant, setTenantState] = useState<string>(() => storedTenant());
  const [workspace, setWorkspaceState] = useState<string>(() => storedWorkspace());
  const [terminalOpen, setTerminalOpen] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [paused, setPaused] = useState(false);
  const [statusText, setStatusText] = useState("");
  const [theme, setTheme] = useTheme();
  const [telemetryData, setTelemetryData] = useState<
    Omit<Telemetry, "paused" | "togglePause">
  >({});

  const capabilities = useMemo(() => getRoleCapabilities(identity), [identity]);

  const standalone = version?.mode === "standalone";
  const soleCluster = standalone ? clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? version?.cluster) : undefined;

  const activeCluster =
    route.view === "cluster" && route.cluster
      ? route.cluster
      : standaloneName ?? (clusters.find((c) => c.ready) ?? clusters[0])?.name;

  // Global ⌘K / Ctrl+K shortcut for Spotlight Command Palette
  useEffect(() => {
    const onKeyDown = (ev: KeyboardEvent) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        setPaletteOpen((open) => !open);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const loadTelemetry = useCallback(async (targetCluster: string | undefined) => {
    if (!targetCluster) {
      setTelemetryData({});
      return;
    }
    const [ovRes, poolsRes] = await Promise.allSettled([
      clusterOverview(targetCluster),
      listFull(targetCluster, "resourcepools"),
    ]);
    let podsRunning: number | undefined;
    let podsTotal: number | undefined;
    if (ovRes.status === "fulfilled" && ovRes.value.pods) {
      podsRunning = ovRes.value.pods.running;
      podsTotal = ovRes.value.pods.total;
    }
    let gpusUsed = 0;
    let gpusTotal = 0;
    let nodes = 0;
    let poolCount: number | undefined;
    if (poolsRes.status === "fulfilled") {
      const pools = poolsRes.value ?? [];
      poolCount = pools.length;
      for (const p of pools) {
        const pm = poolMetrics(p);
        gpusTotal += pm.totalGPU;
        gpusUsed += pm.allocatedGPU;
        nodes += pm.totalNodes;
      }
    }
    setTelemetryData({
      cluster: targetCluster,
      podsRunning,
      podsTotal,
      gpusUsed: poolCount !== undefined ? gpusUsed : undefined,
      gpusTotal: poolCount !== undefined ? gpusTotal : undefined,
      nodes: poolCount !== undefined ? nodes : undefined,
      poolCount,
    });
  }, []);

  const load = useCallback(async () => {
    const hadKey = Boolean(storedKey());
    try {
      const [clustersRes, versionRes, whoRes] = await Promise.allSettled([
        listClusters(),
        hubVersion(),
        fetchWhoami(),
      ]);
      const resolvedVersion = versionRes.status === "fulfilled" ? versionRes.value : undefined;
      if (resolvedVersion) {
        setVersion(resolvedVersion);
      }
      const isFleetMode = resolvedVersion?.mode === "fleet";
      const who = whoRes.status === "fulfilled" ? whoRes.value : undefined;
      setIdentity(who);
      const caps = getRoleCapabilities(who);

      if (clustersRes.status === "fulfilled") {
        const list = clustersRes.value.items;
        setClusters(list);
        setError(undefined);
        setAuthRejected(false);
        const primary = list.find((c) => c.ready) ?? list[0];
        if (primary) {
          const [wsRes, crdTenantRes, v1TenantRes] = await Promise.allSettled([
            listFull(primary.name, "workspaces"),
            caps.canViewTenants && !isFleetMode
              ? listFull(primary.name, "tenants")
              : Promise.resolve([]),
            caps.canViewTenants && isFleetMode
              ? listV1Tenants()
              : Promise.resolve({ items: [], total: 0 }),
          ]);

          // Build WorkspaceSummary[] preserving spec.tenant
          let wsList: WorkspaceSummary[] = [];
          if (wsRes.status === "fulfilled") {
            wsList = (wsRes.value ?? [])
              .map((obj) => {
                const name = String(getPath(obj, "metadata.name") ?? "");
                if (!name) return null;
                const displayName = getPath(obj, "spec.displayName");
                const specTenant = getPath(obj, "spec.tenant");
                const suspended = Boolean(getPath(obj, "spec.suspend"));
                return {
                  name,
                  displayName: typeof displayName === "string" ? displayName : undefined,
                  tenant: typeof specTenant === "string" ? specTenant : undefined,
                  suspended,
                } as WorkspaceSummary;
              })
              .filter((w): w is WorkspaceSummary => w !== null)
              .sort((a, b) => a.name.localeCompare(b.name));
          } else {
            const scoped = who?.workspaces ?? [];
            wsList = [...scoped]
              .filter(Boolean)
              .sort((a, b) => a.localeCompare(b))
              .map((name) => ({
                name,
                tenant: caps.homeTenant || undefined,
              }));
          }
          setAllWorkspaces(wsList);

          // Build TenantSummary[] according to layer mode & role
          const tenantMap = new Map<string, TenantSummary>();
          if (caps.canViewTenants && isFleetMode && v1TenantRes.status === "fulfilled") {
            for (const item of v1TenantRes.value.items ?? []) {
              const name = item.slug || item.id;
              if (!name) continue;
              tenantMap.set(name, {
                name,
                displayName: item.displayName || undefined,
                suspended: item.status === "SUSPENDED",
              });
            }
          } else if (caps.canViewTenants && crdTenantRes.status === "fulfilled") {
            for (const obj of crdTenantRes.value ?? []) {
              const name = String(getPath(obj, "metadata.name") ?? "");
              if (!name) continue;
              const displayName = getPath(obj, "spec.displayName");
              const suspended = Boolean(getPath(obj, "spec.suspend"));
              const wsCount = getPath(obj, "status.workspaceCount");
              tenantMap.set(name, {
                name,
                displayName: typeof displayName === "string" ? displayName : undefined,
                suspended,
                workspaceCount: typeof wsCount === "number" ? wsCount : undefined,
              });
            }
          }
          if (caps.isTenantAdmin) {
            for (const tn of caps.adminTenants) {
              if (!tenantMap.has(tn)) {
                tenantMap.set(tn, { name: tn });
              }
            }
          } else if (caps.isRegularUser && caps.homeTenant) {
            tenantMap.set(caps.homeTenant, { name: caps.homeTenant });
          }
          setTenants(
            Array.from(tenantMap.values()).sort((a, b) => a.name.localeCompare(b.name)),
          );
        }
      } else {
        const err = clustersRes.reason;
        if (err instanceof APIError && err.status === 401) {
          setClusters([]);
          setAuthRejected(hadKey);
        } else {
          setAuthRejected(false);
        }
        setError(err instanceof Error ? err.message : String(err));
        setAllWorkspaces([]);
        setTenants([]);
      }
    } finally {
      setInitialized(true);
    }
  }, []);

  useEffect(() => {
    void load();
    const unsubscribe = subscribeKey(() => {
      setHasKey(Boolean(storedKey()));
      void load();
    });
    return () => {
      unsubscribe();
    };
  }, [load]);

  useEffect(() => {
    if (paused) {
      return;
    }
    const timer = window.setInterval(() => {
      void load();
      void loadTelemetry(activeCluster);
    }, REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [paused, load, loadTelemetry, activeCluster]);

  useEffect(() => {
    if (clusters.length > 0 && activeCluster) {
      void loadTelemetry(activeCluster);
    }
  }, [clusters.length, activeCluster, loadTelemetry]);

  useEffect(() => subscribeWorkspace(setWorkspaceState), []);
  useEffect(() => subscribeTenant(setTenantState), []);

  // Reconcile stored tenant scope with the signed-in user's role.
  useEffect(() => {
    if (!initialized || !identity) return;
    if (capabilities.isTenantAdmin) {
      const allowed = tenants.map((x) => x.name);
      if (allowed.length > 0 && (!tenant || !allowed.includes(tenant))) {
        storeTenant(allowed[0]);
      }
    } else if (capabilities.isRegularUser) {
      if (tenant !== capabilities.homeTenant) {
        storeTenant(capabilities.homeTenant);
      }
    } else if (capabilities.isPlatformAdmin && tenant && tenants.length > 0) {
      if (!tenants.some((x) => x.name === tenant)) {
        storeTenant("");
      }
    }
  }, [initialized, identity, capabilities, tenants, tenant]);

  // Filter visible workspaces by the active tenant scope.
  const workspaces = useMemo(() => {
    if (capabilities.isRegularUser) {
      return allWorkspaces.map((w) => w.name);
    }
    if (!tenant) {
      return allWorkspaces.map((w) => w.name);
    }
    const filtered = allWorkspaces.filter(
      (w) => w.tenant === tenant || (!w.tenant && capabilities.isTenantAdmin && tenants.length <= 1),
    );
    return filtered.map((w) => w.name);
  }, [allWorkspaces, tenant, capabilities, tenants.length]);

  // Ensure non-platform-admins always hold a valid workspace scope to avoid
  // preventable HTTP 400 WORKSPACE_REQUIRED responses on namespaced kinds.
  useEffect(() => {
    if (!initialized || !identity) return;
    if (!capabilities.canViewAllScopes) {
      if (workspaces.length > 0 && (!workspace || !workspaces.includes(workspace))) {
        storeWorkspace(workspaces[0]);
      } else if (workspaces.length === 0 && workspace) {
        storeWorkspace("");
      }
    } else if (tenant && workspace && !workspaces.includes(workspace)) {
      storeWorkspace("");
    }
  }, [initialized, identity, capabilities.canViewAllScopes, tenant, workspaces, workspace]);

  const setWorkspace = useCallback(
    (next: string) => {
      storeWorkspace(next);
      if (route.view === "cluster" || route.view === "overview" || route.view === "metering") {
        navigate({ ...route, workspace: next || undefined });
      }
    },
    [route],
  );

  const setTenant = useCallback(
    (next: string) => {
      storeTenant(next);
      // Adjust workspace selection to remain consistent with the newly chosen tenant.
      const nextWsList = next
        ? allWorkspaces
            .filter(
              (w) => w.tenant === next || (!w.tenant && capabilities.isTenantAdmin && tenants.length <= 1),
            )
            .map((w) => w.name)
        : allWorkspaces.map((w) => w.name);
      if (!capabilities.canViewAllScopes) {
        const picked = nextWsList.includes(workspace) ? workspace : (nextWsList[0] ?? "");
        if (picked !== workspace) {
          storeWorkspace(picked);
        }
      } else if (workspace && !nextWsList.includes(workspace)) {
        storeWorkspace("");
      }
    },
    [allWorkspaces, capabilities, tenants.length, workspace],
  );

  const togglePause = useCallback(() => setPaused((p) => !p), []);
  const toggleSidebar = useCallback(() => setSidebarOpen((o) => !o), []);
  const openTerminal = useCallback(() => setTerminalOpen(true), []);
  const openCommandPalette = useCallback(() => setPaletteOpen(true), []);

  const fleet: Fleet = useMemo(
    () => ({
      clusters,
      version,
      whoami: identity,
      capabilities,
      tenants,
      allWorkspaces,
      workspaces,
      error,
      authRejected,
      telemetry: {
        ...telemetryData,
        paused,
        togglePause,
      },
      shell: {
        sidebarOpen,
        toggleSidebar,
        openTerminal,
        openCommandPalette,
        setStatusText,
      },
      reload: () => {
        void load();
        void loadTelemetry(activeCluster);
      },
    }),
    [
      clusters,
      version,
      identity,
      capabilities,
      tenants,
      allWorkspaces,
      workspaces,
      error,
      authRejected,
      telemetryData,
      paused,
      togglePause,
      sidebarOpen,
      toggleSidebar,
      openTerminal,
      openCommandPalette,
      load,
      loadTelemetry,
      activeCluster,
    ],
  );

  const noKey = !hasKey;
  const blocked = clusters.length === 0 && (Boolean(error) || noKey);
  const needsSignIn = noKey || (Boolean(error) && clusters.length === 0);

  const cycleTheme = () => {
    const next = nextThemeMode(theme);
    setTheme(next);
    const label =
      next === "system" ? t("theme.system") : next === "dark" ? t("theme.dark") : t("theme.light");
    notify(t("theme.toast", { mode: label }), "info");
  };

  const cycleLang = () => {
    const next = nextLangMode(langMode);
    setLangMode(next);
    const label =
      next === "auto" ? t("lang.autoLong") : next === "zh" ? t("lang.zh") : t("lang.en");
    notify(t("lang.toast", { mode: label }), "info");
  };

  const renderBody = () => {
    if (!initialized && hasKey && clusters.length === 0) {
      return (
        <>
          <ViewToolbar
            title={
              standaloneName
                ? t("shell.connectingTo", { name: standaloneName })
                : t("shell.connecting")
            }
            subtitle={t("shell.connectingSub")}
            fleet={fleet}
          />
          <div className="pane-scroll">
            <div className="pane-pad">
              <div className="card">
                <div className="skeleton" style={{ width: "45%", marginBottom: 10 }} />
                <div className="skeleton" style={{ width: "70%" }} />
              </div>
            </div>
          </div>
        </>
      );
    }

    if (blocked) {
      return (
        <>
          <ViewToolbar
            title={needsSignIn ? t("auth.signIn") : t("settings.title")}
            subtitle={
              standaloneName
                ? t("auth.subStandalone", { cluster: standaloneName })
                : t("auth.subFleet")
            }
            fleet={fleet}
          />
          <div className="pane-scroll">
            <div className="pane-pad auth-stage">
              <div className="auth-hero">
                <span className="brand-mark auth-mark" aria-hidden="true">
                  K
                </span>
                <div>
                  <h1 className="auth-title">
                    {needsSignIn ? t("auth.title") : t("auth.settingsTitle")}
                  </h1>
                  <p className="auth-lede">
                    {standalone
                      ? t("auth.ledeStandalone", { cluster: standaloneName ?? "local" })
                      : t("auth.ledeFleet")}
                  </p>
                </div>
              </div>
              {authRejected ? (
                <div style={{ marginBottom: 16 }}>
                  <Notice
                    kind="error"
                    message={t("auth.rejectedMsg")}
                    hint={t("auth.rejectedHint")}
                  />
                </div>
              ) : null}
              <SettingsView
                embedded
                route={route}
                fleet={fleet}
                tenant={tenant}
                setTenant={setTenant}
                workspace={workspace}
                setWorkspace={setWorkspace}
              />
            </div>
          </div>
        </>
      );
    }

    const props = { route, fleet, tenant, setTenant, workspace, setWorkspace };
    switch (route.view) {
      case "cluster":
        return <ClusterView {...props} />;
      case "tenants":
        return <TenantsView {...props} />;
      case "workspace":
        return <WorkspaceView {...props} />;
      case "metering":
        return <MeteringView {...props} />;
      case "settings":
        return <SettingsView {...props} />;
      default:
        return <OverviewView {...props} />;
    }
  };

  return (
    <div className="console-app">
      <TopConsoleBar
        route={route}
        fleet={fleet}
        tenant={tenant}
        setTenant={setTenant}
        workspace={workspace}
        setWorkspace={setWorkspace}
        theme={theme}
        onCycleTheme={cycleTheme}
        langMode={langMode}
        locale={locale}
        onCycleLang={cycleLang}
        roleLabel={identity ? tRole(capabilities.role) : undefined}
      />
      <div className={`shell ${sidebarOpen ? "" : "sidebar-collapsed"}`.trim()}>
        <Sidebar
          route={route}
          fleet={fleet}
          workspace={workspace}
          activeCluster={activeCluster}
          roleLabel={identity ? tRole(capabilities.role) : undefined}
        />
        <div className="workspace-pane">
          {renderBody()}
          <StatusBar
            fleet={fleet}
            tenant={tenant}
            workspace={workspace}
            activeCluster={activeCluster}
            statusText={statusText}
          />
        </div>
      </div>
      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        fleet={fleet}
        activeCluster={activeCluster}
        tenant={tenant}
        setTenant={setTenant}
        workspace={workspace}
        setWorkspace={setWorkspace}
      />
      <TerminalDrawer
        open={terminalOpen}
        onClose={() => setTerminalOpen(false)}
        workspace={workspace}
      />
      <ToastHost />
    </div>
  );
}

function formatVersionLabel(v?: string): string | undefined {
  if (!v) return undefined;
  return v.startsWith("v") ? v : `v${v}`;
}

function ThemeToggleButton({
  theme,
  onClick,
}: {
  theme: ThemeMode;
  onClick: () => void;
}) {
  const { t } = useI18n();
  const title =
    theme === "dark"
      ? t("theme.tip.dark")
      : theme === "light"
        ? t("theme.tip.light")
        : t("theme.tip.system");
  return (
    <button
      type="button"
      className="icon-btn ghost"
      onClick={onClick}
      title={title}
      aria-label={title}
    >
      {theme === "dark" ? <MoonIcon /> : theme === "light" ? <SunIcon /> : <MonitorIcon />}
    </button>
  );
}

function LangToggleButton({
  langMode,
  locale,
  onClick,
}: {
  langMode: LangMode;
  locale: "zh" | "en";
  onClick: () => void;
}) {
  const { t } = useI18n();
  const title =
    langMode === "auto"
      ? t("lang.tip.auto")
      : langMode === "zh"
        ? t("lang.tip.zh")
        : t("lang.tip.en");
  const shortLabel = locale === "zh" ? "中文" : "EN";
  return (
    <button
      type="button"
      className={`topbar-text-btn lang-btn ${langMode === "auto" ? "is-auto" : ""}`.trim()}
      onClick={onClick}
      title={title}
      aria-label={title}
    >
      <span>{shortLabel}</span>
    </button>
  );
}

function TopConsoleBar({
  route,
  fleet,
  tenant,
  setTenant,
  workspace,
  setWorkspace,
  theme,
  onCycleTheme,
  langMode,
  locale,
  onCycleLang,
  roleLabel,
}: {
  route: Route;
  fleet: Fleet;
  tenant: string;
  setTenant: (tenant: string) => void;
  workspace: string;
  setWorkspace: (workspace: string) => void;
  theme: ThemeMode;
  onCycleTheme: () => void;
  langMode: LangMode;
  locale: "zh" | "en";
  onCycleLang: () => void;
  roleLabel?: string;
}) {
  const { t } = useI18n();
  const caps = fleet.capabilities;
  const standalone = fleet.version?.mode === "standalone";
  const soleCluster = standalone ? fleet.clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? fleet.version?.cluster) : undefined;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));
  const activeTab = route.view === "cluster" ? (route.tab ?? defaultClusterTab(caps)) : undefined;
  const scopedWs = workspace || undefined;
  const brandName = fleet.version?.brand?.trim() || "KubePort";
  const principal = fleet.whoami?.user || fleet.whoami?.principal || "";
  const avatarChar = (principal.charAt(0) || brandName.charAt(0) || "K").toUpperCase();

  const [wsDraft, setWsDraft] = useState(workspace);
  useEffect(() => setWsDraft(workspace), [workspace]);

  const applyWorkspace = (value: string) => {
    const trimmed = value.trim();
    setWorkspace(trimmed);
    if (route.view === "workspace") {
      navigate({ view: "workspace", workspace: trimmed || undefined });
    } else if (trimmed) {
      navigate({ ...route, workspace: trimmed });
    }
  };

  const showTenantSelector =
    caps.isPlatformAdmin ||
    (caps.isTenantAdmin && fleet.tenants.length > 0) ||
    (caps.isRegularUser && Boolean(caps.homeTenant));
  const canSwitchTenant =
    caps.isPlatformAdmin || (caps.isTenantAdmin && fleet.tenants.length > 1);

  return (
    <header className="topbar" aria-label="Global console header">
      <div className="topbar-left">
        <button
          type="button"
          className="icon-btn ghost"
          onClick={fleet.shell.toggleSidebar}
          title={fleet.shell.sidebarOpen ? t("shell.hideSidebar") : t("shell.showSidebar")}
          aria-label={fleet.shell.sidebarOpen ? t("shell.hideSidebar") : t("shell.showSidebar")}
        >
          <SidebarToggleIcon />
        </button>

        <a className="topbar-brand" href={href({ view: "overview", workspace: scopedWs })}>
          <ProductEmblem size={22} />
          <span className="topbar-brand-name">{brandName}</span>
        </a>

        <a
          className={`topbar-home-pill ${route.view === "overview" ? "active" : ""}`.trim()}
          href={href({ view: "overview", workspace: scopedWs })}
        >
          <HomeIcon />
          <span>{t("nav.overviewShort")}</span>
        </a>

        <span className="topbar-divider" aria-hidden="true" />

        {/* Inline Context Switchers: Tenant / Workspace / Cluster (aligned with Volcengine top bar) */}
        <div className="topbar-scopes">
          {showTenantSelector ? (
            canSwitchTenant ? (
              <label className="topbar-scope" title={t("shell.tenant")}>
                <span className="topbar-scope-k">{t("shell.tenant")}</span>
                <select
                  aria-label={t("shell.tenant")}
                  value={tenant}
                  onChange={(ev) => {
                    const next = ev.target.value;
                    setTenant(next);
                    notify(
                      next
                        ? t("tenants.switchedToast", { name: next })
                        : t("tenants.allSwitchedToast"),
                      "info",
                    );
                  }}
                >
                  {caps.canViewAllScopes ? (
                    <option value="">{t("shell.allTenants", { n: fleet.tenants.length })}</option>
                  ) : null}
                  {fleet.tenants.map((ten) => (
                    <option key={ten.name} value={ten.name}>
                      {ten.displayName ? `${ten.displayName} (${ten.name})` : ten.name}
                    </option>
                  ))}
                  {tenant && !fleet.tenants.some((x) => x.name === tenant) ? (
                    <option value={tenant}>{tenant}</option>
                  ) : null}
                </select>
              </label>
            ) : (
              <div className="topbar-scope is-static" title={`${t("shell.tenant")}: ${tenant || caps.homeTenant}`}>
                <span className="topbar-scope-k">{t("shell.tenant")}</span>
                <span className="topbar-scope-v">{tenant || caps.homeTenant}</span>
              </div>
            )
          ) : null}

          <label className="topbar-scope" title={t("shell.workspaceFull")}>
            <span className="topbar-scope-k">{t("shell.workspace")}</span>
            {fleet.workspaces.length > 0 ? (
              <select
                aria-label={t("shell.workspaceFull")}
                value={workspace}
                onChange={(ev) => applyWorkspace(ev.target.value)}
              >
                {caps.canViewAllScopes ? (
                  <option value="">{t("shell.allWorkspaces", { n: fleet.workspaces.length })}</option>
                ) : null}
                {fleet.workspaces.map((ws) => (
                  <option key={ws} value={ws}>
                    {ws}
                  </option>
                ))}
                {workspace && !fleet.workspaces.includes(workspace) ? (
                  <option value={workspace}>{workspace}</option>
                ) : null}
              </select>
            ) : caps.canViewAllScopes ? (
              <input
                type="text"
                aria-label={t("shell.workspaceFull")}
                placeholder={t("shell.allWorkspacesPlaceholder")}
                value={wsDraft}
                spellCheck={false}
                autoComplete="off"
                onChange={(ev) => setWsDraft(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    applyWorkspace(wsDraft);
                  }
                }}
                onBlur={() => {
                  if (wsDraft.trim() !== workspace) {
                    applyWorkspace(wsDraft);
                  }
                }}
              />
            ) : (
              <span className="topbar-scope-v muted">{t("shell.noWorkspacesAvailable")}</span>
            )}
          </label>

          {!standalone && fleet.clusters.length > 0 ? (
            <label className="topbar-scope" title={t("shell.cluster")}>
              <span className="topbar-scope-k">{t("shell.cluster")}</span>
              <select
                aria-label={t("shell.cluster")}
                value={route.view === "cluster" ? (route.cluster ?? "") : ""}
                onChange={(ev) => {
                  const name = ev.target.value;
                  if (name) {
                    navigate({
                      view: "cluster",
                      cluster: name,
                      tab: activeTab ?? defaultClusterTab(caps),
                      workspace: scopedWs,
                    });
                  } else {
                    navigate({ view: "overview", workspace: scopedWs });
                  }
                }}
              >
                <option value="">{t("shell.allClusters", { n: fleet.clusters.length })}</option>
                {sorted.map((c) => (
                  <option key={c.name} value={c.name}>
                    {c.displayName || c.name}
                  </option>
                ))}
              </select>
            </label>
          ) : standaloneName ? (
            <div className="topbar-scope is-static" title={`${t("shell.cluster")}: ${standaloneName}`}>
              <span className="topbar-scope-k">{t("shell.cluster")}</span>
              <span className="topbar-scope-v">{standaloneName}</span>
            </div>
          ) : null}
        </div>
      </div>

      {/* Centered Global Search Trigger */}
      <button
        type="button"
        className="topbar-search"
        onClick={fleet.shell.openCommandPalette}
        title={t("shell.quickJumpTitle")}
      >
        <SearchIcon />
        <span className="topbar-search-placeholder">{t("shell.quickJump")}</span>
        <kbd className="kbd">⌘K</kbd>
      </button>

      {/* Right Utilities: Layer Mode, Language, Theme, Terminal, Global Config, User Avatar */}
      <div className="topbar-right">
        <span className={`brand-tag ${standalone ? "is-l1" : "is-l2"}`}>
          {standalone ? t("layer.l1Short") : t("layer.l2Short")}
        </span>
        <LangToggleButton langMode={langMode} locale={locale} onClick={onCycleLang} />
        <ThemeToggleButton theme={theme} onClick={onCycleTheme} />
        <button
          type="button"
          className="icon-btn ghost"
          onClick={fleet.shell.openTerminal}
          title={t("shell.openTerminal")}
          aria-label={t("shell.openTerminal")}
        >
          <TerminalIcon />
        </button>
        <a
          className={`topbar-text-btn ${route.view === "settings" ? "active" : ""}`.trim()}
          href={href({ view: "settings" })}
          title={t("shell.settingsTip")}
        >
          {t("nav.globalConfig")}
        </a>
        <a
          className="topbar-avatar"
          href={href({ view: "settings" })}
          title={
            principal
              ? `${principal}${roleLabel ? ` · ${roleLabel}` : ""}`
              : t("shell.notSignedIn")
          }
        >
          <span className="avatar-circle" aria-hidden="true">
            {avatarChar}
          </span>
          {roleLabel ? <span className={`role-pill role-${caps.role}`}>{roleLabel}</span> : null}
        </a>
      </div>
    </header>
  );
}

function Sidebar({
  route,
  fleet,
  workspace,
  activeCluster,
}: {
  route: Route;
  fleet: Fleet;
  workspace: string;
  activeCluster: string | undefined;
  roleLabel?: string;
}) {
  const { t, tCat, tRes } = useI18n();
  const caps = fleet.capabilities;
  const standalone = fleet.version?.mode === "standalone";
  const soleCluster = standalone ? fleet.clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? fleet.version?.cluster) : undefined;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));
  const currentClusterObj = fleet.clusters.find((c) => c.name === activeCluster) ?? soleCluster;

  const isClusterSurface = route.view === "cluster";
  const activeTab = isClusterSurface ? (route.tab ?? defaultClusterTab(caps)) : undefined;
  const scopedWs = workspace || undefined;

  const [collapsed, setCollapsed] = useState<Partial<Record<ResourceCategory, boolean>>>({});

  const toggleGroup = (id: ResourceCategory) => {
    setCollapsed((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  const tabUrl = (tab: string) =>
    href({
      view: "cluster",
      cluster: activeCluster ?? "",
      tab,
      workspace: scopedWs,
    });

  const groupLink = (groupId: string, badge?: string) => {
    const group = RESOURCE_TAB_GROUPS.find((g) => g.id === groupId);
    if (!group || !activeCluster) return null;
    const visibleTabs = group.tabs.filter((id) => isResourceTabVisible(id, caps));
    if (visibleTabs.length === 0) return null;
    const firstTab = visibleTabs.includes(group.defaultTab) ? group.defaultTab : visibleTabs[0];
    const isSingleFallback = visibleTabs.length === 1;
    const label = isSingleFallback
      ? tRes(firstTab, firstTab)
      : t(`nav.group.${group.id}` as MessageKey);
    const visualId = isSingleFallback ? firstTab : group.visualId;
    const isActive = Boolean(activeTab && visibleTabs.includes(activeTab));
    return (
      <SidebarLink
        key={group.id}
        id={visualId}
        label={label}
        hrefUrl={tabUrl(firstTab)}
        active={isActive}
        badge={badge}
      />
    );
  };

  const gpuPct =
    fleet.telemetry.gpusTotal && fleet.telemetry.gpusTotal > 0
      ? `${fleet.telemetry.gpusUsed ?? 0}/${fleet.telemetry.gpusTotal}`
      : fleet.telemetry.poolCount !== undefined
        ? String(fleet.telemetry.poolCount)
        : undefined;

  const footTitle =
    currentClusterObj?.displayName ||
    currentClusterObj?.name ||
    standaloneName ||
    "KubePort Hub";
  const footSubParts = [
    fleet.whoami?.user || fleet.whoami?.principal || t("shell.notSignedIn"),
    formatVersionLabel(fleet.version?.version),
  ].filter(Boolean);

  const renderNavSection = (
    catId: ResourceCategory,
    hasActive: boolean,
    items: React.ReactNode,
    beta?: boolean,
  ) => {
    const isCollapsed = Boolean(collapsed[catId]) && !hasActive;
    return (
      <div key={catId} className="nav-group">
        <button
          type="button"
          className="nav-group-head"
          aria-expanded={!isCollapsed}
          onClick={() => toggleGroup(catId)}
        >
          <span className="nav-group-title">
            <span>{tCat(catId)}</span>
            {beta ? <span className="nav-beta-tag">{t("nav.beta")}</span> : null}
          </span>
          <span className={`chev ${isCollapsed ? "collapsed" : ""}`.trim()} aria-hidden="true">
            ▾
          </span>
        </button>
        {!isCollapsed ? <div className="nav-group-items">{items}</div> : null}
      </div>
    );
  };

  const computeTabs = ["devboxes", "trainjobs", "trainjobgroups", "inferservices"];
  const experimentTabs = ["rljobs", "sandboxclaims", "sandboxpools", "sandboxes", "benchmarksuites"];
  const assetTabs = [
    "clusterimages",
    "imagerepositories",
    "imagebuilds",
    "imageregistries",
    "models",
    "modelversions",
    "datasets",
    "datasetversions",
    "publicdata",
    "sharedvolumes",
    "clouddisks",
    "objectmounts",
  ];
  const resourceTabs = ["queues", "resourcepools", "instancetypes"];
  const managementTabs = ["sshkeys", "sshroutes", "sshgateways", "usagerecords"];

  return (
    <aside className="sidebar" aria-label="Sidebar">
      {/* Product Header matching Volcengine MLP sidebar ("机器学习平台") */}
      <div className="sidebar-head">
        <a className="brand" href={href({ view: "overview", workspace: scopedWs })}>
          <ProductEmblem size={22} />
          <span className="brand-name">{t("nav.productTitle")}</span>
        </a>
      </div>

      {/* Compact Role-Aware Volcengine MLP 5-Domain Sidebar Navigation */}
      <nav className="nav" aria-label="Platform navigation">
        <SidebarLink
          id="overview"
          label={standalone ? t("nav.overviewL1") : t("nav.overview")}
          hrefUrl={href({ view: "overview", workspace: scopedWs })}
          active={route.view === "overview"}
          badge={!standalone && fleet.clusters.length > 0 ? String(fleet.clusters.length) : undefined}
        />

        {!standalone && sorted.length > 0 ? (
          <div className="nav-group">
            <div className="nav-group-head" style={{ cursor: "default" }}>
              <span>{t("shell.clusters")}</span>
              <span className="nav-badge">{sorted.length}</span>
            </div>
            <div className="nav-group-items">
              {sorted.map((c) => {
                const isActive = route.view === "cluster" && route.cluster === c.name;
                return (
                  <a
                    key={c.name}
                    className={`nav-item ${isActive ? "active" : ""}`.trim()}
                    href={href({
                      view: "cluster",
                      cluster: c.name,
                      tab: activeTab ?? defaultClusterTab(caps),
                      workspace: scopedWs,
                    })}
                  >
                    <span className="nav-item-left">
                      <span className={`cluster-dot ${c.ready ? "on" : ""}`.trim()} />
                      <span className="nav-item-label">{c.displayName || c.name}</span>
                    </span>
                    <span className="nav-badge">
                      {c.connectMode === "Tunnel" ? "tunnel" : "direct"}
                    </span>
                  </a>
                );
              })}
            </div>
          </div>
        ) : null}

        {/* 1. Training & Inference */}
        {activeCluster
          ? renderNavSection(
              "compute",
              Boolean(activeTab && computeTabs.includes(activeTab)),
              <>
                {computeTabs.map((id) => (
                  <SidebarLink
                    key={id}
                    id={id}
                    label={tRes(id, id)}
                    hrefUrl={tabUrl(id)}
                    active={activeTab === id}
                  />
                ))}
              </>,
            )
          : null}

        {/* 2. Experiments (Beta): RL Jobs + AI Sandboxes + Benchmarks */}
        {activeCluster
          ? renderNavSection(
              "experiments",
              Boolean(activeTab && experimentTabs.includes(activeTab)),
              <>
                <SidebarLink
                  id="rljobs"
                  label={tRes("rljobs", "RL jobs")}
                  hrefUrl={tabUrl("rljobs")}
                  active={activeTab === "rljobs"}
                />
                {groupLink("sandboxes")}
                <SidebarLink
                  id="benchmarksuites"
                  label={tRes("benchmarksuites", "Benchmarks")}
                  hrefUrl={tabUrl("benchmarksuites")}
                  active={activeTab === "benchmarksuites"}
                />
              </>,
              true,
            )
          : null}

        {/* 3. Assets: Image Registry + Models & Data + Storage & Mounts */}
        {activeCluster
          ? renderNavSection(
              "assets",
              Boolean(activeTab && assetTabs.includes(activeTab)),
              <>
                {groupLink("images")}
                {groupLink("models_data")}
                {groupLink("storage")}
              </>,
            )
          : null}

        {/* 4. Resources: Queues + Resource Groups / Flavors + Workspaces + Tenants */}
        {renderNavSection(
          "resources",
          route.view === "workspace" ||
            route.view === "tenants" ||
            activeTab === "workspaces" ||
            activeTab === "tenants" ||
            Boolean(activeTab && resourceTabs.includes(activeTab)),
          <>
            {activeCluster ? (
              <SidebarLink
                id="queues"
                label={tRes("queues", "Queues")}
                hrefUrl={tabUrl("queues")}
                active={activeTab === "queues"}
              />
            ) : null}
            {groupLink("resourcegroups", !caps.isRegularUser ? gpuPct : undefined)}
            <SidebarLink
              id="workspaces"
              label={t("nav.workspaces")}
              hrefUrl={href({ view: "workspace" })}
              active={route.view === "workspace" || activeTab === "workspaces"}
              badge={fleet.workspaces.length > 0 ? String(fleet.workspaces.length) : undefined}
            />
            {caps.canViewTenants ? (
              <SidebarLink
                id="tenants"
                label={caps.canManageTenants ? t("nav.tenants") : t("nav.myTenant")}
                hrefUrl={href({ view: "tenants" })}
                active={route.view === "tenants" || activeTab === "tenants"}
                badge={fleet.tenants.length > 0 ? String(fleet.tenants.length) : undefined}
              />
            ) : null}
          </>,
        )}

        {/* 5. Management: Global Config + Metering + Gateway & Keys */}
        {renderNavSection(
          "management",
          route.view === "settings" ||
            route.view === "metering" ||
            Boolean(activeTab && managementTabs.includes(activeTab)),
          <>
            <SidebarLink
              id="settings"
              label={t("nav.globalConfig")}
              hrefUrl={href({ view: "settings" })}
              active={route.view === "settings"}
            />
            <SidebarLink
              id="metering"
              label={t("nav.metering")}
              hrefUrl={href({ view: "metering", workspace: scopedWs })}
              active={route.view === "metering" || activeTab === "usagerecords"}
            />
            {groupLink("gateway")}
          </>,
        )}
      </nav>

      {/* Clean Compact Sidebar Footer */}
      <div className="sidebar-foot">
        <div className="sidebar-foot-meta" title={`${footTitle} — ${footSubParts.join(" · ")}`}>
          <div className="sidebar-foot-title">{footTitle}</div>
          <div className="sidebar-foot-sub">{footSubParts.join(" · ")}</div>
        </div>
        <div className="sidebar-foot-actions">
          <a
            className={`icon-btn ghost ${route.view === "settings" ? "active" : ""}`.trim()}
            href={href({ view: "settings" })}
            title={t("shell.settingsTip")}
            aria-label={t("nav.globalConfig")}
          >
            <GearGlyph size={14} />
          </a>
        </div>
      </div>
    </aside>
  );
}

function SidebarLink({
  id,
  label,
  hrefUrl,
  active,
  badge,
}: {
  id: string;
  label: string;
  hrefUrl: string;
  active: boolean;
  badge?: string;
}) {
  const { color, glyph } = resourceVisual(id);
  return (
    <a className={`nav-item ${active ? "active" : ""}`.trim()} href={hrefUrl}>
      <span className="nav-item-left">
        <NavBadge color={color} active={active}>
          {glyph}
        </NavBadge>
        <span className="nav-item-label">{label}</span>
      </span>
      {badge ? <span className="nav-badge">{badge}</span> : null}
    </a>
  );
}

function StatusBar({
  fleet,
  tenant,
  workspace,
  activeCluster,
  statusText,
}: {
  fleet: Fleet;
  tenant: string;
  workspace: string;
  activeCluster: string | undefined;
  statusText: string;
}) {
  const { t, tRole, locale } = useI18n();
  const { telemetry } = fleet;
  const readyCount = fleet.clusters.filter((c) => c.ready).length;
  const defaultParts = [
    fleet.whoami ? tRole(fleet.capabilities.role) : undefined,
    activeCluster
      ? `${t("shell.cluster")}: ${activeCluster}`
      : `${readyCount}/${fleet.clusters.length} ${t("common.ready")}`,
    tenant ? `${t("shell.tenant")}: ${tenant}` : undefined,
    workspace
      ? `${t("shell.workspaceFull")}: ${workspace}`
      : fleet.capabilities.canViewAllScopes
        ? t("shell.allWorkspacesPlaceholder")
        : undefined,
  ].filter(Boolean);
  const defaultLeft = defaultParts.join(" · ");

  return (
    <footer className="statusbar" aria-label="Cluster telemetry status">
      <div className="statusbar-left">{statusText || defaultLeft}</div>
      <div className="statusbar-right">
        {telemetry.gpusTotal !== undefined && telemetry.gpusTotal > 0 ? (
          <span className="status-metric" title="Allocated / Total GPUs across ResourcePools">
            <span className="status-dot blue" />
            <span>GPU</span>
            <strong>
              {telemetry.gpusUsed ?? 0}/{telemetry.gpusTotal}
            </strong>
          </span>
        ) : telemetry.nodes !== undefined && telemetry.nodes > 0 ? (
          <span className="status-metric" title="Total nodes across ResourcePools">
            <span className="status-dot blue" />
            <span>{locale === "zh" ? "节点" : "Nodes"}</span>
            <strong>{telemetry.nodes}</strong>
          </span>
        ) : null}

        {telemetry.podsTotal !== undefined ? (
          <span className="status-metric" title="Running / Total pods in cluster">
            <span className="status-dot green" />
            <span>Pods</span>
            <strong>
              {telemetry.podsRunning ?? 0}/{telemetry.podsTotal}
            </strong>
          </span>
        ) : null}

        {fleet.capabilities.canViewTenants && fleet.tenants.length > 0 ? (
          <span className="status-metric">
            <span className="status-dot purple" />
            <span>{t("shell.tenant")}</span>
            <strong>{fleet.tenants.length}</strong>
          </span>
        ) : null}

        <span className="status-metric">
          <span className="status-dot orange" />
          <span>{t("nav.workspaces")}</span>
          <strong>{fleet.workspaces.length}</strong>
        </span>

        <button
          type="button"
          className="status-metric status-metric-btn"
          onClick={telemetry.togglePause}
          title={telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
        >
          <span className={`status-dot ${telemetry.paused ? "gray" : "teal"}`.trim()} />
          <span>{telemetry.paused ? t("shell.paused") : locale === "zh" ? "实时" : "Live"}</span>
        </button>
      </div>
    </footer>
  );
}
