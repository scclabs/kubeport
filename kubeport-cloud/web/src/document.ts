/**
 * Document head: title and the one hash change the whole app listens to.
 */

import { useEffect, useState } from "react";
import { RESOURCE_BY_ID } from "./resources/definitions";
import { parseRoute, type Route } from "./router";

export function useRoute(): Route {
  const [route, setRoute] = useState<Route>(() => parseRoute(window.location.hash));

  useEffect(() => {
    const onChange = () => {
      setRoute(parseRoute(window.location.hash));
      window.scrollTo({ top: 0 });
    };
    window.addEventListener("hashchange", onChange);
    return () => window.removeEventListener("hashchange", onChange);
  }, []);

  return route;
}

export function pageTitle(route: Route): string {
  switch (route.view) {
    case "resource": {
      const res = route.tab ? RESOURCE_BY_ID[route.tab]?.label : undefined;
      return res ? `${res} · kubeport` : "kubeport";
    }
    case "workspace":
      return `${route.workspace ?? "Workspaces"} · kubeport`;
    case "users":
      return "Users · kubeport";
    case "pricing":
      return "Instance Specs & Pricing · kubeport";
    case "settings":
      return "Settings · kubeport";
    case "metering":
      return `${route.workspace ? `${route.workspace} · ` : ""}Metering · kubeport`;
    default:
      return "kubeport";
  }
}

export function useDocumentTitle(title: string): void {
  useEffect(() => {
    document.title = title;
  }, [title]);
}
