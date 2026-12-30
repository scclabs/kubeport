import { useEffect, useState } from "react";
import {
  ChevronLeftIcon,
  Code2Icon,
  CopyIcon,
  CopyPlusIcon,
  ExternalLinkIcon,
  FolderOpenIcon,
  Maximize2Icon,
  PlayIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SquareIcon,
  TerminalIcon,
  Trash2Icon,
} from "lucide-react";
import {
  createKind,
  deleteKind,
  getKind,
  listFull,
  listStorageClasses,
  patchKindMerge,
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
import {
  ControlledSheet,
  SheetBody,
  SheetCloseButton,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from "@/components/ui/sheet";
import {
  DetailBlock,
  DetailGrid,
  DetailItem,
} from "@/components/console/detail";
import {
  Page,
  PageBody,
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
  parseSshEndpoint,
  setPendingWorkloadDraft,
} from "../mlPrefs";
import { navigate } from "../router";
import {
  DATADOCK_MOUNTS_ANNOTATION,
  MODELDOCK_MOUNTS_ANNOTATION,
} from "./workloadPayloads";
import {
  STORAGE_UNITS,
  findPvcWorkloadConsumers,
  formatPvcAccessMode,
  getPath,
  getPvcExpansionState,
  metaOf,
  phaseOf,
  poolMetrics,
  splitStorageQuantity,
  stepStorageQuantity,
  validatePvcExpandTarget,
  type ResourceDef,
  type StorageUnit,
} from "./definitions";
import { DiagnosePanel, ExecPanel, LogsPanel, type WorkloadPodTarget } from "./InspectDrawer";
import { PvcFileBrowserSheet } from "./PvcFileBrowserSheet";

export type DetailTab = "overview" | "diagnose" | "logs" | "exec";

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
  initialExpand = false,
  workspace,
  cluster,
  readOnly = false,
  fileSessionEnabled = true,
  canManageFileServer = false,
  volumeTrashEnabled = false,
  devboxesEnabled = true,
  defaultRegistry,
  onClone,
  onBack,
  onChanged,
}: {
  def: ResourceDef;
  object: Record<string, unknown>;
  initialTab?: DetailTab;
  initialExpand?: boolean;
  workspace: string;
  cluster?: string;
  readOnly?: boolean;
  fileSessionEnabled?: boolean;
  canManageFileServer?: boolean;
  volumeTrashEnabled?: boolean;
  devboxesEnabled?: boolean;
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

  const [tab, setTab] = useState<DetailTab>(
    readOnly && initialTab === "exec" ? "overview" : initialTab,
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
  const [commitOptimizeBaseLayers, setCommitOptimizeBaseLayers] = useState(false);
  const [commitRebase, setCommitRebase] = useState(false);
  const [inferSnippetTab, setInferSnippetTab] = useState<"curl" | "python" | "models">("curl");
  const [podTarget, setPodTarget] = useState<WorkloadPodTarget | undefined>(undefined);
  const [showScaleForm, setShowScaleForm] = useState(false);
  const [scaleByRole, setScaleByRole] = useState<Record<string, string>>({});
  const [showRestoreRenameForm, setShowRestoreRenameForm] = useState(false);
  const [restoreClaimName, setRestoreClaimName] = useState("");
  const [showExpandForm, setShowExpandForm] = useState(
    () => Boolean(initialExpand && !readOnly && def.id === "persistentvolumeclaims"),
  );
  const [expandAmount, setExpandAmount] = useState(() => {
    if (def.id !== "persistentvolumeclaims") return "";
    return splitStorageQuantity(getPvcExpansionState(initialObject).effectiveCurrent).amount;
  });
  const [expandUnit, setExpandUnit] = useState<StorageUnit>(() => {
    if (def.id !== "persistentvolumeclaims") return "Gi";
    return splitStorageQuantity(getPvcExpansionState(initialObject).effectiveCurrent).unit;
  });
  const [expandTouched, setExpandTouched] = useState(false);
  const [confirmExpand, setConfirmExpand] = useState(false);
  const [showFileBrowser, setShowFileBrowser] = useState(false);
  const [showRawJson, setShowRawJson] = useState(false);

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
  const pvcStorageClasses = useAsync(
    () =>
      def.id === "persistentvolumeclaims"
        ? listStorageClasses(ns || undefined).catch(() => null)
        : Promise.resolve(null),
    [def.id, ns],
  );
  const pvcConsumersAsync = useAsync(
    async () => {
      if (def.id !== "persistentvolumeclaims" || !ns) return [];
      const [devboxes, traintasks, inferencedeployments, fileservers] = await Promise.all([
        listFull("devboxes", ns, undefined, cluster).catch(() => []),
        listFull("traintasks", ns, undefined, cluster).catch(() => []),
        listFull("inferencedeployments", ns, undefined, cluster).catch(() => []),
        listFull("fileservers", ns, undefined, cluster).catch(() => []),
      ]);
      return findPvcWorkloadConsumers(name, {
        devboxes,
        traintasks,
        inferencedeployments,
        fileservers,
      });
    },
    [def.id, ns, name, cluster, refreshNonce],
  );
  const pvcConsumers = pvcConsumersAsync.data ?? [];
  const reloadDetail = () => setRefreshNonce((n) => n + 1);
  const obj = live.data ?? initialObject;
  const pvcState =
    def.id === "persistentvolumeclaims"
      ? getPvcExpansionState(obj, pvcStorageClasses.data)
      : null;
  const pvcExpandValidation =
    pvcState !== null
      ? validatePvcExpandTarget(pvcState.effectiveCurrent, expandAmount, expandUnit, locale)
      : null;
  const phase = phaseOf(obj);
  const meta = metaOf(obj);
  const dispRaw = getPath(obj, "spec.displayName");
  const displayName =
    typeof dispRaw === "string" && dispRaw.trim() && dispRaw.trim() !== name ? dispRaw.trim() : "";

  useEffect(() => {
    if (def.id === "inferencedeployments") {
      const roles = Array.isArray(getPath(obj, "spec.roles"))
        ? (getPath(obj, "spec.roles") as Array<Record<string, unknown>>)
        : [];
      const next: Record<string, string> = {};
      for (const r of roles) {
        const rName = typeof r?.name === "string" ? r.name : "";
        if (!rName) continue;
        next[rName] = String(r.replicas ?? 1);
      }
      setScaleByRole(next);
    }
  }, [def.id, obj]);

  const mergePatch = useMutation(
    async (req: { patch: Record<string, unknown>; toastMsg: string }) =>
      patchKindMerge(def.id, name, req.patch, ns || undefined),
    (_res, req) => {
      notify(req.toastMsg, "success");
      setShowScaleForm(false);
      setShowRestoreRenameForm(false);
      setShowExpandForm(false);
      setConfirmExpand(false);
      setConfirmPurge(false);
      reloadDetail();
      onChanged();
    },
  );

  useEffect(() => {
    if (mergePatch.error) {
      setConfirmExpand(false);
      setConfirmPurge(false);
    }
  }, [mergePatch.error]);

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
          ...(commitOptimizeBaseLayers &&
          (commitCompression === "auto" || commitCompression === "zstd:chunked")
            ? { optimizeBaseLayers: true }
            : {}),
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

  const remove = useMutation(
    () => deleteKind(def.id, name, ns || undefined, cluster),
    () => {
      setConfirmDelete(false);
      notify(zh ? `已删除 ${name}` : `Deleted ${def.kind} ${name}`, "info");
      onChanged();
      onBack();
    },
  );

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
  ];

  const isStoppedDesired = String(getPath(obj, "spec.desiredState") ?? "Running") === "Stopped";
  const isSuspended = getPath(obj, "spec.suspend") === true;
  const isDisabled = getPath(obj, "spec.disabled") === true;
  const isPaused = getPath(obj, "spec.paused") === true;
  const isRestoreRequested = getPath(obj, "spec.restore") === true;
  const isPurgeRequested = getPath(obj, "spec.purge") === true;
  const inferSpecRoles =
    def.id === "inferencedeployments" && Array.isArray(getPath(obj, "spec.roles"))
      ? (getPath(obj, "spec.roles") as Array<Record<string, unknown>>)
      : [];
  const trainDebugHoldUntil =
    def.id === "traintasks" ? String(getPath(obj, "status.debugHoldUntil") ?? "").trim() : "";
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
            {!readOnly && def.id === "devboxes" ? (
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

            {!readOnly && def.id === "inferencedeployments" ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() =>
                  mergePatch.run(`${name} suspend`, {
                    patch: { spec: { suspend: !isSuspended } },
                    toastMsg: isSuspended
                      ? zh
                        ? `已启动推理服务 ${name}`
                        : `Started ${name}`
                      : zh
                        ? `已停止推理服务 ${name}`
                        : `Stopped ${name}`,
                  })
                }
              >
                {isSuspended ? (
                  <>
                    <PlayIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{zh ? "启动" : "Start"}</span>
                  </>
                ) : (
                  <>
                    <SquareIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{zh ? "停止" : "Stop"}</span>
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

            {!readOnly && def.id === "traintasks" && trainDebugHoldUntil ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending}
                onClick={() => {
                  const token = new Date().toISOString();
                  mergePatch.run(`${name} releaseDebug`, {
                    patch: { spec: { debug: { releaseToken: token } } },
                    toastMsg: zh
                      ? `已释放调试保留现场 (${name})`
                      : `Released debug hold for ${name}`,
                  });
                }}
              >
                <span>{zh ? "释放调试现场" : "Release Debug Hold"}</span>
              </Button>
            ) : null}

            {!readOnly &&
            (def.id === "traintasks" ||
              def.id === "fileservers" ||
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

            {!readOnly && def.id === "persistentvolumeclaims" && ns ? (
              <Button
                variant="outline"
                size="sm"
                disabled={mergePatch.pending || (pvcState !== null && !pvcState.canExpand)}
                title={
                  pvcState?.disabledReason
                    ? zh
                      ? pvcState.disabledReason.zh
                      : pvcState.disabledReason.en
                    : undefined
                }
                onClick={() => {
                  setTab("overview");
                  if (!showExpandForm && pvcState?.effectiveCurrent) {
                    const init = splitStorageQuantity(pvcState.effectiveCurrent);
                    setExpandAmount(init.amount);
                    setExpandUnit(init.unit);
                    setExpandTouched(false);
                  }
                  setShowExpandForm((v) => !v);
                }}
              >
                <Maximize2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "扩容容量" : "Expand Volume"}</span>
              </Button>
            ) : null}

            {!readOnly && def.id === "persistentvolumeclaims" && ns && devboxesEnabled ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => {
                  setPendingWorkloadDraft({
                    kindId: "devboxes",
                    workspace: ns,
                    draft: {
                      sourceName: "",
                      name: "",
                      workspace: ns,
                      volumes: [
                        {
                          kind: "pvc",
                          name,
                          mountPath: "/workspace/data",
                          subPath: "",
                          readOnly: false,
                        },
                      ],
                    },
                  });
                  navigate({
                    view: "resource",
                    tab: "devboxes",
                    workspace: ns,
                    action: "create",
                    ...(cluster ? { cluster } : {}),
                  });
                }}
                title={
                  zh
                    ? "跳转至开发机创建页并自动挂载此存储卷到 /workspace/data"
                    : "Create a new DevBox with this volume pre-mounted at /workspace/data"
                }
              >
                <TerminalIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "挂载并新建开发机" : "Launch DevBox"}</span>
              </Button>
            ) : null}

            {def.id === "persistentvolumeclaims" && ns && fileSessionEnabled ? (
              <Button
                variant="outline"
                size="sm"
                onClick={() => setShowFileBrowser(true)}
              >
                <FolderOpenIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{zh ? "文件浏览" : "Browse Files"}</span>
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
                          onChange={(ev) => {
                            const next = ev.target.value as "auto" | "zstd" | "gzip" | "zstd:chunked";
                            setCommitCompression(next);
                            if (next !== "auto" && next !== "zstd:chunked") {
                              setCommitOptimizeBaseLayers(false);
                            }
                          }}
                        >
                          <option value="auto">auto</option>
                          <option value="zstd">zstd</option>
                          <option value="gzip">gzip</option>
                          <option value="zstd:chunked">zstd:chunked</option>
                        </NativeSelect>
                      </div>
                      <label className="inline-flex cursor-pointer items-center gap-1.5">
                        <Checkbox
                          checked={commitOptimizeBaseLayers}
                          disabled={commitCompression !== "auto" && commitCompression !== "zstd:chunked"}
                          onCheckedChange={(c) => setCommitOptimizeBaseLayers(Boolean(c))}
                        />
                        <span>
                          {zh
                            ? "优化基础层为 zstd:chunked (optimizeBaseLayers)"
                            : "Optimize base layers (zstd:chunked)"}
                        </span>
                      </label>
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

            {showScaleForm && !readOnly && def.id === "inferencedeployments" && inferSpecRoles.length > 0 ? (
              <PageSection
                title={zh ? "调整推理角色副本数 (spec.roles[].replicas)" : "Scale Role Replicas (spec.roles[].replicas)"}
              >
                <div className="flex flex-wrap items-end gap-3">
                  {inferSpecRoles.map((role) => {
                    const rName = String(role.name ?? "role");
                    return (
                      <div key={rName} className="flex flex-col gap-1.5">
                        <Label htmlFor={`infer-scale-${rName}`} className="font-mono">
                          {rName} {zh ? "副本数" : "replicas"}
                        </Label>
                        <Input
                          id={`infer-scale-${rName}`}
                          type="number"
                          min={0}
                          max={64}
                          className="w-[140px] font-mono"
                          value={scaleByRole[rName] ?? String(role.replicas ?? 1)}
                          onChange={(ev) =>
                            setScaleByRole((prev) => ({ ...prev, [rName]: ev.target.value }))
                          }
                        />
                      </div>
                    );
                  })}
                  <Button
                    disabled={mergePatch.pending}
                    onClick={() => {
                      const nextRoles: Array<Record<string, unknown>> = inferSpecRoles.map((role) => {
                        const rName = String(role.name ?? "");
                        const raw = scaleByRole[rName] ?? String(role.replicas ?? 1);
                        const n = Math.max(0, Math.floor(Number(raw) || 0));
                        return { ...role, replicas: n };
                      });
                      const summary = nextRoles
                        .map((r) => `${String(r.name ?? "role")}=${String(r.replicas ?? 0)}`)
                        .join(", ");
                      mergePatch.run(`scale ${name}`, {
                        patch: { spec: { roles: nextRoles } },
                        toastMsg: zh ? `已调整副本数：${summary}` : `Scaled roles: ${summary}`,
                      });
                    }}
                  >
                    {t("common.confirm")}
                  </Button>
                  <Button variant="outline" onClick={() => setShowScaleForm(false)}>
                    {t("common.cancel")}
                  </Button>
                </div>
              </PageSection>
            ) : null}

            {showExpandForm && !readOnly && def.id === "persistentvolumeclaims" && pvcState ? (
              <PageSection title={zh ? "扩容存储卷容量" : "Expand Volume Capacity"}>
                {!pvcState.canExpand ? (
                  <div className="flex flex-col gap-3">
                    <Notice
                      kind="warning"
                      message={
                        pvcState.disabledReason
                          ? zh
                            ? pvcState.disabledReason.zh
                            : pvcState.disabledReason.en
                          : zh
                            ? "当前存储卷不支持扩容。"
                            : "This volume cannot be expanded right now."
                      }
                    />
                    <div>
                      <Button variant="outline" size="sm" onClick={() => setShowExpandForm(false)}>
                        {t("common.close")}
                      </Button>
                    </div>
                  </div>
                ) : (
                  <div className="flex flex-col gap-3">
                    <Notice
                      kind="warning"
                      message={
                        zh
                          ? "存储卷扩容操作不可逆（不支持缩容），并会立即占用工作空间存储配额。"
                          : "Volume expansion is irreversible (volumes cannot be shrunk) and immediately counts against workspace storage quota."
                      }
                    />
                    <div className="flex flex-wrap items-end gap-3">
                      <div className="flex flex-col gap-1.5">
                        <Label className="text-muted-foreground">
                          {zh ? "当前容量" : "Current Size"}
                        </Label>
                        <div className="flex h-9 items-center rounded-md border border-border bg-muted/40 px-3 font-mono text-sm text-foreground">
                          {pvcState.effectiveCurrent || "—"}
                        </div>
                      </div>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="pvc-expand-amount">
                          {zh ? "目标容量" : "Target Size"}
                        </Label>
                        <div className="flex items-center gap-1.5">
                          <Input
                            id="pvc-expand-amount"
                            type="number"
                            min={1}
                            step={1}
                            className="w-[140px] font-mono"
                            value={expandAmount}
                            onChange={(ev) => {
                              setExpandTouched(true);
                              setExpandAmount(ev.target.value);
                            }}
                          />
                          <NativeSelect
                            aria-label={zh ? "容量单位" : "Storage Unit"}
                            className="w-[84px] font-mono"
                            value={expandUnit}
                            onChange={(ev) => {
                              setExpandTouched(true);
                              setExpandUnit(ev.target.value as StorageUnit);
                            }}
                          >
                            {STORAGE_UNITS.map((u) => (
                              <option key={u} value={u}>
                                {u}
                              </option>
                            ))}
                          </NativeSelect>
                        </div>
                      </div>
                      <div className="flex flex-col gap-1.5">
                        <Label className="text-muted-foreground">
                          {zh ? "快捷增量" : "Quick Increment"}
                        </Label>
                        <div className="flex flex-wrap items-center gap-1.5">
                          {(
                            [
                              ["+50Gi", { addGiB: 50 }],
                              ["+100Gi", { addGiB: 100 }],
                              ["+500Gi", { addGiB: 500 }],
                              ["×2", { multiply: 2 }],
                            ] as const
                          ).map(([label, mode]) => (
                            <Button
                              key={label}
                              type="button"
                              variant="outline"
                              size="sm"
                              className="h-9 font-mono text-xs"
                              onClick={() => {
                                const next = stepStorageQuantity(pvcState.effectiveCurrent, mode);
                                setExpandAmount(next.amount);
                                setExpandUnit(next.unit);
                                setExpandTouched(true);
                              }}
                            >
                              {label}
                            </Button>
                          ))}
                        </div>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
                      <div className="text-xs">
                        {pvcExpandValidation?.ok ? (
                          <span className="inline-flex items-center gap-1.5 font-mono text-foreground">
                            <span>{pvcState.effectiveCurrent || "—"}</span>
                            <span className="text-muted-foreground">→</span>
                            <strong className="font-semibold">{pvcExpandValidation.targetQuantity}</strong>
                            <Badge variant="secondary" className="font-mono text-[11px]">
                              +{pvcExpandValidation.deltaLabel}
                            </Badge>
                          </span>
                        ) : expandTouched && pvcExpandValidation ? (
                          <span className="text-destructive">{pvcExpandValidation.error}</span>
                        ) : (
                          <span className="text-muted-foreground">
                            {zh
                              ? "请选择快捷增量或输入大于当前容量的目标值。"
                              : "Pick a quick increment or enter a size larger than the current capacity."}
                          </span>
                        )}
                      </div>
                      <div className="flex items-center gap-2">
                        <Button
                          disabled={mergePatch.pending || !pvcExpandValidation?.ok}
                          onClick={() => setConfirmExpand(true)}
                        >
                          {mergePatch.pending ? t("drawer.submitting") : zh ? "确认扩容" : "Expand"}
                        </Button>
                        <Button variant="outline" onClick={() => setShowExpandForm(false)}>
                          {t("common.cancel")}
                        </Button>
                      </div>
                    </div>
                  </div>
                )}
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
                    rootDiskReadOnly?: boolean;
                  }
                | undefined;
              const k8sAccessSA = String(getPath(obj, "spec.kubernetesAccess.serviceAccountName") ?? "");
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
                      {k8sAccessSA ? (
                        <Badge variant="outline" className="font-mono text-[11px]">
                          SA: {k8sAccessSA}
                        </Badge>
                      ) : null}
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
                    {diag?.rootDiskReadOnly ? (
                      <Notice
                        kind="error"
                        message={
                          zh
                            ? "检测到根盘文件系统处于只读状态 (rootDiskReadOnly=true)"
                            : "Root disk filesystem remounted read-only (rootDiskReadOnly=true)"
                        }
                        hint={
                          zh
                            ? "底层块存储可能发生 I/O 错误或配额耗尽，建议先导出重要数据并执行重启或重置根盘。"
                            : "Underlying block storage may have hit I/O errors or disk exhaustion; back up data and restart or reset the root disk."
                        }
                      />
                    ) : null}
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
              const specRoles = Array.isArray(getPath(obj, "spec.roles"))
                ? (getPath(obj, "spec.roles") as Array<Record<string, unknown>>)
                : [];
              const statusRoles = Array.isArray(getPath(obj, "status.roles"))
                ? (getPath(obj, "status.roles") as Array<{
                    name?: string;
                    replicas?: number;
                    ready?: number;
                    running?: number;
                    pending?: number;
                    failed?: number;
                    succeeded?: number;
                    gpus?: number;
                    gpuType?: string;
                  }>)
                : [];
              const workerSummary = getPath(obj, "status.workerSummary") as
                | {
                    total?: number;
                    ready?: number;
                    running?: number;
                    pending?: number;
                    failed?: number;
                    succeeded?: number;
                  }
                | undefined;
              const desiredWorkers =
                specRoles.reduce((acc, r) => acc + (Number(r?.replicas ?? 0) || 0), 0) || 1;
              const curWorkers = Number(
                getPath(obj, "status.currentWorkers") ?? workerSummary?.running ?? 0,
              );
              const totalGPUs = Number(getPath(obj, "status.resolvedTotalGPUs") ?? 0);
              const gpuType = statusRoles.find((r) => r.gpuType)?.gpuType ?? "";
              const restarts = Number(getPath(obj, "status.restartCount") ?? 0);
              const maxRestarts =
                getPath(obj, "status.maxRestarts") ?? getPath(obj, "spec.faultTolerance.maxRestarts");
              const preemptions = Number(getPath(obj, "status.preemptionCount") ?? 0);
              const nodeFailures = Number(getPath(obj, "status.nodeFailureCount") ?? 0);
              const meteredSec = Number(getPath(obj, "status.meteredSeconds") ?? 0);
              const round = getPath(obj, "status.round");
              const lastFailure = String(getPath(obj, "status.lastFailureSummary") ?? "");
              const startingStep = String(getPath(obj, "status.startingStep") ?? "");
              const queueName = meta.labels?.["kueue.x-k8s.io/queue-name"] ?? "";
              const hasHostfile = Boolean(getPath(obj, "spec.hostfile"));
              const hasSsh = Boolean(getPath(obj, "spec.ssh"));
              const primarySpecRole = specRoles[0];
              const scriptPreview = String(
                primarySpecRole?.script ??
                  getPath(obj, "spec.script") ??
                  (Array.isArray(primarySpecRole?.command)
                    ? (primarySpecRole.command as unknown[]).map(String).join(" ")
                    : Array.isArray(getPath(obj, "spec.command"))
                      ? (getPath(obj, "spec.command") as unknown[]).map(String).join(" ")
                      : ""),
              ).trim();
              const endpoints = Array.isArray(getPath(obj, "status.endpoints"))
                ? (getPath(obj, "status.endpoints") as Array<{
                    name?: string;
                    url?: string;
                    port?: number;
                    role?: string;
                  }>)
                : [];
              const specVolumes = Array.isArray(getPath(obj, "spec.volumes"))
                ? (getPath(obj, "spec.volumes") as Array<Record<string, unknown>>)
                : [];
              const podAnns =
                (getPath(obj, "spec.podAnnotations") && typeof getPath(obj, "spec.podAnnotations") === "object"
                  ? (getPath(obj, "spec.podAnnotations") as Record<string, unknown>)
                  : {}) as Record<string, unknown>;
              const parseAnnMounts = (key: string): Array<{ name: string; mountPath?: string }> => {
                const sources: unknown[] = [
                  podAnns[key],
                  ...specRoles.map((r) =>
                    r?.podAnnotations && typeof r.podAnnotations === "object"
                      ? (r.podAnnotations as Record<string, unknown>)[key]
                      : undefined,
                  ),
                ];
                const seen = new Set<string>();
                const out: Array<{ name: string; mountPath?: string }> = [];
                for (const raw of sources) {
                  if (typeof raw !== "string" || !raw.trim()) continue;
                  try {
                    const arr = JSON.parse(raw) as unknown;
                    if (!Array.isArray(arr)) continue;
                    for (const x of arr) {
                      if (!x || typeof x !== "object" || typeof (x as Record<string, unknown>).name !== "string") {
                        continue;
                      }
                      const item = x as { name: string; mountPath?: string };
                      const dedup = `${item.name}:${item.mountPath ?? ""}`;
                      if (seen.has(dedup)) continue;
                      seen.add(dedup);
                      out.push(item);
                    }
                  } catch {
                    /* ignore malformed annotation */
                  }
                }
                return out;
              };
              const modelDockMounts = parseAnnMounts(MODELDOCK_MOUNTS_ANNOTATION);
              const dataDockMounts = parseAnnMounts(DATADOCK_MOUNTS_ANNOTATION);
              const meteredLabel =
                meteredSec <= 0
                  ? "0m"
                  : meteredSec < 3600
                    ? `${Math.round(meteredSec / 60)}m`
                    : `${(meteredSec / 3600).toFixed(1)}h`;

              return (
                <PageSection
                  title={zh ? "训练实验看板 (Training Run Dashboard)" : "Training Run Dashboard"}
                  actions={
                    <div className="flex flex-wrap items-center gap-1.5">
                      {queueName ? (
                        <Badge variant="info" className="font-mono text-[11px]">
                          queue: {queueName}
                        </Badge>
                      ) : null}
                      {hasHostfile || hasSsh ? (
                        <Badge variant="secondary" className="font-mono text-[11px]">
                          MPI / SSH
                        </Badge>
                      ) : null}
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

                    {trainDebugHoldUntil ? (
                      <Notice
                        kind="warning"
                        message={
                          zh
                            ? `调试现场保留至 ${trainDebugHoldUntil}（可通过 :exec 排查，或点击右上角「释放调试现场」）`
                            : `Debug hold active until ${trainDebugHoldUntil} (inspect with :exec or click Release Debug Hold)`
                        }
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
                        label={zh ? "工作节点 (Running / Total)" : "Workers"}
                        value={
                          workerSummary
                            ? `${workerSummary.ready ?? workerSummary.running ?? curWorkers} / ${workerSummary.total ?? desiredWorkers}`
                            : `${curWorkers} / ${desiredWorkers}`
                        }
                        mono
                      />
                      <DetailItem
                        label={zh ? "总 GPU 算力" : "Total GPUs"}
                        value={totalGPUs > 0 ? `${totalGPUs}× ${gpuType || "GPU"}` : "—"}
                        mono
                      />
                      <DetailItem
                        label={zh ? "已计量运行时长" : "Metered Wall Time"}
                        value={meteredLabel}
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

                    {scriptPreview ? (
                      <div className="flex flex-col gap-1">
                        <div className="flex items-center justify-between">
                          <span className="text-xs font-medium text-muted-foreground">
                            {zh ? "主角色启动入口 (script / command)" : "Primary Entrypoint"}
                          </span>
                          <Button
                            variant="ghost"
                            size="sm"
                            onClick={() =>
                              void copyText(
                                scriptPreview,
                                zh ? "已复制启动脚本" : "Copied startup script",
                              )
                            }
                          >
                            <CopyIcon className="h-3 w-3" aria-hidden="true" />
                            <span>{t("common.copy")}</span>
                          </Button>
                        </div>
                        <pre className="m-0 overflow-x-auto rounded border border-border/70 bg-muted/35 p-2.5 font-mono text-xs leading-relaxed">
                          {scriptPreview}
                        </pre>
                      </div>
                    ) : null}

                    {specVolumes.length > 0 || modelDockMounts.length > 0 || dataDockMounts.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1.5">
                        {specVolumes.map((v, idx) => {
                          const claim = String(getPath(v, "persistentVolumeClaim.claimName") ?? v.name ?? "");
                          return (
                            <Pill
                              key={`vol-${idx}`}
                              label={`Vol ${claim} → ${String(v.mountPath ?? "")}${v.readOnly ? " (RO)" : ""}`}
                            />
                          );
                        })}
                        {modelDockMounts.map((mm, idx) => (
                          <Pill
                            key={`mm-${idx}`}
                            label={`Model ${mm.name} → ${mm.mountPath || `/models/${mm.name}`}`}
                            tone="live"
                          />
                        ))}
                        {dataDockMounts.map((dm, idx) => (
                          <Pill
                            key={`dm-${idx}`}
                            label={`Dataset ${dm.name} → ${dm.mountPath || `/datasets/${dm.name}`}`}
                            tone="ready"
                          />
                        ))}
                      </div>
                    ) : null}

                    {statusRoles.length > 0 ? (
                      <div className="flex flex-col gap-1.5">
                        <div className="text-xs font-medium text-muted-foreground">
                          {zh
                            ? `角色状态列表（${statusRoles.length} 个角色 — 点击直达该角色 Rank 0 日志或终端）`
                            : `Role Status (${statusRoles.length} role(s) — jump straight to role logs or exec)`}
                        </div>
                        <DataTable>
                          <Table>
                            <TableHeader>
                              <TableRow className="hover:bg-transparent">
                                <TableHead>{zh ? "角色" : "Role"}</TableHead>
                                <TableHead>{zh ? "就绪 / 运行 / 总数" : "Ready / Run / Total"}</TableHead>
                                <TableHead>{zh ? "成功 / 失败" : "Succeeded / Failed"}</TableHead>
                                <TableHead>{zh ? "单副本 GPU" : "GPUs"}</TableHead>
                                <TableHead className="text-right">{t("common.actions")}</TableHead>
                              </TableRow>
                            </TableHeader>
                            <TableBody>
                              {statusRoles.map((role, idx) => (
                                <TableRow key={role.name || `role-${idx}`}>
                                  <TableCell className="font-mono text-xs font-semibold">
                                    {role.name || "worker"}
                                  </TableCell>
                                  <TableCell className="font-mono text-xs">
                                    {role.ready ?? 0} / {role.running ?? 0} / {role.replicas ?? 0}
                                  </TableCell>
                                  <TableCell className="font-mono text-xs text-muted-foreground">
                                    {role.succeeded ?? 0} / {role.failed ?? 0}
                                  </TableCell>
                                  <TableCell className="font-mono text-xs text-muted-foreground">
                                    {role.gpus ? `${role.gpus}× ${role.gpuType || "GPU"}` : "—"}
                                  </TableCell>
                                  <TableCell className="text-right">
                                    <div className="inline-flex items-center gap-2">
                                      {ns ? (
                                        <button
                                          type="button"
                                          className="ve-link-action"
                                          onClick={() => {
                                            setPodTarget({
                                              role: role.name || undefined,
                                              rank: 0,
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
                                              role: role.name || undefined,
                                              rank: 0,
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
                              ))}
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
              const statusRoles = Array.isArray(getPath(obj, "status.roles"))
                ? (getPath(obj, "status.roles") as Array<{
                    name?: string;
                    ingress?: boolean;
                    groupSize?: number;
                    workloadKind?: string;
                    workloadName?: string;
                    desiredReplicas?: number;
                    readyReplicas?: number;
                    updatedReplicas?: number;
                    gpus?: number;
                    gpuType?: string;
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
              const readyRep = Number(getPath(obj, "status.readyReplicas") ?? 0);
              const desiredRep = Number(
                getPath(obj, "status.desiredReplicas") ??
                  inferSpecRoles.reduce((acc, r) => acc + (Number(r?.replicas ?? 1) || 0), 0),
              );
              const totalGPUs = Number(getPath(obj, "status.resolvedTotalGPUs") ?? 0);
              const httpRouteName = String(getPath(obj, "status.httpRouteName") ?? "");
              const failureDiag = String(getPath(obj, "status.failureDiagnosis") ?? "");
              const isolatedPods = Array.isArray(getPath(obj, "status.isolatedPods"))
                ? (getPath(obj, "status.isolatedPods") as unknown[]).map(String).filter(Boolean)
                : [];
              const eppOn = getPath(obj, "spec.epp.enabled") === true;
              const snippetCode =
                inferSnippetTab === "curl"
                  ? snippets.curlChat
                  : inferSnippetTab === "python"
                    ? snippets.pythonOpenAI
                    : snippets.curlModels;

              return (
                <PageSection
                  title={zh ? "推理端点、角色拓扑与 OpenAI 调用示例" : "Serving Endpoint, Roles & Quick API Test"}
                  actions={
                    <div className="flex flex-wrap items-center gap-1.5">
                      <Badge variant="secondary" className="font-mono text-[11px]">
                        {inferSpecRoles.length} {zh ? "角色" : inferSpecRoles.length === 1 ? "role" : "roles"}
                      </Badge>
                      {eppOn ? (
                        <Badge variant="info" className="font-mono text-[11px]">
                          EPP
                        </Badge>
                      ) : null}
                      {httpRouteName ? (
                        <Badge variant="outline" className="font-mono text-[11px]">
                          HTTPRoute: {httpRouteName}
                        </Badge>
                      ) : null}
                    </div>
                  }
                >
                  <div className="flex flex-col gap-3">
                    {failureDiag ? (
                      <Notice
                        kind="error"
                        message={zh ? "硬件/推理异常诊断 (failureDiagnosis)" : "Failure Diagnosis"}
                        hint={failureDiag}
                      />
                    ) : null}

                    {isolatedPods.length > 0 ? (
                      <Notice
                        kind="warning"
                        message={
                          zh
                            ? `故障自愈已摘流隔离 Pod：${isolatedPods.join(", ")}`
                            : `Fault healing isolated pod(s): ${isolatedPods.join(", ")}`
                        }
                      />
                    ) : null}

                    <DetailGrid columns={4}>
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
                      <DetailItem
                        label={zh ? "总 GPU 算力" : "Total GPUs"}
                        value={totalGPUs > 0 ? `${totalGPUs} GPU` : "—"}
                        mono
                      />
                    </DetailGrid>

                    {endpoints.length > 0 ? (
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-xs font-medium text-muted-foreground">
                          {zh ? "内部/暴露端点：" : "Endpoints:"}
                        </span>
                        {endpoints.map((ep, idx) => (
                          <Pill
                            key={`${ep.name ?? idx}`}
                            label={`${ep.name || ep.role || "svc"}: ${ep.url || `:${ep.port ?? ""}`}`}
                            tone="live"
                          />
                        ))}
                      </div>
                    ) : null}

                    {statusRoles.length > 0 ? (
                      <DataTable>
                        <Table>
                          <TableHeader>
                            <TableRow className="hover:bg-transparent">
                              <TableHead>{zh ? "角色" : "Role"}</TableHead>
                              <TableHead>{zh ? "底层工作负载" : "Workload"}</TableHead>
                              <TableHead>{zh ? "就绪 / 期望" : "Ready / Desired"}</TableHead>
                              <TableHead>GPUs</TableHead>
                              <TableHead className="text-right">{t("common.actions")}</TableHead>
                            </TableRow>
                          </TableHeader>
                          <TableBody>
                            {statusRoles.map((r, idx) => (
                              <TableRow key={r.name || `ir-${idx}`}>
                                <TableCell className="font-mono text-xs font-semibold">
                                  <span>{r.name || "serving"}</span>
                                  {r.ingress ? (
                                    <Badge variant="info" className="ml-1.5 h-4 px-1 text-[10px]">
                                      ingress
                                    </Badge>
                                  ) : null}
                                </TableCell>
                                <TableCell className="font-mono text-xs text-muted-foreground">
                                  {r.workloadKind || "Deployment"}
                                  {r.groupSize && r.groupSize > 1 ? ` (group=${r.groupSize})` : ""}
                                </TableCell>
                                <TableCell className="font-mono text-xs">
                                  {r.readyReplicas ?? 0} / {r.desiredReplicas ?? 0}
                                </TableCell>
                                <TableCell className="font-mono text-xs text-muted-foreground">
                                  {r.gpus ? `${r.gpus}× ${r.gpuType || "GPU"}` : "—"}
                                </TableCell>
                                <TableCell className="text-right">
                                  <div className="inline-flex items-center gap-2">
                                    {ns ? (
                                      <button
                                        type="button"
                                        className="ve-link-action"
                                        onClick={() => {
                                          setPodTarget({ role: r.name || undefined });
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
                                          setPodTarget({ role: r.name || undefined });
                                          setTab("exec");
                                        }}
                                      >
                                        Exec
                                      </button>
                                    ) : null}
                                  </div>
                                </TableCell>
                              </TableRow>
                            ))}
                          </TableBody>
                        </Table>
                      </DataTable>
                    ) : null}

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
                            ? "提示：该地址为集群内 EPP / Service 端点，可在集群内 DevBox 访问，或配置 spec.expose 通过 Gateway API HTTPRoute 对外暴露。"
                            : "Note: this is a cluster-internal EPP/Service endpoint; invoke from a DevBox or configure spec.expose for Gateway API HTTPRoute access."}
                        </span>
                      ) : null}
                    </div>
                  </div>
                </PageSection>
              );
            })() : null}

            {def.id === "fileservers" ? (() => {
              const execMode = String(
                getPath(obj, "status.executionMode") ?? getPath(obj, "spec.executionMode") ?? "Auto",
              );
              const authMode = String(getPath(obj, "spec.authMode") ?? "Basic");
              const url = String(getPath(obj, "status.url") ?? "");
              const servedVols = Array.isArray(getPath(obj, "status.volumes"))
                ? (getPath(obj, "status.volumes") as unknown[]).map(String).filter(Boolean)
                : [];
              const skipped = Array.isArray(getPath(obj, "status.skippedVolumes"))
                ? (getPath(obj, "status.skippedVolumes") as Array<{ name?: string; reason?: string }>)
                : [];
              return (
                <PageSection title={zh ? "文件服务运行面与挂载状态 (FileServer)" : "FileServer Runtime & Mounts"}>
                  <div className="flex flex-col gap-3">
                    {skipped.length > 0 ? (
                      <Notice
                        kind="warning"
                        message={
                          zh
                            ? `部分声明的卷被跳过：${skipped.map((s) => `${s.name ?? "?"} (${s.reason ?? "?"})`).join(", ")}`
                            : `Skipped volume(s): ${skipped.map((s) => `${s.name ?? "?"} (${s.reason ?? "?"})`).join(", ")}`
                        }
                      />
                    ) : null}
                    <DetailGrid columns={3}>
                      <DetailItem label={zh ? "数据面执行模式" : "Execution Mode"} value={execMode} mono />
                      <DetailItem label={zh ? "认证方式" : "Auth Mode"} value={authMode} mono />
                      <DetailItem label={zh ? "服务地址" : "URL"} value={url || "—"} mono />
                    </DetailGrid>
                    {servedVols.length > 0 ? (
                      <DetailBlock label={zh ? "当前提供服务的卷路径 (status.volumes)" : "Served Volumes"}>
                        <div className="flex flex-wrap items-center gap-1.5">
                          {servedVols.map((v) => (
                            <Pill key={v} label={`/${v}/`} tone="ready" />
                          ))}
                        </div>
                      </DetailBlock>
                    ) : null}
                  </div>
                </PageSection>
              );
            })() : null}

            {def.id === "persistentvolumeclaims" && pvcState ? (
              <PageSection title={zh ? "存储卷容量与扩容状态" : "Volume Capacity & Expansion"}>
                <div className="flex flex-col gap-3">
                  {pvcState.isResizing ? (
                    <Notice
                      kind="info"
                      message={
                        zh
                          ? "底层存储卷正在扩容中，完成后实际生效容量将自动更新。"
                          : "Underlying volume expansion is in progress; actual capacity will update once complete."
                      }
                    />
                  ) : null}
                  {pvcState.isFileSystemResizePending ? (
                    <Notice
                      kind="warning"
                      message={
                        zh
                          ? "底层存储卷已扩容完成，等待节点完成文件系统扩展。若该卷当前被开发机或工作负载挂载，可能需要重启对应负载使新容量生效。"
                          : "Volume expanded at storage layer; waiting for filesystem resize on the node. Restarting attached workloads may be required for some CSI drivers."
                      }
                    />
                  ) : null}
                  <DetailGrid columns={4}>
                    <DetailItem
                      label={zh ? "实际生效容量" : "Actual Capacity"}
                      value={pvcState.capacity || "—"}
                      mono
                    />
                    <DetailItem
                      label={zh ? "请求容量" : "Requested Size"}
                      value={
                        <span className="inline-flex items-center gap-1.5">
                          <span>{pvcState.requested || "—"}</span>
                          {pvcState.isPendingApply ? (
                            <Badge variant="info" className="font-sans text-[10px]">
                              {zh ? "扩容同步中" : "Resizing"}
                            </Badge>
                          ) : null}
                        </span>
                      }
                      mono
                    />
                    <DetailItem
                      label={zh ? "访问模式" : "Access Mode"}
                      value={formatPvcAccessMode(getPath(obj, "spec.accessModes"), locale)}
                    />
                    <DetailItem
                      label={zh ? "存储类与扩容支持" : "StorageClass & Expansion"}
                      value={
                        <span className="inline-flex flex-wrap items-center gap-1.5">
                          <span>{pvcState.storageClassName || "default"}</span>
                          {pvcState.allowVolumeExpansion === true ? (
                            <Pill label={zh ? "支持扩容" : "Expandable"} tone="ready" />
                          ) : pvcState.allowVolumeExpansion === false ? (
                            <Pill label={zh ? "不支持扩容" : "Fixed Size"} tone="degraded" />
                          ) : null}
                        </span>
                      }
                      mono
                    />
                  </DetailGrid>
                </div>
              </PageSection>
            ) : null}

            {def.id === "persistentvolumeclaims" && ns ? (
              <PageSection
                title={zh ? "关联工作负载 / 挂载引用" : "Mounted Workloads"}
                actions={
                  <Badge variant="secondary" className="font-mono text-[11px]">
                    {pvcConsumersAsync.pending
                      ? zh
                        ? "检测中…"
                        : "Checking…"
                      : zh
                        ? `${pvcConsumers.length} 个关联负载`
                        : `${pvcConsumers.length} consumer(s)`}
                  </Badge>
                }
                noPadding={pvcConsumers.length > 0}
              >
                {pvcConsumers.length > 0 ? (
                  <DataTable className="rounded-none border-0 shadow-none">
                    <Table>
                      <TableHeader>
                        <TableRow className="hover:bg-transparent">
                          <TableHead>{zh ? "工作负载" : "Workload"}</TableHead>
                          <TableHead>{zh ? "类型" : "Kind"}</TableHead>
                          <TableHead>{t("common.status")}</TableHead>
                          <TableHead>{zh ? "挂载路径与模式" : "Mount Path & Mode"}</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {pvcConsumers.map((c) => (
                          <TableRow key={`${c.resourceId}/${c.name}/${c.mountPath ?? ""}`}>
                            <TableCell>
                              <button
                                type="button"
                                className="ve-table-link font-mono text-xs font-medium"
                                onClick={() =>
                                  navigate({
                                    view: "resource",
                                    tab: c.resourceId,
                                    workspace: c.namespace || ns,
                                    inspect: c.name,
                                    ...(cluster ? { cluster } : {}),
                                  })
                                }
                              >
                                {c.name}
                              </button>
                            </TableCell>
                            <TableCell>
                              <Badge variant="outline" className="font-mono text-[11px]">
                                {c.kind}
                              </Badge>
                            </TableCell>
                            <TableCell>
                              {c.phase ? (
                                <StatusBadge phase={c.phase} />
                              ) : (
                                <span className="text-muted-foreground">—</span>
                              )}
                            </TableCell>
                            <TableCell className="font-mono text-xs">
                              <span className="inline-flex flex-wrap items-center gap-1.5">
                                <span>{c.mountPath || "—"}</span>
                                {c.readOnly ? (
                                  <Badge variant="secondary" className="font-sans text-[10px]">
                                    RO
                                  </Badge>
                                ) : null}
                                {c.note ? (
                                  <Badge variant="outline" className="font-mono text-[10px]">
                                    {c.note}
                                  </Badge>
                                ) : null}
                              </span>
                            </TableCell>
                          </TableRow>
                        ))}
                      </TableBody>
                    </Table>
                  </DataTable>
                ) : (
                  <p className="text-xs text-muted-foreground">
                    {pvcConsumersAsync.pending
                      ? zh
                        ? "正在扫描同工作空间的开发机、训练任务、推理服务与文件服务挂载记录…"
                        : "Scanning workloads in this workspace for volume references…"
                      : zh
                        ? "当前命名空间暂无开发机、训练任务、推理部署或文件服务挂载此存储卷。"
                        : "No DevBox, TrainTask, InferenceDeployment, or FileServer in this workspace references this volume."}
                  </p>
                )}
              </PageSection>
            ) : null}

            <PageSection
              title={zh ? "基本信息" : "Basic Information"}
              actions={
                <div className="flex items-center gap-1.5">
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => setShowRawJson(true)}
                  >
                    <Code2Icon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{zh ? "查看 JSON" : "View JSON"}</span>
                  </Button>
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
                </div>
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
        ) : (
          <PageSection>
            <ExecPanel
              kind={def.id}
              name={name}
              workspace={ns}
              initialTarget={podTarget}
            />
          </PageSection>
        )}
      </PageBody>

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title={zh ? `确认删除 ${resTitle}` : `Delete ${def.kind}`}
        description={
          def.id === "persistentvolumeclaims" ? (
            <div className="flex flex-col gap-2">
              {pvcConsumers.length > 0 ? (
                <div className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {zh
                    ? `警告：该存储卷当前仍被 ${pvcConsumers.length} 个工作负载挂载（${pvcConsumers
                        .slice(0, 4)
                        .map((c) => `${c.name} [${c.kind}]`)
                        .join("、")}${pvcConsumers.length > 4 ? " 等" : ""}）。直接删除会导致 PVC 卡在 Terminating 状态，直到关联负载停止或解绑。`
                    : `Warning: This PVC is still referenced by ${pvcConsumers.length} workload(s) (${pvcConsumers
                        .slice(0, 4)
                        .map((c) => `${c.name} [${c.kind}]`)
                        .join(", ")}${pvcConsumers.length > 4 ? ", …" : ""}). Deleting now will leave it Terminating until those workloads stop or detach.`}
                </div>
              ) : null}
              <span>
                {volumeTrashEnabled
                  ? zh
                    ? `确定删除持久卷「${name}」？集群已启用回收站，删除后数据卷将暂存至「回收站」并在过期前可一键恢复。`
                    : `Delete PVC "${name}"? Volume trash is enabled—the backing volume will move to the Recycle Bin and can be restored before expiration.`
                  : zh
                    ? `确定删除持久卷「${name}」？此操作不可撤销。`
                    : `Are you sure you want to delete PVC "${name}"? This action cannot be undone.`}
              </span>
            </div>
          ) : zh ? (
            `确定删除「${name}」？此操作不可撤销。`
          ) : (
            `Are you sure you want to delete "${name}"? This action cannot be undone.`
          )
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
        open={confirmExpand}
        onOpenChange={setConfirmExpand}
        title={zh ? `确认扩容持久卷 ${name}` : `Expand PersistentVolumeClaim ${name}`}
        description={
          pvcState && pvcExpandValidation?.ok
            ? zh
              ? `确定将持久卷「${name}」从 ${pvcState.effectiveCurrent || "—"} 扩容至 ${pvcExpandValidation.targetQuantity}（+${pvcExpandValidation.deltaLabel}）？此操作不可缩容，并会立即占用工作空间存储配额。`
              : `Expand PVC "${name}" from ${pvcState.effectiveCurrent || "—"} to ${pvcExpandValidation.targetQuantity} (+${pvcExpandValidation.deltaLabel})? This cannot be reversed (shrinking is unsupported) and counts against workspace storage quota.`
            : undefined
        }
        cancelLabel={t("common.cancel")}
        confirmLabel={mergePatch.pending ? t("drawer.submitting") : zh ? "确认扩容" : "Expand"}
        pending={mergePatch.pending}
        onConfirm={() => {
          if (!pvcExpandValidation?.ok) return;
          const target = pvcExpandValidation.targetQuantity;
          mergePatch.run(`expand ${name}`, {
            patch: { spec: { resources: { requests: { storage: target } } } },
            toastMsg: zh
              ? `已提交扩容请求：${name} → ${target}`
              : `Requested expansion: ${name} → ${target}`,
          });
        }}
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

      <ControlledSheet
        open={showRawJson}
        onClose={() => setShowRawJson(false)}
        wide
        ariaLabel={zh ? `${name} JSON 详情` : `${name} JSON`}
      >
        <SheetHeader>
          <div className="min-w-0">
            <SheetTitle className="truncate font-mono">{name}</SheetTitle>
            <SheetDescription>
              {resTitle}
              {ns ? ` · ${ns}` : ` · ${t("cluster.scopeCluster")}`}
              {cluster ? ` · ${cluster}` : ""}
            </SheetDescription>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                void copyText(JSON.stringify(obj, null, 2), zh ? "已复制完整 JSON" : "Copied full JSON")
              }
            >
              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{t("drawer.copyJson")}</span>
            </Button>
            <SheetCloseButton label={t("common.close")} />
          </div>
        </SheetHeader>
        <SheetBody className="p-4">
          <pre className="m-0 min-h-0 flex-1 overflow-auto rounded-md border border-border bg-muted/50 p-4 font-mono text-xs leading-relaxed whitespace-pre text-foreground">
            {showRawJson ? JSON.stringify(obj, null, 2) : ""}
          </pre>
        </SheetBody>
        <SheetFooter>
          <Button variant="outline" size="sm" onClick={() => setShowRawJson(false)}>
            {t("common.close")}
          </Button>
        </SheetFooter>
      </ControlledSheet>
      {def.id === "persistentvolumeclaims" && ns && fileSessionEnabled ? (
        <PvcFileBrowserSheet
          open={showFileBrowser}
          onClose={() => setShowFileBrowser(false)}
          namespace={ns}
          pvcName={name}
          readOnly={readOnly}
          canManageFileServer={canManageFileServer}
        />
      ) : null}
    </Page>
  );
}
