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
  listKind,
  storedKey,
  subscribeKey,
  whoami as fetchWhoami,
  type Cluster,
  type VersionInfo,
  type Whoami,
} from "./api";
import { href, navigate, type Route } from "./router";
import { storedWorkspace, storeWorkspace, subscribeWorkspace } from "./workspace";
import { TerminalDrawer } from "./terminal";
import { CommandPalette } from "./CommandPalette";
import { ToastHost, notify } from "./toast";
import { nextThemeMode, useTheme } from "./theme";
import { Notice, ViewToolbar } from "./ui";
import type { Fleet, Telemetry } from "./viewprops";
import { OverviewView } from "./views/Overview";
import { ClusterView } from "./views/Cluster";
import { WorkspaceView } from "./views/Workspace";
import { SettingsView } from "./views/Settings";
import { MeteringView } from "./views/Metering";
import { CATEGORIES, RESOURCES, getPath, type ResourceCategory } from "./resources/definitions";
import {
  GearGlyph,
  MonitorIcon,
  MoonIcon,
  NavBadge,
  SearchIcon,
  SidebarToggleIcon,
  SunIcon,
  TerminalIcon,
  resourceVisual,
} from "./icons";

export type { Fleet, ViewProps } from "./viewprops";

const REFRESH_MS = 30_000;

