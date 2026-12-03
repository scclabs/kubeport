import { useState } from "react";
import { ActivityIcon, RefreshCwIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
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
import { EmptyState, ErrorNotice, LoadingBlock } from "@/components/common";
import { useI18n } from "@/i18n";
import { formatDurationHours, humanNumber } from "@/lib/format";
import { useUsage } from "@/queries";
import { useSession } from "@/session";

export function MeteringPage({ namespace }: { namespace?: string }) {
  const { t } = useI18n();
  const session = useSession();
  const scope = namespace ?? session.workspace;
  const [groupBy, setGroupBy] = useState("workload");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const query = useUsage(scope, rfc3339(from), rfc3339(to), groupBy);
  const usageEnabled = session.capabilities?.features.usage === true;
  const data = query.data;

  return (
    <Page>
      <PageHeader
        title={t("metering.title")}
        description={t("metering.description")}
        badges={<Badge variant={usageEnabled ? "success" : "outline"}>{usageEnabled ? t("common.enable") : t("common.notInstalled")}</Badge>}
        actions={
          <Button variant="outline" size="sm" onClick={() => void query.refetch()} disabled={query.isFetching}>
            <RefreshCwIcon className={query.isFetching ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
            {t("common.refresh")}
          </Button>
        }
      />
      <PageBody>
        {!scope ? (
          <EmptyState icon={<ActivityIcon className="h-5 w-5" />} title={t("overview.noNamespace")} hint={t("metering.needNamespace")} />
        ) : !usageEnabled ? (
          <EmptyState icon={<ActivityIcon className="h-5 w-5" />} title={t("metering.unavailable")} hint={t("metering.description")} />
        ) : (
          <>
            <PageToolbar>
              <div className="flex flex-wrap items-end gap-3">
                <div className="flex flex-col gap-1">
                  <Label htmlFor="kp-usage-from" className="text-[11.5px]">
                    {t("metering.from")}
                  </Label>
                  <Input
                    id="kp-usage-from"
                    type="datetime-local"
                    className="h-8 w-[200px] text-xs"
                    value={from}
                    onChange={(event) => setFrom(event.target.value)}
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <Label htmlFor="kp-usage-to" className="text-[11.5px]">
                    {t("metering.to")}
                  </Label>
                  <Input
                    id="kp-usage-to"
                    type="datetime-local"
                    className="h-8 w-[200px] text-xs"
                    value={to}
                    onChange={(event) => setTo(event.target.value)}
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <Label htmlFor="kp-usage-group" className="text-[11.5px]">
                    {t("metering.groupBy")}
                  </Label>
                  <NativeSelect
                    id="kp-usage-group"
                    value={groupBy}
                    onChange={(event) => setGroupBy(event.target.value)}
                  >
                    <option value="workload">{t("metering.groupBy.workload")}</option>
                    <option value="kind">{t("metering.groupBy.kind")}</option>
                    <option value="instanceType">{t("metering.groupBy.instanceType")}</option>
                  </NativeSelect>
                </div>
                <Badge variant="outline" className="h-8 px-2.5">
                  {t("metering.records", { n: data?.recordCount ?? 0 })}
                </Badge>
              </div>
            </PageToolbar>

            <ErrorNotice error={query.error} />

            <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-2 xl:grid-cols-3">
              <Metric label={t("metering.cpuHours")} value={data?.totals.cpuCoreHours} />
              <Metric label={t("metering.memoryHours")} value={data?.totals.memoryGiBHours} />
              <Metric label={t("metering.gpuHours")} value={data?.totals.gpuHours} />
              <Metric label={t("metering.rdmaHours")} value={data?.totals.rdmaHours} />
              <Metric label={t("metering.storageHours")} value={data?.totals.storageGiBHours} />
              <MetricHours label={t("metering.runningHours")} value={data?.totals.runningHours} />
            </div>

            <div className="flex flex-col gap-2">
              <h2 className="text-[13px] font-semibold text-foreground">{t("metering.buckets")}</h2>
              <DataTable>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t("common.name")}</TableHead>
                      <TableHead>{t("common.status")}</TableHead>
                      <TableHead>{t("metering.cpuHours")}</TableHead>
                      <TableHead>{t("metering.memoryHours")}</TableHead>
                      <TableHead>{t("metering.gpuHours")}</TableHead>
                      <TableHead>{t("metering.rdmaHours")}</TableHead>
                      <TableHead>{t("metering.storageHours")}</TableHead>
                      <TableHead>{t("metering.runningHours")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {query.isLoading ? (
                      <TableEmpty colSpan={8}>
                        <LoadingBlock rows={4} />
                      </TableEmpty>
                    ) : !data || data.buckets.length === 0 ? (
                      <TableEmpty colSpan={8}>
                        <EmptyState title={t("common.empty")} hint={t("metering.description")} />
                      </TableEmpty>
                    ) : (
                      data.buckets.map((bucket) => (
                        <TableRow key={bucket.key}>
                          <TableCell className="font-mono text-xs">{bucket.key}</TableCell>
                          <TableCell className="text-xs text-muted-foreground">
                            {bucket.kind ?? "—"} <span className="text-[11px]">· {t("metering.records", { n: bucket.records })}</span>
                          </TableCell>
                          <Num value={bucket.metrics.cpuCoreHours} />
                          <Num value={bucket.metrics.memoryGiBHours} />
                          <Num value={bucket.metrics.gpuHours} />
                          <Num value={bucket.metrics.rdmaHours} />
                          <Num value={bucket.metrics.storageGiBHours} />
                          <Num value={bucket.metrics.runningHours} />
                        </TableRow>
                      ))
                    )}
                  </TableBody>
                </Table>
              </DataTable>
            </div>
          </>
        )}
      </PageBody>
    </Page>
  );
}

function Metric({ label, value }: { label: string; value?: number }) {
  return (
    <Card className="gap-0 p-4">
      <span className="text-[11.5px] font-medium text-muted-foreground">{label}</span>
      <div className="mt-2 font-mono text-[22px] font-semibold leading-none tabular-nums text-foreground">
        {value === undefined ? "—" : humanNumber(value, 2)}
      </div>
    </Card>
  );
}

function MetricHours({ label, value }: { label: string; value?: number }) {
  return (
    <Card className="gap-0 p-4">
      <span className="text-[11.5px] font-medium text-muted-foreground">{label}</span>
      <div className="mt-2 font-mono text-[22px] font-semibold leading-none tabular-nums text-foreground">
        {value === undefined ? "—" : formatDurationHours(value)}
      </div>
    </Card>
  );
}

function Num({ value }: { value: number }) {
  return <TableCell className="font-mono text-xs tabular-nums">{humanNumber(value, 2)}</TableCell>;
}

/** Convert a datetime-local value to RFC3339 in the browser's zone. */
function rfc3339(local: string): string | undefined {
  if (!local) {
    return undefined;
  }
  const date = new Date(local);
  if (Number.isNaN(date.getTime())) {
    return undefined;
  }
  return date.toISOString();
}
