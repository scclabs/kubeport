import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import {
  PlusIcon,
  RefreshCwIcon,
  SearchIcon,
  Trash2Icon,
  TriangleAlertIcon,
} from "lucide-react";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { ConfirmDialog } from "@/components/ui/alert-dialog";
import {
  DataTable,
  Table,
  TableActionCell,
  TableActionHead,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { Page, PageBody, PageHeader, PageToolbar } from "@/components/console/page";
import { EmptyState, ErrorNotice, LoadingBlock, StatusPill } from "@/components/common";
import { ageOf, conditionsOf, phaseOf, specOf, stringAt, workloadSummary } from "@/lib/format";
import { canWrite, metaForPlural, type ResourceMeta } from "@/catalog";
import { useDeleteResource, useResourceList } from "@/queries";
import { useSession } from "@/session";
import { useI18n } from "@/i18n";
import type { K8sObject } from "@/api";
import { notify } from "@/toast";
import { WorkloadActions } from "@/components/WorkloadActions";

export function ResourceListPage({ plural, namespace }: { plural: string; namespace?: string }) {
  const { t } = useI18n();
  const session = useSession();
  const meta = metaForPlural(plural, session.openapi);
  const [search, setSearch] = useState("");
  const [pendingDelete, setPendingDelete] = useState<K8sObject | undefined>();
  const listNamespace = meta?.namespaced ? namespace ?? session.workspace : undefined;
  const listEnabled = Boolean(meta) && (!meta?.namespaced || Boolean(listNamespace) || Boolean(session.whoami.isClusterAdmin));
  const list = useResourceList(meta, listNamespace, listEnabled);
  const remove = useDeleteResource(meta ?? fallbackMeta(plural), listNamespace);

  const items = useMemo(() => {
    const raw = list.data?.items ?? [];
    const query = search.trim().toLowerCase();
    if (!query) {
      return raw;
    }
    return raw.filter((item) => {
      const haystack = [
        item.metadata.name,
        item.metadata.namespace,
        ...Object.entries(item.metadata.labels ?? {}).map(([k, v]) => `${k}=${v}`),
      ]
        .filter(Boolean)
        .join(" ")
        .toLowerCase();
      return haystack.includes(query);
    });
  }, [list.data, search]);

  if (!meta) {
    return (
      <Page>
        <PageHeader title={t("resources.title", { kind: plural })} />
        <PageBody>
          <ErrorNotice error={new Error(t("resources.notFound", { plural }))} />
        </PageBody>
      </Page>
    );
  }

  const title = meta.labelKey ? t(meta.labelKey) : meta.kind;
  const writable = canWrite(meta, session.whoami, listNamespace);
  // Creating a namespaced object needs a concrete namespace: the aggregated
  // API rejects cross-namespace POSTs, so an "all namespaces" scope only lists.
  const canCreate = writable && (!meta.namespaced || Boolean(listNamespace));

  return (
    <Page>
      <PageHeader
        title={title}
        description={meta.namespaced ? t("resources.namespaced") : t("resources.clusterScoped")}
        actions={
          <>
            <Button
              variant="outline"
              size="sm"
              onClick={() => void list.refetch()}
              disabled={list.isFetching}
            >
              <RefreshCwIcon className={list.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
            {canCreate ? (
              <Link
                className={buttonVariants({ size: "sm" })}
                to="/r/$plural/new"
                params={{ plural }}
                search={{ workspace: session.workspace }}
              >
                <PlusIcon className="h-3.5 w-3.5" />
                {t("workloads.create", { kind: title })}
              </Link>
            ) : null}
          </>
        }
      />
      <PageBody>
        <ErrorNotice error={list.error} />
        {!listEnabled ? (
          <EmptyState title={t("overview.noNamespace")} hint={t("metering.needNamespace")} />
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
              <div className="text-xs text-muted-foreground">
                {items.length} / {list.data?.items.length ?? 0}
              </div>
            </PageToolbar>

            <DataTable>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t("common.name")}</TableHead>
                    {!listNamespace ? <TableHead>{t("common.namespace")}</TableHead> : null}
                    <TableHead>{t("common.status")}</TableHead>
                    {["devboxes", "traintasks", "traintaskgroups", "benchmarksuites", "inferenceservices", "imagebuilds"].includes(meta.plural) ? (
                      <>
                        <TableHead>{t("workloads.replicas")}</TableHead>
                        <TableHead>{t("workloads.images")}</TableHead>
                        <TableHead>{t("workloads.gpu")}</TableHead>
                      </>
                    ) : null}
                    <TableHead>{t("common.age")}</TableHead>
                    <TableActionHead>{t("common.actions")}</TableActionHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {list.isLoading ? (
                    <TableEmpty colSpan={8}>
                      <LoadingBlock rows={4} />
                    </TableEmpty>
                  ) : items.length === 0 ? (
                    <TableEmpty colSpan={8}>
                      <EmptyState
                        title={t("workloads.empty", { kind: title })}
                        hint={t("common.emptyHint")}
                        action={
                          canCreate ? (
                            <Link
                              className={buttonVariants({ size: "sm" })}
                              to="/r/$plural/new"
                              params={{ plural }}
                              search={{ workspace: session.workspace }}
                            >
                              <PlusIcon className="h-3.5 w-3.5" />
                              {t("workloads.create", { kind: title })}
                            </Link>
                          ) : undefined
                        }
                      />
                    </TableEmpty>
                  ) : (
                    items.map((item) => {
                      const phase = phaseOf(item);
                      const summary = workloadSummary(item);
                      const itemNamespace = item.metadata.namespace ?? listNamespace;
                      return (
                        <TableRow key={`${item.metadata.namespace ?? ""}/${item.metadata.name}`}>
                          <TableCell>
                            <Link
                              className="font-medium text-foreground hover:text-primary"
                              to={meta.namespaced ? "/r/$plural/$namespace/$name" : "/r/$plural/$name"}
                              params={
                                meta.namespaced
                                  ? { plural, namespace: itemNamespace ?? "", name: item.metadata.name }
                                  : { plural, name: item.metadata.name }
                              }
                              search={{ workspace: session.workspace }}
                            >
                              {item.metadata.name}
                            </Link>
                            <div className="text-[11px] text-muted-foreground">{item.kind}</div>
                          </TableCell>
                          {!listNamespace ? (
                            <TableCell className="font-mono text-xs text-muted-foreground">
                              {item.metadata.namespace ?? "—"}
                            </TableCell>
                          ) : null}
                          <TableCell>
                            <div className="flex items-center gap-1.5">
                              <StatusPill phase={phase} />
                              {conditionsOf(item).some((condition) => condition.status === "False") ? (
                                <TriangleAlertIcon className="h-3.5 w-3.5 text-amber-500" aria-hidden="true" />
                              ) : null}
                            </div>
                          </TableCell>
                          {["devboxes", "traintasks", "traintaskgroups", "benchmarksuites", "inferenceservices", "imagebuilds"].includes(meta.plural) ? (
                            <>
                              <TableCell className="font-mono text-xs tabular-nums">
                                {summary.replicas ?? "—"}
                              </TableCell>
                              <TableCell className="max-w-[280px] truncate font-mono text-[11.5px] text-muted-foreground">
                                {summary.images[0] ?? "—"}
                              </TableCell>
                              <TableCell className="font-mono text-xs tabular-nums">
                                {summary.gpu ?? "—"}
                              </TableCell>
                            </>
                          ) : null}
                          <TableCell className="font-mono text-xs text-muted-foreground">
                            {ageOf(item.metadata.creationTimestamp)}
                          </TableCell>
                          <TableActionCell>
                            <div className="flex items-center justify-end gap-1">
                              <WorkloadActions
                                meta={meta}
                                object={item}
                                namespace={itemNamespace}
                              />
                              {writable ? (
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  className="text-muted-foreground hover:text-destructive"
                                  aria-label={t("common.delete")}
                                  onClick={() => setPendingDelete(item)}
                                >
                                  <Trash2Icon className="h-3.5 w-3.5" />
                                </Button>
                              ) : null}
                            </div>
                          </TableActionCell>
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

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) {
            setPendingDelete(undefined);
          }
        }}
        title={t("common.delete")}
        description={
          pendingDelete
            ? t("workloads.deleteConfirm", { name: pendingDelete.metadata.name })
            : undefined
        }
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        destructive
        pending={remove.isPending}
        onConfirm={() => {
          if (!pendingDelete) {
            return;
          }
          const name = pendingDelete.metadata.name;
          remove.mutate(name, {
            onSuccess: () => {
              notify(t("workloads.deleted", { name }));
              setPendingDelete(undefined);
            },
            onError: (error) => {
              notify(error instanceof Error ? error.message : String(error), "error");
            },
          });
        }}
      />
    </Page>
  );
}

function fallbackMeta(plural: string): ResourceMeta {
  return {
    plural,
    kind: plural,
    namespaced: false,
    group: "other",
    readOnly: true,
  };
}

export function workloadDetailOf(item: K8sObject): { description?: string; instanceType?: string } {
  const spec = specOf(item);
  return {
    description: stringAt(spec.description) ?? stringAt(spec.displayName),
    instanceType: stringAt(spec.instanceTypeRef),
  };
}
