import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  useParams,
} from "@tanstack/react-router";
import { AppShell } from "./App";
import { OverviewPage } from "./views/Overview";
import { ResourceListPage } from "./views/ResourceList";
import { ResourceCreatePage, ResourceDetailPage, ResourceEditPage } from "./views/ResourceDetail";
import { WorkspacesPage } from "./views/Workspaces";
import { VolumesPage } from "./views/Volumes";
import { InstanceTypesPage, StorageClassesPage } from "./views/Platform";
import { MeteringPage } from "./views/Metering";
import { SettingsPage } from "./views/Settings";

interface ConsoleSearch {
  workspace?: string;
}

function validateSearch(raw: Record<string, unknown>): ConsoleSearch {
  return {
    workspace: typeof raw.workspace === "string" && raw.workspace !== "" ? raw.workspace : undefined,
  };
}

const rootRoute = createRootRoute({
  component: AppShell,
  notFoundComponent: NotFound,
});

const overviewRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  validateSearch,
  component: OverviewPage,
});

const resourceListRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/r/$plural",
  validateSearch,
  component: ResourceListRouteComponent,
});

const resourceCreateRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/r/$plural/new",
  validateSearch,
  component: ResourceCreateRouteComponent,
});

const clusterDetailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/r/$plural/$name",
  validateSearch,
  component: ClusterDetailRouteComponent,
});

const namespacedDetailRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/r/$plural/$namespace/$name",
  validateSearch,
  component: NamespacedDetailRouteComponent,
});

const clusterEditRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/r/$plural/$name/edit",
  validateSearch,
  component: ClusterEditRouteComponent,
});

const namespacedEditRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/r/$plural/$namespace/$name/edit",
  validateSearch,
  component: NamespacedEditRouteComponent,
});

const instanceTypesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/instance-types",
  validateSearch,
  component: InstanceTypesPage,
});

const storageRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/storage",
  validateSearch,
  component: StorageClassesPage,
});

const meteringRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/metering",
  validateSearch,
  component: MeteringRouteComponent,
});

const settingsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/settings",
  validateSearch,
  component: SettingsPage,
});

const routeTree = rootRoute.addChildren([
  overviewRoute,
  resourceListRoute,
  resourceCreateRoute,
  clusterDetailRoute,
  namespacedDetailRoute,
  clusterEditRoute,
  namespacedEditRoute,
  instanceTypesRoute,
  storageRoute,
  meteringRoute,
  settingsRoute,
]);

export const router = createRouter({
  routeTree,
  history: createHashHistory(),
  defaultPreload: false,
  scrollRestoration: false,
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

function ResourceListRouteComponent() {
  const { plural } = useParams({ from: "/r/$plural" });
  if (plural === "workspaces") {
    return <WorkspacesPage />;
  }
  if (plural === "persistentvolumeclaims") {
    return <VolumesPage />;
  }
  return <ResourceListPage plural={plural} />;
}

function ResourceCreateRouteComponent() {
  const { plural } = useParams({ from: "/r/$plural/new" });
  return <ResourceCreatePage plural={plural} />;
}

function ClusterDetailRouteComponent() {
  const { plural, name } = useParams({ from: "/r/$plural/$name" });
  return <ResourceDetailPage plural={plural} name={name} />;
}

function NamespacedDetailRouteComponent() {
  const { plural, namespace, name } = useParams({ from: "/r/$plural/$namespace/$name" });
  return <ResourceDetailPage plural={plural} name={name} namespace={namespace} />;
}

function ClusterEditRouteComponent() {
  const { plural, name } = useParams({ from: "/r/$plural/$name/edit" });
  return <ResourceEditPage plural={plural} name={name} />;
}

function NamespacedEditRouteComponent() {
  const { plural, namespace, name } = useParams({ from: "/r/$plural/$namespace/$name/edit" });
  return <ResourceEditPage plural={plural} name={name} namespace={namespace} />;
}

function MeteringRouteComponent() {
  return <MeteringPage />;
}

function NotFound() {
  return (
    <div className="flex h-full flex-col items-center justify-center gap-2 bg-background text-center">
      <span className="font-mono text-2xl font-semibold text-muted-foreground">404</span>
      <span className="text-xs text-muted-foreground">This page does not exist.</span>
      <a className="text-xs text-primary hover:underline" href="#/">
        Back to overview
      </a>
    </div>
  );
}
