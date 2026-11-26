/**
 * Hash routes, not history routes, because the gateway serves the console as a
 * static bundle behind one SPA fallback: a deep link must work when someone
 * bookmarks `/devboxes` and the browser asks the server for that path.
 * Hash keeps every navigation client-side with no server rewrite, which means
 * the same bundle also opens from `file://` during development.
 *
 * A route may carry `?workspace=` (`#/devboxes?workspace=team-a`).
 * The workspace selector writes it there so a copied link reopens the same
 * workspace scope, and resource views read it when listing namespaced kinds.
 */

export interface Route {
  view: "overview" | "resource" | "clusters" | "users" | "workspace" | "metering" | "pricing" | "aigateway" | "settings";
  workspace?: string;
  tab?: string;
  inspect?: string;
  cluster?: string;
  action?: string;
}

export function parseRoute(hash: string): Route {
  const cleaned = hash.replace(/^#/, "").replace(/^\/+/, "");
  const qIdx = cleaned.indexOf("?");
  const pathOnly = qIdx >= 0 ? cleaned.slice(0, qIdx) : cleaned;
  const query = qIdx >= 0 ? cleaned.slice(qIdx + 1) : "";
  const [head, second] = pathOnly.split("/");
  const params = new URLSearchParams(query);
  const scoped = params.get("workspace") || undefined;
  const inspect = params.get("name") || undefined;
  const cluster = params.get("cluster") || undefined;
  const action = params.get("action") || undefined;

  switch (head) {
    case "":
    case "overview":
      return { view: "overview", workspace: scoped };
    case "clusters":
      return { view: "clusters" };
    case "users":
      return { view: "users" };
    case "workspaces":
      return second
        ? { view: "workspace", workspace: decodeURIComponent(second) }
        : { view: "workspace" };
    case "metering":
      if (second === "pricing") {
        return { view: "pricing" };
      }
      if (second === "billing") {
        return { view: "workspace", workspace: scoped };
      }
      return {
        view: "metering",
        tab: second ? decodeURIComponent(second) : undefined,
        workspace: scoped,
      };
    case "billing":
      return { view: "workspace", workspace: scoped };
    case "pricing":
      return { view: "pricing" };
    case "aigateway":
      return {
        view: "aigateway",
        tab: second ? decodeURIComponent(second) : undefined,
        workspace: scoped,
      };
    case "settings":
      return { view: "settings" };
    default:
      return {
        view: "resource",
        tab: decodeURIComponent(head),
        workspace: scoped,
        ...(inspect ? { inspect } : {}),
        ...(cluster ? { cluster } : {}),
        ...(action ? { action } : {}),
      };
  }
}

export function href(route: Route): string {
  const scope = route.workspace ? `?workspace=${encodeURIComponent(route.workspace)}` : "";
  switch (route.view) {
    case "resource": {
      const qp = new URLSearchParams();
      if (route.workspace) qp.set("workspace", route.workspace);
      if (route.inspect) qp.set("name", route.inspect);
      if (route.cluster) qp.set("cluster", route.cluster);
      if (route.action) qp.set("action", route.action);
      const qs = qp.toString();
      return `#/${encodeURIComponent(route.tab ?? "devboxes")}${qs ? `?${qs}` : ""}`;
    }
    case "clusters":
      return "#/clusters";
    case "users":
      return "#/users";
    case "workspace":
      return route.workspace ? `#/workspaces/${encodeURIComponent(route.workspace)}` : "#/workspaces";
    case "metering":
      return (route.tab ? `#/metering/${encodeURIComponent(route.tab)}` : "#/metering") + scope;
    case "pricing":
      return "#/pricing";
    case "aigateway":
      return (route.tab ? `#/aigateway/${encodeURIComponent(route.tab)}` : "#/aigateway") + scope;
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
