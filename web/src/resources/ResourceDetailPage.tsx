import { useEffect, useState } from "react";
import {
  ChevronLeftIcon,
  CopyIcon,
  FolderOpenIcon,
  PlayIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SquareIcon,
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
  getPath,
  metaOf,
  phaseOf,
  poolMetrics,
  stripServerFields,
  type ResourceDef,
} from "./definitions";
import { DiagnosePanel, ExecPanel, LogsPanel } from "./InspectDrawer";

export type DetailTab = "overview" | "diagnose" | "logs" | "exec" | "edit";

export { stripServerFields };

export function ResourceDetailPage({
  def,
  object: initialObject,
  initialTab = "overview",
  workspace,
  cluster,
  readOnly = false,
  fileSessionEnabled = true,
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
  const [commitRepo, setCommitRepo] = useState("");
  const [commitTags, setCommitTags] = useState("latest");
  const [commitConsistency, setCommitConsistency] = useState<"Sync" | "Freeze" | "OfflineOnly">("Sync");
  const [commitCompression, setCommitCompression] = useState<"zstd" | "gzip" | "zstd:chunked">("zstd");
  const [commitRebase, setCommitRebase] = useState(false);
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

  const live = useAsync(
    () => getKind(def.id, name, ns || undefined, cluster),
    [def.id, name, ns, cluster],
  );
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
    if (def.id === "inferenceservices") {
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
      live.reload();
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
      live.reload();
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
      live.reload();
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
  const cliCommand = `kpctl get ${def.id} ${name}${ns ? ` -w ${ns}` : ""}`;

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
    def.id === "inferenceservices" &&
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
            {!readOnly && (def.id === "devboxes" || def.id === "inferenceservices") ? (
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

            {!readOnly && def.id === "inferenceservices" ? (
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

            {!readOnly && (def.id === "sshaccesspolicies" || def.id === "sshroutes") ? (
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

            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                void copyText(cliCommand, zh ? "已复制 kpctl 命令" : "Copied kpctl command")
              }
              title={cliCommand}
            >
              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>CLI</span>
            </Button>
            <Button
              variant="outline"
              size="icon-sm"
              onClick={() => live.reload()}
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
                            setCommitCompression(ev.target.value as "zstd" | "gzip" | "zstd:chunked")
                          }
                        >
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

            {showScaleForm && !readOnly && def.id === "inferenceservices" ? (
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
                  {fileSession.url ? (
                    <Button
                      variant="outline"
                      size="sm"
                      onClick={() => void copyText(fileSession.url!, zh ? "已复制文件服务 URL" : "Copied URL")}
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
            <DiagnosePanel kind={def.id} name={name} workspace={ns} />
          </PageSection>
        ) : tab === "logs" ? (
          <PageSection>
            <LogsPanel kind={def.id} name={name} workspace={ns} cluster={cluster} />
          </PageSection>
        ) : tab === "exec" ? (
          <PageSection>
            <ExecPanel kind={def.id} name={name} workspace={ns} />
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
