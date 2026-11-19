/**
 * Hash routing.
 *
 * Hash routes, not history routes, because the hub serves the console as a
 * static bundle behind one SPA fallback: a deep link must work when someone
 * bookmarks `/clusters/beijing` and the browser asks the hub for that path.
 * Hash keeps every navigation client-side with no server rewrite, which means
 * the same bundle also opens from `file://` during development.
 */

export interface Route {
  view: "overview" | "cluster" | "workspace" | "settings";
  cluster?: string;
  workspace?: string;
  tab?: string;
}

export function parseRoute(hash: string): Route {
  const path = hash.replace(/^#/, "").replace(/^\/+/, "");
  const [head, second, third] = path.split("/");
  switch (head) {
    case "clusters":
      return second ? { view: "cluster", cluster: decodeURIComponent(second), tab: third } : { view: "overview" };
    case "workspaces":
      return second
        ? { view: "workspace", workspace: decodeURIComponent(second) }
        : { view: "workspace" };
    case "settings":
      return { view: "settings" };
    default:
      return { view: "overview" };
  }
}

export function href(route: Route): string {
  switch (route.view) {
    case "cluster":
      return `#/clusters/${encodeURIComponent(route.cluster ?? "")}${route.tab ? "/" + route.tab : ""}`;
    case "workspace":
      return route.workspace ? `#/workspaces/${encodeURIComponent(route.workspace)}` : "#/workspaces";
    case "settings":
      return "#/settings";
    default:
      return "#/";
  }
}

/** navigate updates the hash, which drives the render loop. */
export function navigate(route: Route): void {
  window.location.hash = href(route);
}
