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
  view: "overview" | "cluster" | "tenants" | "users" | "workspace" | "metering" | "settings";
  cluster?: string;
  tenant?: string;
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
  const scopedTenant = params.get("tenant") || undefined;
  const tab = third ? decodeURIComponent(third) : undefined;

  switch (head) {
    case "clusters":
      return second
        ? { view: "cluster", cluster: decodeURIComponent(second), tab, workspace: scoped, tenant: scopedTenant }
        : { view: "overview", workspace: scoped, tenant: scopedTenant };
    case "tenants":
      return second
        ? { view: "tenants", tenant: decodeURIComponent(second) }
        : { view: "tenants", tenant: scopedTenant };
    case "users":
      return { view: "users", tenant: scopedTenant };
    case "workspaces":
      return second
        ? { view: "workspace", workspace: decodeURIComponent(second), tenant: scopedTenant }
        : { view: "workspace", tenant: scopedTenant };
    case "metering":
    case "billing":
      return {
        view: "metering",
        tab: second ? decodeURIComponent(second) : undefined,
        workspace: scoped,
        tenant: scopedTenant,
      };
    case "pricing":
      return { view: "metering", tab: "pricing", workspace: scoped, tenant: scopedTenant };
    case "settings":
      return { view: "settings" };
    default:
      return { view: "overview", workspace: scoped, tenant: scopedTenant };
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
    case "tenants":
      return route.tenant ? `#/tenants/${encodeURIComponent(route.tenant)}` : "#/tenants";
    case "users":
      return route.tenant ? `#/users?tenant=${encodeURIComponent(route.tenant)}` : "#/users";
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
