import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { Outlet, Link, useNavigate, useRouterState, useSearch } from "@tanstack/react-router";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import {
  ActivityIcon,
  BoxesIcon,
  ChevronDownIcon,
  DatabaseIcon,
  GaugeIcon,
  HardDriveIcon,
  LanguagesIcon,
  LayoutDashboardIcon,
  LogOutIcon,
  MenuIcon,
  MonitorIcon,
  MoonIcon,
  NetworkIcon,
  PanelLeftCloseIcon,
  PanelLeftOpenIcon,
  ServerIcon,
  SettingsIcon,
  SunIcon,
  UsersIcon,
  XIcon,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Badge } from "@/components/ui/badge";
import { useI18n, type Lang } from "@/i18n";
import { useTheme, type ThemeMode } from "@/theme";
import {
  accountLabel,
  currentAccount,
  listAccounts,
  removeAccount,
  setActiveAccount,
  subscribeAccounts,
} from "@/auth";
import { UNAUTHORIZED_EVENT } from "@/api";
import { buildNav, namespaceChoices, type ResourceMeta } from "@/catalog";
import { useAuthConfig, useCapabilities, useOpenAPI, useVersion, useWhoami, useWorkspaces } from "@/queries";
import { SessionContext, type SessionValue } from "@/session";
import { LoginPage } from "@/views/Login";
import { cn } from "@/lib/utils";

const WORKSPACE_STORAGE = "kp.workspace";

function storedWorkspace(): string | undefined {
  try {
    return localStorage.getItem(WORKSPACE_STORAGE) || undefined;
  } catch {
    return undefined;
  }
}

function useAccountsVersion(): number {
  const [version, setVersion] = useState(0);
  useEffect(() => subscribeAccounts(() => setVersion((value) => value + 1)), []);
  return version;
}

