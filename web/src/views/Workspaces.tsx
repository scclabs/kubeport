import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { LayersIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { Page, PageBody, PageHeader, PageToolbar } from "@/components/console/page";
import { EmptyState, ErrorNotice, LoadingBlock, StatusPill } from "@/components/common";
import { useI18n } from "@/i18n";
import { ageOf, phaseOf, stringAt } from "@/lib/format";
import { useWorkspaces } from "@/queries";
import { useSession } from "@/session";
import type { K8sObject } from "@/api";

export function WorkspacesPage() {
  const { t } = useI18n();
  const session = useSession();
  const [search, setSearch] = useState("");
  const workspaces = useWorkspaces(session.whoami.isClusterAdmin);

  const items = useMemo(() => {
    const raw = workspaces.data?.items ?? [];
    const query = search.trim().toLowerCase();
    if (!query) {
      return raw;
    }
    return raw.filter((workspace) => {
      const namespace = workspaceNamespace(workspace);
      return `${workspace.metadata.name} ${namespace} ${JSON.stringify(workspace.metadata.labels ?? {})}`
        .toLowerCase()
        .includes(query);
    });
  }, [workspaces.data, search]);

  return (
    <Page>
      <PageHeader
        title={t("workspaces.title")}
        description={t("workspaces.description")}
        badges={<Badge variant="outline">{t("workspaces.count", { n: workspaces.data?.items.length ?? 0 })}</Badge>}
        actions={
          <Button variant="outline" size="sm" onClick={() => void workspaces.refetch()} disabled={workspaces.isFetching}>
            <RefreshCwIcon className={workspaces.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
            {t("common.refresh")}
          </Button>
        }
      />
      <PageBody>
        <ErrorNotice error={workspaces.error} />
        {!session.whoami.isClusterAdmin ? (
          <EmptyState
            icon={<LayersIcon className="h-5 w-5" />}
            title={t("common.adminOnly")}
            hint={t("workspaces.description")}
          />
        ) : (
          <>
            <PageToolbar>
              <div className="relative w-full max-w-sm">
                <SearchIcon className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={search}
                  onChange={(event) => setSearch(event.target.value)}
                  placeholder={t("common.searchPlaceholder")}
                  className="pl-8"
                />
              </div>
            </PageToolbar>
            <DataTable>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t("common.name")}</TableHead>
                    <TableHead>{t("common.namespace")}</TableHead>
                    <TableHead>{t("common.status")}</TableHead>
                    <TableHead>{t("workspaces.pools")}</TableHead>
                    <TableHead>{t("workspaces.queues")}</TableHead>
                    <TableHead>{t("common.age")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {workspaces.isLoading ? (
                    <TableEmpty colSpan={6}>
                      <LoadingBlock rows={4} />
                    </TableEmpty>
                  ) : items.length === 0 ? (
                    <TableEmpty colSpan={6}>
                      <EmptyState title={t("common.empty")} hint={t("common.emptyHint")} />
                    </TableEmpty>
                  ) : (
                    items.map((workspace) => {
                      const namespace = workspaceNamespace(workspace);
                      const spec = (workspace.spec as Record<string, unknown> | undefined) ?? {};
                      const status = (workspace.status as Record<string, unknown> | undefined) ?? {};
                      const phase = stringAt(status.phase) ?? phaseOf(workspace);
                      const queues = Array.isArray(spec.queues) ? (spec.queues as unknown[]).map(String) : [];
                      return (
                        <TableRow key={workspace.metadata.name}>
                          <TableCell>
                            <Link
                              to="/r/$plural/$name"
                              params={{ plural: "workspaces", name: workspace.metadata.name }}
                              search={{ workspace: session.workspace }}
                              className="font-medium text-foreground hover:text-primary"
                            >
                              {stringAt(spec.displayName) ?? workspace.metadata.name}
                            </Link>
                            <div className="font-mono text-[11px] text-muted-foreground">{workspace.metadata.name}</div>
                          </TableCell>
                          <TableCell className="font-mono text-xs">{namespace ?? "—"}</TableCell>
                          <TableCell>
                            <StatusPill phase={phase} />
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {Array.isArray(spec.resourcePools) ? (spec.resourcePools as unknown[]).join(", ") : "—"}
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {queues.length > 0 ? queues.join(", ") : "—"}
                          </TableCell>
                          <TableCell className="font-mono text-xs text-muted-foreground">
                            {ageOf(workspace.metadata.creationTimestamp)}
                          </TableCell>
                        </TableRow>
                      );
                    })
                  )}
                </TableBody>
              </Table>
            </DataTable>
          </>
        )}
      </PageBody>
    </Page>
  );
}

export function workspaceNamespace(workspace: K8sObject): string | undefined {
  const status = workspace.status as { namespace?: unknown } | undefined;
  return stringAt(status?.namespace) ?? workspace.metadata.name;
}
