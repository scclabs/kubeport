/**
 * Document head: title and the one hash change the whole app listens to.
 */

import { useEffect, useState } from "react";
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

export function useDocumentTitle(title: string): void {
  useEffect(() => {
    document.title = title;
  }, [title]);
}
