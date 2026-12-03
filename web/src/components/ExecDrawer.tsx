import { useState } from "react";
import { LoaderCircleIcon, TerminalSquareIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  ControlledSheet,
  SheetBody,
  SheetCloseButton,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { Badge } from "@/components/ui/badge";
import { ErrorNotice } from "@/components/common";
import { useI18n } from "@/i18n";
import { runExec } from "@/queries";
import type { ResourceMeta } from "@/catalog";
import type { ExecResponse, K8sObject } from "@/api";

export function ExecDrawer({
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
  const [command, setCommand] = useState("nvidia-smi");
  const [container, setContainer] = useState("");
  const [pod, setPod] = useState("");
  const [role, setRole] = useState("");
  const [rank, setRank] = useState("");
  const [replica, setReplica] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [result, setResult] = useState<ExecResponse | undefined>();

  async function run() {
    if (!namespace) {
      return;
    }
    const parts = command.trim().split(/\s+/).filter(Boolean);
    if (parts.length === 0) {
      return;
    }
    setBusy(true);
    setError(undefined);
    setResult(undefined);
    try {
      const response = await runExec(meta, namespace, object.metadata.name, {
        command: parts,
        container: container.trim() || undefined,
        pod: pod.trim() || undefined,
        role: role.trim() || undefined,
        rank: rank.trim() ? Number(rank) : undefined,
        replica: replica.trim() ? Number(replica) : undefined,
      });
      setResult(response);
    } catch (err) {
      setError(err);
    } finally {
      setBusy(false);
    }
  }

  return (
    <ControlledSheet open={open} onClose={onClose} wide ariaLabel={t("exec.title", { name: object.metadata.name })}>
      <SheetHeader>
        <div className="flex min-w-0 flex-col gap-1">
          <SheetTitle className="flex items-center gap-2">
            <TerminalSquareIcon className="h-4 w-4 text-muted-foreground" />
            {t("exec.title", { name: object.metadata.name })}
          </SheetTitle>
          <SheetDescription>
            {meta.kind} · {namespace ?? object.metadata.namespace ?? "—"}
          </SheetDescription>
        </div>
        <SheetCloseButton label={t("common.close")} />
      </SheetHeader>

      <SheetBody className="gap-3">
        <div className="rounded-lg border border-border/60 bg-muted/30 px-3 py-2 text-[11.5px] leading-relaxed text-muted-foreground">
          {t("exec.nonInteractive")}
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor="kp-exec-command">{t("exec.command")}</Label>
          <Input
            id="kp-exec-command"
            className="font-mono"
            value={command}
            onChange={(event) => setCommand(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") {
                void run();
              }
            }}
            placeholder="nvidia-smi"
          />
          <p className="text-[11.5px] text-muted-foreground">{t("exec.commandHint")}</p>
        </div>

        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <Field id="kp-exec-container" label={t("exec.container")} value={container} onChange={setContainer} placeholder="default" />
          <Field id="kp-exec-pod" label={t("exec.pod")} value={pod} onChange={setPod} placeholder="auto" />
          <Field id="kp-exec-role" label={t("exec.role")} value={role} onChange={setRole} placeholder="worker" />
          <Field id="kp-exec-rank" label={t("exec.rank")} value={rank} onChange={setRank} placeholder="0" />
          <Field id="kp-exec-replica" label={t("exec.replica")} value={replica} onChange={setReplica} placeholder="0" />
        </div>

        <ErrorNotice error={error} />

        {result ? (
          <div className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant={result.exitCode === 0 ? "success" : "destructive"} className="font-mono">
                {t("exec.exitCode", { code: result.exitCode })}
              </Badge>
              {result.pod ? <Badge variant="outline" className="font-mono text-[11px]">{result.pod}</Badge> : null}
              {result.truncated ? <Badge variant="warning">{t("exec.truncated")}</Badge> : null}
            </div>
            <ResultBlock title={t("exec.stdout")} text={result.stdout} />
            {result.stderr ? <ResultBlock title={t("exec.stderr")} text={result.stderr} tone="danger" /> : null}
          </div>
        ) : null}
      </SheetBody>

      <SheetFooter>
        <Button variant="outline" size="sm" onClick={onClose}>
          {t("common.close")}
        </Button>
        <Button size="sm" onClick={() => void run()} disabled={busy || !namespace}>
          {busy ? <LoaderCircleIcon className="h-3.5 w-3.5 animate-spin" /> : <TerminalSquareIcon className="h-3.5 w-3.5" />}
          {busy ? t("exec.running") : t("exec.run")}
        </Button>
      </SheetFooter>
    </ControlledSheet>
  );
}

function Field({
  id,
  label,
  value,
  onChange,
  placeholder,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
}) {
  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor={id} className="text-[11.5px]">
        {label}
      </Label>
      <Input
        id={id}
        className="h-7 font-mono text-xs"
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
      />
    </div>
  );
}

function ResultBlock({ title, text, tone }: { title: string; text: string; tone?: "danger" }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-[11.5px] font-medium text-muted-foreground">{title}</span>
      <pre
        className={
          tone === "danger"
            ? "max-h-64 overflow-auto rounded-lg border border-destructive/30 bg-destructive/5 p-3 font-mono text-[11.5px] leading-relaxed whitespace-pre-wrap break-words text-destructive"
            : "max-h-80 overflow-auto rounded-lg border border-border/70 bg-[#0b1020] p-3 font-mono text-[11.5px] leading-relaxed whitespace-pre-wrap break-words text-slate-100"
        }
      >
        {text || "(empty)"}
      </pre>
    </div>
  );
}