export function AppShell() {
  const { t } = useI18n();
  const search = useSearch({ strict: false }) as { workspace?: string };
  const navigate = useNavigate();
  const location = useRouterState({ select: (state) => state.location });
  const queryClient = useQueryClient();
  const accountsVersion = useAccountsVersion();
  const account = useMemo(() => currentAccount(), [accountsVersion]);
  const [authRejected, setAuthRejected] = useState(false);
  const [collapse, setCollapse] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);

  const authConfig = useAuthConfig();
  const version = useVersion();
  const whoami = useWhoami(true);
  const authenticated = Boolean(whoami.data) && !authRejected;

  useEffect(() => {
    const onUnauthorized = () => setAuthRejected(true);
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, []);

  const capabilities = useCapabilities(authenticated);
  const openapi = useOpenAPI(authenticated);
  const workspaces = useWorkspaces(authenticated && Boolean(whoami.data?.isClusterAdmin));

  const namespaces = useMemo(
    () => namespaceChoices(whoami.data, workspaces.data?.items ?? []),
    [whoami.data, workspaces.data],
  );
  const workspace = search.workspace ?? storedWorkspace();

  // A restricted identity always needs a namespace. Adopt the first permitted
  // one when the URL or localStorage does not already carry a valid choice.
  // Cluster admins may stay on "all namespaces", so never override that.
  useEffect(() => {
    if (!whoami.data || whoami.data.isClusterAdmin || workspace) {
      return;
    }
    const fallback = namespaces[0];
    if (fallback) {
      try {
        localStorage.setItem(WORKSPACE_STORAGE, fallback);
      } catch {
        /* ignore */
      }
      void navigate({ to: location.pathname, search: { workspace: fallback }, replace: true });
    }
  }, [whoami.data, workspace, namespaces, navigate, location.pathname]);

  const setWorkspace = useCallback(
    (namespace: string | undefined) => {
      try {
        if (namespace) {
          localStorage.setItem(WORKSPACE_STORAGE, namespace);
        } else {
          localStorage.removeItem(WORKSPACE_STORAGE);
        }
      } catch {
        /* ignore */
      }
      void navigate({ to: location.pathname, search: { workspace: namespace }, replace: true });
    },
    [navigate, location.pathname],
  );

  const reloadIdentity = useCallback(() => {
    setAuthRejected(false);
    void queryClient.invalidateQueries({ queryKey: ["whoami"] });
    void queryClient.invalidateQueries({ queryKey: ["capabilities"] });
    void queryClient.invalidateQueries({ queryKey: ["openapi"] });
    void queryClient.invalidateQueries({ queryKey: ["resource-list"] });
  }, [queryClient]);

  if (!authenticated) {
    if (whoami.isLoading && !whoami.error && !authRejected) {
      return <Splash />;
    }
    return (
      <LoginPage
        config={authConfig.data}
        version={version.data}
        initialError={authRejected ? t("login.invalidKey") : undefined}
        onSignedIn={() => {
          setAuthRejected(false);
          reloadIdentity();
        }}
      />
    );
  }

  const session: SessionValue = {
    whoami: whoami.data!,
    account,
    capabilities: capabilities.data,
    openapi: openapi.data,
    workspaces: workspaces.data,
    namespaces,
    workspace,
    setWorkspace,
    version: version.data,
    reloadIdentity,
  };

  const nav = buildNav(openapi.data, capabilities.data, whoami.data);
  const navSections = nav.filter((section) => section.id !== "governance");

  return (
    <SessionContext value={session}>
      <div className="flex h-dvh w-full overflow-hidden bg-background text-foreground">
        {mobileOpen ? (
          <div className="fixed inset-0 z-40 bg-black/40 md:hidden" onClick={() => setMobileOpen(false)} aria-hidden="true" />
        ) : null}
        <aside
          className={cn(
            "z-50 flex h-full shrink-0 flex-col border-r border-sidebar-border bg-sidebar transition-[width] duration-150",
            collapse ? "w-[64px]" : "w-[248px]",
            "max-md:fixed max-md:left-0 max-md:top-0 max-md:w-[268px] max-md:shadow-xl",
            mobileOpen ? "max-md:flex" : "max-md:hidden",
          )}
        >
          <div className={cn("flex h-14 shrink-0 items-center gap-2 border-b border-sidebar-border px-3", collapse && "justify-center px-2")}>
            <Link to="/" search={{ workspace }} className="flex min-w-0 items-center gap-2">
              <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-primary text-primary-foreground">
                <BoxesIcon className="h-4 w-4" aria-hidden="true" />
              </span>
              {!collapse ? (
                <span className="flex min-w-0 flex-col leading-tight">
                  <span className="truncate text-[13.5px] font-semibold tracking-tight">{session.version?.brand || "KubePort"}</span>
                  <span className="truncate text-[10.5px] text-muted-foreground">{t("app.subtitle")}</span>
                </span>
              ) : null}
            </Link>
            {!collapse ? (
              <Button variant="ghost" size="icon-sm" className="ml-auto text-muted-foreground max-md:hidden" onClick={() => setCollapse(true)} aria-label={t("nav.collapse")}>
                <PanelLeftCloseIcon className="h-4 w-4" />
              </Button>
            ) : null}
            <Button variant="ghost" size="icon-sm" className="ml-auto text-muted-foreground md:hidden" onClick={() => setMobileOpen(false)} aria-label={t("common.close")}>
              <XIcon className="h-4 w-4" />
            </Button>
          </div>

          <div className="flex min-h-0 flex-1 flex-col gap-1 overflow-y-auto px-2 py-3">
            <SidebarLink
              to="/"
              search={{ workspace }}
              icon={<LayoutDashboardIcon className="h-4 w-4" />}
              label={t("nav.overview")}
              collapsed={collapse}
              active={location.pathname === "/"}
            />

            {navSections.map((section) => (
              <div key={section.id} className="mt-3 flex flex-col gap-0.5">
                {!collapse ? (
                  <span className="px-2.5 pb-1 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground/80">
                    {t(section.labelKey)}
                  </span>
                ) : (
                  <span className="mx-2 mb-1 h-px bg-sidebar-border" aria-hidden="true" />
                )}
                {section.items.map((meta) => (
                  <ResourceLink
                    key={meta.plural}
                    meta={meta}
                    workspace={workspace}
                    collapsed={collapse}
                    active={location.pathname.startsWith(`/r/${meta.plural}`)}
                  />
                ))}
              </div>
            ))}

            <div className="mt-3 flex flex-col gap-0.5">
              {!collapse ? (
                <span className="px-2.5 pb-1 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground/80">
                  {t("nav.governance")}
                </span>
              ) : (
                <span className="mx-2 mb-1 h-px bg-sidebar-border" aria-hidden="true" />
              )}
              <SidebarLink to="/instance-types" search={{ workspace }} icon={<GaugeIcon className="h-4 w-4" />} label={t("nav.instancetypes")} collapsed={collapse} active={location.pathname === "/instance-types"} />
              <SidebarLink to="/storage" search={{ workspace }} icon={<DatabaseIcon className="h-4 w-4" />} label={t("nav.storageclasses")} collapsed={collapse} active={location.pathname === "/storage"} />
              <SidebarLink to="/metering" search={{ workspace }} icon={<ActivityIcon className="h-4 w-4" />} label={t("nav.metering")} collapsed={collapse} active={location.pathname === "/metering"} />
              {whoami.data?.isClusterAdmin ? (
                <SidebarLink to="/r/$plural" params={{ plural: "workspaces" }} search={{ workspace }} icon={<UsersIcon className="h-4 w-4" />} label={t("nav.workspaces")} collapsed={collapse} active={location.pathname.startsWith("/r/workspaces")} />
              ) : null}
            </div>
          </div>

          <div className="flex shrink-0 flex-col gap-0.5 border-t border-sidebar-border p-2">
            <SidebarLink to="/settings" search={{ workspace }} icon={<SettingsIcon className="h-4 w-4" />} label={t("nav.settings")} collapsed={collapse} active={location.pathname === "/settings"} />
            {collapse ? (
              <Button variant="ghost" size="icon-sm" className="mt-1 text-muted-foreground" onClick={() => setCollapse(false)} aria-label={t("nav.expand")}>
                <PanelLeftOpenIcon className="h-4 w-4" />
              </Button>
            ) : null}
          </div>
        </aside>

        <div className="flex min-w-0 flex-1 flex-col">
          <TopBar
            session={session}
            onMenu={() => setMobileOpen(true)}
            onSwitch={() => reloadIdentity()}
          />
          <main className="min-h-0 flex-1 overflow-hidden">
            <Outlet />
          </main>
        </div>
      </div>
    </SessionContext>
  );
}

