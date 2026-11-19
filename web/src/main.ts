/**
 * Console shell: sidebar, page head, and the render loop.
 *
 * The loop is deliberately blunt — one re-render per navigation or refresh.
 * There is no store and no diffing because every page is fetched from the hub
 * anyway; a cache here would only show the operator something older than the
 * cluster knows.
 */

import { API_KEY_EVENT, hubVersion, listClusters, storedKey, type Cluster, type VersionInfo } from "./api";
import { h } from "./dom";
import { href, parseRoute, type Route } from "./router";
import { overviewView } from "./views/overview";
import { clusterView } from "./views/cluster";
import { workspaceView } from "./views/workspace";
import { settingsView } from "./views/settings";

export interface AppState {
  route: Route;
  clusters: Cluster[];
  version?: VersionInfo;
  error?: string;
  refresh: () => void;
}

const app = document.getElementById("app")!;
const state: AppState = {
  route: parseRoute(window.location.hash),
  clusters: [],
  refresh() {
    void load();
  },
};

async function load(): Promise<void> {
  try {
    const [clusters, version] = await Promise.all([listClusters(), hubVersion()]);
    state.clusters = clusters.items;
    state.version = version;
    state.error = undefined;
  } catch (err) {
    state.error = err instanceof Error ? err.message : String(err);
  }
  render();
}

function sidebar(): HTMLElement {
  const route = state.route;
  const ready = state.clusters.filter((c) => c.ready).length;

  const navItems = [
    h(
      "a",
      { href: "#/", class: route.view === "overview" ? "active" : "" },
      "Overview",
      h("span", { class: "count" }, String(state.clusters.length)),
    ),
    h(
      "a",
      { href: "#/workspaces", class: route.view === "workspace" ? "active" : "" },
      "Workspaces",
    ),
    h("a", { href: "#/settings", class: route.view === "settings" ? "active" : "" }, "Settings"),
  ];

  return h(
    "aside",
    { class: "sidebar" },
    h(
      "div",
      { class: "brand" },
      h("div", { class: "brand-mark" }),
      h(
        "div",
        {},
        h("div", { class: "brand-name" }, "kubeport"),
        h("div", { class: "brand-sub" }, "harbor"),
      ),
    ),
    h(
      "nav",
      { class: "nav" },
      h("div", { class: "nav-label eyebrow" }, "Fleet"),
      ...navItems,
      state.clusters.length > 0
        ? h(
            "div",
            { class: "nav" },
            h("div", { class: "nav-label eyebrow" }, "Clusters"),
            ...[...state.clusters]
              .sort((a, b) => a.name.localeCompare(b.name))
              .map((c) =>
                h(
                  "a",
                  {
                    href: href({ view: "cluster", cluster: c.name }),
                    class: route.view === "cluster" && route.cluster === c.name ? "active" : "",
                  },
                  h("span", { class: "row" }, statusDot(c.ready),
                    h("span", {}, c.displayName || c.name)),
                  h("span", { class: "count" }, c.connectMode === "Tunnel" ? "tunnel" : "direct"),
                ),
              ),
          )
        : null,
    ),
    h(
      "div",
      { class: "sidebar-foot" },
      h("div", { class: "eyebrow" }, "Hub"),
      h(
        "div",
        { class: "mono muted" },
        `v${state.version?.version ?? "—"} · ${ready}/${state.clusters.length} ready`,
      ),
    ),
  );
}

function statusDot(ok: boolean): HTMLElement {
  return h("span", {
    class: "dot",
    style: `display:inline-block;width:6px;height:6px;border-radius:50%;background:${
      ok ? "var(--link)" : "var(--faint)"
    }`,
  });
}

function skeletonPage(): HTMLElement {
  return h(
    "main",
    { class: "main" },
    h("div", { class: "skeleton", style: "width:220px;height:28px;margin-bottom:16px" }),
    h("div", { class: "skeleton", style: "width:60%;margin-bottom:32px" }),
    h(
      "div",
      { class: "grid metrics" },
      ...[0, 1, 2, 3].map(() =>
        h("div", { class: "card" }, h("div", { class: "skeleton", style: "width:40%" }), h("div", { class: "skeleton", style: "width:70%;height:26px;margin-top:12px" })),
      ),
    ),
  );
}

function render(): void {
  app.replaceChildren();
  if (state.clusters.length === 0 && !state.error && !storedKey()) {
    // Nothing to show and nothing to ask with: the settings page is the only
    // useful destination, so open on it rather than an empty dashboard.
    app.append(settingsView(state));
    return;
  }

  const main = (() => {
    if (state.error && state.clusters.length === 0) {
      const shell = h("main", { class: "main" });
      shell.append(settingsView(state));
      return shell;
    }
    switch (state.route.view) {
      case "cluster":
        return clusterView(state);
      case "workspace":
        return workspaceView(state);
      case "settings":
        return settingsView(state);
      default:
        return overviewView(state);
    }
  })();

  app.append(h("div", { class: "shell" }, sidebar(), main));
  document.title = pageTitle(state.route);
}

function pageTitle(route: Route): string {
  switch (route.view) {
    case "cluster":
      return `${route.cluster} · kubeport`;
    case "workspace":
      return `${route.workspace ?? "Workspaces"} · kubeport`;
    case "settings":
      return "Settings · kubeport";
    default:
      return "kubeport hub";
  }
}

window.addEventListener("hashchange", () => {
  state.route = parseRoute(window.location.hash);
  render();
  window.scrollTo({ top: 0 });
});

window.addEventListener(API_KEY_EVENT, () => {
  void load();
});

// A console that shows a stale fleet is worse than one that shows none.
window.setInterval(() => void load(), 30_000);

app.append(skeletonPage());
void load();
