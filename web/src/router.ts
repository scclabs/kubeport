/**
 * Hash routing.
 *
 * Hash routes, not history routes, because the gateway serves the console as a
 * static bundle behind one SPA fallback: a deep link must work when someone
 * bookmarks `/clusters/local` and the browser asks the server for that path.
 * Hash keeps every navigation client-side with no server rewrite, which means
 * the same bundle also opens from `file://` during development.
 *
 * A route may carry `?workspace=` (`#/clusters/local?workspace=team-a`).
 * The workspace selector writes it there so a copied link reopens the same
 * workspace scope, and the cluster view reads it when it lists namespaced kinds.
 */

export interface Route {
  view: "overview" | "cluster" | "users" | "workspace" | "metering" | "settings";
  cluster?: string;
  workspace?: string;
  tab?: string;
}

export function parseRoute(hash: string): Route {
  const cleaned = hash.replace(/^#/, "").replace(/^\/+/, "");
  const qIdx = cleaned.indexOf("?");
  const pathOnly = qIdx >= 0 ? cleaned.slice(0, qIdx) : cleaned;
  const query = qIdx >= 0 ? cleaned.slice(qIdx + 1) : "";
  const [head, second, third] = pathOnly.split("/");
  const params = new URLSearchParams(query);
  const scoped = params.get("workspace") || undefined;
  const tab = third ? decodeURIComponent(third) : undefined;

  switch (head) {
    case "clusters":
      return second
        ? { view: "cluster", cluster: decodeURIComponent(second), tab, workspace: scoped }
        : { view: "overview", workspace: scoped };
    case "users":
      return { view: "users", workspace: scoped };
    case "workspaces":
      return second
        ? { view: "workspace", workspace: decodeURIComponent(second) }
        : { view: "workspace" };
    case "metering":
    case "billing":
      return {
        view: "metering",
        tab: second ? decodeURIComponent(second) : undefined,
        workspace: scoped,
      };
    case "pricing":
      return { view: "metering", tab: "pricing", workspace: scoped };
    case "settings":
      return { view: "settings" };
    default:
      return { view: "overview", workspace: scoped };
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
    case "users":
      return "#/users" + scope;
    case "workspace":
      return route.workspace ? `#/workspaces/${encodeURIComponent(route.workspace)}` : "#/workspaces";
    case "metering":
      return (route.tab ? `#/metering/${encodeURIComponent(route.tab)}` : "#/metering") + scope;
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