function Splash() {
  return (
    <div className="flex h-dvh items-center justify-center bg-background">
      <div className="flex items-center gap-2 text-xs text-muted-foreground">
        <BoxesIcon className="h-4 w-4 animate-pulse" />
        …
      </div>
    </div>
  );
}

function SidebarLink({
  to,
  params,
  search,
  icon,
  label,
  collapsed,
  active,
}: {
  to: string;
  params?: Record<string, string>;
  search: { workspace?: string };
  icon: ReactNode;
  label: string;
  collapsed: boolean;
  active: boolean;
}) {
  return (
    <Link
      // The route table is registered dynamically; `to` is intentionally loose.
      to={to as never}
      params={params as never}
      search={search as never}
      title={collapsed ? label : undefined}
      className={cn(
        "flex h-8 items-center gap-2.5 rounded-md px-2.5 text-[12.5px] font-medium text-sidebar-foreground/80 transition-colors hover:bg-sidebar-accent hover:text-sidebar-accent-foreground",
        active && "bg-sidebar-accent text-sidebar-primary",
        collapsed && "justify-center px-0",
      )}
    >
      <span className={cn("shrink-0", active ? "text-primary" : "text-muted-foreground")}>{icon}</span>
      {!collapsed ? <span className="truncate">{label}</span> : null}
    </Link>
  );
}

function ResourceLink({
  meta,
  workspace,
  collapsed,
  active,
}: {
  meta: ResourceMeta;
  workspace?: string;
  collapsed: boolean;
  active: boolean;
}) {
  const { t } = useI18n();
  const label = meta.labelKey ? t(meta.labelKey) : meta.kind;
  const icon = iconFor(meta.plural);
  return (
    <Link
      to="/r/$plural"
      params={{ plural: meta.plural }}
      search={{ workspace }}
      title={collapsed ? label : undefined}
      className={cn(
        "flex h-8 items-center gap-2.5 rounded-md px-2.5 text-[12.5px] font-medium text-sidebar-foreground/80 transition-colors hover:bg-sidebar-accent hover:text-sidebar-accent-foreground",
        active && "bg-sidebar-accent text-sidebar-primary",
        collapsed && "justify-center px-0",
      )}
    >
      <span className={cn("shrink-0", active ? "text-primary" : "text-muted-foreground")}>{icon}</span>
      {!collapsed ? <span className="truncate">{label}</span> : null}
      {!collapsed && !meta.namespaced ? (
        <Badge variant="outline" className="ml-auto h-4 px-1 text-[9.5px] text-muted-foreground">
          C
        </Badge>
      ) : null}
    </Link>
  );
}

function iconFor(plural: string) {
  switch (plural) {
    case "devboxes":
      return <MonitorIcon className="h-4 w-4" />;
    case "traintasks":
    case "traintaskgroups":
    case "benchmarksuites":
      return <ActivityIcon className="h-4 w-4" />;
    case "inferenceservices":
      return <ServerIcon className="h-4 w-4" />;
    case "imagebuilds":
    case "imageprewarms":
      return <BoxesIcon className="h-4 w-4" />;
    case "persistentvolumeclaims":
    case "fileservers":
      return <HardDriveIcon className="h-4 w-4" />;
    case "clustermodels":
    case "clustermodelpools":
    case "clusterdatasets":
    case "clusterdatasetpools":
      return <DatabaseIcon className="h-4 w-4" />;
    case "sshroutes":
    case "sshgateways":
    case "sshgatewayclasses":
      return <NetworkIcon className="h-4 w-4" />;
    case "workspaces":
    case "resourcepools":
    case "instancetypes":
      return <UsersIcon className="h-4 w-4" />;
    default:
      return <BoxesIcon className="h-4 w-4" />;
  }
}

