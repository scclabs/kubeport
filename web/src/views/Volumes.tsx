import { useMemo, useState } from "react";
import { Link } from "@tanstack/react-router";
import { FolderOpenIcon, HardDriveIcon, LoaderCircleIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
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
import { CopyButton, EmptyState, ErrorNotice, LoadingBlock, StatusPill } from "@/components/common";
import { useI18n } from "@/i18n";
import { ageOf, phaseOf, stringAt } from "@/lib/format";
import { canWrite, metaForPlural } from "@/catalog";
import { openFileSession, useResourceList } from "@/queries";
import { useSession } from "@/session";
import type { FileSessionResponse } from "@/api";

export function VolumesPage({ namespace }: { namespace?: string }) {
  const { t } = useI18n();
  const session = useSession();
  const meta = metaForPlural("persistentvolumeclaims", session.openapi);
  const scope = namespace ?? session.workspace;
  const [search, setSearch] = useState("");
  const [sessionResult, setSessionResult] = useState<FileSessionResponse | undefined>();
  const [sessionOpen, setSessionOpen] = useState(false);
  const [sessionError, setSessionError] = useState<unknown>();
  const [sessionBusy, setSessionBusy] = useState(false);
  const list = useResourceList(meta, scope, Boolean(scope));
  const fileSessionEnabled = session.capabilities?.features.fileSession === true;
  const writable = meta ? canWrite(meta, session.whoami, scope) : false;

  const items = useMemo(() => {
    const raw = list.data?.items ?? [];
    const query = search.trim().toLowerCase();
    if (!query) {
      return raw;
    }
    return raw.filter((item) => `${item.metadata.name} ${item.metadata.namespace ?? ""}`.toLowerCase().includes(query));
  }, [list.data, search]);

  async function requestFileSession() {
    if (!scope) {
      return;
    }
    setSessionBusy(true);
    setSessionError(undefined);
    setSessionResult(undefined);
    setSessionOpen(true);
    try {
      setSessionResult(await openFileSession(scope));
    } catch (error) {
      setSessionError(error);
    } finally {
      setSessionBusy(false);
    }
  }

  return (
    <Page>
      <PageHeader
        title={t("volumes.title")}
        description={t("volumes.description")}
        actions={
          <>
            {fileSessionEnabled && scope ? (
              <Button variant="outline" size="sm" onClick={() => void requestFileSession()}>
                <FolderOpenIcon className="h-3.5 w-3.5" />
                {t("volumes.fileSession")}
              </Button>
            ) : null}
            <Button variant="outline" size="sm" onClick={() => void list.refetch()} disabled={list.isFetching}>
              <RefreshCwIcon className={list.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
            {writable ? (
              <Link
                className={buttonVariants({ size: "sm" })}
                to="/r/$plural/new"
                params={{ plural: "persistentvolumeclaims" }}
                search={{ workspace: session.workspace }}
              >
                {t("workloads.create", { kind: "PVC" })}
              </Link>
            ) : null}
          </>
        }
      />
      <PageBody>
        <ErrorNotice error={list.error} />
        {!scope ? (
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
              <div className="text-xs text-muted-foreground">{scope}</div>
            </PageToolbar>
            <DataTable>
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>{t("common.name")}</TableHead>
                    <TableHead>{t("common.status")}</TableHead>
                    <TableHead>{t("volumes.capacity")}</TableHead>
                    <TableHead>{t("volumes.accessMode")}</TableHead>
                    <TableHead>{t("volumes.storageClass")}</TableHead>
                    <TableHead>{t("common.age")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {list.isLoading ? (
                    <TableEmpty colSpan={6}>
                      <LoadingBlock rows={4} />
                    </TableEmpty>
                  ) : items.length === 0 ? (
                    <TableEmpty colSpan={6}>
                      <EmptyState icon={<HardDriveIcon className="h-5 w-5" />} title={t("common.empty")} hint={t("common.emptyHint")} />
                    </TableEmpty>
                  ) : (
                    items.map((item) => {
                      const spec = (item.spec as Record<string, unknown> | undefined) ?? {};
                      const requests = (spec.resources as { requests?: Record<string, unknown> } | undefined)?.requests;
                      const accessModes = Array.isArray(spec.accessModes) ? (spec.accessModes as unknown[]).map(String) : [];
                      return (
                        <TableRow key={item.metadata.name}>
                          <TableCell>
                            <Link
                              to="/r/$plural/$namespace/$name"
                              params={{ plural: "persistentvolumeclaims", namespace: scope, name: item.metadata.name }}
                              search={{ workspace: session.workspace }}
                              className="font-mono font-medium text-foreground hover:text-primary"
                            >
                              {item.metadata.name}
                            </Link>
                          </TableCell>
                          <TableCell>
                            <StatusPill phase={phaseOf(item)} />
                          </TableCell>
                          <TableCell className="font-mono text-xs tabular-nums">
                            {stringAt(requests?.storage) ?? "—"}
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {accessModes.length > 0 ? accessModes.join(", ") : "—"}
                          </TableCell>
                          <TableCell className="font-mono text-xs text-muted-foreground">
                            {stringAt(spec.storageClassName) ?? "—"}
                          </TableCell>
                          <TableCell className="font-mono text-xs text-muted-foreground">
                            {ageOf(item.metadata.creationTimestamp)}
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

      <Dialog open={sessionOpen} onOpenChange={setSessionOpen}>
        <DialogContent className="w-[min(620px,calc(100vw-2rem))]">
          <DialogHeader>
            <DialogTitle>{t("volumes.fileSessionTitle", { namespace: scope ?? "" })}</DialogTitle>
            <DialogDescription>{t("volumes.description")}</DialogDescription>
          </DialogHeader>
          {sessionBusy ? (
            <div className="flex items-center gap-2 text-xs text-muted-foreground">
              <LoaderCircleIcon className="h-4 w-4 animate-spin" />
              {t("common.loading")}
            </div>
          ) : null}
          <ErrorNotice error={sessionError} />
          {sessionResult ? (
            <div className="flex flex-col gap-3">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <Field label="WebDAV URL" value={sessionResult.url ?? "—"} />
                <Field label={t("common.status")} value={sessionResult.fileServerPhase ?? sessionResult.authMode ?? "—"} />
                <Field label={t("volumes.expiresAt")} value={sessionResult.expiresAt ?? "—"} />
                <Field label="token_type" value={sessionResult.tokenType} />
              </div>
              <div className="flex flex-col gap-1">
                <span className="text-[11.5px] font-medium text-muted-foreground">{t("volumes.token")}</span>
                <div className="flex items-start gap-2 rounded-md border border-border/70 bg-muted/30 p-2">
                  <code className="min-w-0 flex-1 break-all font-mono text-[11px] leading-relaxed">
                    {sessionResult.accessToken}
                  </code>
                  <CopyButton value={sessionResult.accessToken} />
                </div>
              </div>
              {sessionResult.mounts && sessionResult.mounts.length > 0 ? (
                <div className="flex flex-col gap-1">
                  <span className="text-[11.5px] font-medium text-muted-foreground">{t("volumes.mounts")}</span>
                  <div className="flex flex-wrap gap-1.5">
                    {sessionResult.mounts.map((mount) => (
                      <Badge key={mount.name} variant="outline" className="font-mono text-[11px]">
                        {mount.name} → {mount.claimName}:{mount.path}
                        {mount.readOnly ? " (ro)" : ""}
                      </Badge>
                    ))}
                  </div>
                </div>
              ) : null}
            </div>
          ) : null}
          <DialogFooter>
            {sessionResult?.url ? (
              <a className={buttonVariants({ variant: "outline", size: "sm" })} href={sessionResult.url} target="_blank" rel="noreferrer">
                <FolderOpenIcon className="h-3.5 w-3.5" />
                {t("volumes.openWebdav")}
              </a>
            ) : null}
            <Button variant="outline" size="sm" onClick={() => setSessionOpen(false)}>
              {t("common.close")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </Page>
  );
}

function Field({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <span className="text-[11px] font-medium text-muted-foreground">{label}</span>
      <span className="break-all font-mono text-xs text-foreground">{value}</span>
    </div>
  );
}
