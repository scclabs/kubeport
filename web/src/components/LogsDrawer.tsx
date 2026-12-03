import { useEffect, useRef, useState } from "react";
import { DownloadIcon, LoaderCircleIcon, PlayIcon, ScrollTextIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import {
  ControlledSheet,
  SheetBody,
  SheetCloseButton,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import { ErrorNotice } from "@/components/common";
import { useI18n } from "@/i18n";
import { apiFetch, APIError } from "@/api";
import { collectionPath, type ResourceMeta } from "@/catalog";
import type { K8sObject } from "@/api";
import { cn } from "@/lib/utils";

const MAX_CHARS = 400_000;

export function LogsDrawer({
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
  const [text, setText] = useState("");
  const [error, setError] = useState<unknown>();
  const [streaming, setStreaming] = useState(false);
  const [follow, setFollow] = useState(true);
  const [tail, setTail] = useState("200");
  const [container, setContainer] = useState("");
  const [nonce, setNonce] = useState(0);
  const preRef = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (!open) {
      return;
    }
    const controller = new AbortController();
    setText("");
    setError(undefined);
    setStreaming(true);

    const params = new URLSearchParams({ tailLines: tail || "200", follow: String(follow) });
    if (container.trim()) {
      params.set("container", container.trim());
    }
    const url = `${collectionPath(meta, namespace)}/${encodeURIComponent(object.metadata.name)}:logs?${params.toString()}`;

    void (async () => {
      try {
        const res = await apiFetch(url, { signal: controller.signal });
        if (!res.ok) {
          let body = null;
          try {
            body = await res.json();
          } catch {
            body = null;
          }
          throw new APIError(res.status, body);
        }
        const reader = res.body?.getReader();
        if (!reader) {
          throw new Error("the browser did not expose a readable log stream");
        }
        const decoder = new TextDecoder();
        let buffer = "";
        for (;;) {
          const { value, done } = await reader.read();
          if (done) {
            break;
          }
          buffer += decoder.decode(value, { stream: true });
          setText((previous) => {
            const next = previous + buffer;
            return next.length > MAX_CHARS ? next.slice(next.length - MAX_CHARS) : next;
          });
          buffer = "";
        }
      } catch (err) {
        if (!controller.signal.aborted) {
          setError(err);
        }
      } finally {
        if (!controller.signal.aborted) {
          setStreaming(false);
        }
      }
    })();

    return () => controller.abort();
  }, [open, meta.plural, object.metadata.name, namespace, tail, follow, container, nonce]);

  useEffect(() => {
    if (follow && preRef.current) {
      preRef.current.scrollTop = preRef.current.scrollHeight;
    }
  }, [text, follow]);

  function download() {
    const blob = new Blob([text], { type: "text/plain" });
    const link = document.createElement("a");
    link.href = URL.createObjectURL(blob);
    link.download = `${object.metadata.name}.log`;
    link.click();
    URL.revokeObjectURL(link.href);
  }

  return (
    <ControlledSheet open={open} onClose={onClose} wide ariaLabel={t("logs.title", { name: object.metadata.name })}>
      <SheetHeader>
        <div className="flex min-w-0 flex-col gap-1">
          <SheetTitle className="flex items-center gap-2">
            <ScrollTextIcon className="h-4 w-4 text-muted-foreground" />
            {t("logs.title", { name: object.metadata.name })}
          </SheetTitle>
          <SheetDescription>
            {meta.kind} · {namespace ?? object.metadata.namespace ?? "—"}
          </SheetDescription>
        </div>
        <SheetCloseButton label={t("common.close")} />
      </SheetHeader>

      <SheetBody className="gap-3">
        <div className="flex flex-wrap items-end gap-3">
          <div className="flex flex-col gap-1">
            <Label htmlFor="kp-log-container" className="text-[11.5px]">
              {t("logs.container")}
            </Label>
            <Input
              id="kp-log-container"
              className="h-7 w-[180px] text-xs"
              placeholder="default"
              value={container}
              onChange={(event) => setContainer(event.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="kp-log-tail" className="text-[11.5px]">
              {t("logs.tail")}
            </Label>
            <Input
              id="kp-log-tail"
              className="h-7 w-[100px] text-xs"
              inputMode="numeric"
              value={tail}
              onChange={(event) => setTail(event.target.value.replace(/[^0-9]/g, ""))}
            />
          </div>
          <label className="flex h-7 items-center gap-2 text-xs text-foreground">
            <Switch checked={follow} onCheckedChange={(value) => setFollow(Boolean(value))} />
            {t("logs.follow")}
          </label>
          <Button variant="outline" size="sm" className="h-7" onClick={() => setNonce((value) => value + 1)}>
            {streaming ? <LoaderCircleIcon className="h-3.5 w-3.5 animate-spin" /> : <PlayIcon className="h-3.5 w-3.5" />}
            {t("common.refresh")}
          </Button>
          <Button variant="ghost" size="sm" className="h-7" onClick={download} disabled={!text}>
            <DownloadIcon className="h-3.5 w-3.5" />
            {t("logs.download")}
          </Button>
        </div>

        <ErrorNotice error={error} />

        <pre
          ref={preRef}
          className={cn(
            "min-h-0 flex-1 overflow-auto rounded-lg border border-border/70 bg-[#0b1020] p-4 font-mono text-[11.5px] leading-relaxed text-slate-100",
            "whitespace-pre-wrap break-words",
          )}
        >
          {text || (streaming ? t("common.loading") : t("logs.empty"))}
        </pre>
      </SheetBody>

      <SheetFooter>
        <span className="mr-auto font-mono text-[11px] text-muted-foreground">
          {streaming ? "● streaming" : `${text.length} chars`}
        </span>
        <Button variant="outline" size="sm" onClick={onClose}>
          {t("common.close")}
        </Button>
      </SheetFooter>
    </ControlledSheet>
  );
}
