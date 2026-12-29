import { useEffect, useState } from "react";
import {
  ChevronLeftIcon,
  Code2Icon,
  CopyIcon,
  CopyPlusIcon,
  ExternalLinkIcon,
  FolderOpenIcon,
  PlayIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SquareIcon,
  TerminalIcon,
  Trash2Icon,
} from "lucide-react";
import {
  applyManifest,
  createKind,
  deleteKind,
  getKind,
  openVolumeFileSession,
  patchKindMerge,
  type FileSessionResult,
} from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { CardSubTabs, Meter, Notice, Pill, StatusBadge, timeAgo } from "../ui";
import { ConfirmDialog } from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Textarea } from "@/components/ui/textarea";
import {
  DetailBlock,
  DetailGrid,
  DetailItem,
} from "@/components/console/detail";
import {
  Page,
  PageBody,
  PageFooterBar,
  PageHeader,
  PageSection,
} from "@/components/console/page";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { copyText, notify } from "../toast";
import { useI18n } from "../i18n";
import { translateColumnLabel } from "../fieldLabels";
import {
  buildInferenceSnippets,
  formatBytesCompact,
  formatGpuHours,
  parseSshEndpoint,
} from "../mlPrefs";
import {
  getPath,
  metaOf,
  phaseOf,
  poolMetrics,
  stripServerFields,
  type ResourceDef,
} from "./definitions";
import { DiagnosePanel, ExecPanel, LogsPanel, type WorkloadPodTarget } from "./InspectDrawer";

export type DetailTab = "overview" | "diagnose" | "logs" | "exec" | "edit";

export { stripServerFields };

/**
 * safeExternalHref validates untrusted CRD status URLs before rendering them in
 * `<a href=...>`, allowing only `http:` and `https:` schemes so malicious status
 * values (`javascript:...`, `data:...`) can never execute script (S-04).
 */
export function safeExternalHref(raw: unknown): string | undefined {
  if (typeof raw !== "string") return undefined;
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  try {
    const base = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1";
    const parsed = new URL(trimmed, base);
    if (parsed.protocol === "http:" || parsed.protocol === "https:") {
      return parsed.toString();
    }
    return undefined;
  } catch {
    return undefined;
  }
}

