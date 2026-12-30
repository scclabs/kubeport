import {
  Component,
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  ChevronsUpDownIcon,
  LogOutIcon,
  PauseIcon as LucidePauseIcon,
  PlayIcon as LucidePlayIcon,
  PlusIcon as LucidePlusIcon,
  SearchIcon as LucideSearchIcon,
  SettingsIcon,
} from "lucide-react";
import {
  APIError,
  authMethods,
  getClusterCapabilities,
  getOverview,
  isSession,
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
  type ClusterCapabilities,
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
import { currentAccount, storedAccountKind } from "./auth";
import { href, navigate, parseRoute, type Route } from "./router";
import {
  fallbackOverviewScope,
  resolveInitialOverviewScope,
  storedWorkspace,
  storeWorkspace,
  subscribeWorkspace,
} from "./workspace";
import { ToastHost, notify } from "./toast";
import { nextThemeMode, useTheme, type ThemeMode } from "./theme";
import { nextLangMode, useI18n, type LangMode, type MessageKey } from "./i18n";
import {
  defaultClusterTab,
  getRoleCapabilities,
  isClusterFeatureEnabled,
  isResourceAvailable,
  type UserRole,
} from "./rbac";
import { Notice } from "./ui";
import { MobileNavProvider } from "./components/console/page";
import { Avatar, AvatarFallback } from "./components/ui/avatar";
import { Badge } from "./components/ui/badge";
import { Button } from "./components/ui/button";
import { Card } from "./components/ui/card";
import { Kbd } from "./components/ui/kbd";
import { Separator } from "./components/ui/separator";
import {
  Dialog,
  DialogBackdrop,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "./components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "./components/ui/dropdown-menu";
import { Input } from "./components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "./components/ui/select";
import { ControlledSheet } from "./components/ui/sheet";
import { Skeleton } from "./components/ui/skeleton";
import { SimpleTooltip } from "./components/ui/tooltip";
import type { Fleet, Telemetry, WorkspaceSummary } from "./viewprops";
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
  ScopeDiamondIcon,
  SidebarCollapseIcon,
  SunIcon,
  resourceVisual,
} from "./icons";

const OverviewView = lazy(() =>
  import("./views/Overview").then((m) => ({ default: m.OverviewView })),
);

const ResourceView = lazy(() =>
  import("./views/Resources").then((m) => ({ default: m.ResourceView })),
);

const SettingsView = lazy(() =>
  import("./views/Settings").then((m) => ({ default: m.SettingsView })),
);

const LoginPanel = lazy(() =>
  import("./views/Settings").then((m) => ({ default: m.LoginPanel })),
);

const CommandPalette = lazy(() =>
  import("./CommandPalette").then((m) => ({ default: m.CommandPalette })),
);

const MeteringView = lazy(() =>
  import("./views/Metering").then((m) => ({ default: m.MeteringView })),
);

const UsersView = lazy(() =>
  import("./views/Users").then((m) => ({ default: m.UsersView })),
);

const ApiDocsView = lazy(() =>
  import("./views/ApiDocs").then((m) => ({ default: m.ApiDocsView })),
);

export type { Fleet, ViewProps } from "./viewprops";

const REFRESH_MS = 30_000;
const ALL_WORKSPACES_VALUE = "__all_workspaces__";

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
            <div className="flex items-center gap-2">
              <Button onClick={() => this.setState({ error: null })}>
                {this.props.retryLabel}
              </Button>
              <Button
                variant="outline"
                onClick={() => {
                  this.setState({ error: null });
                  this.props.onGoHome();
                }}
              >
                {this.props.homeLabel}
              </Button>
            </div>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

function ViewLoadingFallback() {
  return (
    <div className="flex flex-1 flex-col gap-4 bg-background px-6 py-5 max-md:px-4">
      <Skeleton className="h-8 w-48" />
      <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 lg:grid-cols-4">
        <Skeleton className="h-24 w-full rounded-xl" />
        <Skeleton className="h-24 w-full rounded-xl" />
        <Skeleton className="h-24 w-full rounded-xl" />
        <Skeleton className="h-24 w-full rounded-xl" />
      </div>
      <Skeleton className="h-64 w-full rounded-xl" />
    </div>
  );
}

export function App({ route }: { route: Route }) {
  const { t, tRole, langMode, locale, setLangMode } = useI18n();
  const [cluster, setCluster] = useState<Cluster | undefined>(undefined);
  const [clusters, setClusters] = useState<ManagedCluster[]>([]);
  const [overviewClusters, setOverviewClusters] = useState<ClusterOverviewItem[]>([]);
  const [version, setVersion] = useState<VersionInfo | undefined>(undefined);
  const [identity, setIdentity] = useState<Whoami | undefined>(undefined);
  const [clusterCapabilities, setClusterCapabilities] = useState<ClusterCapabilities | undefined>(undefined);
  const [workspaceSummary, setWorkspaceSummary] = useState<Record<string, unknown> | undefined>(undefined);
  const [allWorkspaces, setAllWorkspaces] = useState<WorkspaceSummary[]>([]);
  const [error, setError] = useState<string | undefined>(undefined);
  const [authRejected, setAuthRejected] = useState<boolean>(false);
  const [anonymousAuth, setAnonymousAuth] = useState<boolean>(false);
  const [initialized, setInitialized] = useState<boolean>(false);
  const [hasKey, setHasKey] = useState<boolean>(() => Boolean(storedKey()));
  const [workspace, setWorkspaceState] = useState<string>(() => storedWorkspace());
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [addAccountOpen, setAddAccountOpen] = useState(false);
  const [reloginPrompt, setReloginPrompt] = useState<{ user?: string; notice?: string } | null>(null);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [paused, setPaused] = useState(false);
  const [, setStatusText] = useState("");
  const [theme, setTheme] = useTheme();
  const [telemetryData, setTelemetryData] = useState<
    Omit<Telemetry, "paused" | "togglePause">
  >({});

  const capabilities = useMemo(() => getRoleCapabilities(identity), [identity]);

  const clusterName = cluster?.name ?? version?.cluster;

  const noKey = !hasKey;
  const blocked = !cluster && (Boolean(error) || (noKey && !anonymousAuth));
  const brandName = version?.brand?.trim() || "KubePort";

  useEffect(() => {
    setMobileNavOpen(false);
  }, [route.view, route.tab, route.workspace, route.inspect, route.action, route.cluster]);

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

  const loadSeqRef = useRef(0);
  const clusterRef = useRef<Cluster | undefined>(undefined);
  clusterRef.current = cluster;
  const lockedNamespace = currentAccount()?.lockedNamespace;

  const load = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    const activeAcctAtStart = currentAccount();
    const tokenAtStart = storedKey();
    const hadKey = Boolean(tokenAtStart);
    try {
      const [versionRes, whoRes, authRes] = await Promise.allSettled([
        serverVersion(),
        fetchWhoami(),
        authMethods(),
      ]);
      if (seq !== loadSeqRef.current) {
        return;
      }
      const resolvedVersion = versionRes.status === "fulfilled" ? versionRes.value : undefined;
      if (resolvedVersion) {
        setVersion(resolvedVersion);
      }
      const who = whoRes.status === "fulfilled" ? whoRes.value : undefined;
      setIdentity(who);
      const auth = authRes.status === "fulfilled" ? authRes.value : undefined;
      setAnonymousAuth(Boolean(auth?.anonymous));

      // `/v1/overview` without a namespace is cluster-admin only, so a
      // workspace-scoped caller reads its own namespace's snapshot instead.
      const clearStaleScope = (staleScope: string, nextScope: string) => {
        storeWorkspace(nextScope);
        const curRoute = parseRoute(window.location.hash);
        if (curRoute.workspace === staleScope) {
          navigate({ ...curRoute, workspace: nextScope || undefined });
        }
      };

      const rememberedScope = storedWorkspace();
      let scope = activeAcctAtStart?.lockedNamespace
        ? activeAcctAtStart.lockedNamespace
        : resolveInitialOverviewScope(rememberedScope, who);
      if (scope !== rememberedScope) {
        clearStaleScope(rememberedScope, scope);
      }
      let overviewRes = (await Promise.allSettled([getOverview(scope || undefined)]))[0];
      if (seq !== loadSeqRef.current) {
        return;
      }
      if (overviewRes.status === "rejected" && !activeAcctAtStart?.lockedNamespace) {
        const fallbackScope = fallbackOverviewScope(scope, overviewRes.reason, who);
        if (fallbackScope !== undefined) {
          const retryRes = (await Promise.allSettled([getOverview(fallbackScope || undefined)]))[0];
          if (seq !== loadSeqRef.current) {
            return;
          }
          overviewRes = retryRes;
          if (retryRes.status === "fulfilled") {
            clearStaleScope(scope, fallbackScope);
            scope = fallbackScope;
          }
        }
      }
      // Never persist ephemeral sessionStorage jump-link tokens into localStorage (S-04).
      if (
        who &&
        tokenAtStart &&
        storedKey() === tokenAtStart &&
        !activeAcctAtStart?.ephemeral &&
        !currentAccount()?.ephemeral
      ) {
        const whoPrincipal = who.principal || who.user;
        if (whoPrincipal) {
          const whoCaps = getRoleCapabilities(who);
          const acctKind = storedAccountKind();
          upsertAccount({
            principal: whoPrincipal,
            token: tokenAtStart,
            kind: acctKind === "workspace" ? "workspace" : isSession() ? "session" : "apikey",
            role: whoCaps.role,
            workspaces: who.workspaces,
            invalid: false,
          });
        }
      }

      if (overviewRes.status === "fulfilled") {
        const currentCluster = overviewRes.value.cluster;
        setCluster(currentCluster);
        setOverviewClusters(overviewRes.value.clusters ?? []);
        setWorkspaceSummary(overviewRes.value.workspace);
        const podsRunning = overviewRes.value.pods?.running;
        const podsTotal = overviewRes.value.pods?.total;
        setError(undefined);
        setAuthRejected(false);

        const resolvedClusterName =
          currentCluster?.name || resolvedVersion?.cluster || resolvedVersion?.brand || "local";
        setClusters([
          {
            name: resolvedClusterName,
            displayName: currentCluster?.displayName || resolvedClusterName,
            apiUrl: window.location.origin,
            region: currentCluster?.region,
            enabled: true,
          },
        ]);

        const isClusterAdmin = Boolean(who?.platformAdmin || who?.isClusterAdmin);
        const [capsRes, wsRes, poolsRes] = await Promise.allSettled([
          getClusterCapabilities(),
          isClusterAdmin ? listFleetKind("workspaces") : Promise.reject(new Error("workspace-scoped")),
          isClusterAdmin ? listFleetResourcePools({ workspace: scope || undefined }) : Promise.reject(new Error("workspace-scoped")),
        ]);
        if (seq !== loadSeqRef.current) {
          return;
        }
        if (capsRes.status === "fulfilled") {
          setClusterCapabilities(capsRes.value);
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

        let wsList: WorkspaceSummary[] = [];
        if (activeAcctAtStart?.lockedNamespace) {
          wsList = [{ name: activeAcctAtStart.lockedNamespace }];
        } else if (wsRes.status === "fulfilled") {
          const byName = new Map<
            string,
            {
              name: string;
              displayName?: string;
              allSuspended: boolean;
              clusters: Set<string>;
            }
          >();
          for (const entry of wsRes.value.items ?? []) {
            const obj = entry.object;
            const name = String(getPath(obj, "metadata.name") ?? "");
            if (!name) continue;
            const displayName = getPath(obj, "spec.displayName");
            const suspended = Boolean(getPath(obj, "spec.suspend"));
            const cur = byName.get(name);
            if (!cur) {
              byName.set(name, {
                name,
                displayName: typeof displayName === "string" ? displayName : undefined,
                allSuspended: suspended,
                clusters: new Set(entry.cluster ? [entry.cluster] : []),
              });
            } else {
              if (!cur.displayName && typeof displayName === "string") {
                cur.displayName = displayName;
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
          if (
            hadKey &&
            tokenAtStart &&
            storedKey() === tokenAtStart &&
            !activeAcctAtStart?.ephemeral
          ) {
            markAccountInvalid(tokenAtStart);
          }
        } else {
          setAuthRejected(false);
        }
        setError(err instanceof Error ? err.message : String(err));
        setAllWorkspaces([]);
      }
    } finally {
      if (seq === loadSeqRef.current) {
        setInitialized(true);
      }
    }
  }, []);

  useEffect(() => {
    void load();
    const unsubKey = subscribeKey(() => {
      const nextHasKey = Boolean(storedKey());
      setHasKey(nextHasKey);
      if (nextHasKey && !clusterRef.current) {
        setError(undefined);
        setAuthRejected(false);
        setInitialized(false);
      }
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
      if (typeof document !== "undefined" && document.visibilityState === "hidden") {
        return;
      }
      void load();
    }, REFRESH_MS);
    const onVisibility = () => {
      if (typeof document !== "undefined" && document.visibilityState === "visible") {
        void load();
      }
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [paused, load]);

  useEffect(() => subscribeWorkspace(setWorkspaceState), []);

  // A deep link carries ?workspace=; adopt it unless locked by an ephemeral jump-link session.
  useEffect(() => {
    if (lockedNamespace) {
      if (storedWorkspace() !== lockedNamespace) {
        storeWorkspace(lockedNamespace);
      }
      return;
    }
    if (route.workspace && route.workspace !== storedWorkspace()) {
      storeWorkspace(route.workspace);
    }
  }, [route.workspace, lockedNamespace]);

  const workspaces = useMemo(() => allWorkspaces.map((w) => w.name), [allWorkspaces]);

  useEffect(() => {
    if (lockedNamespace) {
      if (workspace !== lockedNamespace) {
        storeWorkspace(lockedNamespace);
      }
      return;
    }
    if (!initialized || !identity) return;
    if (!capabilities.canViewAllScopes) {
      if (workspaces.length > 0 && (!workspace || !workspaces.includes(workspace))) {
        storeWorkspace(workspaces[0]);
      } else if (workspaces.length === 0 && workspace) {
        storeWorkspace("");
      }
    }
  }, [initialized, identity, capabilities.canViewAllScopes, workspaces, workspace, lockedNamespace]);

  const setWorkspace = useCallback(
    (next: string) => {
      if (lockedNamespace) {
        storeWorkspace(lockedNamespace);
        return;
      }
      const trimmed = next.trim();
      storeWorkspace(trimmed);
      if (route.view !== "settings") {
        navigate({ ...route, workspace: trimmed || undefined });
      }
    },
    [route, lockedNamespace],
  );

  const togglePause = useCallback(() => setPaused((p) => !p), []);
  const toggleSidebar = useCallback(() => setSidebarOpen((o) => !o), []);
  // Interactive WebSocket PTY is deferred; the gateway exposes non-interactive
  // :exec through the resource panel instead.
  const openTerminal = useCallback(() => {
    setMobileNavOpen(false);
  }, []);
  const openCommandPalette = useCallback(() => {
    setMobileNavOpen(false);
    setPaletteOpen(true);
  }, []);
  const openAddAccount = useCallback(() => {
    setMobileNavOpen(false);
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
        const verifiedCaps = getRoleCapabilities(verified);
        upsertAccount({
          ...account,
          principal: verified.principal || verified.user || account.principal,
          role: verifiedCaps.role,
          workspaces: verified.workspaces,
          invalid: false,
        });
        if (!verifiedCaps.canViewAllScopes) {
          storeWorkspace(verified.workspaces?.[0] ?? "");
        }
        storeKey(account.token);
        notify(t("auth.switchedToast", { principal: account.principal }), "info");
        if (route.workspace) {
          navigate({ ...route, workspace: undefined });
        }
      }).catch(promptForRelogin);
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
      clusterCapabilities,
      workspaceSummary,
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
      },
    }),
    [
      cluster,
      clusters,
      overviewClusters,
      version,
      identity,
      capabilities,
      clusterCapabilities,
      workspaceSummary,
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
              <KubePortLogo size={46} />
              <h1>{clusterName ? t("shell.connectingTo", { name: clusterName }) : t("shell.connecting")}</h1>
              <p className="muted">{t("shell.connectingSub")}</p>
            </div>
            <Card className="p-5 shadow-sm">
              <Skeleton className="mb-2.5 h-3.5 w-1/2" />
              <Skeleton className="h-3.5 w-4/5" />
            </Card>
          </div>
        </div>
        <ToastHost />
      </div>
    );
  }

  if (blocked) {
    if (route.view === "docs") {
      return (
        <div className="console-app">
          <Suspense fallback={<ViewLoadingFallback />}>
            <ApiDocsView workspace={workspace} standalone />
          </Suspense>
          <ToastHost />
        </div>
      );
    }
    return (
      <div className="console-app">
        <div className="login-page">
          <div className="login-top-tools">
            <Button
              variant="ghost"
              size="sm"
              className="h-7 px-2 text-xs text-muted-foreground hover:text-foreground"
              title={t("nav.apiDocs")}
              render={<a href="#/docs" />}
            >
              API
            </Button>
            <ThemeToggleButton theme={theme} onClick={cycleTheme} />
            <LangToggleButton langMode={langMode} locale={locale} onClick={cycleLang} />
          </div>
          <div className="login-shell">
            <div className="login-brand">
              <KubePortLogo size={46} />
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
            ) : hasKey && error ? (
              <Notice kind="error" message={error} />
            ) : null}
            <Suspense fallback={<Skeleton className="h-64 w-full rounded-xl" />}>
              <LoginPanel fleet={fleet} />
            </Suspense>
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
      case "metering":
        return <MeteringView {...props} />;
      case "settings":
        return <SettingsView {...props} />;
      case "users":
        return <UsersView {...props} />;
      case "docs":
        return <ApiDocsView {...props} />;
      default:
        return <OverviewView {...props} />;
    }
  };

  const sidebarSharedProps = {
    route,
    fleet,
    workspace,
    setWorkspace,
    theme,
    onCycleTheme: cycleTheme,
    langMode,
    locale,
    onCycleLang: cycleLang,
    roleLabel: identity ? tRole(capabilities.role) : undefined,
    onSwitchAccount: switchAccount,
    onAddAccount: openAddAccount,
  };

  return (
    <div className="console-app">
      <div className={`shell ${sidebarOpen ? "" : "sidebar-collapsed"}`.trim()}>
        <Sidebar {...sidebarSharedProps} collapsed={!sidebarOpen} />
        <main className="workspace-pane">
          <MobileNavProvider openMobileSidebar={() => setMobileNavOpen(true)}>
            <ViewErrorBoundary
              resetKey={`${route.view}:${route.tab ?? ""}:${route.workspace ?? ""}`}
              errorTitle={t("shell.viewErrorTitle")}
              retryLabel={t("shell.retry")}
              homeLabel={t("shell.backOverview")}
              onGoHome={() => navigate({ view: "overview", workspace: workspace || undefined })}
            >
              <Suspense fallback={<ViewLoadingFallback />}>{renderBody()}</Suspense>
            </ViewErrorBoundary>
          </MobileNavProvider>
        </main>
      </div>

      <ControlledSheet
        side="left"
        open={mobileNavOpen}
        onClose={() => setMobileNavOpen(false)}
        ariaLabel="Navigation menu"
        className="p-0"
      >
        <Sidebar
          {...sidebarSharedProps}
          collapsed={false}
          isMobileDrawer
          onCloseMobileDrawer={() => setMobileNavOpen(false)}
        />
      </ControlledSheet>

      {paletteOpen ? (
        <Suspense fallback={null}>
          <CommandPalette
            open={paletteOpen}
            onClose={() => setPaletteOpen(false)}
            fleet={fleet}
            workspace={workspace}
            setWorkspace={setWorkspace}
            onSwitchAccount={switchAccount}
            onAddAccount={openAddAccount}
          />
        </Suspense>
      ) : null}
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
  tooltipSide = "top",
}: {
  theme: ThemeMode;
  onClick: () => void;
  tooltipSide?: "top" | "right" | "bottom" | "left";
}) {
  const { t } = useI18n();
  const title =
    theme === "dark"
      ? t("theme.tip.dark")
      : theme === "light"
        ? t("theme.tip.light")
        : t("theme.tip.system");
  return (
    <SimpleTooltip content={title} side={tooltipSide}>
      <Button
        variant="ghost"
        size="icon-sm"
        className="text-muted-foreground hover:text-foreground"
        onClick={onClick}
        aria-label={title}
      >
        {theme === "dark" ? <MoonIcon /> : theme === "light" ? <SunIcon /> : <MonitorIcon />}
      </Button>
    </SimpleTooltip>
  );
}

