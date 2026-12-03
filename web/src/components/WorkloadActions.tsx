import { useState } from "react";
import { ScrollTextIcon, StethoscopeIcon, TerminalSquareIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { DiagnoseDrawer } from "@/components/DiagnoseDrawer";
import { LogsDrawer } from "@/components/LogsDrawer";
import { ExecDrawer } from "@/components/ExecDrawer";
import { useI18n } from "@/i18n";
import type { ResourceMeta } from "@/catalog";
import type { K8sObject } from "@/api";

/** Troubleshooting actions shared by every workload and volume row. */
export function WorkloadActions({
  meta,
  object,
  namespace,
}: {
  meta: ResourceMeta;
  object: K8sObject;
  namespace?: string;
}) {
  const { t } = useI18n();
  const [drawer, setDrawer] = useState<"diagnose" | "logs" | "exec" | null>(null);
  const actions = meta.actions ?? [];
  const ns = namespace ?? object.metadata.namespace;

  if (actions.length === 0) {
    return null;
  }

  return (
    <>
      {actions.includes("diagnose") ? (
        <Button
          variant="ghost"
          size="icon-sm"
          className="text-muted-foreground hover:text-foreground"
          title={t("workloads.diagnose")}
          aria-label={t("workloads.diagnose")}
          onClick={() => setDrawer("diagnose")}
        >
          <StethoscopeIcon className="h-3.5 w-3.5" />
        </Button>
      ) : null}
      {actions.includes("logs") ? (
        <Button
          variant="ghost"
          size="icon-sm"
          className="text-muted-foreground hover:text-foreground"
          title={t("workloads.logs")}
          aria-label={t("workloads.logs")}
          onClick={() => setDrawer("logs")}
        >
          <ScrollTextIcon className="h-3.5 w-3.5" />
        </Button>
      ) : null}
      {actions.includes("exec") ? (
        <Button
          variant="ghost"
          size="icon-sm"
          className="text-muted-foreground hover:text-foreground"
          title={t("workloads.exec")}
          aria-label={t("workloads.exec")}
          onClick={() => setDrawer("exec")}
        >
          <TerminalSquareIcon className="h-3.5 w-3.5" />
        </Button>
      ) : null}

      {drawer === "diagnose" ? (
        <DiagnoseDrawer
          open
          onClose={() => setDrawer(null)}
          meta={meta}
          object={object}
          namespace={ns}
        />
      ) : null}
      {drawer === "logs" ? (
        <LogsDrawer open onClose={() => setDrawer(null)} meta={meta} object={object} namespace={ns} />
      ) : null}
      {drawer === "exec" ? (
        <ExecDrawer open onClose={() => setDrawer(null)} meta={meta} object={object} namespace={ns} />
      ) : null}
    </>
  );
}