export function App({ route }: { route: Route }) {
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [version, setVersion] = useState<VersionInfo | undefined>(undefined);
  const [identity, setIdentity] = useState<Whoami | undefined>(undefined);
  const [workspaces, setWorkspaces] = useState<string[]>([]);
  const [error, setError] = useState<string | undefined>(undefined);
  const [authRejected, setAuthRejected] = useState<boolean>(false);
  const [initialized, setInitialized] = useState<boolean>(false);
  const [hasKey, setHasKey] = useState<boolean>(() => Boolean(storedKey()));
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
        const total = Number(getPath(p, "status.totalGPUs") ?? 0);
        const free = Number(getPath(p, "status.availableGPUs") ?? 0);
        const n = Number(getPath(p, "status.nodeCount") ?? 0);
        gpusTotal += total;
        gpusUsed += Math.max(0, total - free);
        nodes += n;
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
      if (versionRes.status === "fulfilled") {
        setVersion(versionRes.value);
      }
      if (whoRes.status === "fulfilled") {
        setIdentity(whoRes.value);
      } else {
        setIdentity(undefined);
      }
      if (clustersRes.status === "fulfilled") {
        const list = clustersRes.value.items;
        setClusters(list);
        setError(undefined);
        setAuthRejected(false);
        const primary = list.find((c) => c.ready) ?? list[0];
        if (primary) {
          try {
            const wsRes = await listKind(primary.name, "workspaces");
            const names = (wsRes.items ?? [])
              .map((w) => w.name)
              .filter(Boolean)
              .sort((a, b) => a.localeCompare(b));
            setWorkspaces(names);
          } catch {
            const scoped = whoRes.status === "fulfilled" ? (whoRes.value.workspaces ?? []) : [];
            setWorkspaces([...scoped].sort((a, b) => a.localeCompare(b)));
          }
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
        setWorkspaces([]);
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
    notify(`Appearance: ${next === "system" ? "Match System" : next === "dark" ? "Dark Mode" : "Light Mode"}`, "info");
  };

  const renderBody = () => {
    if (!initialized && hasKey && clusters.length === 0) {
      return (
        <>
          <ViewToolbar
            title={standaloneName ? `Connecting to ${standaloneName}…` : "Connecting…"}
            subtitle="Verifying credentials and loading cluster inventory"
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
            title={needsSignIn ? "Sign in" : "Settings"}
            subtitle={
              standaloneName
                ? `Cluster ${standaloneName} · authentication required`
                : "Authenticate with your account or API key"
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
                    {needsSignIn ? "Sign in to KubePort" : "Cluster Settings"}
                  </h1>
                  <p className="auth-lede">
                    {standalone
                      ? `Manage compute cluster ${standaloneName ?? "local"} through the KubePort semantic API gateway.`
                      : "Unified AI infrastructure control plane across your registered GPU compute clusters."}
                  </p>
                </div>
              </div>
              {authRejected ? (
                <div style={{ marginBottom: 16 }}>
                  <Notice
                    kind="error"
                    message="Your saved session or API key was rejected (HTTP 401)."
                    hint="The previous session may have expired or been invalidated after a gateway restart. Sign in again below."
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
        </>
      );
    }

    const props = { route, fleet, workspace, setWorkspace };
    switch (route.view) {
      case "cluster":
        return <ClusterView {...props} />;
      case "workspace":
        return <WorkspaceView {...props} />;
      case "metering":
        return <MeteringView {...props} />;
      case "settings":
        return <SettingsView {...props} />;
      default:
        if (soleCluster) {
          return (
            <ClusterView
              {...props}
              route={{
                view: "cluster",
                cluster: soleCluster.name,
                tab: route.tab,
                workspace: route.workspace,
              }}
            />
          );
        }
        return <OverviewView {...props} />;
    }
  };

  return (
    <div className={`shell ${sidebarOpen ? "" : "sidebar-collapsed"}`.trim()}>
      <Sidebar
        route={route}
        fleet={fleet}
        workspace={workspace}
        setWorkspace={setWorkspace}
        activeCluster={activeCluster}
        theme={theme}
        onCycleTheme={cycleTheme}
      />
      <div className="workspace-pane">
        {renderBody()}
        <StatusBar
          fleet={fleet}
          workspace={workspace}
          activeCluster={activeCluster}
          statusText={statusText}
        />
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

function Sidebar({
  route,
  fleet,
  workspace,
  setWorkspace,
  activeCluster,
  theme,
  onCycleTheme,
}: {
  route: Route;
  fleet: Fleet;
  workspace: string;
  setWorkspace: (workspace: string) => void;
  activeCluster: string | undefined;
  theme: "system" | "light" | "dark";
  onCycleTheme: () => void;
}) {
  const standalone = fleet.version?.mode === "standalone";
  const soleCluster = standalone ? fleet.clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? fleet.version?.cluster) : undefined;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));
  const currentClusterObj = fleet.clusters.find((c) => c.name === activeCluster) ?? soleCluster;

  const isClusterSurface = route.view === "cluster" || (route.view === "overview" && standalone);
  const activeTab = isClusterSurface ? (route.tab ?? "resourcepools") : undefined;
  const scopedWs = workspace || undefined;

  const [collapsed, setCollapsed] = useState<Partial<Record<ResourceCategory, boolean>>>({});
  const [wsDraft, setWsDraft] = useState(workspace);
  useEffect(() => setWsDraft(workspace), [workspace]);

  const toggleGroup = (id: ResourceCategory) => {
    setCollapsed((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  const applyWorkspace = (value: string) => {
    const trimmed = value.trim();
    setWorkspace(trimmed);
    if (route.view === "workspace") {
      navigate({ view: "workspace", workspace: trimmed || undefined });
    } else if (trimmed) {
      navigate({ ...route, workspace: trimmed });
    }
  };

  const gpuPct =
    fleet.telemetry.gpusTotal && fleet.telemetry.gpusTotal > 0
      ? `${Math.round(((fleet.telemetry.gpusUsed ?? 0) / fleet.telemetry.gpusTotal) * 100)}%`
      : fleet.telemetry.poolCount !== undefined
        ? String(fleet.telemetry.poolCount)
        : undefined;

  const footTitle =
    currentClusterObj?.displayName ||
    currentClusterObj?.name ||
    standaloneName ||
    "KubePort Hub";
  const footSubParts = [
    fleet.whoami?.user || fleet.whoami?.principal || "Not signed in",
    fleet.version?.version ? `v${fleet.version.version}` : undefined,
  ].filter(Boolean);

  const themeTitle =
    theme === "dark"
      ? "Theme: Dark (click for System)"
      : theme === "light"
        ? "Theme: Light (click for Dark)"
        : "Theme: System (click for Light)";

  return (
    <aside className="sidebar" aria-label="Sidebar">
      {/* Top sidebar chrome: brand + collapse toggle */}
      <div className="sidebar-head">
        <a className="brand" href={href({ view: "overview", workspace: scopedWs })}>
          <span className="brand-mark" aria-hidden="true">
            K
          </span>
          <span className="brand-name">KubePort</span>
          <span className="brand-tag">{standalone ? "local" : "hub"}</span>
        </a>
        <button
          type="button"
          className="icon-btn ghost"
          onClick={fleet.shell.toggleSidebar}
          title="Hide sidebar"
          aria-label="Hide sidebar"
        >
          <SidebarToggleIcon />
        </button>
      </div>

      {/* Quick Jump Command Palette Trigger (`⌘K`) + Scope Selectors */}
      <div className="sidebar-scopes">
        <button
          type="button"
          className="sidebar-search-btn"
          onClick={fleet.shell.openCommandPalette}
          title="Quick jump & commands (⌘K)"
        >
          <span className="row" style={{ gap: 6, flexWrap: "nowrap" }}>
            <SearchIcon />
            <span>Quick jump…</span>
          </span>
          <kbd className="kbd">⌘K</kbd>
        </button>

        {!standalone && fleet.clusters.length > 0 ? (
          <label className="scope-control">
            <span className="scope-label">Cluster</span>
            <select
              aria-label="Cluster"
              value={route.view === "cluster" ? (route.cluster ?? "") : ""}
              onChange={(ev) => {
                const name = ev.target.value;
                if (name) {
                  navigate({
                    view: "cluster",
                    cluster: name,
                    tab: activeTab ?? "resourcepools",
                    workspace: scopedWs,
                  });
                } else {
                  navigate({ view: "overview", workspace: scopedWs });
                }
              }}
            >
              <option value="">All ({fleet.clusters.length})</option>
              {sorted.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.displayName || c.name}
                </option>
              ))}
            </select>
          </label>
        ) : null}

        <label className="scope-control">
          <span className="scope-label">NS</span>
          {fleet.workspaces.length > 0 ? (
            <select
              aria-label="Workspace scope"
              value={workspace}
              onChange={(ev) => applyWorkspace(ev.target.value)}
            >
              <option value="">All workspaces ({fleet.workspaces.length})</option>
              {fleet.workspaces.map((ws) => (
                <option key={ws} value={ws}>
                  {ws}
                </option>
              ))}
              {workspace && !fleet.workspaces.includes(workspace) ? (
                <option value={workspace}>{workspace}</option>
              ) : null}
            </select>
          ) : (
            <input
              type="text"
              aria-label="Workspace scope"
              placeholder="All workspaces"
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
          )}
        </label>
      </div>

      {/* Categorized macOS Sidebar Navigation */}
      <nav className="nav" aria-label="Platform navigation">
        {!standalone ? (
          <SidebarLink
            id="overview"
            label="Fleet Overview"
            hrefUrl={href({ view: "overview", workspace: scopedWs })}
            active={route.view === "overview"}
            badge={fleet.clusters.length > 0 ? String(fleet.clusters.length) : undefined}
          />
        ) : null}

        {activeCluster ? (
          <SidebarLink
            id="resourcepools"
            label="Resource Pools"
            hrefUrl={href({
              view: "cluster",
              cluster: activeCluster,
              tab: "resourcepools",
              workspace: scopedWs,
            })}
            active={activeTab === "resourcepools"}
            badge={gpuPct}
          />
        ) : null}

        <SidebarLink
          id="workspaces"
          label="Workspaces"
          hrefUrl={href({ view: "workspace" })}
          active={route.view === "workspace" || activeTab === "workspaces"}
          badge={fleet.workspaces.length > 0 ? String(fleet.workspaces.length) : undefined}
        />

        {!standalone && sorted.length > 0 ? (
          <div className="nav-group">
            <div className="nav-group-head" style={{ cursor: "default" }}>
              <span>Clusters</span>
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
                      tab: activeTab ?? "resourcepools",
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

        {CATEGORIES.map((cat) => {
          const catResources = RESOURCES.filter((r) => {
            if (r.category !== cat.id) {
              return false;
            }
            if (r.id === "workspaces" || r.id === "resourcepools") {
              return false;
            }
            return true;
          });
          const hasActiveItem =
            (cat.id === "ops" && route.view === "metering") ||
            catResources.some((r) => activeTab === r.id);
          const isCollapsed = Boolean(collapsed[cat.id]) && !hasActiveItem;

          return (
            <div key={cat.id} className="nav-group">
              <button
                type="button"
                className="nav-group-head"
                aria-expanded={!isCollapsed}
                onClick={() => toggleGroup(cat.id)}
              >
                <span>{cat.label}</span>
                <span
                  className={`chev ${isCollapsed ? "collapsed" : ""}`.trim()}
                  aria-hidden="true"
                >
                  ▾
                </span>
              </button>
              {!isCollapsed ? (
                <div className="nav-group-items">
                  {cat.id === "ops" ? (
                    <SidebarLink
                      id="metering"
                      label="Metering"
                      hrefUrl={href({ view: "metering", workspace: scopedWs })}
                      active={route.view === "metering"}
                    />
                  ) : null}
                  {activeCluster
                    ? catResources.map((r) => (
                        <SidebarLink
                          key={r.id}
                          id={r.id}
                          label={r.label}
                          hrefUrl={href({
                            view: "cluster",
                            cluster: activeCluster,
                            tab: r.id,
                            workspace: scopedWs,
                          })}
                          active={activeTab === r.id}
                        />
                      ))
                    : null}
                </div>
              ) : null}
            </div>
          );
        })}
      </nav>

      {/* Pinned macOS Footer: Cluster identity + Theme / Terminal / Settings */}
      <div className="sidebar-foot">
        <div className="sidebar-foot-meta" title={`${footTitle} — ${footSubParts.join(" · ")}`}>
          <div className="sidebar-foot-title">{footTitle}</div>
          <div className="sidebar-foot-sub">{footSubParts.join(" · ")}</div>
        </div>
        <div className="sidebar-foot-actions">
          <button
            type="button"
            className="icon-btn ghost"
            onClick={onCycleTheme}
            title={themeTitle}
            aria-label={themeTitle}
          >
            {theme === "dark" ? <MoonIcon /> : theme === "light" ? <SunIcon /> : <MonitorIcon />}
          </button>
          <button
            type="button"
            className="icon-btn ghost"
            onClick={fleet.shell.openTerminal}
            title="Open Web Terminal"
            aria-label="Open Web Terminal"
          >
            <TerminalIcon />
          </button>
          <a
            className={`icon-btn ghost ${route.view === "settings" ? "active" : ""}`.trim()}
            href={href({ view: "settings" })}
            title="Credentials, Sign-in & Settings"
            aria-label="Settings"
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
  workspace,
  activeCluster,
  statusText,
}: {
  fleet: Fleet;
  workspace: string;
  activeCluster: string | undefined;
  statusText: string;
}) {
  const { telemetry } = fleet;
  const readyCount = fleet.clusters.filter((c) => c.ready).length;
  const defaultLeft = [
    activeCluster ? `Cluster: ${activeCluster}` : `${readyCount}/${fleet.clusters.length} clusters ready`,
    workspace ? `Workspace: ${workspace}` : "All workspaces",
  ].join(" · ");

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
            <span>Nodes</span>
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

        <span className="status-metric" title="Active workspaces in cluster">
          <span className="status-dot orange" />
          <span>Workspaces</span>
          <strong>{fleet.workspaces.length}</strong>
        </span>

        <button
          type="button"
          className="status-metric status-metric-btn"
          onClick={telemetry.togglePause}
          title={telemetry.paused ? "Auto-refresh paused (click to resume)" : "Auto-refresh active (click to pause)"}
        >
          <span className={`status-dot ${telemetry.paused ? "gray" : "teal"}`.trim()} />
          <span>{telemetry.paused ? "Paused" : "Live"}</span>
        </button>
      </div>
    </footer>
  );
}