function LangToggleButton({
  langMode,
  locale,
  onClick,
  tooltipSide = "top",
}: {
  langMode: LangMode;
  locale: "zh" | "en";
  onClick: () => void;
  tooltipSide?: "top" | "right" | "bottom" | "left";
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
    <SimpleTooltip content={title} side={tooltipSide}>
      <Button
        variant="ghost"
        size="icon-sm"
        className="relative text-xs font-medium text-primary hover:bg-primary/10 hover:text-primary"
        onClick={onClick}
        aria-label={title}
      >
        <span>{shortLabel}</span>
        {langMode === "auto" ? (
          <span
            className="absolute top-1 right-1 size-1 rounded-full bg-primary"
            aria-hidden="true"
          />
        ) : null}
      </Button>
    </SimpleTooltip>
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
  onSwitchAccount,
  onAddAccount,
  isMobileDrawer = false,
  onCloseMobileDrawer,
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
  onSwitchAccount: (account: SavedAccount) => void;
  onAddAccount: () => void;
  isMobileDrawer?: boolean;
  onCloseMobileDrawer?: () => void;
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

  const wsSelectItems = useMemo(() => {
    const out: Array<{ value: string; label: string }> = [];
    if (caps.canViewAllScopes) {
      out.push({
        value: ALL_WORKSPACES_VALUE,
        label: t("shell.allWorkspaces", { n: fleet.workspaces.length }),
      });
    }
    for (const ws of fleet.workspaces) {
      out.push({ value: ws, label: ws });
    }
    if (workspace && !fleet.workspaces.includes(workspace)) {
      out.push({ value: workspace, label: workspace });
    }
    return out;
  }, [caps.canViewAllScopes, fleet.workspaces, workspace, t]);

  const selectedWsValue = workspace || (caps.canViewAllScopes ? ALL_WORKSPACES_VALUE : "");

  const tabUrl = (tab: string) =>
    href({
      view: "resource",
      tab,
      workspace: scopedWs,
    });

  const groupLink = (groupId: string, badge?: string, tag?: string) => {
    const group = RESOURCE_TAB_GROUPS.find((g) => g.id === groupId);
    if (!group || !soleCluster) return null;
    const visibleTabs = group.tabs.filter((id) =>
      isResourceAvailable(id, caps, fleet.clusterCapabilities),
    );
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
      return <Separator className="my-1 w-6" />;
    }
    return (
      <div className="nav-group-label">
        <span className="font-medium tracking-tight text-muted-foreground">{tCat(catId)}</span>
        {experimentalTag ? (
          <Badge variant="warning" className="mr-auto h-4 px-1.5 text-[10px]">
            {t("nav.experimental")}
          </Badge>
        ) : null}
      </div>
    );
  };

  const computeLinks = soleCluster
    ? [groupLink("devbox_suite"), groupLink("training"), groupLink("serving")].filter(Boolean)
    : [];
  const assetLinks = soleCluster
    ? [groupLink("builds"), groupLink("models_data"), groupLink("storage")].filter(Boolean)
    : [];
  const resourceLinks = soleCluster ? [groupLink("resources")].filter(Boolean) : [];
  const networkLinks = soleCluster
    ? [groupLink("network"), groupLink("gateway_egress")].filter(Boolean)
    : [];
  const managementGroupLink = groupLink("management");
  const showMeteringNav = isClusterFeatureEnabled("usage", fleet.clusterCapabilities);
  const showUsersNav =
    caps.canManageUsers &&
    isClusterFeatureEnabled("workspaces", fleet.clusterCapabilities);

  const verLabel = formatVersionLabel(fleet.version?.version);
  const tipSide = collapsed ? "right" : "top";

  return (
    <aside
      className={`sidebar ${collapsed ? "is-rail" : ""} ${isMobileDrawer ? "is-mobile-drawer" : ""}`.trim()}
      aria-label="Product sidebar"
    >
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
        {isMobileDrawer && onCloseMobileDrawer ? (
          <Button
            variant="ghost"
            size="icon-sm"
            onClick={onCloseMobileDrawer}
            aria-label={t("common.close")}
          >
            <CloseIcon />
          </Button>
        ) : !collapsed ? (
          <SimpleTooltip content={t("shell.hideSidebar")} side="right">
            <Button
              variant="ghost"
              size="icon-sm"
              className="shrink-0 text-muted-foreground hover:text-foreground"
              onClick={fleet.shell.toggleSidebar}
              aria-label={t("shell.hideSidebar")}
            >
              <SidebarCollapseIcon collapsed={false} />
            </Button>
          </SimpleTooltip>
        ) : null}
      </div>

      <div className="sidebar-controls">
        {collapsed ? (
          <>
            <SimpleTooltip
              content={`${t("shell.workspaceFull")}: ${workspace || t("shell.allWorkspacesPlaceholder")}`}
              side="right"
            >
              <Button
                variant="outline"
                size="icon"
                className="text-muted-foreground hover:border-primary/40 hover:bg-primary/10 hover:text-primary"
                onClick={fleet.shell.toggleSidebar}
                aria-label={t("shell.workspaceFull")}
              >
                <ScopeDiamondIcon />
              </Button>
            </SimpleTooltip>
            <SimpleTooltip content={t("shell.quickJumpTitle")} side="right">
              <Button
                variant="outline"
                size="icon"
                className="text-muted-foreground hover:border-primary/40 hover:bg-primary/10 hover:text-primary"
                onClick={fleet.shell.openCommandPalette}
                aria-label={t("shell.quickJumpTitle")}
              >
                <LucideSearchIcon className="size-3.5" aria-hidden="true" />
              </Button>
            </SimpleTooltip>
          </>
        ) : (
          <>
            {fleet.workspaces.length > 0 ? (
              <Select
                items={wsSelectItems}
                value={selectedWsValue}
                onValueChange={(next) => {
                  if (!next) return;
                  applyWorkspace(next === ALL_WORKSPACES_VALUE ? "" : next);
                }}
              >
                <SelectTrigger
                  aria-label={t("shell.workspaceFull")}
                  className="h-8 bg-background/60 px-2.5 text-xs font-medium"
                >
                  <span className="flex min-w-0 items-center gap-2 truncate">
                    <span className="inline-flex shrink-0 text-primary">
                      <ScopeDiamondIcon />
                    </span>
                    <SelectValue />
                  </span>
                </SelectTrigger>
                <SelectContent>
                  {wsSelectItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : caps.canViewAllScopes ? (
              <div className="flex h-8 items-center gap-1.5 rounded-md border border-input bg-background/60 px-2.5 shadow-2xs focus-within:border-ring focus-within:ring-2 focus-within:ring-ring/20">
                <span className="inline-flex shrink-0 text-primary">
                  <ScopeDiamondIcon />
                </span>
                <Input
                  type="text"
                  aria-label={t("shell.workspaceFull")}
                  placeholder={t("shell.allWorkspacesPlaceholder")}
                  value={wsDraft}
                  spellCheck={false}
                  autoComplete="off"
                  onValueChange={setWsDraft}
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
                  className="h-6 border-0 bg-transparent px-0 text-xs font-medium shadow-none focus-visible:ring-0"
                />
              </div>
            ) : (
              <div className="flex h-8 items-center gap-2 rounded-md border border-border bg-muted/40 px-2.5 text-xs text-muted-foreground">
                <span className="inline-flex shrink-0 text-muted-foreground">
                  <ScopeDiamondIcon />
                </span>
                <span className="truncate">{t("shell.noWorkspacesAvailable")}</span>
              </div>
            )}

            <button
              type="button"
              onClick={fleet.shell.openCommandPalette}
              aria-label={t("shell.quickJumpTitle")}
              className="flex h-8 w-full cursor-pointer items-center gap-2 rounded-md border border-input bg-background px-2.5 text-xs text-muted-foreground shadow-xs transition-[color,box-shadow,background-color] outline-none hover:bg-accent hover:text-accent-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 dark:bg-input/30 dark:hover:bg-input/50"
            >
              <LucideSearchIcon className="size-3.5 shrink-0 opacity-60" aria-hidden="true" />
              <span className="flex-1 truncate text-left">{t("shell.quickJump")}</span>
              <Kbd>⌘K</Kbd>
            </button>
          </>
        )}
      </div>

      <nav className="nav" aria-label="Platform navigation">
        <SidebarLink
          id="overview"
          label={t("nav.overviewL1")}
          hrefUrl={href({ view: "overview", workspace: scopedWs })}
          active={route.view === "overview"}
          collapsed={collapsed}
        />

        {computeLinks.length > 0 ? (
          <div className="nav-group">
            {renderGroupTitle("compute")}
            <div className="nav-group-items">{computeLinks}</div>
          </div>
        ) : null}

        {assetLinks.length > 0 ? (
          <div className="nav-group">
            {renderGroupTitle("assets")}
            <div className="nav-group-items">{assetLinks}</div>
          </div>
        ) : null}

        {resourceLinks.length > 0 ? (
          <div className="nav-group">
            {renderGroupTitle("resources")}
            <div className="nav-group-items">{resourceLinks}</div>
          </div>
        ) : null}

        {networkLinks.length > 0 ? (
          <div className="nav-group">
            {renderGroupTitle("network")}
            <div className="nav-group-items">{networkLinks}</div>
          </div>
        ) : null}

        <div className="nav-group">
          {renderGroupTitle("management")}
          <div className="nav-group-items">
            {managementGroupLink}
            {showMeteringNav ? (
              <SidebarLink
                id="metering"
                label={t("nav.metering")}
                hrefUrl={href({ view: "metering", workspace: scopedWs })}
                active={route.view === "metering" || activeTab === "resourceusages"}
                collapsed={collapsed}
              />
            ) : null}
            {showUsersNav ? (
              <SidebarLink
                id="users"
                label={t("nav.users")}
                hrefUrl={href({ view: "users" })}
                active={route.view === "users"}
                collapsed={collapsed}
              />
            ) : null}
            <SidebarLink
              id="docs"
              label={t("nav.apiDocs")}
              hrefUrl={href({ view: "docs", workspace: scopedWs })}
              active={route.view === "docs"}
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

      <div className="sidebar-footer">
        <div className="sidebar-tools">
          <SimpleTooltip
            content={fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")}
            side={tipSide}
          >
            <Button
              variant="ghost"
              size="icon-sm"
              className={
                fleet.telemetry.paused
                  ? "bg-amber-500/10 text-amber-700 hover:bg-amber-500/20 hover:text-amber-700 dark:text-amber-400"
                  : "text-muted-foreground hover:text-foreground"
              }
              onClick={fleet.telemetry.togglePause}
              aria-label={
                fleet.telemetry.paused ? t("shell.resumeRefresh") : t("shell.pauseRefresh")
              }
            >
              {fleet.telemetry.paused ? (
                <LucidePlayIcon className="size-3.5" aria-hidden="true" />
              ) : (
                <LucidePauseIcon className="size-3.5" aria-hidden="true" />
              )}
            </Button>
          </SimpleTooltip>

          <ThemeToggleButton theme={theme} onClick={onCycleTheme} tooltipSide={tipSide} />
          <LangToggleButton
            langMode={langMode}
            locale={locale}
            onClick={onCycleLang}
            tooltipSide={tipSide}
          />

          {collapsed && !isMobileDrawer ? (
            <SimpleTooltip content={t("shell.showSidebar")} side="right">
              <Button
                variant="ghost"
                size="icon-sm"
                className="text-muted-foreground hover:text-foreground"
                onClick={fleet.shell.toggleSidebar}
                aria-label={t("shell.showSidebar")}
              >
                <SidebarCollapseIcon collapsed />
              </Button>
            </SimpleTooltip>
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
  role: UserRole;
  isRegularUser: boolean;
  verLabel?: string;
  collapsed: boolean;
  onSwitchAccount: (account: SavedAccount) => void;
  onAddAccount: () => void;
}) {
  const { t, tRole } = useI18n();
  const savedAccounts = useSavedAccounts();
  const [open, setOpen] = useState(false);

  const currentKey = storedKey();
  const otherAccounts = savedAccounts.filter(
    (a) => a.token !== currentKey && a.principal.toLowerCase() !== principal.toLowerCase(),
  );

  return (
    <div className="sidebar-account-wrap">
      <DropdownMenu open={open} onOpenChange={setOpen}>
        <DropdownMenuTrigger
          className={`sidebar-account ${open ? "active" : ""}`.trim()}
          title={
            principal
              ? `${principal}${roleLabel ? ` · ${roleLabel}` : ""} (${t("auth.switchAccount")})`
              : t("shell.notSignedIn")
          }
        >
          <Avatar className="h-7 w-7">
            <AvatarFallback>{avatarChar}</AvatarFallback>
          </Avatar>
          {!collapsed ? (
            <>
              <span className="sidebar-account-meta">
                <span className="sidebar-account-name">{principal || t("shell.notSignedIn")}</span>
                <span className="sidebar-account-sub">
                  {roleLabel && !isRegularUser ? (
                    <Badge variant="info" className="h-4 px-1.5 text-[10px]">
                      {roleLabel}
                    </Badge>
                  ) : (
                    <span>{roleLabel ?? verLabel ?? t("layer.l1Short")}</span>
                  )}
                </span>
              </span>
              <ChevronsUpDownIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
            </>
          ) : null}
        </DropdownMenuTrigger>

        <DropdownMenuContent
          side="top"
          align="start"
          aria-label={t("auth.switchAccount")}
          className="w-[252px] p-1.5"
        >
          <div className="px-2 py-1.5">
            <div className="mb-1.5 text-[11px] font-medium text-muted-foreground">
              {t("auth.currentAccount")}
            </div>
            <div className="flex items-center gap-2.5">
              <Avatar className="h-7 w-7">
                <AvatarFallback>{avatarChar}</AvatarFallback>
              </Avatar>
              <span className="account-item-copy">
                <span className="account-item-name">{principal || t("shell.notSignedIn")}</span>
                {roleLabel ? (
                  <span className="account-item-meta">
                    <Badge
                      variant={role === "platform_admin" ? "info" : "secondary"}
                      className="h-4 px-1.5 text-[10px]"
                    >
                      {roleLabel}
                    </Badge>
                  </span>
                ) : null}
              </span>
            </div>
          </div>

          {otherAccounts.length > 0 ? (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuLabel>{t("auth.switchAccount")}</DropdownMenuLabel>
                {otherAccounts.map((acc) => {
                  const needsRelogin = acc.invalid || isAccountExpired(acc);
                  return (
                    <div key={acc.id} className="flex items-center gap-1">
                      <DropdownMenuItem
                        className="flex-1 py-1.5"
                        onSelect={() => onSwitchAccount(acc)}
                      >
                        <Avatar className="h-6 w-6">
                          <AvatarFallback className="text-[11px]">
                            {(acc.principal.charAt(0) || "K").toUpperCase()}
                          </AvatarFallback>
                        </Avatar>
                        <span className="account-item-copy">
                          <span className="account-item-name">{acc.principal}</span>
                          <span className="account-item-meta">
                            {acc.role ? (
                              <Badge
                                variant={
                                  acc.role === "platform_admin"
                                    ? "info"
                                    : acc.role === "workspace_admin"
                                      ? "success"
                                      : "secondary"
                                }
                                className="h-4 px-1.5 text-[10px]"
                              >
                                {tRole(acc.role)}
                              </Badge>
                            ) : null}
                            {needsRelogin ? (
                              <Badge variant="warning" className="h-4 px-1.5 text-[10px]">
                                {t("auth.expiredShort")}
                              </Badge>
                            ) : null}
                          </span>
                        </span>
                      </DropdownMenuItem>
                      <Button
                        variant="ghost"
                        size="icon-sm"
                        className="size-6 shrink-0 text-muted-foreground hover:text-destructive"
                        title={t("auth.removeSaved")}
                        aria-label={t("auth.removeSaved")}
                        onClick={(ev) => {
                          ev.stopPropagation();
                          removeAccount(acc.id);
                          notify(t("auth.removedToast", { principal: acc.principal }), "info");
                        }}
                      >
                        <CloseIcon />
                      </Button>
                    </div>
                  );
                })}
              </DropdownMenuGroup>
            </>
          ) : null}

          <DropdownMenuSeparator />
          <DropdownMenuItem onSelect={() => onAddAccount()}>
            <LucidePlusIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
            <span>{t("auth.addAccount")}</span>
          </DropdownMenuItem>
          <DropdownMenuItem render={<a href={href({ view: "settings" })} />}>
            <SettingsIcon className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
            <span>{t("nav.globalConfig")}</span>
          </DropdownMenuItem>
          <DropdownMenuItem destructive onSelect={() => void logout()}>
            <LogOutIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{t("auth.signOutCurrent")}</span>
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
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

  return (
    <Dialog open={open} onOpenChange={(next) => (!next ? onClose() : undefined)}>
      <DialogBackdrop />
      <DialogContent className="w-[min(460px,calc(100vw-2rem))] p-5">
        <DialogHeader>
          <DialogTitle>{t("auth.addAccountTitle")}</DialogTitle>
          <DialogDescription>{t("auth.addAccountSub")}</DialogDescription>
        </DialogHeader>
        <Suspense fallback={<Skeleton className="h-48 w-full rounded-xl" />}>
          <LoginPanel
            fleet={fleet}
            showSavedAccounts={false}
            initialApiKey=""
            initialUser={initialUser}
            noticeMessage={noticeMessage}
            onAuthenticated={onClose}
          />
        </Suspense>
      </DialogContent>
    </Dialog>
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
  const link = (
    <a
      className={`nav-item ${active ? "active" : ""} ${collapsed ? "is-rail" : ""}`.trim()}
      href={hrefUrl}
      aria-label={collapsed ? label : undefined}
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
      {!collapsed && tag ? (
        <Badge variant="warning" className="h-4 px-1.5 text-[10px]">
          {tag}
        </Badge>
      ) : null}
      {!collapsed && !tag && badge ? <span className="nav-badge">{badge}</span> : null}
    </a>
  );

  if (collapsed) {
    return (
      <SimpleTooltip content={tag ? `${label} (${tag})` : label} side="right">
        {link}
      </SimpleTooltip>
    );
  }
  return link;
}
