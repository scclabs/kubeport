/**
 * KubePort Console Shell (Sidebar-First Layout):
 *   - Unified collapsible Left Product Sidebar (224px expanded / 56px icon rail)
 *     containing the KubePort brand mark, workspace scope switcher, quick search
 *     (`⌘K`), domain navigation (`负载`, optional `实验性`, `存储`, `资源`, `管理`),
 *     and bottom utility/account controls (live telemetry toggle, Web Terminal,
 *     theme, language, collapse toggle, and user profile).
 *   - Full-height right content canvas with zero top-bar chrome overhead.
 */

import { Component, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  APIError,
  getOverview,
  isSession,
  listClusters,
  listFleetKind,
  listFleetResourcePools,
  logout,
  serverVersion,
  storeKey,
  storedKey,
  subscribeKey,
  verifyToken,
  whoami as fetchWhoami,
  type Cluster,
  type ClusterOverviewItem,
  type ManagedCluster,
  type VersionInfo,
  type Whoami,
} from "./api";
import {
  isAccountExpired,
  markAccountInvalid,
  removeAccount,
  upsertAccount,
  useSavedAccounts,
  type SavedAccount,
} from "./accounts";
import { href, navigate, type Route } from "./router";
import {
  storedWorkspace,
  storeWorkspace,
  subscribeWorkspace,
} from "./workspace";
import { useExperimentalFeatures, type ExperimentalFeatures } from "./features";
import { TerminalDrawer } from "./terminal";
import { CommandPalette } from "./CommandPalette";
import { ToastHost, notify } from "./toast";
import { nextThemeMode, useTheme, type ThemeMode } from "./theme";
import { nextLangMode, useI18n, type LangMode, type MessageKey } from "./i18n";
import { defaultClusterTab, getRoleCapabilities, isResourceTabVisible } from "./rbac";
import { Notice } from "./ui";
import type { Fleet, Telemetry, WorkspaceSummary } from "./viewprops";
import { OverviewView } from "./views/Overview";
import { ResourceView } from "./views/Resources";
import { ClustersView } from "./views/Clusters";
import { UsersView } from "./views/Users";
import { WorkspaceView } from "./views/Workspace";
import { LoginPanel, SettingsView } from "./views/Settings";
import { MeteringView, PricingView } from "./views/Metering";
import { AIGatewayView } from "./views/AIGateway";
import {
  RESOURCE_TAB_GROUPS,
  getPath,
  poolMetrics,
  type ResourceCategory,
} from "./resources/definitions";
import {
  CloseIcon,
  KubePortLogo,
  MonitorIcon,
  MoonIcon,
  NavBadge,
  PlusIcon,
  ScopeDiamondIcon,
  SidebarCollapseIcon,
  SunIcon,
  resourceVisual,
} from "./icons";

export type { Fleet, ViewProps } from "./viewprops";

const REFRESH_MS = 30_000;

class ViewErrorBoundary extends Component<
  {
    resetKey: string;
    errorTitle: string;
    retryLabel: string;
    homeLabel: string;
    onGoHome: () => void;
    children: ReactNode;
  },
  { error: Error | null }