function TopBar({
  session,
  onMenu,
  onSwitch,
}: {
  session: SessionValue;
  onMenu: () => void;
  onSwitch: () => void;
}) {
  const { t, lang, setLang } = useI18n();
  const [theme, setTheme] = useTheme();
  const accounts = listAccounts();
  const account = currentAccount();

  const scopeOptions = session.namespaces;
  const workspaceValue = session.workspace ?? "__all__";

  return (
    <header className="flex h-14 shrink-0 items-center gap-2 border-b border-border/80 bg-card/85 px-4 backdrop-blur-md">
      <Button variant="ghost" size="icon-sm" className="md:hidden" onClick={onMenu} aria-label={t("nav.expand")}>
        <MenuIcon className="h-4 w-4" />
      </Button>

      {scopeOptions.length > 0 ? (
        <div className="flex items-center gap-2">
          <span className="hidden text-[11.5px] text-muted-foreground sm:inline">{t("common.workspace")}</span>
          <Select
            value={workspaceValue}
            onValueChange={(value) => session.setWorkspace(!value || value === "__all__" ? undefined : value)}
          >
            <SelectTrigger className="h-8 w-[190px] text-xs">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {session.whoami.isClusterAdmin ? <SelectItem value="__all__">{t("common.allNamespaces")}</SelectItem> : null}
              {scopeOptions.map((namespace) => (
                <SelectItem key={namespace} value={namespace}>
                  {namespace}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>
      ) : null}

      <div className="ml-auto flex items-center gap-1">
        {session.whoami.isClusterAdmin ? <Badge variant="info" className="hidden sm:inline-flex">admin</Badge> : null}
        <Button
          variant="ghost"
          size="icon-sm"
          className="text-muted-foreground"
          onClick={() => setLang(lang === "zh" ? "en" : "zh")}
          title={t("settings.language")}
          aria-label={t("settings.language")}
        >
          <LanguagesIcon className="h-4 w-4" />
        </Button>
        <ThemeButton theme={theme} setTheme={setTheme} />
        <DropdownMenu>
          <DropdownMenuTrigger
            className="ml-1 flex items-center gap-2 rounded-md border border-border/70 bg-background px-2 py-1 text-[12px] hover:bg-accent"
          >
            <span className="flex h-5 w-5 items-center justify-center rounded-full bg-primary/10 text-[10px] font-semibold text-primary">
              {(account ? accountLabel(account) : "?").slice(0, 1).toUpperCase()}
            </span>
            <span className="max-w-[140px] truncate">{account ? accountLabel(account) : session.whoami.user}</span>
            <ChevronDownIcon className="h-3 w-3 text-muted-foreground" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[260px]">
            <DropdownMenuLabel>{t("login.chooseAccount")}</DropdownMenuLabel>
            {accounts.items.map((item) => (
              <DropdownMenuItem
                key={item.id}
                onClick={() => {
                  setActiveAccount(item.id);
                  onSwitch();
                }}
              >
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-[12.5px]">{accountLabel(item)}</span>
                  <span className="truncate text-[10.5px] text-muted-foreground">
                    {t(`login.accountKind.${item.kind}`)}
                  </span>
                </span>
                {item.id === accounts.activeId ? <span className="text-primary">✓</span> : null}
              </DropdownMenuItem>
            ))}
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onClick={() => {
                if (account) {
                  removeAccount(account.id);
                  onSwitch();
                }
              }}
            >
              <LogOutIcon className="h-3.5 w-3.5" />
              {t("login.signOut")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  );
}

function ThemeButton({ theme, setTheme }: { theme: ThemeMode; setTheme: (mode: ThemeMode) => void }) {
  const next: ThemeMode = theme === "system" ? "light" : theme === "light" ? "dark" : "system";
  const icon =
    theme === "dark" ? <MoonIcon className="h-4 w-4" /> : theme === "light" ? <SunIcon className="h-4 w-4" /> : <MonitorIcon className="h-4 w-4" />;
  return (
    <Button variant="ghost" size="icon-sm" className="text-muted-foreground" onClick={() => setTheme(next)} title={theme}>
      {icon}
    </Button>
  );
}

export type { QueryClient };
export type ConsoleLang = Lang;
