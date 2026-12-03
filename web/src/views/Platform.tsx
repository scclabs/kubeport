import { CpuIcon, GaugeIcon, RefreshCwIcon } from "lucide-react";
import { Link } from "@tanstack/react-router";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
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
import { Page, PageBody, PageHeader } from "@/components/console/page";
import { EmptyState, ErrorNotice, LoadingBlock, StatusPill } from "@/components/common";
import { useI18n } from "@/i18n";
import { useInstanceTypes, useStorageClasses } from "@/queries";
import { useSession } from "@/session";

export function InstanceTypesPage() {
  const { t } = useI18n();
  const session = useSession();
  const query = useInstanceTypes(session.workspace, true);
  const items = query.data?.items ?? [];

  return (
    <Page>
      <PageHeader
        title={t("instanceTypes.title")}
        description={t("instanceTypes.description")}
        badges={<Badge variant="outline">{items.length}</Badge>}
        actions={
          <>
            <Button variant="outline" size="sm" onClick={() => void query.refetch()} disabled={query.isFetching}>
              <RefreshCwIcon className={query.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
            {session.whoami.isClusterAdmin ? (
              <Link
                className={buttonVariants({ variant: "outline", size: "sm" })}
                to="/r/$plural"
                params={{ plural: "instancetypes" }}
                search={{ workspace: session.workspace }}
              >
                {t("nav.instancetypes")}
              </Link>
            ) : null}
          </>
        }
      />
      <PageBody>
        <ErrorNotice error={query.error} />
        <DataTable>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("common.name")}</TableHead>
                <TableHead>{t("instanceTypes.cpu")}</TableHead>
                <TableHead>{t("instanceTypes.memory")}</TableHead>
                <TableHead>{t("instanceTypes.gpus")}</TableHead>
                <TableHead>{t("instanceTypes.gpuModel")}</TableHead>
                <TableHead>{t("instanceTypes.rdma")}</TableHead>
                <TableHead>{t("instanceTypes.schedulable")}</TableHead>
                <TableHead>{t("instanceTypes.pools")}</TableHead>
                <TableHead>{t("common.status")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {query.isLoading ? (
                <TableEmpty colSpan={9}>
                  <LoadingBlock rows={4} />
                </TableEmpty>
              ) : items.length === 0 ? (
                <TableEmpty colSpan={9}>
                  <EmptyState
                    icon={<CpuIcon className="h-5 w-5" />}
                    title={t("common.empty")}
                    hint={t("instanceTypes.description")}
                  />
                </TableEmpty>
              ) : (
                items.map((item) => (
                  <TableRow key={item.name}>
                    <TableCell>
                      <div className="font-medium text-foreground">{item.displayName ?? item.name}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">{item.name}</div>
                    </TableCell>
                    <TableCell className="font-mono text-xs tabular-nums">{item.cpu}</TableCell>
                    <TableCell className="font-mono text-xs tabular-nums">{item.memory}</TableCell>
                    <TableCell className="font-mono text-xs tabular-nums">{item.gpus}</TableCell>
                    <TableCell className="font-mono text-xs">{item.gpuModel ?? "—"}</TableCell>
                    <TableCell>
                      {item.rdma ? <Badge variant="info">RDMA</Badge> : <span className="text-muted-foreground">—</span>}
                    </TableCell>
                    <TableCell>
                      <span className={item.schedulableCount > 0 ? "font-mono text-sm font-semibold text-emerald-600 tabular-nums" : "font-mono text-sm text-muted-foreground tabular-nums"}>
                        {item.schedulableCount}
                      </span>
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {item.resourcePools && item.resourcePools.length > 0 ? item.resourcePools.join(", ") : "—"}
                    </TableCell>
                    <TableCell>
                      <StatusPill phase={item.phase} />
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </DataTable>
      </PageBody>
    </Page>
  );
}

export function StorageClassesPage() {
  const { t } = useI18n();
  const query = useStorageClasses();
  const items = query.data?.items ?? [];

  return (
    <Page>
      <PageHeader
        title={t("storage.title")}
        description={t("storage.description")}
        badges={<Badge variant="outline">{items.length}</Badge>}
        actions={
          <Button variant="outline" size="sm" onClick={() => void query.refetch()} disabled={query.isFetching}>
            <RefreshCwIcon className={query.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
            {t("common.refresh")}
          </Button>
        }
      />
      <PageBody>
        <ErrorNotice error={query.error} />
        <DataTable>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("common.name")}</TableHead>
                <TableHead>{t("storage.accessModes")}</TableHead>
                <TableHead>{t("storage.bindingMode")}</TableHead>
                <TableHead>{t("storage.reclaimPolicy")}</TableHead>
                <TableHead>{t("storage.expansion")}</TableHead>
                <TableHead>{t("common.status")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {query.isLoading ? (
                <TableEmpty colSpan={6}>
                  <LoadingBlock rows={4} />
                </TableEmpty>
              ) : items.length === 0 ? (
                <TableEmpty colSpan={6}>
                  <EmptyState icon={<GaugeIcon className="h-5 w-5" />} title={t("common.empty")} hint={t("storage.description")} />
                </TableEmpty>
              ) : (
                items.map((item) => (
                  <TableRow key={item.name}>
                    <TableCell>
                      <div className="font-medium text-foreground">{item.displayName ?? item.name}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">{item.name}</div>
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">
                      {item.supportedAccessModes && item.supportedAccessModes.length > 0
                        ? item.supportedAccessModes.join(", ")
                        : item.defaultAccessMode ?? "—"}
                    </TableCell>
                    <TableCell className="font-mono text-xs">{item.volumeBindingMode ?? "—"}</TableCell>
                    <TableCell className="font-mono text-xs">{item.reclaimPolicy ?? "—"}</TableCell>
                    <TableCell>
                      {item.allowVolumeExpansion ? (
                        <Badge variant="success">{t("common.yes")}</Badge>
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <div className="flex flex-wrap gap-1.5">
                        {item.isDefault ? <Badge variant="info">{t("storage.default")}</Badge> : null}
                        {item.isDefaultShared ? <Badge variant="secondary">{t("storage.shared")}</Badge> : null}
                        {!item.isDefault && !item.isDefaultShared ? <span className="text-muted-foreground">—</span> : null}
                      </div>
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </DataTable>
      </PageBody>
    </Page>
  );
}
