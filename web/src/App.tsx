/**
 * Volcengine Machine Learning Platform (MLP) Console Shell for Layer 1 & Layer 2:
 *   - 48px Global Top Console Bar (`#ffffff`) with far-left hamburger menu (`☰`),
 *     brand wordmark, soft-blue `🏠 总览` pill, Volcengine project/tenant/workspace
 *     (`<ScopeDiamondIcon />`) and cluster/region (`<RegionPinIcon />`) switchers,
 *     rounded pill search trigger (`⌘K`), live telemetry status, Web Terminal,
 *     Global Config, theme & language toggles, and circular user avatar.
 *   - 200px Left Product Sidebar (`#f6f8fa`, collapsible to a 52px icon rail) with
 *     circular AI brain emblem (`机器学习平台`), 5 Volcengine MLP domains
 *     (`训练 & 推理`, `实验管理 Beta`, `资产`, `资源`, `管理`), and bottom collapse bar.
 *   - Clean full-height right content canvas without IDE clutter.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import {
  APIError,
  clusterOverview,
  hubVersion,
  listClusters,
  listFull,
  storedKey,
  subscribeKey,
  whoami as fetchWhoami,
  type Cluster,
  type VersionInfo,
  type Whoami,
} from "./api";
import { href, navigate, type Route } from "./router";
import {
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
import { Notice, PageHeader } from "./ui";
import type { Fleet, Telemetry, WorkspaceSummary } from "./viewprops";
import { OverviewView } from "./views/Overview";
import { ClusterView } from "./views/Cluster";
import { UsersView } from "./views/Users";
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
  BrandFlameEmblem,
  HamburgerIcon,
  HomeIcon,
  MonitorIcon,
  MoonIcon,
  NavBadge,
  ProductEmblem,
  RegionPinIcon,
  ScopeDiamondIcon,
  SearchIcon,
  SidebarCollapseIcon,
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
  const [allWorkspaces, setAllWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [error, setError] = useState<string | undefined>(undefined);
  const [authRejected, setAuthRejected] = useState<boolean>(false);
  const [initialized, setInitialized] = useState<boolean>(false);
  const [hasKey, setHasKey] = useState<boolean>(() => Boolean(storedKey()));
  const [workspace, setWorkspaceState] = useState<string>(() => storedWorkspace());
  const [terminalOpen, setTerminalOpen] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [paused, setPaused] = useState(false);
  const [, setStatusText] = useState("");
  const [theme, setTheme] = useTheme();
  const [telemetryData, setTelemetryData] = useState<
    Omit<Telemetry, "paused" | "togglePause">
  >({});

  const capabilities = useMemo(() => getRoleCapabilities(identity), [identity]);

  const soleCluster = clusters[0];
  const clusterName = soleCluster?.name ?? version?.cluster;

  const activeCluster =
    route.view === "cluster" && route.cluster ? route.cluster : clusterName;

  // Global ⌘K / Ctrl+K shortcut for Command Palette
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
      const who = whoRes.status === "fulfilled" ? whoRes.value : undefined;
      setIdentity(who);

      if (clustersRes.status === "fulfilled") {
        const list = clustersRes.value.items;
        setClusters(list);
        setError(undefined);
        setAuthRejected(false);
        const primary = list[0];
        if (primary) {
          const [wsRes] = await Promise.allSettled([
            listFull(primary.name, "workspaces"),
          ]);

          let wsList: WorkspaceSummary[] = [];
          if (wsRes.status === "fulfilled") {
            wsList = (wsRes.value ?? [])
              .map((obj) => {
                const name = String(getPath(obj, "metadata.name") ?? "");
                if (!name) return null;
                const displayName = getPath(obj, "spec.displayName");
                const cohort = getPath(obj, "spec.cohort");
                const suspended = Boolean(getPath(obj, "spec.suspend"));
                return {
                  name,
                  displayName: typeof displayName === "string" ? displayName : undefined,
                  cohort: typeof cohort === "string" ? cohort : undefined,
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
              .map((name) => ({ name }));
          }
          setAllWorkspaces(wsList);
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

  const workspaces = useMemo(() => allWorkspaces.map((w) => w.name), [allWorkspaces]);

  useEffect(() => {
    if (!initialized || !identity) return;
    if (!capabilities.canViewAllScopes) {
      if (workspaces.length > 0 && (!workspace || !workspaces.includes(workspace))) {
        storeWorkspace(workspaces[0]);
      } else if (workspaces.length === 0 && workspace) {
        storeWorkspace("");
      }
    }
  }, [initialized, identity, capabilities.canViewAllScopes, workspaces, workspace]);

  const setWorkspace = useCallback(
    (next: string) => {
      storeWorkspace(next);
      if (route.view === "cluster" || route.view === "overview" || route.view === "metering") {
        navigate({ ...route, workspace: next || undefined });
      }
    },
    [route],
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
        <div className="pane-scroll">
          <PageHeader
            title={
              clusterName
                ? t("shell.connectingTo", { name: clusterName })
                : t("shell.connecting")
            }
            subtitle={t("shell.connectingSub")}
          />
          <div className="pane-pad">
            <div className="card">
              <div className="skeleton" style={{ width: "45%", marginBottom: 10 }} />
              <div className="skeleton" style={{ width: "70%" }} />
            </div>
          </div>
        </div>
      );
    }

    if (blocked) {
      return (
        <div className="pane-scroll">
          <PageHeader
            title={needsSignIn ? t("auth.signIn") : t("settings.title")}
            subtitle={t("auth.subStandalone", { cluster: clusterName ?? "local" })}
          />
          <div className="pane-pad auth-stage">
            <div className="auth-hero">
              <ProductEmblem size={36} />
              <div>
                <h2 className="auth-title">
                  {needsSignIn ? t("auth.title") : t("auth.settingsTitle")}
                </h2>
                <p className="auth-lede">
                  {t("auth.ledeStandalone", { cluster: clusterName ?? "local" })}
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
              workspace={workspace}
              setWorkspace={setWorkspace}
            />
          </div>
        </div>
      );
    }

    const props = { route, fleet, workspace, setWorkspace };
    switch (route.view) {
      case "cluster":
        return <ClusterView {...props} />;
      case "users":
        return <UsersView {...props} />;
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
          collapsed={!sidebarOpen}
        />
        <main className="workspace-pane">{renderBody()}</main>
      </div>
      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        fleet={fleet}
        activeCluster={activeCluster}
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
      className={`topbar-lang-btn ${langMode === "auto" ? "is-auto" : ""}`.trim()}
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
  const soleCluster = fleet.clusters[0];
  const clusterDisplay = soleCluster?.displayName || soleCluster?.name || fleet.version?.cluster;
  const scopedWs = workspace || undefined;
  const brandName = fleet.version?.brand?.trim() || "KubePort";
  const principal = fleet.whoami?.user || fleet.whoami?.principal || "";
  const avatarChar = (principal.charAt(0) || brandName.charAt(0) || "W").toUpperCase();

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

  const { telemetry } = fleet;
  const gpuTelemetryLabel =
    telemetry.gpusTotal !== undefined && telemetry.gpusTotal > 0
      ? `GPU ${telemetry.gpusUsed ?? 0}/${telemetry.gpusTotal}`
      : undefined;

  return (
    <header className="topbar" aria-label="Global console header">
      <div className="topbar-left">
        <button
          type="button"
          className="icon-btn ghost topbar-menu-btn"
          onClick={fleet.shell.toggleSidebar}
          title={fleet.shell.sidebarOpen ? t("shell.hideSidebar") : t("shell.showSidebar")}
          aria-label={fleet.shell.sidebarOpen ? t("shell.hideSidebar") : t("shell.showSidebar")}
        >
          <HamburgerIcon />
        </button>

        <a className="topbar-brand" href={href({ view: "overview", workspace: scopedWs })}>
          <BrandFlameEmblem size={20} />
          <span className="topbar-brand-name">{brandName}</span>
        </a>

        <a
          className={`topbar-home-pill ${route.view === "overview" ? "active" : ""}`.trim()}
          href={href({ view: "overview", workspace: scopedWs })}
        >
          <HomeIcon />
          <span>{t("nav.overviewShort")}</span>
        </a>

        {/* Context Switchers: Workspace (◇) + Cluster (📍) */}
        <div className="topbar-scopes">
          <label className="topbar-scope" title={t("shell.workspaceFull")}>
            <span className="topbar-scope-icon">
              <ScopeDiamondIcon />
            </span>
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

          {clusterDisplay ? (
            <div className="topbar-scope is-static" title={`${t("shell.cluster")}: ${clusterDisplay}`}>
              <span className="topbar-scope-icon">
                <RegionPinIcon />
              </span>
              <span className="topbar-scope-v">{clusterDisplay}</span>
            </div>
          ) : null}
        </div>
      </div>

      {/* Rounded Pill Global Search Trigger */}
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

      {/* Right Console Utilities */}
      <div className="topbar-right">
        <button
          type="button"
          className={`topbar-live-pill ${telemetry.paused ? "is-paused" : ""}`.trim()}
          onClick={telemetry.togglePause}
          title={telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
        >
          <span className={`status-dot ${telemetry.paused ? "orange" : "green"}`.trim()} />
          <span>{gpuTelemetryLabel ?? t("layer.l1Short")}</span>
        </button>

        <button
          type="button"
          className="topbar-text-btn"
          onClick={fleet.shell.openTerminal}
          title={t("shell.openTerminal")}
        >
          <TerminalIcon />
          <span>{t("shell.openTerminal")}</span>
        </button>

        <a
          className={`topbar-text-btn ${route.view === "settings" ? "active" : ""}`.trim()}
          href={href({ view: "settings" })}
          title={t("shell.settingsTip")}
        >
          {t("nav.globalConfig")}
        </a>

        <ThemeToggleButton theme={theme} onClick={onCycleTheme} />
        <LangToggleButton langMode={langMode} locale={locale} onClick={onCycleLang} />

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
          {roleLabel && !caps.isRegularUser ? (
            <span className={`role-pill role-${caps.role}`}>{roleLabel}</span>
          ) : null}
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
  collapsed,
}: {
  route: Route;
  fleet: Fleet;
  workspace: string;
  activeCluster: string | undefined;
  collapsed: boolean;
}) {
  const { t, tCat, tRes } = useI18n();
  const caps = fleet.capabilities;

  const isClusterSurface = route.view === "cluster";
  const activeTab = isClusterSurface ? (route.tab ?? defaultClusterTab(caps)) : undefined;
  const scopedWs = workspace || undefined;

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
        collapsed={collapsed}
      />
    );
  };

  const gpuPct =
    fleet.telemetry.gpusTotal && fleet.telemetry.gpusTotal > 0
      ? `${fleet.telemetry.gpusUsed ?? 0}/${fleet.telemetry.gpusTotal}`
      : undefined;

  const renderGroupTitle = (catId: ResourceCategory, beta?: boolean) => {
    if (collapsed) {
      return <div className="nav-rail-divider" aria-hidden="true" />;
    }
    return (
      <div className="nav-group-label">
        <span>{tCat(catId)}</span>
        {beta ? <span className="nav-beta-tag">{t("nav.beta")}</span> : null}
      </div>
    );
  };

  const computeTabs = ["devboxes", "trainjobs", "trainjobgroups", "inferservices"];
  const verLabel = formatVersionLabel(fleet.version?.version);

  return (
    <aside className={`sidebar ${collapsed ? "is-rail" : ""}`.trim()} aria-label="Product sidebar">
      {/* Volcengine MLP Product Header (`机器学习平台`) */}
      <div className="sidebar-head">
        <a
          className="brand"
          href={href({ view: "overview", workspace: scopedWs })}
          title={t("nav.productTitle")}
        >
          <ProductEmblem size={24} />
          {!collapsed ? <span className="brand-name">{t("nav.productTitle")}</span> : null}
        </a>
      </div>

      {/* Volcengine MLP 5-Domain Menu */}
      <nav className="nav" aria-label="Platform navigation">
        <SidebarLink
          id="overview"
          label={t("nav.overviewL1")}
          hrefUrl={href({ view: "overview", workspace: scopedWs })}
          active={route.view === "overview"}
          collapsed={collapsed}
        />

        {/* 1. 训练 & 推理 */}
        {activeCluster ? (
          <div className="nav-group">
            {renderGroupTitle("compute")}
            <div className="nav-group-items">
              {computeTabs.map((id) => (
                <SidebarLink
                  key={id}
                  id={id}
                  label={tRes(id, id)}
                  hrefUrl={tabUrl(id)}
                  active={activeTab === id}
                  dot={id === "devboxes" || id === "trainjobs"}
                  collapsed={collapsed}
                />
              ))}
            </div>
          </div>
        ) : null}

        {/* 2. 实验管理 Beta */}
        {activeCluster ? (
          <div className="nav-group">
            {renderGroupTitle("experiments", true)}
            <div className="nav-group-items">
              <SidebarLink
                id="rljobs"
                label={tRes("rljobs", "RL jobs")}
                hrefUrl={tabUrl("rljobs")}
                active={activeTab === "rljobs"}
                collapsed={collapsed}
              />
              {groupLink("sandboxes")}
              <SidebarLink
                id="benchmarksuites"
                label={tRes("benchmarksuites", "Benchmarks")}
                hrefUrl={tabUrl("benchmarksuites")}
                active={activeTab === "benchmarksuites"}
                collapsed={collapsed}
              />
            </div>
          </div>
        ) : null}

        {/* 3. 资产 */}
        {activeCluster ? (
          <div className="nav-group">
            {renderGroupTitle("assets")}
            <div className="nav-group-items">
              {groupLink("images")}
              {groupLink("models_data")}
              {groupLink("storage")}
            </div>
          </div>
        ) : null}

        {/* 4. 资源 */}
        <div className="nav-group">
          {renderGroupTitle("resources")}
          <div className="nav-group-items">
            {activeCluster ? (
              <SidebarLink
                id="queues"
                label={tRes("queues", "Queues")}
                hrefUrl={tabUrl("queues")}
                active={activeTab === "queues"}
                collapsed={collapsed}
              />
            ) : null}
            {groupLink("resourcegroups", !caps.isRegularUser ? gpuPct : undefined)}
            <SidebarLink
              id="workspaces"
              label={t("nav.workspaces")}
              hrefUrl={href({ view: "workspace" })}
              active={route.view === "workspace" || activeTab === "workspaces"}
              badge={fleet.workspaces.length > 0 ? String(fleet.workspaces.length) : undefined}
              collapsed={collapsed}
            />
            {caps.canManageUsers ? (
              <SidebarLink
                id="users"
                label={t("nav.users")}
                hrefUrl={href({ view: "users" })}
                active={route.view === "users"}
                collapsed={collapsed}
              />
            ) : null}
          </div>
        </div>

        {/* 5. 管理 */}
        <div className="nav-group">
          {renderGroupTitle("management")}
          <div className="nav-group-items">
            <SidebarLink
              id="settings"
              label={t("nav.globalConfig")}
              hrefUrl={href({ view: "settings" })}
              active={route.view === "settings"}
              collapsed={collapsed}
            />
            <SidebarLink
              id="metering"
              label={t("nav.metering")}
              hrefUrl={href({ view: "metering", workspace: scopedWs })}
              active={route.view === "metering" || activeTab === "usagerecords"}
              collapsed={collapsed}
            />
            {groupLink("gateway")}
          </div>
        </div>
      </nav>

      {/* Volcengine MLP Bottom Collapse Bar (`volc-menu-collapse-btn`) */}
      <div className="sidebar-foot">
        <button
          type="button"
          className="sidebar-collapse-btn"
          onClick={fleet.shell.toggleSidebar}
          title={collapsed ? t("shell.showSidebar") : t("shell.hideSidebar")}
          aria-label={collapsed ? t("shell.showSidebar") : t("shell.hideSidebar")}
        >
          <SidebarCollapseIcon collapsed={collapsed} />
        </button>
        {!collapsed ? (
          <span className="sidebar-foot-ver">
            {t("layer.l1Short")}
            {verLabel ? ` · ${verLabel}` : ""}
          </span>
        ) : null}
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
  dot,
  collapsed,
}: {
  id: string;
  label: string;
  hrefUrl: string;
  active: boolean;
  badge?: string;
  dot?: boolean;
  collapsed?: boolean;
}) {
  const { color, glyph } = resourceVisual(id);
  return (
    <a
      className={`nav-item ${active ? "active" : ""} ${collapsed ? "is-rail" : ""}`.trim()}
      href={hrefUrl}
      title={collapsed ? label : undefined}
    >
      <span className="nav-item-left">
        <NavBadge color={color} active={active}>
          {glyph}
        </NavBadge>
        {!collapsed ? (
          <span className="nav-item-label">
            <span>{label}</span>
            {dot ? <span className="nav-feature-dot" aria-hidden="true" /> : null}
          </span>
        ) : null}
      </span>
      {!collapsed && badge ? <span className="nav-badge">{badge}</span> : null}
    </a>
  );
}
