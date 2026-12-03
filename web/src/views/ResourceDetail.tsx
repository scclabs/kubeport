import { useMemo, useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { PencilIcon, RefreshCwIcon, Trash2Icon } from "lucide-react";
import YAML from "yaml";
import { Badge } from "@/components/ui/badge";
import { Button, buttonVariants } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/alert-dialog";
import { DetailGrid, DetailItem } from "@/components/console/detail";
import { Page, PageBody, PageHeader, PageSection } from "@/components/console/page";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/console/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  CopyButton,
  EmptyState,
  ErrorNotice,
  JsonBlock,
  LoadingBlock,
  StatusPill,
  flattenObject,
} from "@/components/common";
import { WorkloadActions } from "@/components/WorkloadActions";
import { ManifestEditor } from "@/components/ManifestEditor";
import { useI18n } from "@/i18n";
import { canWrite, metaForPlural } from "@/catalog";
import { useDeleteResource, useResource } from "@/queries";
import { useSession } from "@/session";
import { ageOf, conditionsOf, phaseOf, readyOf, specOf, stringAt, workloadSummary } from "@/lib/format";
import { notify } from "@/toast";

export function ResourceDetailPage({
  plural,
  name,
  namespace,
}: {
  plural: string;
  name: string;
  namespace?: string;
}) {
  const { t } = useI18n();
  const session = useSession();
  const navigate = useNavigate();
  const meta = metaForPlural(plural, session.openapi);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [tab, setTab] = useState("overview");
  const query = useResource(meta, name, namespace, Boolean(meta));
  const remove = useDeleteResource(meta ?? { plural, kind: plural, namespaced: false, group: "other", readOnly: true }, namespace);
  const object = query.data;
  const writable = meta ? canWrite(meta, session.whoami, namespace ?? object?.metadata.namespace) : false;

  const yaml = useMemo(
    () => (object ? YAML.stringify(object) : ""),
    [object],
  );

  if (!meta) {
    return (
      <Page>
        <PageHeader title={name} />
        <PageBody>
          <ErrorNotice error={new Error(t("resources.notFound", { plural }))} />
        </PageBody>
      </Page>
    );
  }

  const title = meta.labelKey ? t(meta.labelKey) : meta.kind;
  const phase = phaseOf(object);
  const ready = readyOf(object);
  const summary = object ? workloadSummary(object) : undefined;
  const spec = specOf(object);
  const status = (object?.status as Record<string, unknown> | undefined) ?? {};

  return (
    <Page>
      <PageHeader
        breadcrumb={
          <Link
            className="inline-flex items-center gap-1 text-muted-foreground hover:text-foreground"
            to="/r/$plural"
            params={{ plural }}
            search={{ workspace: session.workspace }}
          >
            {title}
          </Link>
        }
        title={
          <span className="flex items-center gap-2">
            <span className="font-mono">{name}</span>
            <StatusPill phase={phase} />
            {ready === true ? <Badge variant="success">{t("common.yes")}</Badge> : null}
          </span>
        }
        description={[meta.kind, namespace ?? object?.metadata.namespace].filter(Boolean).join(" · ")}
        actions={
          <>
            <WorkloadActions
              meta={meta}
              object={object ?? { apiVersion: "", kind: meta.kind, metadata: { name } }}
              namespace={namespace}
            />
            <Button variant="outline" size="sm" onClick={() => void query.refetch()} disabled={query.isFetching}>
              <RefreshCwIcon className={query.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              {t("common.refresh")}
            </Button>
            {writable ? (
              <Link
                className={buttonVariants({ variant: "outline", size: "sm" })}
                to={meta.namespaced ? "/r/$plural/$namespace/$name/edit" : "/r/$plural/$name/edit"}
                params={
                  meta.namespaced
                    ? { plural, namespace: namespace ?? object?.metadata.namespace ?? "", name }
                    : { plural, name }
                }
                search={{ workspace: session.workspace }}
              >
                <PencilIcon className="h-3.5 w-3.5" />
                {t("common.edit")}
              </Link>
            ) : null}
            {writable ? (
              <Button variant="ghost" size="sm" className="text-muted-foreground hover:text-destructive" onClick={() => setConfirmDelete(true)}>
                <Trash2Icon className="h-3.5 w-3.5" />
                {t("common.delete")}
              </Button>
            ) : null}
          </>
        }
      />
      <PageBody>
        <ErrorNotice error={query.error} />
        {query.isLoading ? <LoadingBlock rows={8} /> : null}

        {object ? (
          <Tabs value={tab} onValueChange={(value) => setTab(value ?? "overview")}>
            <TabsList>
              <TabsTrigger value="overview">{t("common.details")}</TabsTrigger>
              <TabsTrigger value="conditions">
                {t("common.conditions")}
                {conditionsOf(object).length > 0 ? (
                  <Badge variant="secondary" className="ml-1 h-4 px-1.5 text-[10px]">
                    {conditionsOf(object).length}
                  </Badge>
                ) : null}
              </TabsTrigger>
              <TabsTrigger value="yaml">{t("common.raw")}</TabsTrigger>
            </TabsList>

            <TabsContent value="overview" className="mt-4">
              <div className="flex flex-col gap-4">
                <PageSection title={meta.kind}>
                  <DetailGrid columns={3}>
                    <DetailItem label={t("common.name")} value={object.metadata.name} mono />
                    <DetailItem label={t("common.namespace")} value={object.metadata.namespace ?? namespace} mono />
                    <DetailItem label={t("common.createdAt")} value={object.metadata.creationTimestamp} mono />
                    <DetailItem label={t("common.age")} value={ageOf(object.metadata.creationTimestamp)} mono />
                    <DetailItem label="apiVersion" value={object.apiVersion} mono />
                    <DetailItem label="kind" value={object.kind} mono />
                    {summary?.replicas !== undefined ? (
                      <DetailItem label={t("workloads.replicas")} value={String(summary.replicas)} mono />
                    ) : null}
                    {summary?.gpu ? <DetailItem label={t("workloads.gpu")} value={summary.gpu} mono /> : null}
                    {stringAt(spec.instanceTypeRef) ? (
                      <DetailItem label="instanceType" value={stringAt(spec.instanceTypeRef)} mono />
                    ) : null}
                  </DetailGrid>
                  {summary && summary.images.length > 0 ? (
                    <div className="mt-4 flex flex-col gap-1.5">
                      <span className="text-[11.5px] font-medium text-muted-foreground">{t("workloads.images")}</span>
                      <div className="flex flex-wrap gap-1.5">
                        {summary.images.map((image) => (
                          <Badge key={image} variant="outline" className="font-mono text-[11px]">
                            {image}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  ) : null}
                  {object.metadata.labels && Object.keys(object.metadata.labels).length > 0 ? (
                    <div className="mt-4 flex flex-col gap-1.5">
                      <span className="text-[11.5px] font-medium text-muted-foreground">{t("common.labels")}</span>
                      <div className="flex flex-wrap gap-1.5">
                        {Object.entries(object.metadata.labels).map(([key, value]) => (
                          <Badge key={key} variant="secondary" className="font-mono text-[11px]">
                            {key}={value}
                          </Badge>
                        ))}
                      </div>
                    </div>
                  ) : null}
                </PageSection>

                {object.metadata.ownerReferences && object.metadata.ownerReferences.length > 0 ? (
                  <PageSection title={t("workloads.ownerChain")}>
                    <div className="flex flex-wrap items-center gap-1.5">
                      {object.metadata.ownerReferences.map((owner) => (
                        <Badge key={`${owner.kind}/${owner.name}`} variant="outline" className="font-mono text-[11px]">
                          {owner.kind}/{owner.name}
                        </Badge>
                      ))}
                    </div>
                  </PageSection>
                ) : null}

                <PageSection title={t("common.spec")}>
                  {Object.keys(spec).length === 0 ? (
                    <span className="text-xs text-muted-foreground">{t("common.empty")}</span>
                  ) : (
                    <DetailGrid columns={3}>
                      {flattenObject(spec)
                        .slice(0, 60)
                        .map((entry) => (
                          <DetailItem key={entry.key} label={entry.key} value={entry.value} />
                        ))}
                    </DetailGrid>
                  )}
                </PageSection>

                {Object.keys(status).length > 0 ? (
                  <PageSection title={t("common.statusSection")}>
                    <DetailGrid columns={3}>
                      {flattenObject(status)
                        .slice(0, 60)
                        .map((entry) => (
                          <DetailItem key={entry.key} label={entry.key} value={entry.value} mono />
                        ))}
                    </DetailGrid>
                  </PageSection>
                ) : null}
              </div>
            </TabsContent>

            <TabsContent value="conditions" className="mt-4">
              {conditionsOf(object).length === 0 ? (
                <EmptyState title={t("common.empty")} />
              ) : (
                <div className="overflow-hidden rounded-xl border border-border/70 bg-card">
                  <Table>
                    <TableHeader>
                      <TableRow>
                        <TableHead>Type</TableHead>
                        <TableHead>Status</TableHead>
                        <TableHead>Reason</TableHead>
                        <TableHead>Message</TableHead>
                        <TableHead>Last transition</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {conditionsOf(object).map((condition) => (
                        <TableRow key={condition.type}>
                          <TableCell className="font-mono text-xs">{condition.type}</TableCell>
                          <TableCell>
                            <Badge variant={condition.status === "True" ? "success" : "warning"}>{condition.status}</Badge>
                          </TableCell>
                          <TableCell className="text-xs text-muted-foreground">{condition.reason ?? "—"}</TableCell>
                          <TableCell className="whitespace-normal text-xs text-muted-foreground">
                            {condition.message ?? "—"}
                          </TableCell>
                          <TableCell className="font-mono text-[11px] text-muted-foreground">
                            {condition.lastTransitionTime ? ageOf(condition.lastTransitionTime) : "—"}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </div>
              )}
            </TabsContent>

            <TabsContent value="yaml" className="mt-4">
              <div className="flex justify-end">
                <CopyButton value={yaml} />
              </div>
              <JsonBlock value={object} />
            </TabsContent>
          </Tabs>
        ) : null}
      </PageBody>

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={t("common.delete")}
        description={t("workloads.deleteConfirm", { name })}
        confirmLabel={t("common.delete")}
        cancelLabel={t("common.cancel")}
        destructive
        pending={remove.isPending}
        onConfirm={() => {
          remove.mutate(name, {
            onSuccess: () => {
              notify(t("workloads.deleted", { name }));
              void navigate({
                to: "/r/$plural",
                params: { plural },
                search: { workspace: session.workspace },
              });
            },
            onError: (error) => notify(error instanceof Error ? error.message : String(error), "error"),
          });
        }}
      />
    </Page>
  );
}

export function ResourceCreatePage({ plural, namespace }: { plural: string; namespace?: string }) {
  const { t } = useI18n();
  const session = useSession();
  const meta = metaForPlural(plural, session.openapi);
  if (!meta) {
    return (
      <Page>
        <PageHeader title={t("workloads.create", { kind: plural })} />
        <PageBody>
          <ErrorNotice error={new Error(t("resources.notFound", { plural }))} />
        </PageBody>
      </Page>
    );
  }
  return (
    <Page>
      <PageHeader
        breadcrumb={
          <Link
            to="/r/$plural"
            params={{ plural }}
            search={{ workspace: session.workspace }}
            className="text-muted-foreground hover:text-foreground"
          >
            {meta.labelKey ? t(meta.labelKey) : meta.kind}
          </Link>
        }
        title={t("workloads.create", { kind: meta.labelKey ? t(meta.labelKey) : meta.kind })}
        description={meta.namespaced ? t("resources.namespaced") : t("resources.clusterScoped")}
      />
      <PageBody>
        <ManifestEditorSection meta={meta} namespace={namespace} />
      </PageBody>
    </Page>
  );
}

export function ResourceEditPage({ plural, name, namespace }: { plural: string; name: string; namespace?: string }) {
  const { t } = useI18n();
  const session = useSession();
  const meta = metaForPlural(plural, session.openapi);
  const query = useResource(meta, name, namespace, Boolean(meta));
  if (!meta) {
    return (
      <Page>
        <PageHeader title={name} />
        <PageBody>
          <ErrorNotice error={new Error(t("resources.notFound", { plural }))} />
        </PageBody>
      </Page>
    );
  }
  return (
    <Page>
      <PageHeader
        breadcrumb={
          <Link
            to={meta.namespaced ? "/r/$plural/$namespace/$name" : "/r/$plural/$name"}
            params={
              meta.namespaced
                ? { plural, namespace: namespace ?? query.data?.metadata.namespace ?? "", name }
                : { plural, name }
            }
            search={{ workspace: session.workspace }}
            className="text-muted-foreground hover:text-foreground"
          >
            <span className="font-mono">{name}</span>
          </Link>
        }
        title={t("workloads.edit", { kind: meta.labelKey ? t(meta.labelKey) : meta.kind })}
        description={[meta.kind, namespace ?? query.data?.metadata.namespace].filter(Boolean).join(" · ")}
      />
      <PageBody>
        <ErrorNotice error={query.error} />
        {query.isLoading ? <LoadingBlock rows={8} /> : query.data ? (
          <ManifestEditorSection meta={meta} namespace={namespace} initial={query.data as unknown as Record<string, unknown>} />
        ) : null}
      </PageBody>
    </Page>
  );
}

function ManifestEditorSection({
  meta,
  namespace,
  initial,
}: {
  meta: import("@/catalog").ResourceMeta;
  namespace?: string;
  initial?: Record<string, unknown>;
}) {
  return <ManifestEditor meta={meta} mode={initial ? "edit" : "create"} initial={initial} namespace={namespace} />;
}
