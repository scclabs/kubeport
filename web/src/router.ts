/**
 * Hash routing.
 *
 * Hash routes, not history routes, because the hub serves the console as a
 * static bundle behind one SPA fallback: a deep link must work when someone
 * bookmarks `/clusters/beijing` and the browser asks the hub for that path.
 * Hash keeps every navigation client-side with no server rewrite, which means
 * the same bundle also opens from `file://` during development.
 *
 * A route may carry `?workspace=` (`#/clusters/beijing?workspace=team-a`).
 * The workspace selector writes it there so a copied link reopens the same
 * tenant scope, and the cluster view reads it when it lists namespaced kinds.
 */

export interface Route {
  view: "overview" | "cluster" | "workspace" | "billing" | "settings";
  cluster?: string;
  workspace?: string;
  tab?: string;
}

export function parseRoute(hash: string): Route {
  const path = hash.replace(/^#/, "").replace(/^\/+/, "");
  const [head, second, third] = path.split("/");
  // `second` may still be `<name>?workspace=<ws>`; split it apart before
  // decoding so a workspace name containing a slash survives.
  const [secondPath, query = ""] = (second ?? "").split("?");
  const params = new URLSearchParams(query);
  const scoped = params.get("workspace") || undefined;
  const tab = third?.split("?")[0];

  switch (head) {
    case "clusters":
      return secondPath
        ? { view: "cluster", cluster: decodeURIComponent(secondPath), tab, workspace: scoped }
        : { view: "overview" };
    case "workspaces":
      return secondPath
        ? { view: "workspace", workspace: decodeURIComponent(secondPath) }
        : { view: "workspace" };
    case "billing":
      return { view: "billing" };
    case "settings":
      return { view: "settings" };
    default:
      return { view: "overview" };
  }
}

export function href(route: Route): string {
  const scope = route.workspace ? `?workspace=${encodeURIComponent(route.workspace)}` : "";
  switch (route.view) {
    case "cluster": {
      const tab = route.tab ? `/${route.tab}` : "";
      // The query has to follow the last path segment, so the tab goes first.
      return `#/clusters/${encodeURIComponent(route.cluster ?? "")}${tab}${scope}`;
    }
    case "workspace":
      return route.workspace ? `#/workspaces/${encodeURIComponent(route.workspace)}` : "#/workspaces";
    case "billing":
      return "#/billing";
    case "settings":
      return "#/settings";
    default:
      return "#/" + scope;
  }
}

/** navigate updates the hash, which drives the render loop. */
export function navigate(route: Route): void {
  const next = href(route);
  if (window.location.hash === next) {
    return;
  }
  window.location.hash = next;
}