> {
  state: { error: Error | null } = { error: null };

  static getDerivedStateFromError(error: Error): { error: Error } {
    return { error };
  }

  componentDidUpdate(prevProps: { resetKey: string }) {
    if (prevProps.resetKey !== this.props.resetKey && this.state.error) {
      this.setState({ error: null });
    }
  }

  render() {
    if (this.state.error) {
      return (
        <div className="pane-scroll">
          <div className="ve-page-body stack">
            <Notice
              kind="error"
              message={this.props.errorTitle}
              hint={this.state.error.message}
            />
            <div className="row" style={{ gap: 8 }}>
              <button
                type="button"
                className="btn primary"
                onClick={() => this.setState({ error: null })}
              >
                {this.props.retryLabel}
              </button>
              <button
                type="button"
                className="btn"
                onClick={() => {
                  this.setState({ error: null });
                  this.props.onGoHome();
                }}
              >
                {this.props.homeLabel}
              </button>
            </div>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

export function App({ route }: { route: Route }) {
  const { t, tRole, langMode, locale, setLangMode } = useI18n();
  const [cluster, setCluster] = useState<Cluster | undefined>(undefined);
  const [clusters, setClusters] = useState<ManagedCluster[]>([]);
  const [overviewClusters, setOverviewClusters] = useState<ClusterOverviewItem[]>([]);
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
  const [addAccountOpen, setAddAccountOpen] = useState(false);
  const [reloginPrompt, setReloginPrompt] = useState<{ user?: string; notice?: string } | null>(null);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [paused, setPaused] = useState(false);
  const [, setStatusText] = useState("");
  const [theme, setTheme] = useTheme();
  const [experimental] = useExperimentalFeatures();
  const [telemetryData, setTelemetryData] = useState<
    Omit<Telemetry, "paused" | "togglePause">
  >({});

  const capabilities = useMemo(() => getRoleCapabilities(identity), [identity]);

  const clusterName = cluster?.name ?? version?.cluster;

  const noKey = !hasKey;
  const blocked = !cluster && (Boolean(error) || noKey);
  const brandName = version?.brand?.trim() || "KubePort";

  // Global ⌘K / Ctrl+K shortcut for Command Palette (only when signed in)
  useEffect(() => {
    if (blocked) return;
    const onKeyDown = (ev: KeyboardEvent) => {
      if ((ev.metaKey || ev.ctrlKey) && ev.key.toLowerCase() === "k") {
        ev.preventDefault();
        setPaletteOpen((open) => !open);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [blocked]);

  const loadTelemetry = useCallback(async () => {
    const [ovRes, poolsRes] = await Promise.allSettled([
      getOverview(),
      listFleetResourcePools({ workspace: workspace || undefined }),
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
      const pools = (poolsRes.value.items ?? []).map((it) => it.object);
      poolCount = pools.length;
      for (const p of pools) {
        const pm = poolMetrics(p);
        gpusTotal += pm.totalGPU;
        gpusUsed += pm.allocatedGPU;
        nodes += pm.totalNodes;
      }
    }
    setTelemetryData({
      podsRunning,
      podsTotal,
      gpusUsed: poolCount !== undefined ? gpusUsed : undefined,
      gpusTotal: poolCount !== undefined ? gpusTotal : undefined,
      nodes: poolCount !== undefined ? nodes : undefined,
      poolCount,
    });
  }, [workspace]);

  const load = useCallback(async () => {
    const hadKey = Boolean(storedKey());
    try {
      const [overviewRes, versionRes, whoRes] = await Promise.allSettled([
        getOverview(),
        serverVersion(),
        fetchWhoami(),
      ]);
      const resolvedVersion = versionRes.status === "fulfilled" ? versionRes.value : undefined;
      if (resolvedVersion) {
        setVersion(resolvedVersion);
      }
      const who = whoRes.status === "fulfilled" ? whoRes.value : undefined;
      setIdentity(who);
      const activeToken = storedKey();
      if (who && activeToken) {
        const whoPrincipal = who.principal || who.user;
        if (whoPrincipal) {
          upsertAccount({
            principal: whoPrincipal,
            token: activeToken,
            kind: isSession() ? "session" : "apikey",
            role: who.platformAdmin ? "platform_admin" : "user",
            workspaces: who.workspaces,
            invalid: false,
          });
        }
      }

      if (overviewRes.status === "fulfilled") {
        const currentCluster = overviewRes.value.cluster;
        setCluster(currentCluster);
        setOverviewClusters(overviewRes.value.clusters ?? []);
        setError(undefined);
        setAuthRejected(false);

        const [wsRes, clRes] = await Promise.allSettled([
          listFleetKind("workspaces"),
          listClusters(),
        ]);
        if (clRes.status === "fulfilled") {
          const clItems = (clRes.value.items ?? []).filter((c) => c.enabled !== false);
          setClusters(clItems);
        }

        let wsList: WorkspaceSummary[] = [];
        if (wsRes.status === "fulfilled") {
          const byName = new Map<
            string,
            {
              name: string;
              displayName?: string;
              cohort?: string;
              allSuspended: boolean;
              clusters: Set<string>;
            }
          >();
          for (const entry of wsRes.value.items ?? []) {
            const obj = entry.object;
            const name = String(getPath(obj, "metadata.name") ?? "");
            if (!name) continue;
            const displayName = getPath(obj, "spec.displayName");
            const cohort = getPath(obj, "spec.cohort");
            const suspended = Boolean(getPath(obj, "spec.suspend"));
            const cur = byName.get(name);
            if (!cur) {
              byName.set(name, {
                name,
                displayName: typeof displayName === "string" ? displayName : undefined,
                cohort: typeof cohort === "string" ? cohort : undefined,
                allSuspended: suspended,
                clusters: new Set(entry.cluster ? [entry.cluster] : []),
              });
            } else {
              if (!cur.displayName && typeof displayName === "string") {
                cur.displayName = displayName;
              }
              if (!cur.cohort && typeof cohort === "string") {
                cur.cohort = cohort;
              }
              cur.allSuspended = cur.allSuspended && suspended;
              if (entry.cluster) {
                cur.clusters.add(entry.cluster);
              }
            }
          }
          wsList = [...byName.values()]
            .map((w) => ({
              name: w.name,
              displayName: w.displayName,
              cohort: w.cohort,
              suspended: w.allSuspended,
              clusters: [...w.clusters].sort(),
            }))
            .sort((a, b) => a.name.localeCompare(b.name));
        } else {
          const scoped = who?.workspaces ?? [];
          wsList = [...scoped]
            .filter(Boolean)
            .sort((a, b) => a.localeCompare(b))
            .map((name) => ({ name }));
        }
        setAllWorkspaces(wsList);
      } else {
        const err = overviewRes.reason;
        if (err instanceof APIError && err.status === 401) {
          setCluster(undefined);
          setOverviewClusters([]);
          setAuthRejected(hadKey);
          if (hadKey && activeToken) {
            markAccountInvalid(activeToken);
          }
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
    const unsubKey = subscribeKey(() => {
      setHasKey(Boolean(storedKey()));
      void load();
    });
    return () => {
      unsubKey();
    };
  }, [load]);

  useEffect(() => {
    if (paused) {
      return;
    }
    const timer = window.setInterval(() => {
      void load();
      if (cluster) {
        void loadTelemetry();
      }
    }, REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [paused, load, loadTelemetry, cluster]);

  useEffect(() => {
    if (cluster) {
      void loadTelemetry();
    }
  }, [cluster, loadTelemetry]);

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
      const trimmed = next.trim();
      storeWorkspace(trimmed);
      if (route.view === "workspace") {
        navigate({ view: "workspace", workspace: trimmed || undefined });
      } else if (
        route.view !== "settings" &&
        route.view !== "users" &&
        route.view !== "clusters" &&
        route.view !== "pricing"
      ) {
        navigate({ ...route, workspace: trimmed || undefined });
      }
    },
    [route],
  );

  const togglePause = useCallback(() => setPaused((p) => !p), []);
  const toggleSidebar = useCallback(() => setSidebarOpen((o) => !o), []);
  const openTerminal = useCallback(() => setTerminalOpen(true), []);
  const openCommandPalette = useCallback(() => setPaletteOpen(true), []);
  const openAddAccount = useCallback(() => {
    setReloginPrompt(null);
    setAddAccountOpen(true);
  }, []);

  const switchAccount = useCallback(
    (account: SavedAccount) => {
      const promptForRelogin = () => {
        markAccountInvalid(account.id);
        setReloginPrompt({
          user: account.loginName || account.principal,
          notice:
            account.kind === "apikey"
              ? t("auth.apiKeyInvalidPrompt", { principal: account.principal })
              : t("auth.sessionInvalidPrompt", { principal: account.principal }),
        });
        setAddAccountOpen(true);
      };

      if (account.invalid || isAccountExpired(account)) {
        promptForRelogin();
        return;
      }

      void verifyToken(account.token).then((verified) => {
        if (!verified) {
          promptForRelogin();
          return;
        }
        const resolvedRole = verified.platformAdmin ? "platform_admin" : "user";
        upsertAccount({
          ...account,
          principal: verified.principal || verified.user || account.principal,
          role: resolvedRole,
          workspaces: verified.workspaces,
          invalid: false,
        });
        if (resolvedRole !== "platform_admin") {
          storeWorkspace(verified.workspaces?.[0] ?? "");
        }
        storeKey(account.token);
        notify(t("auth.switchedToast", { principal: account.principal }), "info");
        if (
          (route.view === "users" || route.view === "clusters" || route.view === "pricing") &&
          resolvedRole !== "platform_admin"
        ) {
          navigate({ view: "overview" });
        } else if (route.workspace) {
          navigate({ ...route, workspace: undefined });
        }
      });
    },
    [route, t],
  );

  const fleet: Fleet = useMemo(
    () => ({
      cluster,
      clusters,
      overviewClusters,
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
        if (cluster) {
          void loadTelemetry();
        }
      },
    }),
    [
      cluster,
      clusters,
      overviewClusters,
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
    ],
  );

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

  if (!initialized && hasKey && !cluster) {
    return (
      <div className="console-app">
        <div className="login-page">
          <div className="login-shell">
            <div className="login-brand">
              <KubePortLogo size={44} />
              <h1>{clusterName ? t("shell.connectingTo", { name: clusterName }) : t("shell.connecting")}</h1>
              <p className="muted">{t("shell.connectingSub")}</p>
            </div>
            <div className="login-card" style={{ padding: 20 }}>
              <div className="skeleton" style={{ width: "50%", marginBottom: 10 }} />
              <div className="skeleton" style={{ width: "80%" }} />
            </div>
          </div>
        </div>
        <ToastHost />
      </div>
    );
  }

  if (blocked) {
    return (
      <div className="console-app">
        <div className="login-page">
          <div className="login-top-tools">
            <ThemeToggleButton theme={theme} onClick={cycleTheme} />
            <LangToggleButton langMode={langMode} locale={locale} onClick={cycleLang} />
          </div>
          <div className="login-shell">
            <div className="login-brand">
              <KubePortLogo size={44} />
              <h1>{brandName}</h1>
              <p className="muted">
                {t("auth.ledeStandalone", { cluster: clusterName ?? "local" })}
              </p>
            </div>
            {authRejected ? (
              <Notice
                kind="error"
                message={t("auth.rejectedMsg")}
                hint={t("auth.rejectedHint")}
              />
            ) : null}
            <LoginPanel fleet={fleet} />
          </div>
        </div>
        <ToastHost />
      </div>
    );
  }

  const renderBody = () => {
    const props = { route, fleet, workspace, setWorkspace };
    switch (route.view) {
      case "resource":
        return <ResourceView {...props} />;
      case "clusters":
        return <ClustersView {...props} />;
      case "users":
        return <UsersView {...props} />;
      case "workspace":
        return <WorkspaceView {...props} />;
      case "metering":
        return <MeteringView {...props} />;
      case "pricing":
        return <PricingView {...props} />;
      case "aigateway":
        return <AIGatewayView {...props} />;
      case "settings":
        return <SettingsView {...props} />;
      default:
        return <OverviewView {...props} />;
    }
  };

  return (
    <div className="console-app">
      <div className={`shell ${sidebarOpen ? "" : "sidebar-collapsed"}`.trim()}>
        <Sidebar
          route={route}
          fleet={fleet}
          workspace={workspace}
          setWorkspace={setWorkspace}
          collapsed={!sidebarOpen}
          theme={theme}
          onCycleTheme={cycleTheme}
          langMode={langMode}
          locale={locale}
          onCycleLang={cycleLang}
          roleLabel={identity ? tRole(capabilities.role) : undefined}
          experimental={experimental}
          onSwitchAccount={switchAccount}
          onAddAccount={openAddAccount}
        />
        <main className="workspace-pane">
          <ViewErrorBoundary
            resetKey={`${route.view}:${route.tab ?? ""}:${route.workspace ?? ""}`}
            errorTitle={t("shell.viewErrorTitle")}
            retryLabel={t("shell.retry")}
            homeLabel={t("shell.backOverview")}
            onGoHome={() => navigate({ view: "overview", workspace: workspace || undefined })}
          >
            {renderBody()}
          </ViewErrorBoundary>
        </main>
      </div>
      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        fleet={fleet}
        workspace={workspace}
        setWorkspace={setWorkspace}
        onSwitchAccount={switchAccount}
        onAddAccount={openAddAccount}
      />
      <AddAccountModal
        open={addAccountOpen}
        onClose={() => {
          setAddAccountOpen(false);
          setReloginPrompt(null);
        }}
        fleet={fleet}
        initialUser={reloginPrompt?.user}
        noticeMessage={reloginPrompt?.notice}
      />
      <TerminalDrawer
        open={terminalOpen}
        onClose={() => setTerminalOpen(false)}
        workspace={workspace}
        clusters={clusters}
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
      className="sidebar-tool-btn"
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
  const shortLabel = locale === "zh" ? "中" : "EN";
  return (
    <button
      type="button"
      className={`sidebar-tool-btn sidebar-lang-btn ${langMode === "auto" ? "is-auto" : ""}`.trim()}
      onClick={onClick}
      title={title}
      aria-label={title}
    >
      <span>{shortLabel}</span>
    </button>
  );
}

function Sidebar({
  route,
  fleet,
  workspace,
  setWorkspace,
  collapsed,
  theme,
  onCycleTheme,
  langMode,
  locale,
  onCycleLang,
  roleLabel,
  experimental,
  onSwitchAccount,
  onAddAccount,
}: {
  route: Route;
  fleet: Fleet;
  workspace: string;
  setWorkspace: (workspace: string) => void;
  collapsed: boolean;
  theme: ThemeMode;
  onCycleTheme: () => void;
  langMode: LangMode;
  locale: "zh" | "en";
  onCycleLang: () => void;
  roleLabel?: string;
  experimental: ExperimentalFeatures;
  onSwitchAccount: (account: SavedAccount) => void;
  onAddAccount: () => void;
}) {
  const { t, tCat, tRes } = useI18n();
  const caps = fleet.capabilities;

  const isResourceSurface = route.view === "resource";
  const activeTab = isResourceSurface ? (route.tab ?? defaultClusterTab(caps)) : undefined;
  const scopedWs = workspace || undefined;
  const brandName = fleet.version?.brand?.trim() || "KubePort";
  const soleCluster = fleet.cluster;
  const clusterCount = fleet.clusters?.length ?? 0;
  const clusterDisplay =
    clusterCount > 1
      ? locale === "zh"
        ? `${clusterCount} 个集群`
        : `${clusterCount} clusters`
      : soleCluster?.displayName || soleCluster?.name || fleet.version?.cluster;
  const principal = fleet.whoami?.user || fleet.whoami?.principal || "";
  const avatarChar = (principal.charAt(0) || brandName.charAt(0) || "K").toUpperCase();

  const [wsDraft, setWsDraft] = useState(workspace);
  useEffect(() => setWsDraft(workspace), [workspace]);

  const applyWorkspace = (value: string) => {
    setWorkspace(value);
  };

  const tabUrl = (tab: string) =>
    href({
      view: "resource",
      tab,
      workspace: scopedWs,
    });

  const groupLink = (groupId: string, badge?: string, tag?: string) => {
    const group = RESOURCE_TAB_GROUPS.find((g) => g.id === groupId);
    if (!group || !soleCluster) return null;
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
        tag={tag}
        collapsed={collapsed}
      />
    );
  };

  const renderGroupTitle = (catId: ResourceCategory, experimentalTag?: boolean) => {
    if (collapsed) {
      return <div className="nav-rail-divider" aria-hidden="true" />;
    }
    return (
      <div className="nav-group-label">
        <span>{tCat(catId)}</span>
        {experimentalTag ? <span className="nav-experimental-tag">{t("nav.experimental")}</span> : null}
      </div>
    );
  };

  const computeTabs = ["devboxes", "trainjobs", "inferservices"];
  const showExperimentalGroup =
    Boolean(soleCluster) && (experimental.rljobs || experimental.sandboxes);
  const verLabel = formatVersionLabel(fleet.version?.version);

  return (
    <aside className={`sidebar ${collapsed ? "is-rail" : ""}`.trim()} aria-label="Product sidebar">
      {/* Brand Header */}
      <div className="sidebar-head">
        <a
          className="brand"
          href={href({ view: "overview", workspace: scopedWs })}
          title={clusterDisplay ? `${brandName} · ${clusterDisplay}` : brandName}
        >
          <KubePortLogo size={26} />
          {!collapsed ? (
            <span className="brand-copy">
              <span className="brand-name">{brandName}</span>
              {clusterDisplay ? <span className="brand-sub">{clusterDisplay}</span> : null}
            </span>
          ) : null}
        </a>
        {!collapsed ? (
          <button
            type="button"
            className="sidebar-collapse-btn"
            onClick={fleet.shell.toggleSidebar}
            title={t("shell.hideSidebar")}
            aria-label={t("shell.hideSidebar")}
          >
            <SidebarCollapseIcon collapsed={false} />
          </button>
        ) : null}
      </div>

      {/* Workspace Scope Switcher + Quick Search */}
      <div className="sidebar-controls">
        {collapsed ? (
          <button
            type="button"
            className="sidebar-rail-btn"
            onClick={fleet.shell.toggleSidebar}
            title={`${t("shell.workspaceFull")}: ${workspace || t("shell.allWorkspacesPlaceholder")}`}
            aria-label={t("shell.workspaceFull")}
          >
            <ScopeDiamondIcon />
          </button>
        ) : (
          <label className="sidebar-ws-box" title={t("shell.workspaceFull")}>
            <span className="sidebar-ws-icon">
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
              <span className="sidebar-ws-empty muted">{t("shell.noWorkspacesAvailable")}</span>
            )}
          </label>
        )}
      </div>

      {/* Navigation Domains */}
      <nav className="nav" aria-label="Platform navigation">
        <SidebarLink
          id="overview"
          label={t("nav.overviewL1")}
          hrefUrl={href({ view: "overview", workspace: scopedWs })}
          active={route.view === "overview"}
          collapsed={collapsed}
        />

        {/* 1. 负载 */}
        {soleCluster ? (
          <div className="nav-group">
            {renderGroupTitle("compute")}
            <div className="nav-group-items">
              {computeTabs.map((id) => {
                const isTrainFamily =
                  id === "trainjobs" &&
                  (activeTab === "trainjobs" ||
                    activeTab === "trainjobgroups" ||
                    activeTab === "benchmarksuites");
                return (
                  <SidebarLink
                    key={id}
                    id={id}
                    label={tRes(id, id)}
                    hrefUrl={tabUrl(id)}
                    active={activeTab === id || isTrainFamily}
                    collapsed={collapsed}
                  />
                );
              })}
            </div>
          </div>
        ) : null}

        {/* 2. 实验性 (opt-in via Global Config) */}
        {showExperimentalGroup ? (
          <div className="nav-group">
            {renderGroupTitle("experiments", true)}
            <div className="nav-group-items">
              {experimental.rljobs ? (
                <SidebarLink
                  id="rljobs"
                  label={tRes("rljobs", "RL jobs")}
                  hrefUrl={tabUrl("rljobs")}
                  active={activeTab === "rljobs"}
                  tag={t("nav.experimental")}
                  collapsed={collapsed}
                />
              ) : null}
              {experimental.sandboxes
                ? groupLink("sandboxes", undefined, t("nav.experimental"))
                : null}
            </div>
          </div>
        ) : null}

        {/* 3. 存储 */}
        {soleCluster ? (
          <div className="nav-group">
            {renderGroupTitle("assets")}
            <div className="nav-group-items">
              {groupLink("images")}
              {groupLink("models_data")}
              {groupLink("datasets")}
              {groupLink("storage")}
            </div>
          </div>
        ) : null}

        {/* 4. 资源 */}
        {soleCluster ? (
          <div className="nav-group">
            {renderGroupTitle("resources")}
            <div className="nav-group-items">
              <SidebarLink
                id="queues"
                label={tRes("queues", "Queues")}
                hrefUrl={tabUrl("queues")}
                active={activeTab === "queues"}
                collapsed={collapsed}
              />
              {groupLink("resourcegroups")}
              {caps.canManagePricing ? (
                <SidebarLink
                  id="pricing"
                  label={t("nav.pricing")}
                  hrefUrl={href({ view: "pricing" })}
                  active={route.view === "pricing"}
                  collapsed={collapsed}
                />
              ) : null}
            </div>
          </div>
        ) : null}

        {/* 5. 网络 */}
        {soleCluster ? (
          <div className="nav-group">
            {renderGroupTitle("network")}
            <div className="nav-group-items">
              {groupLink("gateway")}
              {groupLink("httpgateway")}
              <SidebarLink
                id="networkaccesspolicies"
                label={tRes("networkaccesspolicies", "Network Access Lists")}
                hrefUrl={tabUrl("networkaccesspolicies")}
                active={activeTab === "networkaccesspolicies"}
                collapsed={collapsed}
              />
            </div>
          </div>
        ) : null}

        {/* 6. 管理 */}
        <div className="nav-group">
          {renderGroupTitle("management")}
          <div className="nav-group-items">
            <SidebarLink
              id="workspaces"
              label={t("nav.workspaces")}
              hrefUrl={href({ view: "workspace" })}
              active={route.view === "workspace" || activeTab === "workspaces"}
              collapsed={collapsed}
            />
            {caps.canManageClusters ? (
              <SidebarLink
                id="clusters"
                label={t("nav.clusters")}
                hrefUrl={href({ view: "clusters" })}
                active={route.view === "clusters"}
                collapsed={collapsed}
              />
            ) : null}
            {caps.canManageUsers ? (
              <SidebarLink
                id="users"
                label={t("nav.users")}
                hrefUrl={href({ view: "users" })}
                active={route.view === "users"}
                collapsed={collapsed}
              />
            ) : null}
            <SidebarLink
              id="aigateway"
              label={t("nav.aigateway")}
              hrefUrl={href({ view: "aigateway", workspace: scopedWs })}
              active={route.view === "aigateway"}
              collapsed={collapsed}
            />
            <SidebarLink
              id="metering"
              label={t("nav.metering")}
              hrefUrl={href({ view: "metering", workspace: scopedWs })}
              active={route.view === "metering" || activeTab === "usagerecords"}
              collapsed={collapsed}
            />
            <SidebarLink
              id="settings"
              label={t("nav.globalConfig")}
              hrefUrl={href({ view: "settings" })}
              active={route.view === "settings"}
              collapsed={collapsed}
            />
          </div>
        </div>
      </nav>

      {/* Bottom Utilities & Account */}
      <div className="sidebar-footer">
        <div className="sidebar-tools">
          <ThemeToggleButton theme={theme} onClick={onCycleTheme} />
          <LangToggleButton langMode={langMode} locale={locale} onClick={onCycleLang} />

          {collapsed ? (
            <button
              type="button"
              className="sidebar-tool-btn"
              onClick={fleet.shell.toggleSidebar}
              title={t("shell.showSidebar")}
              aria-label={t("shell.showSidebar")}
            >
              <SidebarCollapseIcon collapsed />
            </button>
          ) : null}
        </div>

        <AccountSwitcherMenu
          principal={principal}
          avatarChar={avatarChar}
          roleLabel={roleLabel}
          role={caps.role}
          isRegularUser={caps.isRegularUser}
          verLabel={verLabel}
          collapsed={collapsed}
          onSwitchAccount={onSwitchAccount}
          onAddAccount={onAddAccount}
        />
      </div>
    </aside>
  );
}

function AccountSwitcherMenu({
  principal,
  avatarChar,
  roleLabel,
  role,
  isRegularUser,
  verLabel,
  collapsed,
  onSwitchAccount,
  onAddAccount,
}: {
  principal: string;
  avatarChar: string;
  roleLabel?: string;
  role: "platform_admin" | "user";
  isRegularUser: boolean;
  verLabel?: string;
  collapsed: boolean;
  onSwitchAccount: (account: SavedAccount) => void;
  onAddAccount: () => void;
}) {
  const { t, tRole } = useI18n();
  const savedAccounts = useSavedAccounts();
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (ev: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(ev.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        setOpen(false);
      }
    };
    window.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      window.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const currentKey = storedKey();
  const otherAccounts = savedAccounts.filter(
    (a) => a.token !== currentKey && a.principal.toLowerCase() !== principal.toLowerCase(),
  );

  return (
    <div ref={wrapRef} className="sidebar-account-wrap">
      {open ? (
        <div
          className="account-popover"
          role="menu"
          aria-label={t("auth.switchAccount")}
        >
          <div className="account-popover-head">
            <span className="account-popover-kicker">{t("auth.currentAccount")}</span>
            <div className="account-popover-current">
              <span className="avatar-circle" aria-hidden="true">
                {avatarChar}
              </span>
              <span className="account-item-copy">
                <span className="account-item-name">{principal || t("shell.notSignedIn")}</span>
                {roleLabel ? (
                  <span className="account-item-meta">
                    <span className={`role-pill role-${role}`}>{roleLabel}</span>
                  </span>
                ) : null}
              </span>
            </div>
          </div>

          {otherAccounts.length > 0 ? (
            <div className="account-popover-section">
              <div className="account-popover-kicker">{t("auth.switchAccount")}</div>
              <div className="account-popover-list">
                {otherAccounts.map((acc) => {
                  const needsRelogin = acc.invalid || isAccountExpired(acc);
                  return (
                    <div key={acc.id} className="account-item-row">
                      <button
                        type="button"
                        role="menuitem"
                        className="account-item-btn"
                        onClick={() => {
                          setOpen(false);
                          onSwitchAccount(acc);
                        }}
                      >
                        <span className="avatar-circle" aria-hidden="true">
                          {(acc.principal.charAt(0) || "K").toUpperCase()}
                        </span>
                        <span className="account-item-copy">
                          <span className="account-item-name">{acc.principal}</span>
                          <span className="account-item-meta">
                            {acc.role ? (
                              <span className={`role-pill role-${acc.role}`}>{tRole(acc.role)}</span>
                            ) : null}
                            {needsRelogin ? (
                              <span className="account-expired-tag">{t("auth.expiredShort")}</span>
                            ) : null}
                          </span>
                        </span>
                      </button>
                      <button
                        type="button"
                        className="account-remove-btn"
                        title={t("auth.removeSaved")}
                        aria-label={t("auth.removeSaved")}
                        onClick={(ev) => {
                          ev.stopPropagation();
                          removeAccount(acc.id);
                          notify(t("auth.removedToast", { principal: acc.principal }), "info");
                        }}
                      >
                        <CloseIcon />
                      </button>
                    </div>
                  );
                })}
              </div>
            </div>
          ) : null}

          <div className="account-popover-actions">
            <button
              type="button"
              role="menuitem"
              className="account-action-btn"
              onClick={() => {
                setOpen(false);
                onAddAccount();
              }}
            >
              <PlusIcon />
              <span>{t("auth.addAccount")}</span>
            </button>
            <a
              role="menuitem"
              className="account-action-btn"
              href={href({ view: "settings" })}
              onClick={() => setOpen(false)}
            >
              <span>{t("nav.globalConfig")}</span>
            </a>
            <button
              type="button"
              role="menuitem"
              className="account-action-btn danger"
              onClick={() => {
                setOpen(false);
                void logout();
              }}
            >
              <span>{t("auth.signOutCurrent")}</span>
            </button>
          </div>
        </div>
      ) : null}

      <button
        type="button"
        className={`sidebar-account ${open ? "active" : ""}`.trim()}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
        title={
          principal
            ? `${principal}${roleLabel ? ` · ${roleLabel}` : ""} (${t("auth.switchAccount")})`
            : t("shell.notSignedIn")
        }
      >
        <span className="avatar-circle" aria-hidden="true">
          {avatarChar}
        </span>
        {!collapsed ? (
          <>
            <span className="sidebar-account-meta">
              <span className="sidebar-account-name">{principal || t("shell.notSignedIn")}</span>
              <span className="sidebar-account-sub">
                {roleLabel && !isRegularUser ? (
                  <span className={`role-pill role-${role}`}>{roleLabel}</span>
                ) : (
                  <span>{roleLabel ?? verLabel ?? t("layer.l1Short")}</span>
                )}
              </span>
            </span>
            <span className="sidebar-account-caret" aria-hidden="true">
              ⇅
            </span>
          </>
        ) : null}
      </button>
    </div>
  );
}

function AddAccountModal({
  open,
  onClose,
  fleet,
  initialUser,
  noticeMessage,
}: {
  open: boolean;
  onClose: () => void;
  fleet: Fleet;
  initialUser?: string;
  noticeMessage?: string;
}) {
  const { t } = useI18n();

  useEffect(() => {
    if (!open) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  if (!open) return null;

  return (
    <div className="cmd-scrim" role="presentation" onClick={onClose}>
      <div
        className="account-modal"
        role="dialog"
        aria-modal="true"
        aria-label={t("auth.addAccountTitle")}
        onClick={(ev) => ev.stopPropagation()}
      >
        <div className="account-modal-head">
          <div>
            <h3>{t("auth.addAccountTitle")}</h3>
            <p className="muted">{t("auth.addAccountSub")}</p>
          </div>
          <button
            type="button"
            className="icon-btn ghost"
            onClick={onClose}
            aria-label={t("common.close")}
          >
            <CloseIcon />
          </button>
        </div>
        <LoginPanel
          fleet={fleet}
          showSavedAccounts={false}
          initialApiKey=""
          initialUser={initialUser}
          noticeMessage={noticeMessage}
          onAuthenticated={onClose}
        />
      </div>
    </div>
  );
}

function SidebarLink({
  id,
  label,
  hrefUrl,
  active,
  badge,
  tag,
  dot,
  collapsed,
}: {
  id: string;
  label: string;
  hrefUrl: string;
  active: boolean;
  badge?: string;
  tag?: string;
  dot?: boolean;
  collapsed?: boolean;
}) {
  const { color, glyph } = resourceVisual(id);
  return (
    <a
      className={`nav-item ${active ? "active" : ""} ${collapsed ? "is-rail" : ""}`.trim()}
      href={hrefUrl}
      title={collapsed ? (tag ? `${label} (${tag})` : label) : undefined}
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
      {!collapsed && tag ? <span className="nav-item-exp-tag">{tag}</span> : null}
      {!collapsed && !tag && badge ? <span className="nav-badge">{badge}</span> : null}
    </a>
  );
}
