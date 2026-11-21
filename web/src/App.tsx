/**
 * The console shell: a persistent top bar, a fleet sidebar, the page.
 *
 * The design asks for a two-layer navigation — a global bar (cluster switcher,
 * workspace scope, the AICoder terminal, credentials) that never moves, and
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
  hubVersion,
  listClusters,
  storedKey,
  subscribeKey,
  type Cluster,
  type VersionInfo,
} from "./api";
import { href, navigate, type Route } from "./router";
import { storedWorkspace, storeWorkspace, subscribeWorkspace } from "./workspace";
import { TerminalDrawer } from "./terminal";
import { PageHead } from "./ui";
import type { Fleet } from "./viewprops";
import { OverviewView } from "./views/Overview";
import { ClusterView } from "./views/Cluster";
import { WorkspaceView } from "./views/Workspace";
import { SettingsView } from "./views/Settings";
import { BillingView } from "./views/Billing";

export type { Fleet, ViewProps } from "./viewprops";

const REFRESH_MS = 30_000;

export function App({ route }: { route: Route }) {
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [version, setVersion] = useState<VersionInfo | undefined>(undefined);
  const [error, setError] = useState<string | undefined>(undefined);
  const [hasKey, setHasKey] = useState<boolean>(() => Boolean(storedKey()));
  const [workspace, setWorkspaceState] = useState<string>(() => storedWorkspace());
  const [terminalOpen, setTerminalOpen] = useState(false);

  const load = useCallback(async () => {
    const [clustersRes, versionRes] = await Promise.allSettled([listClusters(), hubVersion()]);
    if (versionRes.status === "fulfilled") {
      setVersion(versionRes.value);
    }
    if (clustersRes.status === "fulfilled") {
      setClusters(clustersRes.value.items);
      setError(undefined);
    } else {
      const err = clustersRes.reason;
      setError(err instanceof Error ? err.message : String(err));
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
      if (route.view === "cluster" || route.view === "overview") {
        navigate({ ...route, workspace: next || undefined });
      }
    },
    [route],
  );

  const fleet: Fleet = useMemo(
    () => ({ clusters, version, error, reload: () => void load() }),
    [clusters, version, error, load],
  );

  const standalone = version?.mode === "standalone";
  const soleCluster = standalone ? clusters[0] : undefined;

  // Nothing to show and nothing to ask with: the settings page is the only
  // useful destination, so open on it rather than an empty dashboard. An
  // expired session is the same situation one level deeper — the key is still
  // in storage, the hub just rejects it — so the banner says which.
  const noKey = !hasKey;
  const blocked = clusters.length === 0 && (Boolean(error) || noKey);
  const needsSignIn = noKey || (Boolean(error) && clusters.length === 0);

  const body = () => {
    if (blocked) {
      return (
        <main className="main">
          <PageHead
            title={needsSignIn ? "Sign in" : "Settings"}
            lede={
              needsSignIn
                ? standalone
                  ? "This console connects to this cluster's kubeport API gateway and holds no session of its own. " +
                    "Sign in with your account, or paste an API key if you were given one."
                  : "This console reads the fleet through kp-hub and holds no session of its own. Sign in with your " +
                    "account, or paste an API key if you were given one."
                : ""
            }
          />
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
      case "billing":
        return <BillingView {...props} />;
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
      <Sidebar route={route} fleet={fleet} />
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
  const ready = fleet.clusters.filter((c) => c.ready).length;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));
  const [draft, setDraft] = useState(workspace);

  useEffect(() => setDraft(workspace), [workspace]);

  const applyWorkspace = () => {
    const value = draft.trim();
    setWorkspace(value);
    if (value && route.view !== "workspace") {
      navigate({ ...route, workspace: value });
    }
  };

  return (
    <header className="topbar">
      {brand()}
      <div className="topbar-scopes">
        {soleCluster ? (
          <a
            className="switcher"
            href={href({ view: "cluster", cluster: soleCluster.name, workspace: workspace || undefined })}
            style={{ textDecoration: "none", color: "inherit" }}
          >
            <span className="eyebrow">cluster</span>
            <span className="mono">
              {soleCluster.displayName ? `${soleCluster.displayName} (${soleCluster.name})` : soleCluster.name}
            </span>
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
          <input
            type="text"
            aria-label="Workspace"
            placeholder="tenant workspace"
            value={draft}
            spellCheck={false}
            autoComplete="off"
            onChange={(ev) => setDraft(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter") {
                applyWorkspace();
              }
            }}
            onBlur={() => {
              if (draft.trim() !== workspace) {
                applyWorkspace();
              }
            }}
          />
        </label>
      </div>
      <div className="topbar-actions">
        <button className="btn terminal-trigger" onClick={onTerminal} title="Open the AICoder web terminal">
          <TerminalIcon />
          <span>AICoder</span>
        </button>
        <a className={`btn ${route.view === "settings" ? "active" : ""}`.trim()} href={href({ view: "settings" })}>
          <KeyIcon />
          <span>Keys</span>
        </a>
      </div>
    </header>
  );
}

function Sidebar({ route, fleet }: { route: Route; fleet: Fleet }) {
  const standalone = fleet.version?.mode === "standalone";
  const soleCluster = standalone ? fleet.clusters[0] : undefined;
  const ready = fleet.clusters.filter((c) => c.ready).length;
  const sorted = [...fleet.clusters].sort((a, b) => a.name.localeCompare(b.name));

  return (
    <aside className="sidebar">
      <nav className="nav">
        <div className="nav-label eyebrow">{standalone ? "Single cluster" : "Aggregation plane"}</div>
        {soleCluster ? (
          <a
            href={href({ view: "cluster", cluster: soleCluster.name })}
            className={route.view === "overview" || route.view === "cluster" ? "active" : ""}
          >
            <span className="row">
              <span className={`dot ${soleCluster.ready ? "on" : ""}`.trim()} />
              <span>{soleCluster.displayName || soleCluster.name}</span>
            </span>
            <span className="count">local</span>
          </a>
        ) : (
          <a href={href({ view: "overview" })} className={route.view === "overview" ? "active" : ""}>
            Overview
            <span className="count">{fleet.clusters.length}</span>
          </a>
        )}
        <a href={href({ view: "workspace" })} className={route.view === "workspace" ? "active" : ""}>
          Workspaces
        </a>
        <a href={href({ view: "billing" })} className={route.view === "billing" ? "active" : ""}>
          Billing
        </a>

        {!standalone && sorted.length > 0 ? (
          <div className="nav">
            <div className="nav-label eyebrow">Compute clusters</div>
            {sorted.map((c) => (
              <a
                key={c.name}
                href={href({ view: "cluster", cluster: c.name })}
                className={route.view === "cluster" && route.cluster === c.name ? "active" : ""}
              >
                <span className="row">
                  <span className={`dot ${c.ready ? "on" : ""}`.trim()} />
                  <span>{c.displayName || c.name}</span>
                </span>
                <span className="count">{c.connectMode === "Tunnel" ? "tunnel" : "direct"}</span>
              </a>
            ))}
          </div>
        ) : null}

        <div className="nav-label eyebrow" style={{ marginTop: 16 }}>
          This browser
        </div>
        <a href={href({ view: "settings" })} className={route.view === "settings" ? "active" : ""}>
          Credentials & keys
        </a>
      </nav>

      <div className="sidebar-foot">
        <div className="eyebrow">{standalone ? "Cluster API" : "Hub"}</div>
        <div className="mono muted">
          {standalone
            ? `v${fleet.version?.version ?? "—"} · ${fleet.version?.cluster ?? soleCluster?.name ?? "local"}`
            : `v${fleet.version?.version ?? "—"} · ${ready}/${fleet.clusters.length} ready`}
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
