/**
 * The console shell: a persistent top bar, a fleet sidebar, the page.
 *
 * The design asks for a two-layer navigation — a global bar (cluster switcher,
 * workspace scope, the web terminal, credentials) that never moves, and
 * the page below it. The sidebar keeps the fleet one click away and is what
 * makes a large fleet navigable; the bar is what makes a *scoped* fleet
 * navigable, because cluster and workspace apply to every page under it.
 *
 * There is no store and no cache: every page fetches from the hub, so a
 * re-render only ever shows what the cluster said. The 30 s refresh exists
 * because a console that shows a stale fleet is worse than one that shows none.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import {
  APIError,
  hubVersion,
  listClusters,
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
import { Notice, PageHead } from "./ui";
import type { Fleet } from "./viewprops";
import { OverviewView } from "./views/Overview";
import { ClusterView } from "./views/Cluster";
import { WorkspaceView } from "./views/Workspace";
import { SettingsView } from "./views/Settings";
import { MeteringView } from "./views/Metering";
import { CATEGORIES, RESOURCES, type ResourceCategory } from "./resources/definitions";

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
        // Discover workspaces from the primary cluster so every switcher and
        // create form offers real tenant names instead of a blank text box.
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
            // Non-admin callers may be scoped to specific workspaces in whoami.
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
    const timer = window.setInterval(() => void load(), REFRESH_MS);
    const unsubscribe = subscribeKey(() => {
      setHasKey(Boolean(storedKey()));
      void load();
    });
    return () => {
      window.clearInterval(timer);
      unsubscribe();
    };
  }, [load]);

  // A workspace chosen in another tab — or by the picker on the workspaces page
  // — applies here too, because the kind queries below read this value.
  useEffect(() => subscribeWorkspace(setWorkspaceState), []);

  const setWorkspace = useCallback(
    (next: string) => {
      storeWorkspace(next);
      // Keep the URL honest: a link copied from the bar reopens the same scope.
      if (route.view === "cluster" || route.view === "overview" || route.view === "metering") {
        navigate({ ...route, workspace: next || undefined });
      }
    },
    [route],
  );

  const fleet: Fleet = useMemo(
    () => ({ clusters, version, whoami: identity, workspaces, error, authRejected, reload: () => void load() }),
    [clusters, version, identity, workspaces, error, authRejected, load],
  );

  const standalone = version?.mode === "standalone";
  const soleCluster = standalone ? clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? version?.cluster) : undefined;

  // Nothing to show and nothing to ask with: the settings page is the only
  // useful destination, so open on it rather than an empty dashboard. An
  // expired session is the same situation one level deeper — the key is still
  // in storage, the hub just rejects it — so the banner says which.
  const noKey = !hasKey;
  const blocked = clusters.length === 0 && (Boolean(error) || noKey);
  const needsSignIn = noKey || (Boolean(error) && clusters.length === 0);

  const body = () => {
    if (!initialized && hasKey && clusters.length === 0) {
      return (
        <main className="main">
          <PageHead
            title={standaloneName ? `Connecting to ${standaloneName}…` : "Connecting…"}
            lede="Verifying credentials and loading cluster inventory."
          />
          <div className="card">
            <div className="skeleton" style={{ width: "45%", marginBottom: 10 }} />
            <div className="skeleton" style={{ width: "70%" }} />
          </div>
        </main>
      );
    }
    if (blocked) {
      return (
        <main className="main">
          <PageHead
            title={needsSignIn ? "Sign in" : "Settings"}
            lede={
              needsSignIn
                ? standalone
                  ? `Sign in to manage cluster ${standaloneName ?? "local"} through this kubeport API gateway, or paste an API key if you were given one.`
                  : "This console reads the fleet through kp-hub and holds no session of its own. Sign in with your " +
                    "account, or paste an API key if you were given one."
                : ""
            }
          />
          {authRejected ? (
            <div style={{ marginBottom: 16 }}>
              <Notice
                kind="error"
                message="Your saved session or API key was rejected (HTTP 401)."
                hint="The previous session may have expired or been invalidated after a gateway restart. Sign in again below."
              />
            </div>
          ) : null}
          <SettingsView embedded route={route} fleet={fleet} workspace={workspace} setWorkspace={setWorkspace} />
        </main>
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
              route={{ view: "cluster", cluster: soleCluster.name, tab: route.tab, workspace: route.workspace }}
            />
          );
        }
        return <OverviewView {...props} />;
    }
  };

  return (
    <div className="shell">
      <TopBar
        route={route}
        fleet={fleet}
        workspace={workspace}
        setWorkspace={setWorkspace}
        onTerminal={() => setTerminalOpen(true)}
      />
      <Sidebar route={route} fleet={fleet} workspace={workspace} />
      {body()}
      <TerminalDrawer open={terminalOpen} onClose={() => setTerminalOpen(false)} workspace={workspace} />
    </div>
  );
}

function brand() {
  return (
    <a className="brand" href={href({ view: "overview" })}>
      <span className="brand-mark" aria-hidden="true" />
      <span>
        <span className="brand-name">kubeport</span>
        <span className="brand-sub">harbor</span>
      </span>
    </a>
  );
}

function TopBar({
  route,
  fleet,
  workspace,
  setWorkspace,
  onTerminal,
}: {
  route: Route;
  fleet: Fleet;
  workspace: string;
  setWorkspace: (workspace: string) => void;
  onTerminal: () => void;
}) {
  const standalone = fleet.version?.mode === "standalone";
  const soleCluster = standalone ? fleet.clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? fleet.version?.cluster) : undefined;
  const standaloneLabel = soleCluster
    ? soleCluster.displayName
      ? `${soleCluster.displayName} (${soleCluster.name})`
      : soleCluster.name
    : standaloneName;
  const ready = fleet.clusters.filter((c) => c.ready).length;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));
  const [draft, setDraft] = useState(workspace);

  useEffect(() => setDraft(workspace), [workspace]);

  const applyWorkspace = (value: string) => {
    const trimmed = value.trim();
    setWorkspace(trimmed);
    if (route.view === "workspace") {
      navigate({ view: "workspace", workspace: trimmed || undefined });
    } else if (trimmed) {
      navigate({ ...route, workspace: trimmed });
    }
  };

  const identityLabel = fleet.whoami?.user || fleet.whoami?.principal || "Sign in";

  return (
    <header className="topbar">
      {brand()}
      <div className="topbar-scopes">
        {standaloneName ? (
          <a
            className="switcher"
            href={href({ view: "cluster", cluster: standaloneName, workspace: workspace || undefined })}
            style={{ textDecoration: "none", color: "inherit" }}
          >
            <span className="eyebrow">cluster</span>
            <span className="mono">{standaloneLabel}</span>
          </a>
        ) : (
          <label className="switcher">
            <span className="eyebrow">cluster</span>
            <select
              aria-label="Cluster"
              value={route.view === "cluster" ? (route.cluster ?? "") : ""}
              onChange={(ev) => {
                const name = ev.target.value;
                if (name) {
                  navigate({ view: "cluster", cluster: name, tab: "devboxes", workspace: workspace || undefined });
                } else {
                  navigate({ view: "overview", workspace: workspace || undefined });
                }
              }}
            >
              <option value="">All clusters · {ready}/{fleet.clusters.length} ready</option>
              {sorted.map((c) => (
                <option key={c.name} value={c.name}>
                  {c.displayName ? `${c.displayName} (${c.name})` : c.name} · {c.ready ? "ready" : c.phase || "unknown"}
                </option>
              ))}
            </select>
          </label>
        )}

        <label className="switcher">
          <span className="eyebrow">workspace</span>
          {fleet.workspaces.length > 0 ? (
            <select
              aria-label="Workspace"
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
              aria-label="Workspace"
              placeholder="all workspaces"
              value={draft}
              spellCheck={false}
              autoComplete="off"
              onChange={(ev) => setDraft(ev.target.value)}
              onKeyDown={(ev) => {
                if (ev.key === "Enter") {
                  applyWorkspace(draft);
                }
              }}
              onBlur={() => {
                if (draft.trim() !== workspace) {
                  applyWorkspace(draft);
                }
              }}
            />
          )}
        </label>
      </div>
      <div className="topbar-actions">
        <button className="btn terminal-trigger" onClick={onTerminal} title="Open the web terminal">
          <TerminalIcon />
          <span>Terminal</span>
        </button>
        <a
          className={`btn ${route.view === "settings" ? "active" : ""}`.trim()}
          href={href({ view: "settings" })}
          title="Credentials, sign-in & API keys"
        >
          <KeyIcon />
          <span>{identityLabel}</span>
        </a>
      </div>
    </header>
  );
}

function Sidebar({ route, fleet, workspace }: { route: Route; fleet: Fleet; workspace: string }) {
  const standalone = fleet.version?.mode === "standalone";
  const soleCluster = standalone ? fleet.clusters[0] : undefined;
  const standaloneName = standalone ? (soleCluster?.name ?? fleet.version?.cluster) : undefined;
  const ready = fleet.clusters.filter((c) => c.ready).length;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));

  // Target cluster for platform resource links in the sidebar.
  const activeCluster =
    route.view === "cluster" && route.cluster
      ? route.cluster
      : standaloneName ?? (fleet.clusters.find((c) => c.ready) ?? fleet.clusters[0])?.name;

  const isClusterSurface = route.view === "cluster" || (route.view === "overview" && standalone);
  const activeTab = isClusterSurface ? (route.tab ?? "resourcepools") : undefined;
  const scopedWs = workspace || undefined;

  const [collapsed, setCollapsed] = useState<Partial<Record<ResourceCategory, boolean>>>({});
  const toggleGroup = (id: ResourceCategory) => {
    setCollapsed((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  return (
    <aside className="sidebar">
      <nav className="nav" aria-label="Platform navigation">
        {standaloneName ? (
          <>
            <div className="nav-label eyebrow">Single cluster</div>
            <a
              href={href({ view: "cluster", cluster: standaloneName, tab: "resourcepools", workspace: scopedWs })}
              title={soleCluster?.displayName || standaloneName}
            >
              <span className="row" style={{ minWidth: 0 }}>
                <span className={`dot ${soleCluster?.ready ? "on" : ""}`.trim()} />
                <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                  {soleCluster?.displayName || standaloneName}
                </span>
              </span>
              <span className="count">local</span>
            </a>
          </>
        ) : (
          <>
            <div className="nav-label eyebrow">Aggregation plane</div>
            <a href={href({ view: "overview", workspace: scopedWs })} className={route.view === "overview" ? "active" : ""}>
              Overview
              <span className="count">{fleet.clusters.length}</span>
            </a>
            {sorted.length > 0 ? (
              <div className="nav">
                <div className="nav-label eyebrow">Compute clusters</div>
                {sorted.map((c) => (
                  <a
                    key={c.name}
                    href={href({ view: "cluster", cluster: c.name, tab: activeTab ?? "resourcepools", workspace: scopedWs })}
                    className={route.view === "cluster" && route.cluster === c.name ? "active" : ""}
                  >
                    <span className="row" style={{ minWidth: 0 }}>
                      <span className={`dot ${c.ready ? "on" : ""}`.trim()} />
                      <span style={{ overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
                        {c.displayName || c.name}
                      </span>
                    </span>
                    <span className="count">{c.connectMode === "Tunnel" ? "tunnel" : "direct"}</span>
                  </a>
                ))}
              </div>
            ) : null}
          </>
        )}

        {CATEGORIES.map((cat) => {
          const catResources = RESOURCES.filter((r) => {
            if (r.category !== cat.id) {
              return false;
            }
            // Workspaces has a dedicated rich management page (`#/workspaces`),
            // rendered as the first item under Cluster & Tenancy below.
            if (cat.id === "tenancy" && r.id === "workspaces") {
              return false;
            }
            return true;
          });
          const hasActiveItem =
            (cat.id === "tenancy" && (route.view === "workspace" || activeTab === "workspaces")) ||
            (cat.id === "ops" && route.view === "metering") ||
            catResources.some((r) => activeTab === r.id);
          const isCollapsed = Boolean(collapsed[cat.id]) && !hasActiveItem;

          return (
            <div key={cat.id} className="nav-group">
              <button
                type="button"
                className="nav-group-head eyebrow"
                aria-expanded={!isCollapsed}
                onClick={() => toggleGroup(cat.id)}
              >
                <span>{cat.label}</span>
                <span className={`chev ${isCollapsed ? "collapsed" : ""}`.trim()} aria-hidden="true">
                  ▾
                </span>
              </button>
              {!isCollapsed ? (
                <div className="nav-group-items">
                  {cat.id === "tenancy" ? (
                    <a
                      href={href({ view: "workspace" })}
                      className={route.view === "workspace" || activeTab === "workspaces" ? "active" : ""}
                    >
                      <span>Workspaces</span>
                      {fleet.workspaces.length > 0 ? <span className="count">{fleet.workspaces.length}</span> : null}
                    </a>
                  ) : null}
                  {cat.id === "ops" ? (
                    <a
                      href={href({ view: "metering", workspace: scopedWs })}
                      className={route.view === "metering" ? "active" : ""}
                    >
                      <span>Metering</span>
                    </a>
                  ) : null}
                  {activeCluster
                    ? catResources.map((r) => (
                        <a
                          key={r.id}
                          href={href({
                            view: "cluster",
                            cluster: activeCluster,
                            tab: r.id,
                            workspace: scopedWs,
                          })}
                          className={activeTab === r.id ? "active" : ""}
                        >
                          <span>{r.label}</span>
                        </a>
                      ))
                    : null}
                </div>
              ) : null}
            </div>
          );
        })}

        <div className="nav-group">
          <div className="nav-label eyebrow">System</div>
          <a href={href({ view: "settings" })} className={route.view === "settings" ? "active" : ""}>
            Credentials & keys
          </a>
        </div>
      </nav>

      <div className="sidebar-foot">
        {fleet.whoami?.user ? (
          <div>
            <div className="eyebrow">Signed in</div>
            <div className="mono" style={{ overflow: "hidden", textOverflow: "ellipsis" }}>
              {fleet.whoami.user}
            </div>
            {fleet.whoami.tenant || (fleet.whoami.adminTenants && fleet.whoami.adminTenants.length > 0) ? (
              <div className="mono muted" style={{ fontSize: 11, overflow: "hidden", textOverflow: "ellipsis" }}>
                tenant: {fleet.whoami.tenant || fleet.whoami.adminTenants?.join(", ")}
              </div>
            ) : null}
          </div>
        ) : null}
        <div>
          <div className="eyebrow">{standalone ? "Cluster API" : "Hub"}</div>
          <div className="mono muted">
            {standalone
              ? `v${fleet.version?.version ?? "—"} · ${fleet.version?.cluster ?? soleCluster?.name ?? "local"}`
              : `v${fleet.version?.version ?? "—"} · ${ready}/${fleet.clusters.length} ready`}
          </div>
        </div>
      </div>
    </aside>
  );
}

function TerminalIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <rect x="1.5" y="2.5" width="13" height="11" rx="2" stroke="currentColor" strokeWidth="1.2" />
      <path d="M4.5 6.5 6.8 8.5 4.5 10.5M8.5 10.5h3" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  );
}

function KeyIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
      <circle cx="5.5" cy="8" r="2.5" stroke="currentColor" strokeWidth="1.2" />
      <path d="M8 8h6.5M12 8v2.5M14 8v2" stroke="currentColor" strokeWidth="1.2" strokeLinecap="round" />
    </svg>
  );
}
