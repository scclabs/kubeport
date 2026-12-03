import type { ReactNode } from "react";
import { ActivityIcon, CircleCheckIcon, CircleXIcon, LightbulbIcon } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import {
  SheetBody,
  SheetCloseButton,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  ControlledSheet,
} from "@/components/ui/sheet";
import { EmptyState, ErrorNotice, JsonBlock, StatusPill } from "@/components/common";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/console/table";
import { useI18n } from "@/i18n";
import { useDiagnosis } from "@/queries";
import type { ResourceMeta } from "@/catalog";
import type { K8sObject } from "@/api";
import { ageOf } from "@/lib/format";

export function DiagnoseDrawer({
  open,
  onClose,
  meta,
  object,
  namespace,
}: {
  open: boolean;
  onClose: () => void;
  meta: ResourceMeta;
  object: K8sObject;
  namespace?: string;
}) {
  const { t } = useI18n();
  const diagnosis = useDiagnosis(meta, object.metadata.name, namespace, open);
  const data = diagnosis.data;
  const ready = data?.ready;

  return (
    <ControlledSheet open={open} onClose={onClose} wide ariaLabel={t("diagnose.title", { name: object.metadata.name })}>
      <SheetHeader>
        <div className="flex min-w-0 flex-col gap-1">
          <SheetTitle>{t("diagnose.title", { name: object.metadata.name })}</SheetTitle>
          <SheetDescription>
            {meta.kind} · {namespace ?? object.metadata.namespace ?? "—"}
          </SheetDescription>
        </div>
        <SheetCloseButton label={t("common.close")} />
      </SheetHeader>
      <SheetBody>
        {diagnosis.isLoading ? (
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <ActivityIcon className="h-4 w-4 animate-pulse" />
            {t("diagnose.loading")}
          </div>
        ) : null}
        <ErrorNotice error={diagnosis.error} />

        {data ? (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <StatusPill phase={data.phase} />
              {ready !== undefined ? (
                ready ? (
                  <Badge variant="success" className="gap-1">
                    <CircleCheckIcon className="h-3 w-3" />
                    {t("diagnose.ready")}
                  </Badge>
                ) : (
                  <Badge variant="destructive" className="gap-1">
                    <CircleXIcon className="h-3 w-3" />
                    {t("diagnose.notReady")}
                  </Badge>
                )
              ) : null}
              {data.kind ? <Badge variant="outline">{data.kind}</Badge> : null}
            </div>

            {data.hints && data.hints.length > 0 ? (
              <Section title={t("diagnose.hints")} icon={<LightbulbIcon className="h-3.5 w-3.5" />}>
                <ul className="flex flex-col gap-1.5 text-[12.5px] leading-relaxed text-foreground">
                  {data.hints.map((hint, index) => (
                    <li key={index} className="flex gap-2">
                      <span className="text-primary">•</span>
                      <span>{hint}</span>
                    </li>
                  ))}
                </ul>
              </Section>
            ) : null}

            {data.conditions && data.conditions.length > 0 ? (
              <Section title={t("diagnose.conditions")}>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Type</TableHead>
                      <TableHead>Status</TableHead>
                      <TableHead>Reason</TableHead>
                      <TableHead>Message</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.conditions.map((condition) => (
                      <TableRow key={condition.type}>
                        <TableCell className="font-mono text-xs">{condition.type}</TableCell>
                        <TableCell>
                          <Badge variant={condition.status === "True" ? "success" : "warning"}>{condition.status}</Badge>
                        </TableCell>
                        <TableCell className="text-xs text-muted-foreground">{condition.reason ?? "—"}</TableCell>
                        <TableCell className="whitespace-normal text-xs text-muted-foreground">{condition.message ?? "—"}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </Section>
            ) : null}

            {data.ownerChain && data.ownerChain.length > 0 ? (
              <Section title={t("diagnose.ownerChain")}>
                <div className="flex flex-wrap items-center gap-1.5">
                  {data.ownerChain.map((owner, index) => (
                    <span key={`${owner.kind}/${owner.name}`} className="flex items-center gap-1.5">
                      {index > 0 ? <span className="text-muted-foreground">→</span> : null}
                      <Badge variant={owner.exists === false ? "destructive" : "outline"} className="font-mono text-[11px]">
                        {owner.kind}/{owner.name}
                      </Badge>
                    </span>
                  ))}
                </div>
              </Section>
            ) : null}

            {data.pods && data.pods.length > 0 ? (
              <Section title={t("diagnose.pods")}>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Pod</TableHead>
                      <TableHead>{t("common.status")}</TableHead>
                      <TableHead>{t("diagnose.restarts")}</TableHead>
                      <TableHead>{t("diagnose.node")}</TableHead>
                      <TableHead>{t("common.age")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.pods.map((pod) => (
                      <TableRow key={pod.name}>
                        <TableCell className="font-mono text-xs">{pod.name}</TableCell>
                        <TableCell>
                          <StatusPill phase={pod.phase} />
                        </TableCell>
                        <TableCell className="font-mono text-xs tabular-nums">{pod.restarts ?? "—"}</TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground">{pod.node ?? "—"}</TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground">
                          {ageOf((pod as { createdAt?: string }).createdAt)}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </Section>
            ) : null}

            {data.events && data.events.length > 0 ? (
              <Section title={t("diagnose.events")}>
                <div className="flex flex-col divide-y divide-border/60">
                  {data.events.map((event, index) => (
                    <div key={index} className="flex flex-col gap-0.5 py-2 first:pt-0 last:pb-0">
                      <div className="flex items-center gap-2">
                        <Badge variant={event.type === "Warning" ? "warning" : "outline"} className="text-[10.5px]">
                          {event.type ?? "Normal"}
                        </Badge>
                        <span className="font-mono text-[11.5px] text-foreground">{event.reason ?? "—"}</span>
                        {(event.count ?? 1) > 1 ? (
                          <span className="text-[11px] text-muted-foreground">×{event.count}</span>
                        ) : null}
                      </div>
                      <p className="text-xs leading-relaxed text-muted-foreground">{event.message}</p>
                    </div>
                  ))}
                </div>
              </Section>
            ) : null}

            <Section title={t("common.raw")}>
              <JsonBlock value={data} />
            </Section>
          </>
        ) : !diagnosis.isLoading && !diagnosis.error ? (
          <EmptyState title={t("common.empty")} />
        ) : null}
      </SheetBody>
    </ControlledSheet>
  );
}

function Section({ title, icon, children }: { title: string; icon?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-2">
      <h3 className="flex items-center gap-1.5 text-[12.5px] font-semibold text-foreground">
        {icon}
        {title}
      </h3>
      <div className="rounded-lg border border-border/70 bg-card">{children}</div>
    </section>
  );
}
