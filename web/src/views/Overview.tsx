import { useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  ActivityIcon,
  HardDriveIcon,
  LayersIcon,
  RefreshCwIcon,
  ServerIcon,
} from "lucide-react";
import type { ReactNode } from "react";
import { Button, buttonVariants } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Badge } from "@/components/ui/badge";
import { DetailGrid, DetailItem } from "@/components/console/detail";
import { Page, PageBody, PageHeader, PageSection } from "@/components/console/page";
import { ErrorNotice, InfoRow, LoadingBlock } from "@/components/common";
import { useI18n } from "@/i18n";
import { flattenObject } from "@/components/common";
import { queryKeys, useOverview } from "@/queries";
import { useSession } from "@/session";
import { buildNav, metaForPlural } from "@/catalog";

export function OverviewPage() {
  const { t } = useI18n();
  const session = useSession();
  const client = useQueryClient();
  const overview = useOverview(session.workspace);
  const nav = buildNav(session.openapi, session.capabilities, session.whoami);

  const data = overview.data;
  const workloadCounts = Object.entries(data?.workloads ?? {}).filter(([, count]) => count > 0);
  const workloadTotal = workloadCounts.reduce((sum, [, count]) => sum + count, 0);

  return (
    <Page>
      <PageHeader
        title={t("overview.title")}
        description={t("overview.description")}
        badges={
          session.whoami.isClusterAdmin ? (
            <Badge variant="info">{t("overview.clusterAdmin")}</Badge>
          ) : (
            <Badge variant="outline">{t("overview.scopedUser")}</Badge>
          )
        }
        actions={
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              void client.invalidateQueries({ queryKey: queryKeys.overview(session.workspace) });
            }}
            disabled={overview.isFetching}
          >
            <RefreshCwIcon className={overview.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
            {t("common.refresh")}
          </Button>
        }
      />
      <PageBody>
        <ErrorNotice error={overview.error} />

        {overview.isLoading ? (
          <LoadingBlock rows={6} />
        ) : (
          <>
            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-4">
              <StatCard
                label={t("overview.runningPods")}
                value={data?.pods ? `${data.pods.running}/${data.pods.total}` : "—"}
                icon={<ActivityIcon className="h-4 w-4" />}
                hint={t("nav.workloads")}
              />
              <StatCard
                label={t("overview.workloads")}
                value={String(workloadTotal)}
                icon={<LayersIcon className="h-4 w-4" />}
                hint={`${workloadCounts.length} kind(s)`}
              />
              <StatCard
                label={t("overview.volumes")}
                value={data?.volumes !== undefined ? String(data.volumes) : "—"}
                icon={<HardDriveIcon className="h-4 w-4" />}
                hint={t("nav.volumes")}
              />
              <StatCard
                label={t("overview.namespaces")}
                value={data?.namespaces !== undefined ? String(data.namespaces) : session.workspace ?? "—"}
                icon={<ServerIcon className="h-4 w-4" />}
                hint={session.workspace ?? t("common.allNamespaces")}
              />
            </div>

            <div className="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1.1fr)_minmax(0,0.9fr)]">
              <PageSection title={t("overview.workloads")} description={t("overview.description")}>
                {workloadCounts.length === 0 ? (
                  <div className="text-xs text-muted-foreground">{t("common.empty")}</div>
                ) : (
                  <div className="flex flex-col divide-y divide-border/60">
                    {workloadCounts.map(([kind, count]) => (
                      <div key={kind} className="flex items-center justify-between gap-3 py-2 first:pt-0 last:pb-0">
                        <span className="font-mono text-[12.5px] text-foreground">{kind}</span>
                        <div className="flex items-center gap-3">
                          <div className="h-1.5 w-28 overflow-hidden rounded-full bg-muted">
                            <div
                              className="h-full rounded-full bg-primary"
                              style={{ width: `${Math.min(100, (count / Math.max(1, workloadTotal)) * 100)}%` }}
                            />
                          </div>
                          <span className="w-8 text-right font-mono text-[12.5px] tabular-nums text-foreground">{count}</span>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </PageSection>

              <div className="flex flex-col gap-4">
                <PageSection title={t("overview.cluster")}>
                  <DetailGrid columns={1}>
                    <DetailItem label={t("overview.cluster")} value={data?.cluster.displayName || data?.cluster.name || session.version?.cluster || "—"} />
                    <DetailItem label={t("overview.kubernetesVersion")} value={data?.cluster.kubernetesVersion} mono />
                    <DetailItem label={t("common.status")} value={data?.cluster.ready ? "Ready" : data?.cluster.phase} />
                    <DetailItem label={t("settings.version")} value={session.version?.version} mono />
                  </DetailGrid>
                </PageSection>

                <PageSection title={t("overview.quickActions")}>
                  <div className="flex flex-wrap gap-2">
                    {nav
                      .flatMap((section) => section.items)
                      .slice(0, 8)
                      .map((meta) => (
                        <Link
                          key={meta.plural}
                          className={buttonVariants({ variant: "outline", size: "sm" })}
                          to="/r/$plural"
                          params={{ plural: meta.plural }}
                          search={{ workspace: session.workspace }}
                        >
                          {meta.labelKey ? t(meta.labelKey) : meta.kind}
                        </Link>
                      ))}
                  </div>
                </PageSection>
              </div>
            </div>

            {data?.workspace ? (
              <PageSection title={t("overview.workspace")} description={data.workspace.name}>
                <DetailGrid columns={3}>
                  {flattenObject(data.workspace.spec, "spec")
                    .slice(0, 12)
                    .map((entry) => (
                      <DetailItem key={entry.key} label={entry.key} value={entry.value} />
                    ))}
                  {flattenObject(data.workspace.status, "status")
                    .slice(0, 9)
                    .map((entry) => (
                      <DetailItem key={entry.key} label={entry.key} value={entry.value} mono />
                    ))}
                </DetailGrid>
              </PageSection>
            ) : session.workspace ? (
              <InfoRow label={t("overview.workspace")}>
                <span className="text-xs text-muted-foreground">{t("overview.noNamespace")}</span>
              </InfoRow>
            ) : null}

            <PageSection title={t("overview.moduleStatus")}>
              <div className="flex flex-wrap gap-1.5">
                {Object.entries(session.capabilities?.modules ?? {})
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([name, enabled]) => (
                    <Badge key={name} variant={enabled ? "success" : "outline"} className="font-mono text-[11px]">
                      {name}
                      {enabled ? "" : ` · ${t("common.notInstalled")}`}
                    </Badge>
                  ))}
              </div>
            </PageSection>
          </>
        )}
      </PageBody>
    </Page>
  );
}

function StatCard({
  label,
  value,
  hint,
  icon,
}: {
  label: string;
  value: string;
  hint?: string;
  icon: ReactNode;
}) {
  return (
    <Card className="gap-0 p-4">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[11.5px] font-medium text-muted-foreground">{label}</span>
        <span className="text-muted-foreground/70">{icon}</span>
      </div>
      <div className="mt-2 font-mono text-[24px] font-semibold leading-none tracking-tight tabular-nums text-foreground">
        {value}
      </div>
      {hint ? <div className="mt-2 truncate text-[11.5px] text-muted-foreground">{hint}</div> : null}
    </Card>
  );
}

export function overviewMetaFor(plural: string) {
  return metaForPlural(plural);
}
