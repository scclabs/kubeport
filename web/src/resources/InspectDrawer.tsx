import { useCallback, useEffect, useState } from "react";
import { CopyIcon, RefreshCwIcon } from "lucide-react";
import { fetchLogs, getInventory, listFull, type LogsResult } from "../api";
import { useAsync } from "../useAsync";
import { errorLine } from "../useMutation";
import { Notice } from "../ui";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { FormGrid } from "@/components/console/form";
import { copyText } from "../toast";
import { useI18n } from "../i18n";
import { formatFlavorAvailability, getPath, metaOf, type ActionModalKind } from "./definitions";

export function ActionForm({
  modal,
  obj,
  cluster,
  busy,
  onCancel,
  onSubmit,
}: {
  modal: ActionModalKind;
  obj: Record<string, unknown>;
  cluster?: string;
  busy: boolean;
  onCancel: () => void;
  onSubmit: (verb: string, body: Record<string, unknown>, label: string) => void;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [replicas, setReplicas] = useState(() => String(getPath(obj, "spec.replicas") ?? 1));
  const [image, setImage] = useState(() => String(getPath(obj, "spec.image") ?? ""));
  const [strategy, setStrategy] = useState("RollingUpdate");
  const [canaryPct, setCanaryPct] = useState("20");
  const [instanceType, setInstanceType] = useState(
    () => String(getPath(obj, "spec.instanceType") ?? getPath(obj, "status.instanceType") ?? ""),
  );
  const [resourcePool, setResourcePool] = useState(
    () => String(getPath(obj, "spec.resourcePool") ?? ""),
  );
  const [targetImage, setTargetImage] = useState("");
  const [registry, setRegistry] = useState("");
  const [baseImage, setBaseImage] = useState(() => String(getPath(obj, "spec.image") ?? ""));
  const [err, setErr] = useState("");

  const resizeWorkspace = String(
    getPath(obj, "spec.workspace") ?? metaOf(obj).namespace ?? "",
  );
  const flavors = useAsync(
    () => (modal === "resize" ? listFull("instancetypes", undefined, undefined, cluster) : Promise.resolve([])),
    [modal, cluster],
  );
  const pools = useAsync(
    () => (modal === "resize" ? listFull("resourcepools", undefined, undefined, cluster) : Promise.resolve([])),
    [modal, cluster],
  );
  const resizeInventory = useAsync(
    () =>
      modal === "resize"
        ? getInventory({
            workspace: resizeWorkspace || undefined,
            resourcePool: resourcePool.trim() || undefined,
            cluster,
          })
        : Promise.resolve({ cluster: "", synced: false, availability: [], instanceTypes: [] }),
    [modal, resizeWorkspace, resourcePool, cluster],
  );

  const selectedResizeInst = resizeInventory.data?.instanceTypes?.find(
    (it) => it.flavor === instanceType.trim(),
  );

  const submit = () => {
    setErr("");
    if (modal === "scale") {
      const n = Number(replicas);
      if (!Number.isInteger(n) || n < 0) {
        setErr(zh ? "副本数必须为非负整数。" : "Replicas must be a non-negative integer.");
        return;
      }
      onSubmit("scale", { replicas: n }, `scaled to ${n} replicas`);
      return;
    }
    if (modal === "rollout") {
      if (!image.trim()) {
        setErr(zh ? "请填写目标镜像地址。" : "Target image is required.");
        return;
      }
      const body: Record<string, unknown> = { image: image.trim(), strategy };
      if (strategy === "Canary" && canaryPct.trim()) {
        body.canaryTrafficPercent = Number(canaryPct);
      }
      onSubmit("rollout", body, `started ${strategy} rollout to ${image.trim()}`);
      return;
    }
    if (modal === "resize") {
      if (!instanceType.trim()) {
        setErr(zh ? "请选择或输入目标实例规格。" : "Instance type is required.");
        return;
      }
      if (selectedResizeInst?.state === "exceeds_quota") {
        setErr(
          zh
            ? "目标规格超出当前工作空间配额上限，请更换较小规格。"
            : "Selected instance type exceeds workspace quota ceiling.",
        );
        return;
      }
      const body: Record<string, unknown> = { instanceType: instanceType.trim() };
      if (resourcePool.trim()) {
        body.resourcePool = resourcePool.trim();
      }
      onSubmit("resize", body, `resized to ${instanceType.trim()}`);
      return;
    }
    if (modal === "commitImage") {
      if (!targetImage.trim()) {
        setErr(
          zh
            ? "请填写目标镜像引用（例如 registry/project/name:tag）。"
            : "Target image reference is required (e.g. registry/project/name:tag).",
        );
        return;
      }
      const body: Record<string, unknown> = { targetImage: targetImage.trim() };
      if (registry.trim()) {
        body.registry = registry.trim();
      }
      if (baseImage.trim()) {
        body.baseImage = baseImage.trim();
      }
      onSubmit("commitImage", body, `committed snapshot to ${targetImage.trim()}`);
    }
  };

  return (
    <div className="flex flex-col gap-3">
      {modal === "scale" ? (
        <FormGrid>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-replicas">{zh ? "副本数" : "Replicas"}</Label>
            <Input
              id="act-replicas"
              type="number"
              min={0}
              value={replicas}
              disabled={busy}
              onChange={(ev) => setReplicas(ev.target.value)}
            />
          </div>
        </FormGrid>
      ) : modal === "rollout" ? (
        <FormGrid>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-img">{zh ? "目标新镜像 *" : "New image *"}</Label>
            <Input
              id="act-img"
              value={image}
              disabled={busy}
              spellCheck={false}
              className="font-mono"
              onChange={(ev) => setImage(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-strat">{zh ? "发布策略" : "Strategy"}</Label>
            <NativeSelect
              id="act-strat"
              className="w-full"
              value={strategy}
              disabled={busy}
              onChange={(ev) => setStrategy(ev.target.value)}
            >
              <option value="RollingUpdate">RollingUpdate</option>
              <option value="Canary">Canary</option>
              <option value="ManualBatch">ManualBatch</option>
            </NativeSelect>
          </div>
          {strategy === "Canary" ? (
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="act-canary">{zh ? "灰度流量比例 (%)" : "Canary traffic %"}</Label>
              <Input
                id="act-canary"
                type="number"
                min={0}
                max={100}
                value={canaryPct}
                disabled={busy}
                onChange={(ev) => setCanaryPct(ev.target.value)}
              />
            </div>
          ) : null}
        </FormGrid>
      ) : modal === "resize" ? (
        <FormGrid>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-it">{zh ? "目标实例规格 *" : "Instance type *"}</Label>
            {flavors.data && flavors.data.length > 0 ? (
              <NativeSelect
                id="act-it"
                className="w-full"
                value={instanceType}
                disabled={busy}
                onChange={(ev) => setInstanceType(ev.target.value)}
              >
                <option value="">{zh ? "— 请选择规格 —" : "— select flavor —"}</option>
                {flavors.data.map((f) => {
                  const n = metaOf(f).name;
                  const gpusRaw = getPath(f, "spec.gpuCount") ?? getPath(f, "spec.gpu") ?? 0;
                  const gpuCount = typeof gpusRaw === "number" ? gpusRaw : Number(gpusRaw) || 0;
                  const instAvail = resizeInventory.data?.instanceTypes?.find((it) => it.flavor === n);
                  const poolAvail = resizeInventory.data?.availability?.find(
                    (av) => av.flavor === n && (!resourcePool.trim() || av.pool === resourcePool.trim()),
                  );
                  const fmt = formatFlavorAvailability(instAvail, poolAvail, gpuCount, zh);
                  const isDisabled = Boolean(fmt?.disabled && n !== instanceType);
                  return (
                    <option key={n} value={n} disabled={isDisabled}>
                      {fmt ? `${n} (${fmt.badge})` : n}
                    </option>
                  );
                })}
              </NativeSelect>
            ) : (
              <Input
                id="act-it"
                value={instanceType}
                disabled={busy}
                spellCheck={false}
                className="font-mono"
                onChange={(ev) => setInstanceType(ev.target.value)}
              />
            )}
            {selectedResizeInst
              ? (() => {
                  const selFlavor = flavors.data?.find((f) => metaOf(f).name === instanceType.trim());
                  const gpusRaw = selFlavor
                    ? (getPath(selFlavor, "spec.gpuCount") ?? getPath(selFlavor, "spec.gpu") ?? 0)
                    : (selectedResizeInst.gpus ?? 0);
                  const gpuCount = typeof gpusRaw === "number" ? gpusRaw : Number(gpusRaw) || 0;
                  const fmt = formatFlavorAvailability(selectedResizeInst, undefined, gpuCount, zh);
                  return fmt?.hint ? <div className="text-xs text-muted-foreground">{fmt.hint}</div> : null;
                })()
              : null}
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-pool">{zh ? "目标资源组（可选）" : "Resource pool (optional)"}</Label>
            {pools.data && pools.data.length > 0 ? (
              <NativeSelect
                id="act-pool"
                className="w-full"
                value={resourcePool}
                disabled={busy}
                onChange={(ev) => setResourcePool(ev.target.value)}
              >
                <option value="">{zh ? "— 自动匹配（Kueue 逻辑池）—" : "— auto (Kueue logical pool) —"}</option>
                {pools.data.map((p) => {
                  const n = metaOf(p).name;
                  return (
                    <option key={n} value={n}>
                      {n}
                    </option>
                  );
                })}
              </NativeSelect>
            ) : (
              <Input
                id="act-pool"
                value={resourcePool}
                disabled={busy}
                spellCheck={false}
                className="font-mono"
                onChange={(ev) => setResourcePool(ev.target.value)}
              />
            )}
          </div>
        </FormGrid>
      ) : (
        <FormGrid>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-target-img">{zh ? "目标镜像 *" : "Target image *"}</Label>
            <Input
              id="act-target-img"
              value={targetImage}
              disabled={busy}
              spellCheck={false}
              className="font-mono"
              placeholder="cr.example.com/library/my-dev:v1"
              onChange={(ev) => setTargetImage(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-reg">{zh ? "镜像仓库（可选）" : "Registry (optional)"}</Label>
            <Input
              id="act-reg"
              value={registry}
              disabled={busy}
              spellCheck={false}
              className="font-mono"
              onChange={(ev) => setRegistry(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="act-base">{zh ? "基础镜像（可选）" : "Base image (optional)"}</Label>
            <Input
              id="act-base"
              value={baseImage}
              disabled={busy}
              spellCheck={false}
              className="font-mono"
              onChange={(ev) => setBaseImage(ev.target.value)}
            />
          </div>
        </FormGrid>
      )}
      {err ? <div className="text-xs text-destructive">{err}</div> : null}
      <div className="flex items-center gap-2 pt-1">
        <Button disabled={busy} onClick={submit}>
          {busy ? t("drawer.submitting") : t("common.confirm")}
        </Button>
        <Button variant="outline" disabled={busy} onClick={onCancel}>
          {t("common.cancel")}
        </Button>
      </div>
    </div>
  );
}

export function LogsPanel({
  kind,
  name,
  workspace,
  cluster,
}: {
  kind: string;
  name: string;
  workspace: string;
  cluster?: string;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const [tailLines, setTailLines] = useState(200);
  const [container, setContainer] = useState("");
  const [previous, setPrevious] = useState(false);
  const [search, setSearch] = useState("");
  const [wrap, setWrap] = useState(true);
  const [autoFollow, setAutoFollow] = useState(false);

  const load = useCallback(
    (): Promise<LogsResult> =>
      fetchLogs(kind, name, workspace, {
        tailLines,
        container: container.trim() || undefined,
        previous,
        cluster,
      }),
    [kind, name, workspace, tailLines, container, previous, cluster],
  );

  const state = useAsync(load, [load]);

  useEffect(() => {
    if (!autoFollow) return;
    const timer = window.setInterval(() => state.reload(), 5000);
    return () => window.clearInterval(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoFollow, load]);

  const rawText = state.data?.text ?? "";
  const displayedText = search.trim()
    ? rawText
        .split("\n")
        .filter((line) => line.toLowerCase().includes(search.trim().toLowerCase()))
        .join("\n")
    : rawText;

  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="log-tail">{zh ? "显示行数" : "Tail lines"}</Label>
          <NativeSelect
            id="log-tail"
            className="w-full"
            value={tailLines}
            onChange={(ev) => setTailLines(Number(ev.target.value))}
          >
            <option value={100}>100</option>
            <option value={200}>200</option>
            <option value={500}>500</option>
            <option value={1000}>1000</option>
          </NativeSelect>
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="log-container">{zh ? "容器名称（可选）" : "Container (optional)"}</Label>
          <Input
            id="log-container"
            value={container}
            placeholder={zh ? "默认首个容器" : "default first container"}
            spellCheck={false}
            className="font-mono"
            onChange={(ev) => setContainer(ev.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="log-filter">{zh ? "关键词过滤" : "Filter lines"}</Label>
          <Input
            id="log-filter"
            value={search}
            placeholder={zh ? "输入关键字过滤…" : "grep substring…"}
            spellCheck={false}
            onChange={(ev) => setSearch(ev.target.value)}
          />
        </div>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-4 text-xs text-foreground">
          <label className="inline-flex cursor-pointer items-center gap-1.5">
            <Checkbox checked={previous} onCheckedChange={(c) => setPrevious(Boolean(c))} />
            <span>{zh ? "上次退出容器" : "Previous"}</span>
          </label>
          <label className="inline-flex cursor-pointer items-center gap-1.5">
            <Checkbox checked={wrap} onCheckedChange={(c) => setWrap(Boolean(c))} />
            <span>{zh ? "自动换行" : "Wrap"}</span>
          </label>
          <label className="inline-flex cursor-pointer items-center gap-1.5">
            <Checkbox checked={autoFollow} onCheckedChange={(c) => setAutoFollow(Boolean(c))} />
            <span>{zh ? "实时刷新 (5s)" : "Live (5s)"}</span>
          </label>
          {state.data?.pod ? (
            <span className="font-mono text-muted-foreground">
              {state.data.pod}
              {state.data.container ? `/${state.data.container}` : ""}
            </span>
          ) : null}
        </div>
        <div className="flex items-center gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={!displayedText}
            onClick={() => void copyText(displayedText, zh ? "已复制日志到剪贴板" : "Copied logs to clipboard")}
          >
            <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{t("common.copy")}</span>
          </Button>
          <Button variant="outline" size="sm" disabled={state.pending} onClick={() => state.reload()}>
            <RefreshCwIcon
              className={`h-3.5 w-3.5 ${state.pending ? "animate-spin" : ""}`.trim()}
              aria-hidden="true"
            />
            <span>{t("common.refresh")}</span>
          </Button>
        </div>
      </div>

      {state.error ? (
        <Notice
          kind="error"
          message={zh ? "无法加载容器日志" : "Could not load logs."}
          hint={errorLine(state.error)}
        />
      ) : (
        <pre
          className="log-screen mono"
          style={{
            whiteSpace: wrap ? "pre-wrap" : "pre",
            wordBreak: wrap ? "break-word" : "normal",
          }}
        >
          {state.pending && !state.data ? (
            zh ? "正在加载日志…" : "Loading logs…"
          ) : (
            displayedText || (
              <span className="muted">
                {search
                  ? zh ? "（无匹配日志行）" : "(no matching log lines)"
                  : zh ? "（暂无日志输出）" : "(no log output yet)"}
              </span>
            )
          )}
        </pre>
      )}
    </div>
  );
}