export function ResourceDetailPage({
  def,
  object: initialObject,
  initialTab = "overview",
  workspace,
  cluster,
  readOnly = false,
  fileSessionEnabled = true,
  defaultRegistry,
  onClone,
  onBack,
  onChanged,
}: {
  def: ResourceDef;
  object: Record<string, unknown>;
  initialTab?: DetailTab;
  workspace: string;
  cluster?: string;
  readOnly?: boolean;
  fileSessionEnabled?: boolean;
  defaultRegistry?: string;
  onClone?: (obj: Record<string, unknown>) => void;
  onBack: () => void;
  onChanged: () => void;
}) {
  const { t, tRes, locale } = useI18n();
  const zh = locale === "zh";
  const resTitle = tRes(def.id, def.label);
  const initMeta = metaOf(initialObject);
  const name = initMeta.name;
  const ns = def.namespaced ? initMeta.namespace || workspace || "" : "";
  const canEditSpec = !readOnly && !def.immutableSpec;

  const [tab, setTab] = useState<DetailTab>(
    (!canEditSpec && initialTab === "edit") || (readOnly && initialTab === "exec")
      ? "overview"
      : initialTab,
  );
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [confirmPurge, setConfirmPurge] = useState(false);
  const [confirmResetDisk, setConfirmResetDisk] = useState(false);
  const [showCommitForm, setShowCommitForm] = useState(false);
  const [commitRepo, setCommitRepo] = useState(() =>
    defaultRegistry && ns ? `${defaultRegistry}/ws-${ns}/${name}` : "",
  );
  const [commitTags, setCommitTags] = useState("latest");
  const [commitConsistency, setCommitConsistency] = useState<"Sync" | "Freeze" | "OfflineOnly">("Sync");
  const [commitCompression, setCommitCompression] = useState<"auto" | "zstd" | "gzip" | "zstd:chunked">("auto");
  const [commitRebase, setCommitRebase] = useState(false);
  const [inferSnippetTab, setInferSnippetTab] = useState<"curl" | "python" | "models">("curl");
  const [podTarget, setPodTarget] = useState<WorkloadPodTarget | undefined>(undefined);
  const [showScaleForm, setShowScaleForm] = useState(false);
  const [scaleReplicas, setScaleReplicas] = useState("1");
  const [scalePrefillReplicas, setScalePrefillReplicas] = useState("1");
  const [scaleDecodeReplicas, setScaleDecodeReplicas] = useState("1");
  const [showRestoreRenameForm, setShowRestoreRenameForm] = useState(false);
  const [restoreClaimName, setRestoreClaimName] = useState("");
  const [fileSession, setFileSession] = useState<FileSessionResult | null>(null);
  const [showRawJson, setShowRawJson] = useState(false);
  const [jsonText, setJsonText] = useState("");
  const [jsonDirty, setJsonDirty] = useState(false);
  const [jsonError, setJsonError] = useState("");

  const hasInitialManifest =
    Boolean(initMeta.creationTimestamp) ||
    Boolean(initialObject.spec && typeof initialObject.spec === "object");
  const [refreshNonce, setRefreshNonce] = useState(0);
  const live = useAsync(
    () =>
      hasInitialManifest && refreshNonce === 0
        ? Promise.resolve(initialObject)
        : getKind(def.id, name, ns || undefined, cluster),
    [def.id, name, ns, cluster, refreshNonce],
  );
  const reloadDetail = () => setRefreshNonce((n) => n + 1);
  const obj = live.data ?? initialObject;
  const phase = phaseOf(obj);
  const meta = metaOf(obj);
  const dispRaw = getPath(obj, "spec.displayName");
  const displayName =
    typeof dispRaw === "string" && dispRaw.trim() && dispRaw.trim() !== name ? dispRaw.trim() : "";

  useEffect(() => {
    if (!jsonDirty) {
      setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
    }
  }, [obj, jsonDirty]);

  useEffect(() => {
    if (def.id === "inferencedeployments") {
      const curRep = getPath(obj, "spec.topology.replicas") ?? getPath(obj, "status.desiredReplicas") ?? 1;
      setScaleReplicas(String(curRep));
      const curPre = getPath(obj, "spec.topology.prefillPool.replicas") ?? 1;
      const curDec = getPath(obj, "spec.topology.decodePool.replicas") ?? 1;
      setScalePrefillReplicas(String(curPre));
      setScaleDecodeReplicas(String(curDec));
    }
  }, [def.id, obj]);

  const mergePatch = useMutation(
    async (req: { patch: Record<string, unknown>; toastMsg: string }) =>
      patchKindMerge(def.id, name, req.patch, ns || undefined),
    (_res, req) => {
      notify(req.toastMsg, "success");
      setShowScaleForm(false);
      setShowRestoreRenameForm(false);
      setConfirmPurge(false);
      reloadDetail();
      onChanged();
    },
  );

  const devboxOp = useMutation(
    async (opType: "Restart" | "ResetRootDisk" | "Snapshot") => {
      const suffix = `${opType.toLowerCase()}-${Date.now().toString(36)}`;
      const prefixMax = Math.max(1, 62 - suffix.length);
      const prefix = name.slice(0, prefixMax).replace(/-+$/, "") || "devbox";
      return createKind(
        "devboxoperations",
        {
          name: `${prefix}-${suffix}`,
          devBoxName: name,
          type: opType,
          ...(opType === "Snapshot" ? { consistency: "Sync" } : {}),
        },
        ns,
        cluster,
      );
    },
    (_res, opType) => {
      setConfirmResetDisk(false);
      notify(
        zh ? `已下发开发机操作：${opType}` : `Submitted DevBoxOperation (${opType})`,
        "success",
      );
      reloadDetail();
      onChanged();
    },
  );

  const devboxCommit = useMutation(
    async () => {
      const tags = commitTags
        .split(/[\s,]+/)
        .map((s) => s.trim())
        .filter(Boolean);
      const suffix = `commit-${Date.now().toString(36)}`;
      const prefix = name.slice(0, Math.max(1, 62 - suffix.length)).replace(/-+$/, "") || "devbox";
      return createKind(
        "devboxcommits",
        {
          name: `${prefix}-${suffix}`,
          devBoxName: name,
          consistency: commitConsistency,
          compression: commitCompression,
          ...(commitRebase && commitConsistency !== "Freeze" ? { rebaseDevBox: true } : {}),
          destination: {
            repository: commitRepo.trim(),
            tags: tags.length > 0 ? tags : ["latest"],
          },
        },
        ns,
        cluster,
      );
    },
    () => {
      notify(
        zh ? `已创建镜像提交任务 (${commitRepo.trim()})` : `Created DevBoxCommit (${commitRepo.trim()})`,
        "success",
      );
      setShowCommitForm(false);
      setCommitRepo("");
      onChanged();
    },
  );

  const openFiles = useMutation(
    async () => openVolumeFileSession(ns, readOnly ? "files:ro" : undefined),
    (res) => {
      setFileSession(res);
      notify(
        zh ? "已唤醒空间文件服务并签发短期令牌" : "Woke namespace FileServer and minted short-lived token",
        "success",
      );
    },
  );

  const saveEdit = useMutation(
    async (doc: Record<string, unknown>) => applyManifest(doc, ns || undefined, cluster),
    () => {
      notify(zh ? `已保存 ${name}` : `Saved ${def.kind} ${name}`, "success");
      setJsonDirty(false);
      reloadDetail();
      onChanged();
    },
  );

  const remove = useMutation(
    () => deleteKind(def.id, name, ns || undefined, cluster),
    () => {
      setConfirmDelete(false);
      notify(zh ? `已删除 ${name}` : `Deleted ${def.kind} ${name}`, "info");
      onChanged();
      onBack();
    },
  );

  const handleApply = () => {
    setJsonError("");
    let parsed: unknown;
    try {
      parsed = JSON.parse(jsonText);
    } catch (err) {
      setJsonError(
        zh
          ? `JSON 格式错误：${err instanceof Error ? err.message : String(err)}`
          : `Invalid JSON: ${err instanceof Error ? err.message : String(err)}`,
      );
      return;
    }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      setJsonError(zh ? "Manifest 必须为 JSON 对象。" : "Manifest must be a JSON object.");
      return;
    }
    const doc = parsed as Record<string, unknown>;
    if (!doc.apiVersion) doc.apiVersion = def.apiVersion;
    if (!doc.kind) doc.kind = def.kind;
    saveEdit.run(`updated ${name}`, doc);
  };

  type CondItem = {
    type?: string;
    status?: string;
    reason?: string;
    message?: string;
    lastTransitionTime?: string;
  };
  const directConditions = Array.isArray(getPath(obj, "status.conditions"))
    ? (getPath(obj, "status.conditions") as CondItem[])
    : [];
  const parentConditions: CondItem[] =
    directConditions.length === 0 && Array.isArray(getPath(obj, "status.parents"))
      ? (
          getPath(obj, "status.parents") as Array<{
            parentRef?: { name?: string };
            conditions?: CondItem[];
          }>
        ).flatMap((p) =>
          (Array.isArray(p?.conditions) ? p.conditions : []).map((c) => ({
            ...c,
            type: p?.parentRef?.name ? `${p.parentRef.name}/${c.type ?? ""}` : c.type,
          })),
        )
      : [];
  const conditions = directConditions.length > 0 ? directConditions : parentConditions;
  const cliCommand = `kubectl get ${def.id} ${name}${ns ? ` -n ${ns}` : ""}`;

  const tabItems = [
    {
      id: "overview",
      label: zh ? "基本信息" : "Overview",
      active: tab === "overview",
      onClick: () => setTab("overview"),
    },
    ...(def.hasDiagnose && ns
      ? [
          {
            id: "diagnose",
            label: zh ? "智能诊断 (:diagnose)" : "Diagnose",
            active: tab === "diagnose",
            onClick: () => setTab("diagnose"),
          },
        ]
      : []),
    ...(def.hasLogs && ns
      ? [
          {
            id: "logs",
            label: t("drawer.tabLogs"),
            active: tab === "logs",
            onClick: () => setTab("logs"),
          },
        ]
      : []),
    ...(def.hasExec && !readOnly && ns
      ? [
          {
            id: "exec",
            label: zh ? "命令执行 (:exec)" : "Exec",
            active: tab === "exec",
            onClick: () => setTab("exec"),
          },
        ]
      : []),
    ...(canEditSpec
      ? [
          {
            id: "edit",
            label: t("drawer.tabEdit"),
            active: tab === "edit",
            onClick: () => setTab("edit"),
          },
        ]
      : []),
  ];

  const isStoppedDesired = String(getPath(obj, "spec.desiredState") ?? "Running") === "Stopped";
  const isSuspended = getPath(obj, "spec.suspend") === true;
  const isDisabled = getPath(obj, "spec.disabled") === true;
  const isPaused = getPath(obj, "spec.paused") === true;
  const isRestoreRequested = getPath(obj, "spec.restore") === true;
  const isPurgeRequested = getPath(obj, "spec.purge") === true;
  const isDisaggregatedInfer =
    def.id === "inferencedeployments" &&
    String(getPath(obj, "spec.topology.mode") ?? "") === "Disaggregated";
  const currentTrainRunID = Number(getPath(obj, "spec.runID") ?? getPath(obj, "status.runID") ?? 1) || 1;

  const poolNodeSelector =
    getPath(obj, "spec.nodeSelector") && typeof getPath(obj, "spec.nodeSelector") === "object"
      ? (getPath(obj, "spec.nodeSelector") as Record<string, string>)
      : {};

  return (
    <Page>
      <PageHeader
        breadcrumb={
          <button
            type="button"
            onClick={onBack}
            className="inline-flex items-center gap-1 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
          >
            <ChevronLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{resTitle}</span>
          </button>
        }
        title={
          <span className="inline-flex items-center gap-1.5">
            <span className={displayName ? "" : "font-mono"}>{displayName || name}</span>
            {displayName ? (
              <span className="font-mono text-xs font-normal text-muted-foreground">{name}</span>
            ) : null}
            <button
              type="button"
              className="row-copy-btn opacity-100"
              title={`${t("common.copy")} "${name}"`}
              aria-label={`${t("common.copy")} ${name}`}
              onClick={() => void copyText(name, `${t("common.copy")}: "${name}"`)}
            >
              <CopyIcon className="h-3 w-3" aria-hidden="true" />
            </button>
          </span>
        }
        badges={
          <>
            {phase ? <StatusBadge phase={phase} /> : null}
            {cluster ? <Pill label={cluster} tone="live" /> : null}
          </>
        }
        actions={
          <>
            {!readOnly && (def.id === "devboxes" || def.id === "inferencedeployments") ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() =>
                  mergePatch.run(`${name} desiredState`, {
                    patch: { spec: { desiredState: isStoppedDesired ? "Running" : "Stopped" } },
                    toastMsg: isStoppedDesired
                      ? zh
                        ? `已开机 ${name}`
                        : `Started ${name}`
                      : zh
                        ? `已关机 ${name}`
                        : `Stopped ${name}`,
                  })
                }
              >
                {isStoppedDesired ? (
                  <>
                    <PlayIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{zh ? "启动" : "Start"}</span>
                  </>
                ) : (
                  <>
                    <SquareIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{zh ? "关机" : "Stop"}</span>
                  </>
                )}
              </Button>
            ) : null}

            {!readOnly && def.id === "devboxes" ? (
              <>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={devboxOp.pending}
                  onClick={() => devboxOp.run(`restart ${name}`, "Restart")}
                >
                  <RotateCcwIcon className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>{zh ? "重启" : "Restart"}</span>
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={devboxOp.pending}
                  onClick={() => devboxOp.run(`snapshot ${name}`, "Snapshot")}
                >
                  <span>{zh ? "根盘快照" : "Snapshot"}</span>
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={devboxOp.pending}
                  onClick={() => setConfirmResetDisk(true)}
                >
                  <span>{zh ? "重置根盘" : "Reset Disk"}</span>
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setTab("overview");
                    setShowCommitForm((v) => !v);
                  }}
                >
                  <span>{zh ? "导出镜像" : "Commit Image"}</span>
                </Button>
              </>
            ) : null}

            {!readOnly && def.id === "inferencedeployments" ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setTab("overview");
                  setShowScaleForm((v) => !v);
                }}
              >
                <span>{zh ? "调整副本" : "Scale"}</span>
              </Button>
            ) : null}

            {!readOnly && def.id === "traintasks" ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() =>
                  mergePatch.run(`${name} rerun`, {
                    patch: { spec: { runID: currentTrainRunID + 1 } },
                    toastMsg: zh
                      ? `已触发重新运行 ${name} (runID=${currentTrainRunID + 1})`
                      : `Triggered re-run for ${name} (runID=${currentTrainRunID + 1})`,
                  })
                }
              >
                <RotateCcwIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "重跑" : "Re-run"}</span>
              </Button>
            ) : null}

            {!readOnly &&
            (def.id === "traintasks" ||
              def.id === "workspaces" ||
              def.id === "metricstenants" ||
              def.id === "metricsviews") ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() =>
                  mergePatch.run(`${name} suspend`, {
                    patch: { spec: { suspend: !isSuspended } },
                    toastMsg: isSuspended
                      ? zh
                        ? `已恢复 ${name}`
                        : `Resumed ${name}`
                      : zh
                        ? `已挂起 ${name}`
                        : `Suspended ${name}`,
                  })
                }
              >
                <span>{isSuspended ? t("common.resume") : t("common.suspend")}</span>
              </Button>
            ) : null}

            {!readOnly &&
            (def.id === "metricstenants" || def.id === "metricsviews") ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() => {
                  const rot = new Date().toISOString().replace(/\.\d+Z$/, "Z");
                  mergePatch.run(`${name} rotate`, {
                    patch: { spec: { rotateID: rot } },
                    toastMsg: zh ? `已触发凭据轮换 (${rot})` : `Triggered credential rotation (${rot})`,
                  });
                }}
              >
                <RotateCcwIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "轮换凭据" : "Rotate Credentials"}</span>
              </Button>
            ) : null}

            {!readOnly && (def.id === "sshaccesspolicies" || def.id === "httpaccesspolicies" || def.id === "sshroutes") ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() =>
                  mergePatch.run(`${name} disabled`, {
                    patch: { spec: { disabled: !isDisabled } },
                    toastMsg: isDisabled
                      ? zh
                        ? `已启用 ${name}`
                        : `Enabled ${name}`
                      : zh
                        ? `已停用 ${name}`
                        : `Disabled ${name}`,
                  })
                }
              >
                <span>{isDisabled ? (zh ? "启用" : "Enable") : zh ? "停用" : "Disable"}</span>
              </Button>
            ) : null}

            {!readOnly && def.id === "clusterdatasetpools" ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() =>
                  mergePatch.run(`${name} paused`, {
                    patch: { spec: { paused: !isPaused } },
                    toastMsg: isPaused
                      ? zh
                        ? `已恢复投影 ${name}`
                        : `Resumed projection ${name}`
                      : zh
                        ? `已暂停投影 ${name}`
                        : `Paused projection ${name}`,
                  })
                }
              >
                <span>{isPaused ? t("common.resume") : zh ? "暂停投影" : "Pause"}</span>
              </Button>
            ) : null}

            {!readOnly && def.id === "trashedvolumes" && !isRestoreRequested && !isPurgeRequested ? (
              <>
                <Button
                  size="sm"
                  disabled={mergePatch.pending}
                  onClick={() =>
                    mergePatch.run(`restore ${name}`, {
                      patch: { spec: { restore: true } },
                      toastMsg: zh ? `已触发持久卷恢复：${name}` : `Triggered volume restore for ${name}`,
                    })
                  }
                >
                  <RotateCcwIcon className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>{zh ? "恢复持久卷" : "Restore PVC"}</span>
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setTab("overview");
                    setShowRestoreRenameForm((v) => !v);
                  }}
                >
                  <span>{zh ? "重命名恢复 / 延期" : "Restore As / Extend"}</span>
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  className="text-destructive"
                  disabled={mergePatch.pending}
                  onClick={() => setConfirmPurge(true)}
                >
                  <span>{zh ? "彻底清理" : "Purge"}</span>
                </Button>
              </>
            ) : null}

            {def.id === "persistentvolumeclaims" && ns && fileSessionEnabled ? (
              <Button
                variant="outline"
                size="sm"
                disabled={openFiles.pending}
                onClick={() => {
                  setTab("overview");
                  openFiles.run(`file-session ${ns}`, undefined);
                }}
              >
                <FolderOpenIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "文件浏览 (:file-session)" : "File Session"}</span>
              </Button>
            ) : null}

            {!readOnly &&
            onClone &&
            (def.id === "devboxes" || def.id === "traintasks" || def.id === "inferencedeployments") ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => onClone(obj)}
                title={
                  zh
                    ? "复制当前工作负载配置到创建页，微调参数后快速新建"
                    : "Clone this workload into the create form to tweak and relaunch"
                }
              >
                <CopyPlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "克隆新建" : "Clone"}</span>
              </Button>
            ) : null}

            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                void copyText(cliCommand, zh ? "已复制 kubectl 命令" : "Copied kubectl command")
              }
              title={cliCommand}
            >
              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>CLI</span>
            </Button>
            <Button
              variant="outline"
              size="icon-sm"
              onClick={reloadDetail}
              title={t("common.refresh")}
              aria-label={t("common.refresh")}
            >
              <RefreshCwIcon
                className={`h-3.5 w-3.5 ${live.pending ? "animate-spin" : ""}`.trim()}
                aria-hidden="true"
              />
            </Button>
            {!readOnly ? (
              <Button
                variant="destructive"
                size="sm"
                onClick={() => setConfirmDelete(true)}
              >
                <Trash2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{t("common.delete")}</span>
              </Button>
            ) : null}
          </>
        }
      />

      <CardSubTabs ariaLabel={`${def.kind} ${name}`} items={tabItems} />

      <PageBody className="mx-auto w-full max-w-6xl">
        {mergePatch.error ? (
          <Notice
            kind="error"
            message={zh ? "更新状态失败" : "Patch failed."}
            hint={errorLine(mergePatch.error)}
          />
        ) : null}
        {devboxOp.error ? (
          <Notice
            kind="error"
            message={zh ? "开发机操作下发失败" : "DevBoxOperation failed."}
            hint={errorLine(devboxOp.error)}
          />
        ) : null}
        {devboxCommit.error ? (
          <Notice
            kind="error"
            message={zh ? "镜像导出任务创建失败" : "DevBoxCommit failed."}
            hint={errorLine(devboxCommit.error)}
          />
        ) : null}
        {openFiles.error ? (
          <Notice
            kind="error"
            message={zh ? "打开文件会话失败" : "File session failed."}
            hint={errorLine(openFiles.error)}
          />
        ) : null}
        {remove.error ? (
          <Notice
            kind="error"
            message={zh ? "删除失败" : "Delete failed."}
            hint={errorLine(remove.error)}
          />
        ) : null}

        {tab === "overview" ? (
          <>
            {showCommitForm && !readOnly && def.id === "devboxes" ? (
              <PageSection title={zh ? "导出开发机快照为镜像 (DevBoxCommit)" : "Snapshot DevBox to OCI Image (DevBoxCommit)"}>
                <div className="flex flex-col gap-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
                    <div className="flex flex-col gap-1.5 sm:col-span-2">
                      <Label htmlFor="dbc-repo">{zh ? "目标仓库地址 (repository)" : "Destination repository"}</Label>
                      <Input
                        id="dbc-repo"
                        className="font-mono"
                        placeholder="registry.example.com/team-a/my-devbox"
                        value={commitRepo}
                        onChange={(ev) => setCommitRepo(ev.target.value)}
                      />
                    </div>
                    <div className="flex flex-col gap-1.5">
                      <Label htmlFor="dbc-tags">{zh ? "标签 (Tags)" : "Tags"}</Label>
                      <Input
                        id="dbc-tags"
                        className="font-mono"
                        value={commitTags}
                        onChange={(ev) => setCommitTags(ev.target.value)}
                      />
                    </div>
                    <div className="flex flex-col gap-1.5">
                      <Label htmlFor="dbc-consistency">{zh ? "一致性模式" : "Consistency"}</Label>
                      <NativeSelect
                        id="dbc-consistency"
                        value={commitConsistency}
                        onChange={(ev) => {
                          const next = ev.target.value as "Sync" | "Freeze" | "OfflineOnly";
                          setCommitConsistency(next);
                          if (next === "Freeze") setCommitRebase(false);
                        }}
                      >
                        <option value="Sync">Sync</option>
                        <option value="Freeze">Freeze</option>
                        <option value="OfflineOnly">OfflineOnly</option>
                      </NativeSelect>
                    </div>
                  </div>
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex flex-wrap items-center gap-4 text-xs">
                      <div className="flex items-center gap-2">
                        <Label htmlFor="dbc-compression">{zh ? "压缩格式" : "Compression"}</Label>
                        <NativeSelect
                          id="dbc-compression"
                          className="h-8 w-[140px]"
                          value={commitCompression}
                          onChange={(ev) =>
                            setCommitCompression(ev.target.value as "auto" | "zstd" | "gzip" | "zstd:chunked")
                          }
                        >
                          <option value="auto">auto</option>
                          <option value="zstd">zstd</option>
                          <option value="gzip">gzip</option>
                          <option value="zstd:chunked">zstd:chunked</option>
                        </NativeSelect>
                      </div>
                      <label className="inline-flex cursor-pointer items-center gap-1.5">
                        <Checkbox
                          checked={commitRebase}
                          disabled={commitConsistency === "Freeze"}
                          onCheckedChange={(c) => setCommitRebase(Boolean(c))}
                        />
                        <span>
                          {zh
                            ? "提交后自动切换基础镜像 (rebaseDevBox)"
                            : "Rebase DevBox after commit"}
                        </span>
                      </label>
                    </div>
                    <div className="flex items-center gap-2">
                      <Button
                        disabled={!commitRepo.trim() || devboxCommit.pending}
                        onClick={() => devboxCommit.run(`commit ${name}`, undefined)}
                      >
                        {devboxCommit.pending ? t("drawer.submitting") : t("common.confirm")}
                      </Button>
                      <Button variant="outline" onClick={() => setShowCommitForm(false)}>
                        {t("common.cancel")}
                      </Button>
                    </div>
                  </div>
                </div>
              </PageSection>
            ) : null}

            {showRestoreRenameForm && !readOnly && def.id === "trashedvolumes" ? (
              <PageSection title={zh ? "重命名恢复或延长保留期限" : "Restore as New PVC or Extend Retention"}>
                <div className="flex flex-wrap items-end gap-3">
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="tv-restore-name">
                      {zh ? "目标 PVC 名称（解决 RestoreConflict 时填写）" : "Target PVC Name (for RestoreConflict)"}
                    </Label>
                    <Input
                      id="tv-restore-name"
                      className="w-[260px] font-mono"
                      placeholder={String(getPath(obj, "spec.claimName") ?? "restored-pvc")}
                      value={restoreClaimName}
                      onChange={(ev) => setRestoreClaimName(ev.target.value)}
                    />
                  </div>
                  <Button
                    disabled={mergePatch.pending || !restoreClaimName.trim()}
                    onClick={() =>
                      mergePatch.run(`restore-as ${name}`, {
                        patch: { spec: { restore: true, restoreClaimName: restoreClaimName.trim() } },
                        toastMsg: zh
                          ? `已触发恢复为新 PVC：${restoreClaimName.trim()}`
                          : `Triggered restore as ${restoreClaimName.trim()}`,
                      })
                    }
                  >
                    {zh ? "重命名恢复" : "Restore As"}
                  </Button>
                  <Button
                    variant="outline"
                    disabled={mergePatch.pending}
                    onClick={() => {
                      const base = String(getPath(obj, "status.expireAt") ?? getPath(obj, "spec.expireAt") ?? "");
                      const baseMs = base ? new Date(base).getTime() : Date.now();
                      const next = new Date(
                        Math.max(Date.now(), Number.isFinite(baseMs) ? baseMs : Date.now()) +
                          7 * 24 * 3600 * 1000,
                      ).toISOString();
                      mergePatch.run(`extend ${name}`, {
                        patch: { spec: { extendUntil: next } },
                        toastMsg: zh ? `已将保留期延长 7 天至 ${next}` : `Extended expiration by 7 days to ${next}`,
                      });
                    }}
                  >
                    {zh ? "延长保留 +7 天" : "Extend +7d"}
                  </Button>
                  <Button variant="ghost" onClick={() => setShowRestoreRenameForm(false)}>
                    {t("common.cancel")}
                  </Button>
                </div>
              </PageSection>
            ) : null}

            {showScaleForm && !readOnly && def.id === "inferencedeployments" ? (
              <PageSection
                title={
                  isDisaggregatedInfer
                    ? zh
                      ? "调整 PD 分离副本数 (prefillPool / decodePool)"
                      : "Scale Disaggregated Pools (prefillPool / decodePool)"
                    : zh
                      ? "调整推理服务副本数 (spec.topology.replicas)"
                      : "Scale Replicas (spec.topology.replicas)"
                }
              >
                <div className="flex flex-wrap items-end gap-3">
                  {isDisaggregatedInfer ? (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="infer-scale-prefill">{zh ? "Prefill 副本数" : "Prefill Replicas"}</Label>
                        <Input
                          id="infer-scale-prefill"
                          type="number"
                          min={1}
                          max={64}
                          className="w-[140px]"
                          value={scalePrefillReplicas}
                          onChange={(ev) => setScalePrefillReplicas(ev.target.value)}
                        />
                      </div>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="infer-scale-decode">{zh ? "Decode 副本数" : "Decode Replicas"}</Label>
                        <Input
                          id="infer-scale-decode"
                          type="number"
                          min={1}
                          max={64}
                          className="w-[140px]"
                          value={scaleDecodeReplicas}
                          onChange={(ev) => setScaleDecodeReplicas(ev.target.value)}
                        />
                      </div>
                      <Button
                        disabled={
                          mergePatch.pending ||
                          Number(scalePrefillReplicas) < 1 ||
                          Number(scaleDecodeReplicas) < 1
                        }
                        onClick={() => {
                          const pre = Math.max(1, Math.floor(Number(scalePrefillReplicas) || 1));
                          const dec = Math.max(1, Math.floor(Number(scaleDecodeReplicas) || 1));
                          mergePatch.run(`scale ${name}`, {
                            patch: {
                              spec: {
                                topology: {
                                  prefillPool: { replicas: pre },
                                  decodePool: { replicas: dec },
                                },
                              },
                            },
                            toastMsg: zh
                              ? `已调整副本数：Prefill=${pre}, Decode=${dec}`
                              : `Scaled pools: Prefill=${pre}, Decode=${dec}`,
                          });
                        }}
                      >
                        {t("common.confirm")}
                      </Button>
                    </>
                  ) : (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="infer-scale-rep">{zh ? "目标副本数 (>= 1)" : "Replicas (>= 1)"}</Label>
                        <Input
                          id="infer-scale-rep"
                          type="number"
                          min={1}
                          max={64}
                          className="w-[140px]"
                          value={scaleReplicas}
                          onChange={(ev) => setScaleReplicas(ev.target.value)}
                        />
                      </div>
                      <Button
                        disabled={mergePatch.pending || Number(scaleReplicas) < 1}
                        onClick={() => {
                          const n = Math.max(1, Math.floor(Number(scaleReplicas) || 1));
                          mergePatch.run(`scale ${name}`, {
                            patch: { spec: { topology: { replicas: n } } },
                            toastMsg: zh ? `已将副本数调整为 ${n}` : `Scaled replicas to ${n}`,
                          });
                        }}
                      >
                        {t("common.confirm")}
                      </Button>
                    </>
                  )}
                  <Button variant="outline" onClick={() => setShowScaleForm(false)}>
                    {t("common.cancel")}
                  </Button>
                </div>
              </PageSection>
            ) : null}

            {fileSession ? (
              <PageSection title={zh ? "WebDAV / HTTP 文件浏览会话 (:file-session)" : "WebDAV / HTTP File Session"}>
                <DetailGrid columns={3}>
                  <DetailItem
                    label="Endpoint URL"
                    value={fileSession.url || (zh ? "文件服务唤醒中，请稍候重试…" : "FileServer waking up…")}
                    mono
                  />
                  <DetailItem label={zh ? "服务阶段 / 认证" : "Phase / Auth"} value={[fileSession.fileServerPhase, fileSession.authMode].filter(Boolean).join(" · ") || "—"} mono />
                  <DetailItem label={zh ? "有效期至" : "Expires At"} value={fileSession.expiresAt || "—"} mono />
                </DetailGrid>
                {(fileSession.mounts?.length ?? 0) > 0 ? (
                  <div className="mt-3">
                    <DetailBlock label={zh ? "可访问挂载目录 (mounts)" : "Accessible Mounts"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {fileSession.mounts!.map((m) => (
                          <Pill
                            key={`${m.name}-${m.path}`}
                            label={`${m.claimName || m.claim || m.name} → ${m.path}${m.readOnly ? " (RO)" : ""}`}
                            tone={m.readOnly ? "degraded" : "ready"}
                          />
                        ))}
                      </div>
                    </DetailBlock>
                  </div>
                ) : null}
                <div className="mt-3 flex flex-wrap items-center gap-2">
                  { safeExternalHref(fileSession.url) ? (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() =>
                        void copyText(safeExternalHref(fileSession.url)!, zh ? "已复制文件服务 URL" : "Copied URL")
                      }
                    >
                      <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>{zh ? "复制 URL" : "Copy URL"}</span>
                    </Button>
                  ) : null}
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      void copyText(
                        fileSession.accessToken,
                        zh ? "已复制短期访问 Token" : "Copied access token",
                      )
                    }
                  >
                    <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{zh ? "复制 STS Token" : "Copy STS Token"}</span>
                  </Button>
                </div>
              </PageSection>
            ) : null}

            {def.id === "devboxes" ? (() => {
              const sshRaw = String(getPath(obj, "status.endpoints.ssh") ?? "");
              const sshConn = parseSshEndpoint(sshRaw, name, ns);
              const portsMap = getPath(obj, "status.endpoints.ports");
              const portEntries: Array<[string, string]> =
                portsMap && typeof portsMap === "object" && !Array.isArray(portsMap)
                  ? Object.entries(portsMap as Record<string, unknown>)
                      .map(([k, v]) => [k, String(v ?? "").trim()] as [string, string])
                      .filter(([, url]) => Boolean(url))
                  : [];
              const diag = getPath(obj, "status.diagnostics") as
                | {
                    gpuActive?: boolean;
                    oomKills?: number;
                    lastOOMAt?: string;
                    rootDiskPercent?: number;
                    rootDiskUsedBytes?: number;
                    rootDiskTotalBytes?: number;
                  }
                | undefined;
              const startingStep = String(getPath(obj, "status.startingStep") ?? "");
              const stopReason = String(getPath(obj, "status.stopReason") ?? "");
              const activeImage = String(getPath(obj, "status.activeImage") ?? getPath(obj, "spec.image") ?? "");
              const flavor = String(meta.labels?.["workspace.scclabs.dev/instance-type"] ?? "");
              const rootSize = String(getPath(obj, "spec.rootDisk.size") ?? "");
              const idleMin = getPath(obj, "spec.lifecycle.idleShutdownMinutes");
              const totalUsageSec = Number(getPath(obj, "status.totalUsageSeconds") ?? 0);
              const mounts = Array.isArray(getPath(obj, "spec.volumes"))
                ? (getPath(obj, "spec.volumes") as Array<Record<string, unknown>>)
                : [];

              return (
                <PageSection
                  title={zh ? "快速接入与开发机状态 (Quick Connect)" : "Quick Connect & Runtime Health"}
                  actions={
                    <div className="flex flex-wrap items-center gap-1.5">
                      {flavor ? <Badge variant="secondary" className="font-mono text-[11px]">{flavor}</Badge> : null}
                      {typeof diag?.gpuActive === "boolean" ? (
                        <Pill
                          label={
                            diag.gpuActive
                              ? zh
                                ? "GPU 活跃"
                                : "GPU Active"
                              : zh
                                ? "GPU 空闲"
                                : "GPU Idle"
                          }
                          tone={diag.gpuActive ? "live" : ""}
                        />
                      ) : null}
                      {ns && def.hasExec && !readOnly ? (
                        <Button variant="outline" size="sm" onClick={() => setTab("exec")}>
                          <TerminalIcon className="h-3.5 w-3.5" aria-hidden="true" />
                          <span>{zh ? "快捷终端 (:exec)" : "Quick Exec"}</span>
                        </Button>
                      ) : null}
                    </div>
                  }
                >
                  <div className="flex flex-col gap-3">
                    {diag?.oomKills && diag.oomKills > 0 ? (
                      <Notice
                        kind="warning"
                        message={
                          zh
                            ? `检测到 ${diag.oomKills} 次容器 OOM Kill${diag.lastOOMAt ? `（最近：${timeAgo(diag.lastOOMAt)}）` : ""}`
                            : `Detected ${diag.oomKills} OOM kill(s)${diag.lastOOMAt ? ` (last: ${timeAgo(diag.lastOOMAt)})` : ""}`
                        }
                        hint={
                          zh
                            ? "建议减小 batch_size、调整 PYTORCH_CUDA_ALLOC_CONF 或克隆升级至更大内存规格。"
                            : "Consider reducing batch size, setting PYTORCH_CUDA_ALLOC_CONF, or cloning to a larger memory flavor."
                        }
                      />
                    ) : null}

                    {startingStep && phase !== "Running" ? (
                      <div className="rounded-md border border-border/70 bg-muted/30 px-3 py-2 font-mono text-xs text-muted-foreground">
                        {zh ? "启动阶段：" : "Starting step: "}
                        <strong className="text-foreground">{startingStep}</strong>
                      </div>
                    ) : null}

                    {stopReason && phase === "Stopped" ? (
                      <div className="rounded-md border border-border/70 bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
                        {zh ? "上次关机原因：" : "Last stop reason: "}
                        <strong className="font-mono text-foreground">{stopReason}</strong>
                      </div>
                    ) : null}

                    {sshConn ? (
                      <div className="flex flex-col gap-2 rounded-lg border border-border/80 bg-muted/25 p-3">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="text-xs font-medium text-foreground">
                            {zh ? "SSH 直连 / 本地 IDE 远程开发" : "SSH & Remote IDE Connect"}
                          </span>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <Button
                              size="sm"
                              onClick={() =>
                                void copyText(
                                  sshConn.sshCommand,
                                  zh ? "已复制 SSH 连接命令" : "Copied SSH command",
                                )
                              }
                            >
                              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>{zh ? "复制 SSH" : "Copy SSH"}</span>
                            </Button>
                            <Button
                              variant="outline"
                              size="sm"
                              onClick={() =>
                                void copyText(
                                  sshConn.sshConfigBlock,
                                  zh
                                    ? `已复制 ~/.ssh/config 片段（Host ${sshConn.alias}）`
                                    : `Copied ~/.ssh/config stanza (Host ${sshConn.alias})`,
                                )
                              }
                            >
                              <Code2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>~/.ssh/config</span>
                            </Button>
                            <Button
                              variant="outline"
                              size="sm"
                              render={<a href={sshConn.vscodeUri} />}
                            >
                              <ExternalLinkIcon className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>VS Code</span>
                            </Button>
                            <Button
                              variant="outline"
                              size="sm"
                              render={<a href={sshConn.cursorUri} />}
                            >
                              <ExternalLinkIcon className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>Cursor</span>
                            </Button>
                          </div>
                        </div>
                        <pre className="m-0 overflow-x-auto rounded bg-background/80 px-2.5 py-2 font-mono text-xs text-foreground">
                          {sshConn.sshCommand}
                        </pre>
                      </div>
                    ) : (
                      <div className="rounded-lg border border-dashed border-border/70 bg-muted/15 px-3 py-2.5 text-xs text-muted-foreground">
                        {phase === "Stopped"
                          ? zh
                            ? "开发机已关机，点击右上角「启动」恢复运行后即可获取 SSH 与 Web 端口接入地址。"
                            : "DevBox is stopped. Click Start above to restore SSH and Web port access."
                          : zh
                            ? "SSH 端点尚未发布（请确认已配置 SSH 公钥且集群 SSHGateway 已就绪；可先使用「命令执行 (:exec)」快速调试）。"
                            : "SSH endpoint not published yet (ensure SSH public key and SSHGateway are configured; use :exec in the meantime)."}
                      </div>
                    )}

                    {portEntries.length > 0 ? (
                      <div className="flex flex-col gap-1.5">
                        <div className="text-xs font-medium text-muted-foreground">
                          {zh ? "Web 应用端口 (Jupyter / TensorBoard / WebIDE)" : "Published Web Ports"}
                        </div>
                        <div className="flex flex-wrap gap-2">
                          {portEntries.map(([portName, url]) => {
                            const safeUrl = safeExternalHref(url);
                            return (
                              <div
                                key={portName}
                                className="inline-flex items-center gap-1.5 rounded-md border border-border/80 bg-card px-2.5 py-1.5 text-xs"
                              >
                                {safeUrl ? (
                                  <a
                                    href={safeUrl}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
                                  >
                                    <span className="capitalize">{portName}</span>
                                    <ExternalLinkIcon className="h-3 w-3" aria-hidden="true" />
                                  </a>
                                ) : (
                                  <span className="font-mono text-muted-foreground">{portName}</span>
                                )}
                                <button
                                  type="button"
                                  className="text-muted-foreground hover:text-foreground"
                                  title={url}
                                  onClick={() => void copyText(url, `${portName} URL`)}
                                >
                                  <CopyIcon className="h-3 w-3" aria-hidden="true" />
                                </button>
                              </div>
                            );
                          })}
                        </div>
                      </div>
                    ) : null}

                    {typeof diag?.rootDiskPercent === "number" ? (
                      <Meter
                        label={
                          zh
                            ? `系统根盘使用率（${formatBytesCompact(diag.rootDiskUsedBytes)} / ${formatBytesCompact(diag.rootDiskTotalBytes)}）`
                            : `Root disk usage (${formatBytesCompact(diag.rootDiskUsedBytes)} / ${formatBytesCompact(diag.rootDiskTotalBytes)})`
                        }
                        used={diag.rootDiskPercent}
                        total={100}
                      />
                    ) : null}

                    <DetailGrid columns={4}>
                      <DetailItem label={zh ? "当前镜像" : "Active Image"} value={activeImage || "—"} mono />
                      <DetailItem
                        label={zh ? "系统盘 / 闲置关机" : "Root Disk / Idle"}
                        value={`${rootSize || "default"} · ${
                          typeof idleMin === "number" && idleMin > 0
                            ? `${idleMin}m`
                            : zh
                              ? "不自动关机"
                              : "never"
                        }`}
                        mono
                      />
                      <DetailItem
                        label={zh ? "累计运行时长" : "Total Usage"}
                        value={
                          totalUsageSec > 0
                            ? `${(totalUsageSec / 3600).toFixed(1)} h`
                            : "—"
                        }
                        mono
                      />
                      <DetailItem
                        label={zh ? "挂载卷数" : "PVC Mounts"}
                        value={
                          mounts.length > 0
                            ? mounts
                                .map((m) => `${String(getPath(m, "persistentVolumeClaim.claimName") ?? m.name ?? "")}:${String(m.mountPath ?? "")}`)
                                .join(", ")
                            : zh
                              ? "仅系统盘"
                              : "Root disk only"
                        }
                        mono
                      />
                    </DetailGrid>
                  </div>
                </PageSection>
              );
            })() : null}

            {def.id === "traintasks" ? (() => {
              const fw = String(getPath(obj, "spec.framework") ?? "PyTorch");
              const cap = String(getPath(obj, "spec.capacityType") ?? "Guaranteed");
              const desiredWorkers = Number(getPath(obj, "spec.workers") ?? 1);
              const curWorkers = Number(getPath(obj, "status.currentWorkers") ?? 0);
              const totalGPUs = Number(getPath(obj, "status.resolvedTotalGPUs") ?? 0);
              const gpuType = String(getPath(obj, "status.gpuType") ?? "");
              const restarts = Number(getPath(obj, "status.restartCount") ?? 0);
              const maxRestarts = getPath(obj, "status.maxRestarts") ?? getPath(obj, "spec.faultTolerance.maxRestarts");
              const preemptions = Number(getPath(obj, "status.preemptionCount") ?? 0);
              const nodeFailures = Number(getPath(obj, "status.nodeFailureCount") ?? 0);
              const meteredGPUSec = Number(getPath(obj, "status.meteredGPUSeconds") ?? 0);
              const round = getPath(obj, "status.round");
              const lastFailure = String(getPath(obj, "status.lastFailureSummary") ?? "");
              const startingStep = String(getPath(obj, "status.startingStep") ?? "");
              const cmdArr = Array.isArray(getPath(obj, "spec.command"))
                ? (getPath(obj, "spec.command") as unknown[]).map(String)
                : [];
              const workerList = Array.isArray(getPath(obj, "status.workers"))
                ? (getPath(obj, "status.workers") as Array<{
                    name?: string;
                    node?: string;
                    phase?: string;
                    ready?: boolean;
                    role?: string;
                    workerIndex?: number;
                  }>)
                : [];
              const endpoints = Array.isArray(getPath(obj, "status.endpoints"))
                ? (getPath(obj, "status.endpoints") as Array<{
                    name?: string;
                    url?: string;
                    port?: number;
                    role?: string;
                  }>)
                : [];
              const sharedStorage = Array.isArray(getPath(obj, "spec.sharedStorage"))
                ? (getPath(obj, "spec.sharedStorage") as Array<Record<string, unknown>>)
                : [];
              const modelMounts = Array.isArray(getPath(obj, "spec.modelMounts"))
                ? (getPath(obj, "spec.modelMounts") as Array<Record<string, unknown>>)
                : [];

              return (
                <PageSection
                  title={zh ? "训练实验看板 (Training Run Dashboard)" : "Training Run Dashboard"}
                  actions={
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant="secondary" className="font-mono text-[11px]">
                        {fw}
                      </Badge>
                      <Badge variant={cap === "Spot" ? "outline" : "info"} className="font-mono text-[11px]">
                        {cap}
                      </Badge>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        Run #{currentTrainRunID}
                        {round !== undefined ? ` · Round ${String(round)}` : ""}
                      </Badge>
                    </div>
                  }
                >
                  <div className="flex flex-col gap-3">
                    {lastFailure ? (
                      <Notice
                        kind="error"
                        message={zh ? "最近一次失败摘要 (lastFailureSummary)" : "Last Failure Summary"}
                        hint={lastFailure}
                      />
                    ) : null}

                    {startingStep && phase !== "Running" && phase !== "Succeeded" ? (
                      <div className="rounded-md border border-border/70 bg-muted/30 px-3 py-2 font-mono text-xs text-muted-foreground">
                        {zh ? "当前启动步骤：" : "Starting step: "}
                        <strong className="text-foreground">{startingStep}</strong>
                      </div>
                    ) : null}

                    <DetailGrid columns={4}>
                      <DetailItem
                        label={zh ? "并发节点 (Workers)" : "Workers"}
                        value={`${curWorkers} / ${desiredWorkers}`}
                        mono
                      />
                      <DetailItem
                        label={zh ? "总 GPU 算力" : "Total GPUs"}
                        value={totalGPUs > 0 ? `${totalGPUs}× ${gpuType || "GPU"}` : "—"}
                        mono
                      />
                      <DetailItem
                        label={zh ? "已消耗 GPU 卡·时" : "Metered GPU-Hours"}
                        value={formatGpuHours(meteredGPUSec)}
                        mono
                      />
                      <DetailItem
                        label={zh ? "重启 / 抢占 / 节点故障" : "Restarts / Preempt / NodeFail"}
                        value={`${restarts}${maxRestarts !== undefined ? `/${String(maxRestarts)}` : ""} · ${preemptions} · ${nodeFailures}`}
                        mono
                      />
                    </DetailGrid>

                    {endpoints.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-xs font-medium text-muted-foreground">
                          {zh ? "任务服务端点：" : "Endpoints:"}
                        </span>
                        {endpoints.map((ep, idx) => {
                          const safeEpUrl = safeExternalHref(ep.url);
                          return (
                            <Badge key={idx} variant="outline" className="gap-1.5 font-mono text-[11px]">
                              <span>{ep.name || ep.role || `port-${ep.port ?? ""}`}</span>
                              {safeEpUrl ? (
                                <a
                                  href={safeEpUrl}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="inline-flex items-center gap-0.5 text-primary hover:underline"
                                >
                                  {ep.url}
                                  <ExternalLinkIcon className="h-3 w-3" aria-hidden="true" />
                                </a>
                              ) : ep.url ? (
                                <span className="text-muted-foreground">{ep.url}</span>
                              ) : null}
                            </Badge>
                          );
                        })}
                      </div>
                    ) : null}

                    {cmdArr.length > 0 ? (
                      <div className="flex flex-col gap-1">
                        <div className="flex items-center justify-between">
                          <span className="text-xs font-medium text-muted-foreground">
                            {zh ? "启动脚本 (spec.command)" : "Startup Command"}
                          </span>
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() =>
                              void copyText(
                                cmdArr.join("\n"),
                                zh ? "已复制启动命令" : "Copied startup command",
                              )
                            }
                          >
                            <CopyIcon className="h-3 w-3" aria-hidden="true" />
                            <span>{t("common.copy")}</span>
                          </Button>
                        </div>
                        <pre className="m-0 overflow-x-auto rounded border border-border/70 bg-muted/35 p-2.5 font-mono text-xs leading-relaxed">
                          {cmdArr.join("\n")}
                        </pre>
                      </div>
                    ) : null}

                    {sharedStorage.length > 0 || modelMounts.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1.5">
                        {sharedStorage.map((s, idx) => (
                          <Pill
                            key={`ss-${idx}`}
                            label={`PVC ${String(s.claimName ?? "")} → ${String(s.mountPath ?? "")}${s.readOnly ? " (RO)" : ""}`}
                          />
                        ))}
                        {modelMounts.map((mm, idx) => (
                          <Pill
                            key={`mm-${idx}`}
                            label={`Model ${String(mm.modelCache ?? "")} → ${String(mm.mountPath ?? `/models/${String(mm.modelCache ?? "")}`)}`}
                            tone="live"
                          />
                        ))}
                      </div>
                    ) : null}

                    {workerList.length > 0 ? (
                      <div className="flex flex-col gap-1.5">
                        <div className="text-xs font-medium text-muted-foreground">
                          {zh
                            ? `分布式 Worker 列表（${workerList.length} 个 — 点击直达该 Rank 日志或终端）`
                            : `Distributed Workers (${workerList.length} — jump straight to rank logs or exec)`}
                        </div>
                        <DataTable>
                          <Table>
                            <TableHeader>
                              <TableRow className="hover:bg-transparent">
                                <TableHead>Rank / Pod</TableHead>
                                <TableHead>{zh ? "角色" : "Role"}</TableHead>
                                <TableHead>{zh ? "节点" : "Node"}</TableHead>
                                <TableHead>{t("common.status")}</TableHead>
                                <TableHead className="text-right">{t("common.actions")}</TableHead>
                              </TableRow>
                            </TableHeader>
                            <TableBody>
                              {workerList.map((wk, idx) => {
                                const rank = typeof wk.workerIndex === "number" ? wk.workerIndex : idx;
                                return (
                                  <TableRow key={wk.name || `${wk.role ?? "worker"}-${rank}`}>
                                    <TableCell className="font-mono text-xs">
                                      <span className="font-semibold">#{rank}</span>{" "}
                                      <span className="text-muted-foreground">{wk.name || "—"}</span>
                                    </TableCell>
                                    <TableCell className="font-mono text-xs">{wk.role || "worker"}</TableCell>
                                    <TableCell className="font-mono text-xs text-muted-foreground">
                                      {wk.node || "—"}
                                    </TableCell>
                                    <TableCell>
                                      <StatusBadge phase={wk.phase || (wk.ready ? "Running" : "Pending")} />
                                    </TableCell>
                                    <TableCell className="text-right">
                                      <div className="inline-flex items-center gap-2">
                                        {ns ? (
                                          <button
                                            type="button"
                                            className="ve-link-action"
                                            onClick={() => {
                                              setPodTarget({
                                                pod: wk.name || undefined,
                                                role: wk.role || undefined,
                                                rank,
                                              });
                                              setTab("logs");
                                            }}
                                          >
                                            {t("common.logs")}
                                          </button>
                                        ) : null}
                                        {ns && !readOnly ? (
                                          <button
                                            type="button"
                                            className="ve-link-action"
                                            onClick={() => {
                                              setPodTarget({
                                                pod: wk.name || undefined,
                                                role: wk.role || undefined,
                                                rank,
                                              });
                                              setTab("exec");
                                            }}
                                          >
                                            Exec
                                          </button>
                                        ) : null}
                                      </div>
                                    </TableCell>
                                  </TableRow>
                                );
                              })}
                            </TableBody>
                          </Table>
                        </DataTable>
                      </div>
                    ) : null}
                  </div>
                </PageSection>
              );
            })() : null}

            {def.id === "inferencedeployments" ? (() => {
              const snippets = buildInferenceSnippets(obj);
              const engineType = String(getPath(obj, "spec.engine.type") ?? "vllm");
              const topoMode = String(getPath(obj, "spec.topology.mode") ?? "SingleNode");
              const tp = getPath(obj, "spec.topology.tensorParallelSize");
              const pp = getPath(obj, "spec.topology.pipelineParallelSize");
              const readyRep = Number(getPath(obj, "status.readyReplicas") ?? 0);
              const desiredRep = Number(
                getPath(obj, "status.desiredReplicas") ?? getPath(obj, "spec.topology.replicas") ?? 1,
              );
              const snippetCode =
                inferSnippetTab === "curl"
                  ? snippets.curlChat
                  : inferSnippetTab === "python"
                    ? snippets.pythonOpenAI
                    : snippets.curlModels;

              return (
                <PageSection
                  title={zh ? "推理端点与 OpenAI 兼容调用示例" : "Serving Endpoint & Quick API Test"}
                  actions={
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant="secondary" className="font-mono text-[11px]">
                        {engineType}
                      </Badge>
                      <Badge variant="outline" className="font-mono text-[11px]">
                        {topoMode}
                        {tp ? ` · TP=${String(tp)}` : ""}
                        {pp && Number(pp) > 1 ? ` · PP=${String(pp)}` : ""}
                      </Badge>
                    </div>
                  }
                >
                  <div className="flex flex-col gap-3">
                    <DetailGrid columns={3}>
                      <DetailItem
                        label={zh ? "推理服务端点 (Base URL)" : "Base URL"}
                        value={snippets.baseUrl}
                        mono
                      />
                      <DetailItem
                        label={zh ? "模型名称 (model)" : "Model Name"}
                        value={snippets.modelName}
                        mono
                      />
                      <DetailItem
                        label={zh ? "就绪副本" : "Ready Replicas"}
                        value={`${readyRep} / ${desiredRep}`}
                        mono
                      />
                    </DetailGrid>

                    <div className="flex flex-col gap-2 rounded-lg border border-border/80 bg-muted/25 p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-1.5">
                          {(
                            [
                              ["curl", "cURL Chat"],
                              ["python", "Python (OpenAI SDK)"],
                              ["models", "GET /v1/models"],
                            ] as const
                          ).map(([id, label]) => (
                            <button
                              key={id}
                              type="button"
                              className={`ve-pill-btn ${inferSnippetTab === id ? "active" : ""}`.trim()}
                              onClick={() => setInferSnippetTab(id)}
                            >
                              <span>{label}</span>
                            </button>
                          ))}
                        </div>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() =>
                            void copyText(snippetCode, zh ? "已复制推理调用代码" : "Copied API snippet")
                          }
                        >
                          <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                          <span>{t("common.copy")}</span>
                        </Button>
                      </div>
                      <pre className="m-0 overflow-x-auto rounded bg-background/85 p-2.5 font-mono text-xs leading-relaxed">
                        {snippetCode}
                      </pre>
                      {snippets.isClusterInternal ? (
                        <span className="text-[11px] text-muted-foreground">
                          {zh
                            ? "提示：该地址为集群内 EPP / Service 端点，可在集群内 DevBox 或通过关联的 InferenceRoute 外部网关访问。"
                            : "Note: this is a cluster-internal EPP/Service endpoint; invoke from a DevBox or through an attached InferenceRoute."}
                        </span>
                      ) : null}
                    </div>
                  </div>
                </PageSection>
              );
            })() : null}

            <PageSection
              title={zh ? "基本信息" : "Basic Information"}
              actions={
                <Button
                  variant="ghost"
                  size="sm"
                  onClick={() =>
                    void copyText(JSON.stringify(obj, null, 2), zh ? "已复制完整 JSON" : "Copied full JSON")
                  }
                >
                  <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>{t("drawer.copyJson")}</span>
                </Button>
              }
            >
              <DetailGrid columns={3}>
                <DetailItem label={t("common.name")} value={name} mono />
                <DetailItem
                  label={t("common.status")}
                  value={phase ? <StatusBadge phase={phase} /> : "—"}
                />
                <DetailItem
                  label={t("common.namespace")}
                  value={ns || t("cluster.scopeCluster")}
                  mono
                />
                {cluster ? (
                  <DetailItem label={zh ? "所属集群" : "Cluster"} value={cluster} mono />
                ) : null}
                <DetailItem
                  label={t("common.age")}
                  value={<span title={meta.creationTimestamp ?? ""}>{timeAgo(meta.creationTimestamp)}</span>}
                  mono
                />
                <DetailItem label={zh ? "API 版本" : "API Version"} value={def.apiVersion} mono />
                {def.columns.map((col) => (
                  <DetailItem
                    key={col.label}
                    label={translateColumnLabel(locale, col.label)}
                    value={col.value(obj)}
                    mono={col.mono}
                  />
                ))}
              </DetailGrid>
            </PageSection>

            {def.id === "resourcepools" ? (() => {
              const pm = poolMetrics(obj);
              const gpuModel = String(getPath(obj, "spec.gpuModel") ?? "CPU");
              const topologyName = String(getPath(obj, "spec.topologyName") ?? "");
              const hotSpareNodes = getPath(obj, "spec.hotSpareNodes");
              const selectorEntries = Object.entries(poolNodeSelector);
              return (
                <PageSection title={zh ? "容量与节点筛选" : "Capacity & Node Selector"}>
                  <DetailGrid columns={3} className="mb-4">
                    <DetailItem
                      label={zh ? "GPU 分配 / 总量" : "Allocated / Total GPU"}
                      value={`${pm.allocatedGPU} / ${pm.totalGPU} (${zh ? "空闲" : "free"} ${pm.freeGPU})`}
                      mono
                    />
                    <DetailItem
                      label={zh ? "可调度 / 异常节点" : "Schedulable / Unhealthy Nodes"}
                      value={`${pm.totalNodes}${pm.unhealthyNodes > 0 ? ` (${pm.unhealthyNodes} unhealthy)` : ""}`}
                      mono
                    />
                    <DetailItem
                      label={zh ? "热备 / 拓扑" : "HotSpare / Topology"}
                      value={[
                        gpuModel,
                        `hotSpareGPU=${pm.hotSpareGPU}`,
                        hotSpareNodes !== undefined ? `hotSpareNodes=${String(hotSpareNodes)}` : "",
                        pm.reclaimableSpotGPU > 0 ? `reclaimableSpot=${pm.reclaimableSpotGPU}` : "",
                        topologyName ? `topology=${topologyName}` : "",
                      ]
                        .filter(Boolean)
                        .join(" · ")}
                      mono
                    />
                  </DetailGrid>
                  {pm.totalGPU > 0 ? (
                    <div className="mb-4">
                      <Meter
                        label={zh ? "GPU 利用率" : "GPU Utilization"}
                        used={pm.allocatedGPU}
                        total={pm.totalGPU}
                      />
                    </div>
                  ) : null}
                  <DetailBlock label={zh ? "节点标签筛选 (nodeSelector)" : "Node Selector"}>
                    <div className="flex flex-wrap items-center gap-1.5">
                      {selectorEntries.length > 0 ? (
                        selectorEntries.map(([k, v]) => <Pill key={k} label={`${k}=${v}`} />)
                      ) : (
                        <span className="text-muted-foreground">{zh ? "全部节点" : "All nodes"}</span>
                      )}
                    </div>
                  </DetailBlock>
                </PageSection>
              );
            })() : null}

            {def.id === "sshgateways" ? (() => {
              const gwClass = String(getPath(obj, "spec.gatewayClassName") ?? "sshgw");
              const svcType = String(getPath(obj, "spec.serviceType") ?? "LoadBalancer");
              const externalHost = String(getPath(obj, "spec.externalHost") ?? "");
              const rawTrafficPolicy = getPath(obj, "spec.externalTrafficPolicy");
              const trafficPolicy =
                svcType !== "ClusterIP" && typeof rawTrafficPolicy === "string" && rawTrafficPolicy.trim()
                  ? rawTrafficPolicy.trim()
                  : "";
              const listeners = Array.isArray(getPath(obj, "spec.listeners"))
                ? (getPath(obj, "spec.listeners") as Array<Record<string, unknown>>)
                : [];
              const srcRanges = Array.isArray(getPath(obj, "spec.loadBalancerSourceRanges"))
                ? (getPath(obj, "spec.loadBalancerSourceRanges") as unknown[]).map(String).filter(Boolean)
                : [];
              return (
                <PageSection title={zh ? "SSH 网关监听器与接入配置" : "SSH Gateway Listeners & Exposure"}>
                  <DetailGrid columns={3} className="mb-3">
                    <DetailItem label="GatewayClass" value={gwClass} mono />
                    <DetailItem
                      label="Service"
                      value={trafficPolicy ? `${svcType} (${trafficPolicy})` : svcType}
                      mono
                    />
                    <DetailItem label={zh ? "外部域名" : "External Host"} value={externalHost || "—"} mono />
                  </DetailGrid>
                  {listeners.length > 0 ? (
                    <DetailBlock label={zh ? "监听端口 (listeners)" : "Listeners"}>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {listeners.map((l, idx) => (
                          <Pill
                            key={idx}
                            label={`${String(l.name ?? "ssh")}:${String(l.port ?? 2222)}`}
                            tone="ready"
                          />
                        ))}
                      </div>
                    </DetailBlock>
                  ) : null}
                  {srcRanges.length > 0 ? (
                    <div className="mt-3">
                      <DetailBlock label="LoadBalancer Source Ranges">
                        <div className="flex flex-wrap items-center gap-1.5">
                          {srcRanges.map((c) => (
                            <Pill key={c} label={c} tone="live" />
                          ))}
                        </div>
                      </DetailBlock>
                    </div>
                  ) : null}
                </PageSection>
              );
            })() : null}

            {def.id === "sshroutes" ? (() => {
              const endpoint = String(getPath(obj, "status.endpoint") ?? "");
              const parentRefs = Array.isArray(getPath(obj, "spec.parentRefs"))
                ? (getPath(obj, "spec.parentRefs") as Array<Record<string, unknown>>)
                : [];
              const rules = Array.isArray(getPath(obj, "spec.rules"))
                ? (getPath(obj, "spec.rules") as Array<Record<string, unknown>>)
                : [];
              return (
                <PageSection title={zh ? "SSH 路由绑定与规则" : "SSH Route Parent Gateways & Rules"}>
                  <DetailGrid columns={2}>
                    <DetailItem label={zh ? "分配端点" : "Endpoint"} value={endpoint || "—"} mono />
                    <DetailBlock label="Parent Gateways">
                      <div className="flex flex-wrap items-center gap-1.5">
                        {parentRefs.length > 0 ? (
                          parentRefs.map((p, idx) => (
                            <Pill key={idx} label={String(p.name ?? "default")} tone="live" />
                          ))
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </div>
                    </DetailBlock>
                  </DetailGrid>
                  {rules.length > 0 ? (
                    <div className="mt-3 font-mono text-xs text-muted-foreground">
                      {zh ? `共配置 ${rules.length} 条转发规则` : `${rules.length} routing rule(s) configured`}
                    </div>
                  ) : null}
                </PageSection>
              );
            })() : null}

            {conditions.length > 0 ? (
              <PageSection title={t("drawer.conditionsTitle")} noPadding>
                <DataTable className="rounded-none border-0 shadow-none">
                  <Table>
                    <TableHeader>
                      <TableRow className="hover:bg-transparent">
                        <TableHead>{zh ? "类型" : "Type"}</TableHead>
                        <TableHead>{zh ? "状态" : "Status"}</TableHead>
                        <TableHead>{zh ? "原因 / 详情" : "Reason / Message"}</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {conditions.map((c, idx) => (
                        <TableRow key={`${c.type ?? idx}`}>
                          <TableCell className="font-mono text-xs">{c.type ?? "—"}</TableCell>
                          <TableCell>
                            <Pill
                              label={c.status ?? "Unknown"}
                              tone={c.status === "True" ? "ready" : c.status === "False" ? "degraded" : ""}
                            />
                          </TableCell>
                          <TableCell className="whitespace-normal font-mono text-xs text-muted-foreground">
                            {c.reason ? <strong className="text-foreground">{c.reason}</strong> : null}
                            {c.message ? ` ${c.message}` : ""}
                          </TableCell>
                        </TableRow>
                      ))}
                    </TableBody>
                  </Table>
                </DataTable>
              </PageSection>
            ) : null}

            <PageSection
              title={zh ? "声明式配置与状态 (Spec / Status)" : "Declarative Spec & Status"}
              actions={
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setShowRawJson((v) => !v)}
                >
                  {showRawJson
                    ? zh
                      ? "收起 JSON"
                      : "Hide JSON"
                    : zh
                      ? "展开完整 JSON"
                      : "Show Full JSON"}
                </Button>
              }
            >
              {showRawJson ? (
                <div className="flex flex-col gap-3">
                  <div>
                    <div className="eyebrow mb-1.5">spec</div>
                    <pre className="json-preview mono">{JSON.stringify(obj.spec ?? {}, null, 2)}</pre>
                  </div>
                  {obj.status ? (
                    <div>
                      <div className="eyebrow mb-1.5">status</div>
                      <pre className="json-preview mono">{JSON.stringify(obj.status, null, 2)}</pre>
                    </div>
                  ) : null}
                </div>
              ) : (
                <p className="text-xs text-muted-foreground">
                  {zh
                    ? "点击右上角「展开完整 JSON」查看对象的原始 Kubernetes Spec 与 Status 结构。"
                    : "Click Show Full JSON to inspect the raw Kubernetes Spec and Status fields."}
                </p>
              )}
            </PageSection>
          </>
        ) : tab === "diagnose" ? (
          <PageSection>
            <DiagnosePanel
              kind={def.id}
              name={name}
              workspace={ns}
              canExec={!readOnly && Boolean(def.hasExec)}
              onJumpPod={
                ns && def.hasLogs
                  ? (target, nextTab) => {
                      setPodTarget(target);
                      setTab(nextTab);
                    }
                  : undefined
              }
            />
          </PageSection>
        ) : tab === "logs" ? (
          <PageSection>
            <LogsPanel
              kind={def.id}
              name={name}
              workspace={ns}
              cluster={cluster}
              initialTarget={podTarget}
            />
          </PageSection>
        ) : tab === "exec" ? (
          <PageSection>
            <ExecPanel
              kind={def.id}
              name={name}
              workspace={ns}
              initialTarget={podTarget}
            />
          </PageSection>
        ) : (
          <PageSection
            title={zh ? "声明式配置 JSON (Server-Side Apply)" : "Manifest JSON (Server-Side Apply)"}
            description={
              zh
                ? "修改后点击底部「保存变更」通过 Server-Side Apply 生效。"
                : "Click Save Changes below to apply via Kubernetes Server-Side Apply."
            }
          >
            <div className="flex flex-col gap-3">
              {jsonError ? <Notice kind="error" message={jsonError} /> : null}
              {saveEdit.error ? (
                <Notice
                  kind="error"
                  message={zh ? "保存应用失败" : "Apply failed."}
                  hint={errorLine(saveEdit.error)}
                />
              ) : null}
              <Textarea
                rows={24}
                spellCheck={false}
                className="min-h-[420px] font-mono text-xs leading-relaxed"
                value={jsonText}
                disabled={saveEdit.pending}
                onChange={(ev) => {
                  setJsonText(ev.target.value);
                  setJsonDirty(true);
                }}
              />
            </div>
          </PageSection>
        )}
      </PageBody>

      {tab === "edit" && canEditSpec ? (
        <PageFooterBar>
          <Button
            variant="outline"
            disabled={saveEdit.pending}
            onClick={() => {
              setJsonDirty(false);
              setJsonText(JSON.stringify(stripServerFields(obj), null, 2));
              setJsonError("");
            }}
          >
            {t("drawer.reset")}
          </Button>
          <div className="flex items-center gap-2.5">
            <Button variant="outline" disabled={saveEdit.pending} onClick={() => setTab("overview")}>
              {t("common.cancel")}
            </Button>
            <Button disabled={saveEdit.pending} onClick={handleApply}>
              {saveEdit.pending ? t("drawer.submitting") : t("drawer.saveChanges")}
            </Button>
          </div>
        </PageFooterBar>
      ) : null}

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={zh ? `确认删除 ${resTitle}` : `Delete ${def.kind}`}
        description={
          zh
            ? `确定删除「${name}」？此操作不可撤销。`
            : `Are you sure you want to delete "${name}"? This action cannot be undone.`
        }
        cancelLabel={t("common.cancel")}
        confirmLabel={remove.pending ? t("drawer.submitting") : t("common.delete")}
        destructive
        pending={remove.pending}
        onConfirm={() => remove.run(`deleted ${name}`, undefined)}
      />

      <ConfirmDialog
        open={confirmPurge}
        onOpenChange={setConfirmPurge}
        title={zh ? `彻底清理回收卷 ${name}` : `Permanently purge ${name}`}
        description={
          zh
            ? `确定设置 spec.purge=true 立即释放底层持久卷数据？清理后无法恢复。`
            : `Set spec.purge=true to immediately reclaim the backing PV? Data cannot be recovered.`
        }
        cancelLabel={t("common.cancel")}
        confirmLabel={mergePatch.pending ? t("drawer.submitting") : zh ? "确认彻底清理" : "Purge"}
        destructive
        pending={mergePatch.pending}
        onConfirm={() =>
          mergePatch.run(`purge ${name}`, {
            patch: { spec: { purge: true } },
            toastMsg: zh ? `已触发彻底清理：${name}` : `Triggered purge for ${name}`,
          })
        }
      />

      <ConfirmDialog
        open={confirmResetDisk}
        onOpenChange={setConfirmResetDisk}
        title={zh ? `重置开发机根盘 ${name}` : `Reset DevBox root disk ${name}`}
        description={
          zh
            ? `将提交 DevBoxOperation(ResetRootDisk) 清空开发机根盘 Overlay 层，挂载的独立 PVC 不受影响。`
            : `Submits DevBoxOperation(ResetRootDisk) to wipe the root overlay filesystem. Mounted PVCs are unaffected.`
        }
        cancelLabel={t("common.cancel")}
        confirmLabel={devboxOp.pending ? t("drawer.submitting") : zh ? "确认重置" : "Reset Disk"}
        destructive
        pending={devboxOp.pending}
        onConfirm={() => devboxOp.run(`reset ${name}`, "ResetRootDisk")}
      />
    </Page>
  );
}
