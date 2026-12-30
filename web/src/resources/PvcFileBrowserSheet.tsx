/**
 * Embedded PVC File Browser side drawer backed by kubeport's `:file-session`
 * endpoint and the namespace `FileServer/default` data plane (HTTP+JSON / WebDAV).
 *
 * Handles missing `FileServer/default` gracefully (with one-click provisioning
 * for workspace/platform admins), adapts auth tokens for `Kubernetes` vs
 * `External` authMode, detects unmounted RWO PVCs, and falls back cleanly to
 * ready-to-copy `curl` / `kubectl ffs` commands when direct browser access is
 * blocked by CORS or cluster-internal DNS.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ChevronRightIcon,
  CopyIcon,
  DownloadIcon,
  EyeIcon,
  FileTextIcon,
  FolderIcon,
  FolderPlusIcon,
  PlusIcon,
  RefreshCwIcon,
  TerminalIcon,
  Trash2Icon,
  UploadIcon,
  XIcon,
} from "lucide-react";
import {
  createKind,
  describe as describeApiError,
  openVolumeFileSession,
  storedKey,
  type FileSessionResult,
} from "../api";
import { useI18n } from "../i18n";
import { formatBytesCompact } from "../mlPrefs";
import { navigate } from "../router";
import { copyText, notify } from "../toast";
import { Notice, Pill, timeAgo } from "../ui";
import { ConfirmDialog } from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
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
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import {
  FileBrowserError,
  MAX_PREVIEW_BYTES,
  buildFileSessionCommands,
  createRemoteDirectory,
  deleteRemoteEntry,
  downloadRemoteFile,
  isTextPreviewable,
  listRemoteDirectory,
  previewRemoteTextFile,
  resolveBrowserFileServerUrl,
  resolveFileSessionToken,
  resolvePvcMountPath,
  uploadRemoteFile,
  type FileEntry,
} from "./pvcFileBrowser";

interface SessionErrorState {
  notFound: boolean;
  message: string;
  hint?: string;
}

function formatErr(err: unknown): string {
  const info = describeApiError(err);
  return info.hint ? `${info.message} (${info.hint})` : info.message;
}

export function PvcFileBrowserSheet({
  open,
  onClose,
  namespace,
  pvcName,
  readOnly,
  canManageFileServer = false,
}: {
  open: boolean;
  onClose: () => void;
  namespace: string;
  pvcName: string;
  readOnly: boolean;
  canManageFileServer?: boolean;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";

  const [scope, setScope] = useState<"files:ro" | "files:rw">(() =>
    readOnly ? "files:ro" : "files:rw",
  );
  const [session, setSession] = useState<FileSessionResult | null>(null);
  const [sessionPending, setSessionPending] = useState(false);
  const [sessionError, setSessionError] = useState<SessionErrorState | null>(null);
  const [initAuthMode, setInitAuthMode] = useState<"Kubernetes" | "External" | "Basic">(
    "Kubernetes",
  );
  const [provisioning, setProvisioning] = useState(false);

  const [segments, setSegments] = useState<string[]>([]);
  const [mountedAtRoot, setMountedAtRoot] = useState(false);
  const [entries, setEntries] = useState<FileEntry[]>([]);
  const [listPending, setListPending] = useState(false);
  const [listError, setListError] = useState<{ message: string; isCors: boolean; isWaking?: boolean } | null>(null);

  const [showCli, setShowCli] = useState(false);
  const [cliTab, setCliTab] = useState<"ffs" | "upload" | "download" | "list">("ffs");
  const [showMkdir, setShowMkdir] = useState(false);
  const [newFolderName, setNewFolderName] = useState("");
  const [mutating, setMutating] = useState(false);
  const [dragOver, setDragOver] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<FileEntry | null>(null);
  const [preview, setPreview] = useState<{
    name: string;
    content: string;
    truncated: boolean;
    pending: boolean;
    error?: string;
  } | null>(null);

  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const effectiveScope: "files:ro" | "files:rw" = readOnly ? "files:ro" : scope;
  const canWrite = effectiveScope === "files:rw" && !readOnly;

  const rootSegments = useMemo(
    () =>
      mountedAtRoot
        ? []
        : resolvePvcMountPath(session, pvcName)
            .split("/")
            .filter(Boolean),
    [session, pvcName, mountedAtRoot],
  );

  const resolvedAuth = useMemo(
    () =>
      session
        ? resolveFileSessionToken(session, storedKey())
        : { token: "", tokenSource: "sts" as const },
    [session],
  );

  const browserBaseUrl = useMemo(
    () => (session?.url ? resolveBrowserFileServerUrl(session.url) : ""),
    [session?.url],
  );

  const loadDirectory = useCallback(
    async (
      sess: FileSessionResult,
      targetSegs: string[],
      opts?: { allowRootFallback?: boolean },
    ) => {
      const baseUrl = resolveBrowserFileServerUrl(sess.url ?? "");
      const auth = resolveFileSessionToken(sess, storedKey());
      if (!baseUrl) {
        setEntries([]);
        setListError({
          message: zh
            ? `文件服务正在初始化或唤醒中（当前阶段：${sess.fileServerPhase || "Pending"}），请稍候几秒点击刷新重试。`
            : `FileServer is provisioning or waking up (phase: ${sess.fileServerPhase || "Pending"}); refresh in a moment.`,
          isCors: false,
          isWaking: true,
        });
        return;
      }
      if (auth.tokenSource === "basic") {
        setEntries([]);
        setListError({
          message: zh
            ? "当前空间 FileServer/default 使用 Basic 密码认证模式，浏览器无法直接使用 Bearer 令牌访问。建议将 FileServer authMode 切换为 Kubernetes 或 External，或使用下方命令行访问。"
            : "FileServer/default is configured with Basic auth; switch authMode to Kubernetes or External for browser access, or use CLI below.",
          isCors: false,
        });
        setShowCli(true);
        return;
      }
      setListPending(true);
      setListError(null);
      try {
        const items = await listRemoteDirectory(baseUrl, auth.token, targetSegs);
        setEntries(items);
      } catch (err) {
        // When fileserver has `mountAtRoot: true` and serves a single volume,
        // `/<pvcName>/` returns 404 while `/` serves that PVC directly.
        if (
          opts?.allowRootFallback &&
          targetSegs.length > 0 &&
          (sess.mounts?.length ?? 0) <= 1 &&
          err instanceof FileBrowserError &&
          err.status === 404
        ) {
          try {
            const rootItems = await listRemoteDirectory(baseUrl, auth.token, []);
            setMountedAtRoot(true);
            setSegments([]);
            setEntries(rootItems);
            return;
          } catch (rootErr) {
            err = rootErr;
          }
        }
        if (err instanceof FileBrowserError && err.isBackendStarting) {
          setEntries([]);
          setListError({
            message: zh
              ? `文件服务正在按需启动后端 Pod（约需 ${err.retryAfterSeconds ?? 5} 秒），请稍候点击刷新重试。`
              : `FileServer backend pod is starting (~${err.retryAfterSeconds ?? 5}s); click Refresh in a moment.`,
            isCors: false,
            isWaking: true,
          });
          return;
        }
        const isCors = err instanceof FileBrowserError ? err.isNetworkOrCors : true;
        const msg = formatErr(err);
        setEntries([]);
        setListError({ message: msg, isCors });
        setShowCli(true);
      } finally {
        setListPending(false);
      }
    },
    [zh],
  );

  const startSession = useCallback(
    async (requestedScope: "files:ro" | "files:rw") => {
      if (!namespace) return;
      setSessionPending(true);
      setSessionError(null);
      setListError(null);
      setPreview(null);
      setMountedAtRoot(false);
      try {
        const res = await openVolumeFileSession(namespace, requestedScope);
        setSession(res);
        const initSegs = resolvePvcMountPath(res, pvcName).split("/").filter(Boolean);
        setSegments(initSegs);
        await loadDirectory(res, initSegs, { allowRootFallback: true });
      } catch (err) {
        const info = describeApiError(err);
        const rawStatus =
          err && typeof err === "object" && "status" in err
            ? Number((err as { status?: unknown }).status)
            : 0;
        const notFound =
          rawStatus === 404 ||
          info.code === "NOT_FOUND" ||
          /not found/i.test(info.message);
        setSession(null);
        setSessionError({
          notFound,
          message: info.message,
          hint: info.hint,
        });
      } finally {
        setSessionPending(false);
      }
    },
    [namespace, pvcName, loadDirectory],
  );

  useEffect(() => {
    if (!open) return;
    void startSession(effectiveScope);
  }, [open, effectiveScope, startSession]);

  const handleProvisionFileServer = async () => {
    if (!namespace || !canManageFileServer) return;
    setProvisioning(true);
    try {
      await createKind(
        "fileservers",
        {
          name: "default",
          authMode: initAuthMode,
          idleTimeout: "30m",
        },
        namespace,
      );
      notify(
        zh
          ? `已在工作空间 ${namespace} 创建 FileServer/default（${initAuthMode} 认证）`
          : `Created FileServer/default in ${namespace} (${initAuthMode} auth)`,
        "success",
      );
      await startSession(effectiveScope);
    } catch (err) {
      const info = describeApiError(err);
      notify(
        zh ? `创建文件服务失败：${info.message}` : `Failed to create FileServer: ${info.message}`,
        "error",
      );
    } finally {
      setProvisioning(false);
    }
  };

  const navigateTo = (nextSegs: string[]) => {
    setPreview(null);
    setSegments(nextSegs);
    if (session) {
      void loadDirectory(session, nextSegs);
    }
  };

  const handleUploadFiles = async (files: FileList | File[]) => {
    if (!browserBaseUrl || !canWrite) return;
    const list = Array.from(files);
    if (list.length === 0) return;
    setMutating(true);
    let okCount = 0;
    try {
      for (const f of list) {
        await uploadRemoteFile(browserBaseUrl, resolvedAuth.token, segments, f);
        okCount += 1;
      }
      notify(
        zh ? `已上传 ${okCount} 个文件` : `Uploaded ${okCount} file(s)`,
        "success",
      );
      if (session) await loadDirectory(session, segments);
    } catch (err) {
      notify(
        zh ? `上传失败：${formatErr(err)}` : `Upload failed: ${formatErr(err)}`,
        "error",
      );
    } finally {
      setMutating(false);
      if (fileInputRef.current) fileInputRef.current.value = "";
    }
  };

  const handleCreateFolder = async () => {
    if (!browserBaseUrl || !canWrite || !newFolderName.trim()) return;
    setMutating(true);
    try {
      await createRemoteDirectory(browserBaseUrl, resolvedAuth.token, segments, newFolderName.trim());
      notify(
        zh ? `已新建文件夹：${newFolderName.trim()}` : `Created folder: ${newFolderName.trim()}`,
        "success",
      );
      setNewFolderName("");
      setShowMkdir(false);
      if (session) await loadDirectory(session, segments);
    } catch (err) {
      notify(
        zh ? `新建文件夹失败：${formatErr(err)}` : `Failed to create folder: ${formatErr(err)}`,
        "error",
      );
    } finally {
      setMutating(false);
    }
  };

  const handleDelete = async (entry: FileEntry) => {
    if (!browserBaseUrl || !canWrite) return;
    setMutating(true);
    try {
      await deleteRemoteEntry(browserBaseUrl, resolvedAuth.token, segments, entry);
      notify(zh ? `已删除：${entry.name}` : `Deleted: ${entry.name}`, "success");
      setDeleteTarget(null);
      if (preview?.name === entry.name) setPreview(null);
      if (session) await loadDirectory(session, segments);
    } catch (err) {
      notify(
        zh ? `删除失败：${formatErr(err)}` : `Delete failed: ${formatErr(err)}`,
        "error",
      );
    } finally {
      setMutating(false);
    }
  };

  const handleDownload = async (entry: FileEntry) => {
    if (!browserBaseUrl) return;
    try {
      await downloadRemoteFile(browserBaseUrl, resolvedAuth.token, segments, entry.name);
    } catch (err) {
      notify(
        zh ? `下载失败：${formatErr(err)}` : `Download failed: ${formatErr(err)}`,
        "error",
      );
    }
  };

  const handlePreview = async (entry: FileEntry) => {
    if (!browserBaseUrl) return;
    setPreview({ name: entry.name, content: "", truncated: false, pending: true });
    try {
      const res = await previewRemoteTextFile(browserBaseUrl, resolvedAuth.token, segments, entry.name);
      setPreview({
        name: entry.name,
        content: res.content,
        truncated: res.truncated,
        pending: false,
      });
    } catch (err) {
      setPreview({
        name: entry.name,
        content: "",
        truncated: false,
        pending: false,
        error: formatErr(err),
      });
    }
  };

  const commands = useMemo(
    () =>
      session
        ? buildFileSessionCommands(session, pvcName, namespace, segments, storedKey(), mountedAtRoot)
        : null,
    [session, pvcName, namespace, segments, mountedAtRoot],
  );

  const activeSnippet = commands
    ? cliTab === "ffs"
      ? commands.kubectlFfs
      : cliTab === "upload"
        ? commands.curlUpload
        : cliTab === "download"
          ? commands.curlDownload
          : commands.curlList
    : "";

  const mounts = session?.mounts ?? [];
  const matchedMount = mounts.find((m) => (m.claimName || m.claim || m.name) === pvcName);
  const pvcNotMounted = Boolean(session && mounts.length > 0 && !matchedMount);
  const effectiveCanWrite = canWrite && !matchedMount?.readOnly && resolvedAuth.tokenSource !== "basic";

  return (
    <>
      <ControlledSheet
        open={open}
        onClose={onClose}
        wide
        ariaLabel={zh ? `文件浏览：${pvcName}` : `File Browser: ${pvcName}`}
      >
        <SheetHeader>
          <div className="min-w-0">
            <SheetTitle className="flex items-center gap-2 font-mono">
              <span className="truncate">{pvcName}</span>
              {session ? (
                <Badge variant={effectiveCanWrite ? "secondary" : "outline"} className="font-sans text-[10px]">
                  {effectiveCanWrite
                    ? zh
                      ? "读写模式"
                      : "Read/Write"
                    : zh
                      ? "只读模式"
                      : "Read-Only"}
                </Badge>
              ) : null}
            </SheetTitle>
            <SheetDescription>
              {namespace}
              {session?.fileServerPhase ? ` · FileServer ${session.fileServerPhase}` : ""}
              {session?.authMode ? ` · ${session.authMode}` : ""}
              {session?.expiresAt
                ? zh
                  ? ` · 令牌有效期至 ${new Date(session.expiresAt).toLocaleTimeString()}`
                  : ` · expires ${new Date(session.expiresAt).toLocaleTimeString()}`
                : ""}
            </SheetDescription>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {session && !readOnly ? (
              <div className="inline-flex rounded-md border border-border p-0.5 text-xs">
                {(
                  [
                    ["files:ro", zh ? "只读" : "RO"],
                    ["files:rw", zh ? "读写" : "RW"],
                  ] as const
                ).map(([s, label]) => (
                  <button
                    key={s}
                    type="button"
                    disabled={sessionPending}
                    onClick={() => setScope(s)}
                    className={`cursor-pointer rounded px-2 py-1 text-[11px] font-medium transition-colors ${
                      effectiveScope === s
                        ? "bg-primary text-primary-foreground"
                        : "text-muted-foreground hover:text-foreground"
                    }`.trim()}
                  >
                    {label}
                  </button>
                ))}
              </div>
            ) : null}
            {session ? (
              <Button
                variant={showCli ? "secondary" : "outline"}
                size="sm"
                onClick={() => setShowCli((v) => !v)}
              >
                <TerminalIcon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>CLI / cURL</span>
              </Button>
            ) : null}
            <SheetCloseButton label={t("common.close")} />
          </div>
        </SheetHeader>

        <SheetBody className="gap-3 p-4">
          {sessionError?.notFound ? (
            <div className="flex flex-col gap-4 rounded-xl border border-border bg-muted/25 p-5">
              <div className="flex flex-col gap-1.5">
                <h3 className="text-sm font-semibold text-foreground">
                  {zh
                    ? `工作空间「${namespace}」尚未启用文件服务 (FileServer/default)`
                    : `FileServer/default is not provisioned in workspace "${namespace}"`}
                </h3>
                <p className="text-xs leading-relaxed text-muted-foreground">
                  {zh
                    ? "文件浏览依赖当前工作空间内名为 default 的 FileServer 资源。启用后会自动挂载空间内的 RWX 共享持久卷，并在闲置 30 分钟后自动休眠以节省资源。"
                    : "File browsing requires a FileServer named \"default\" in this workspace. It automatically serves RWX volumes and sleeps when idle."}
                </p>
              </div>

              {canManageFileServer ? (
                <div className="flex flex-col gap-3 rounded-lg border border-border bg-background p-3.5">
                  <div className="flex flex-wrap items-end gap-3">
                    <div className="flex flex-col gap-1.5">
                      <label htmlFor="fs-init-auth" className="text-xs font-medium text-foreground">
                        {zh ? "认证方式 (authMode)" : "Auth Mode"}
                      </label>
                      <NativeSelect
                        id="fs-init-auth"
                        className="w-[180px]"
                        value={initAuthMode}
                        onChange={(ev) =>
                          setInitAuthMode(ev.target.value as "Kubernetes" | "External" | "Basic")
                        }
                      >
                        <option value="Kubernetes">Kubernetes（推荐）</option>
                        <option value="External">External (STS)</option>
                        <option value="Basic">Basic</option>
                      </NativeSelect>
                    </div>
                    <Button
                      disabled={provisioning}
                      onClick={() => void handleProvisionFileServer()}
                    >
                      <PlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>
                        {provisioning
                          ? zh
                            ? "正在创建…"
                            : "Creating…"
                          : zh
                            ? "一键创建并启用文件服务"
                            : "Provision FileServer/default"}
                      </span>
                    </Button>
                    <Button
                      variant="outline"
                      onClick={() => {
                        onClose();
                        navigate({
                          view: "resource",
                          tab: "fileservers",
                          workspace: namespace,
                          action: "create",
                        });
                      }}
                    >
                      {zh ? "前往高级配置" : "Advanced Setup"}
                    </Button>
                  </div>
                  <p className="text-[11px] text-muted-foreground">
                    {initAuthMode === "Kubernetes"
                      ? zh
                        ? "Kubernetes 认证直接复用当前登录令牌（TokenReview + RBAC），开箱即用，无需额外部署外部鉴权服务。"
                        : "Kubernetes auth verifies the caller's Bearer token directly via TokenReview + SubjectAccessReview."
                      : initAuthMode === "External"
                        ? zh
                          ? "External 认证使用网关签发的短期 STS 令牌，需要集群 fileserver-config 中已配置 externalAuth.verifyURL。"
                          : "External auth validates STS JWTs through externalAuth.verifyURL configured in fileserver-config."
                        : zh
                          ? "Basic 认证使用自动生成的用户名密码 Secret，仅适用于命令行或外部客户端。"
                          : "Basic auth uses a generated credentials Secret (not suited for token-based browser access)."}
                  </p>
                </div>
              ) : (
                <Notice
                  kind="info"
                  message={
                    zh
                      ? "请联系工作空间管理员或平台管理员在「存储 → 文件服务」中创建名为 default 的 FileServer 实例，创建后即可直接浏览和上传下载文件。"
                      : "Ask a workspace or platform admin to create FileServer/default under Storage → File servers."
                  }
                />
              )}
            </div>
          ) : sessionError ? (
            <Notice
              kind="error"
              message={zh ? "无法开启文件浏览会话" : "Could not open file session"}
              hint={[sessionError.message, sessionError.hint].filter(Boolean).join(" · ")}
            />
          ) : null}

          {pvcNotMounted ? (
            <Notice
              kind="warning"
              message={
                zh
                  ? `存储卷「${pvcName}」未在 FileServer/default 的已挂载列表中（默认仅自动暴露 RWX 共享卷；RWO 卷需管理员显式配置 mounts 或通过开发机终端访问）。`
                  : `PVC "${pvcName}" is not listed in FileServer/default mounts (only RWX volumes are auto-discovered by default).`
              }
            />
          ) : null}

          {session && mounts.length > 0 ? (
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              <span className="text-muted-foreground">{zh ? "已挂载卷：" : "Mounted volumes:"}</span>
              {mounts.map((m) => {
                const mSegs = mountedAtRoot
                  ? []
                  : (m.path || `/${m.name}`).split("/").filter(Boolean);
                const active = mountedAtRoot
                  ? (m.claimName || m.claim || m.name) === pvcName
                  : segments[0] === mSegs[0];
                return (
                  <button
                    key={`${m.name}-${m.path}`}
                    type="button"
                    className={`ve-pill-btn ${active ? "active" : ""}`.trim()}
                    onClick={() => navigateTo(mSegs)}
                  >
                    <span className="font-mono">
                      {m.claimName || m.claim || m.name}
                      {m.readOnly ? " (RO)" : ""}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : null}

          {session && showCli && commands ? (
            <div className="flex flex-col gap-2 rounded-lg border border-border bg-muted/30 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-1.5">
                  {(
                    [
                      ["ffs", "kubectl ffs"],
                      ["upload", zh ? "cURL 上传" : "cURL Upload"],
                      ["download", zh ? "cURL 下载" : "cURL Download"],
                      ["list", zh ? "cURL 列目录" : "cURL List"],
                    ] as const
                  ).map(([id, label]) => (
                    <button
                      key={id}
                      type="button"
                      className={`ve-pill-btn ${cliTab === id ? "active" : ""}`.trim()}
                      onClick={() => setCliTab(id)}
                    >
                      <span>{label}</span>
                    </button>
                  ))}
                </div>
                <div className="flex items-center gap-1.5">
                  {session.url ? (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() =>
                        void copyText(commands.targetUrl, zh ? "已复制目录地址" : "Copied directory URL")
                      }
                    >
                      <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>URL</span>
                    </Button>
                  ) : null}
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      void copyText(activeSnippet, zh ? "已复制命令" : "Copied command")
                    }
                  >
                    <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>{t("common.copy")}</span>
                  </Button>
                </div>
              </div>
              <pre className="m-0 overflow-x-auto rounded bg-background/90 p-2.5 font-mono text-[11.5px] leading-relaxed text-foreground">
                {activeSnippet}
              </pre>
            </div>
          ) : null}

          {session ? (
            <>
              {/* Toolbar & breadcrumbs */}
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex min-w-0 flex-wrap items-center gap-1 font-mono text-xs">
                  {mountedAtRoot ? (
                    <>
                      {segments.length === 0 ? (
                        <span className="font-semibold text-foreground">{pvcName}</span>
                      ) : (
                        <button
                          type="button"
                          className="ve-link-action font-mono"
                          onClick={() => navigateTo([])}
                        >
                          {pvcName}
                        </button>
                      )}
                      {segments.map((seg, idx) => {
                        const isCurrent = idx === segments.length - 1;
                        const targetSegs = segments.slice(0, idx + 1);
                        return (
                          <span key={`${seg}-${idx}`} className="inline-flex items-center gap-1">
                            <ChevronRightIcon className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
                            {isCurrent ? (
                              <span className="font-semibold text-foreground">{seg}</span>
                            ) : (
                              <button
                                type="button"
                                className="ve-link-action font-mono"
                                onClick={() => navigateTo(targetSegs)}
                              >
                                {seg}
                              </button>
                            )}
                          </span>
                        );
                      })}
                    </>
                  ) : (
                    segments.map((seg, idx) => {
                      const isRoot = idx < rootSegments.length - 1;
                      const isCurrent = idx === segments.length - 1;
                      const targetSegs = segments.slice(0, idx + 1);
                      return (
                        <span key={`${seg}-${idx}`} className="inline-flex items-center gap-1">
                          {idx > 0 ? (
                            <ChevronRightIcon className="h-3 w-3 text-muted-foreground" aria-hidden="true" />
                          ) : null}
                          {isCurrent || isRoot ? (
                            <span className={isCurrent ? "font-semibold text-foreground" : "text-muted-foreground"}>
                              {seg}
                            </span>
                          ) : (
                            <button
                              type="button"
                              className="ve-link-action font-mono"
                              onClick={() => navigateTo(targetSegs)}
                            >
                              {seg}
                            </button>
                          )}
                        </span>
                      );
                    })
                  )}
                </div>

                <div className="flex flex-wrap items-center gap-1.5">
                  {effectiveCanWrite ? (
                    <>
                      <input
                        ref={fileInputRef}
                        type="file"
                        multiple
                        className="hidden"
                        onChange={(ev) => {
                          if (ev.target.files) void handleUploadFiles(ev.target.files);
                        }}
                      />
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={mutating || listPending || Boolean(listError)}
                        onClick={() => fileInputRef.current?.click()}
                      >
                        <UploadIcon className="h-3.5 w-3.5" aria-hidden="true" />
                        <span>{zh ? "上传文件" : "Upload"}</span>
                      </Button>
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={mutating || listPending || Boolean(listError)}
                        onClick={() => setShowMkdir((v) => !v)}
                      >
                        <FolderPlusIcon className="h-3.5 w-3.5" aria-hidden="true" />
                        <span>{zh ? "新建目录" : "New Folder"}</span>
                      </Button>
                    </>
                  ) : null}
                  <Button
                    variant="outline"
                    size="icon-sm"
                    disabled={listPending || sessionPending}
                    title={t("common.refresh")}
                    aria-label={t("common.refresh")}
                    onClick={() =>
                      listError?.isWaking
                        ? void startSession(effectiveScope)
                        : void loadDirectory(session, segments)
                    }
                  >
                    <RefreshCwIcon
                      className={`h-3.5 w-3.5 ${listPending || sessionPending ? "animate-spin" : ""}`.trim()}
                      aria-hidden="true"
                    />
                  </Button>
                </div>
              </div>

              {showMkdir && effectiveCanWrite ? (
                <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-muted/25 p-2.5">
                  <Input
                    className="h-8 max-w-[260px] font-mono text-xs"
                    placeholder={zh ? "输入新文件夹名称" : "New folder name"}
                    value={newFolderName}
                    onChange={(ev) => setNewFolderName(ev.target.value)}
                    onKeyDown={(ev) => {
                      if (ev.key === "Enter") void handleCreateFolder();
                    }}
                  />
                  <Button
                    size="sm"
                    disabled={mutating || !newFolderName.trim()}
                    onClick={() => void handleCreateFolder()}
                  >
                    {t("common.confirm")}
                  </Button>
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      setShowMkdir(false);
                      setNewFolderName("");
                    }}
                  >
                    {t("common.cancel")}
                  </Button>
                </div>
              ) : null}

              {listError ? (
                <Notice
                  kind={listError.isWaking ? "info" : "warning"}
                  message={
                    listError.isCors
                      ? zh
                        ? `浏览器无法直连 FileServer 地址（${session.url || ""}）`
                        : `Browser could not connect directly to FileServer (${session.url || ""})`
                      : listError.isWaking
                        ? listError.message
                        : zh
                          ? "读取目录失败"
                          : "Could not list directory"
                  }
                  hint={
                    listError.isCors
                      ? zh
                        ? `通常由于当前访问域名不在 FileServer 的 cors.allowedOrigins 白名单内、或目标使用集群内网域名/自签证书。已展开上方 CLI / cURL 命令可直接操作。原始错误：${listError.message}`
                        : `Usually caused by CORS allowedOrigins, cluster-internal DNS, or an untrusted TLS cert. Use the CLI / cURL commands above. Raw error: ${listError.message}`
                      : listError.isWaking
                        ? undefined
                        : listError.message
                  }
                />
              ) : null}

              {!listError ? (
                <div
                  onDragOver={(ev) => {
                    if (!effectiveCanWrite) return;
                    ev.preventDefault();
                    setDragOver(true);
                  }}
                  onDragLeave={() => setDragOver(false)}
                  onDrop={(ev) => {
                    ev.preventDefault();
                    setDragOver(false);
                    if (effectiveCanWrite && ev.dataTransfer.files.length > 0) {
                      void handleUploadFiles(ev.dataTransfer.files);
                    }
                  }}
                  className={`flex min-h-0 flex-1 flex-col rounded-lg border transition-colors ${
                    dragOver ? "border-primary bg-primary/5" : "border-border"
                  }`.trim()}
                >
                  <DataTable className="rounded-none border-0 shadow-none">
                    <Table>
                      <TableHeader>
                        <TableRow className="hover:bg-transparent">
                          <TableHead>{zh ? "名称" : "Name"}</TableHead>
                          <TableHead className="w-[100px]">{zh ? "大小" : "Size"}</TableHead>
                          <TableHead className="w-[120px]">{zh ? "修改时间" : "Modified"}</TableHead>
                          <TableHead className="w-[140px] text-right">{t("common.actions")}</TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {segments.length > rootSegments.length ? (
                          <TableRow>
                            <TableCell colSpan={4}>
                              <button
                                type="button"
                                className="inline-flex cursor-pointer items-center gap-1.5 font-mono text-xs text-muted-foreground hover:text-foreground"
                                onClick={() => navigateTo(segments.slice(0, -1))}
                              >
                                <FolderIcon className="h-3.5 w-3.5" aria-hidden="true" />
                                <span>..</span>
                              </button>
                            </TableCell>
                          </TableRow>
                        ) : null}

                        {listPending && entries.length === 0 ? (
                          <TableRow>
                            <TableCell colSpan={4} className="py-8 text-center text-xs text-muted-foreground">
                              {zh ? "正在加载目录内容…" : "Loading directory…"}
                            </TableCell>
                          </TableRow>
                        ) : entries.length === 0 ? (
                          <TableRow>
                            <TableCell colSpan={4} className="py-8 text-center text-xs text-muted-foreground">
                              {effectiveCanWrite
                                ? zh
                                  ? "当前目录为空，可点击「上传文件」或将文件拖拽到此区域上传。"
                                  : "Directory is empty. Click Upload or drag files here."
                                : zh
                                  ? "当前目录为空。"
                                  : "Directory is empty."}
                            </TableCell>
                          </TableRow>
                        ) : (
                          entries.map((entry) => (
                            <TableRow key={entry.name}>
                              <TableCell>
                                {entry.isDir ? (
                                  <button
                                    type="button"
                                    className="inline-flex cursor-pointer items-center gap-2 font-mono text-xs font-medium text-foreground hover:text-primary"
                                    onClick={() => navigateTo([...segments, entry.name])}
                                  >
                                    <FolderIcon
                                      className="h-3.5 w-3.5 shrink-0 text-amber-500"
                                      aria-hidden="true"
                                    />
                                    <span>{entry.name}/</span>
                                  </button>
                                ) : (
                                  <span className="inline-flex items-center gap-2 font-mono text-xs text-foreground">
                                    <FileTextIcon
                                      className="h-3.5 w-3.5 shrink-0 text-muted-foreground"
                                      aria-hidden="true"
                                    />
                                    <span className="break-all">{entry.name}</span>
                                  </span>
                                )}
                              </TableCell>
                              <TableCell className="font-mono text-xs text-muted-foreground">
                                {entry.isDir || entry.size === null
                                  ? "—"
                                  : formatBytesCompact(entry.size)}
                              </TableCell>
                              <TableCell className="font-mono text-xs text-muted-foreground">
                                {entry.mtimeMs ? timeAgo(new Date(entry.mtimeMs).toISOString()) : "—"}
                              </TableCell>
                              <TableCell className="text-right">
                                <div className="inline-flex items-center gap-2">
                                  {!entry.isDir && isTextPreviewable(entry.name) ? (
                                    <button
                                      type="button"
                                      className="ve-link-action inline-flex items-center gap-1"
                                      onClick={() => void handlePreview(entry)}
                                    >
                                      <EyeIcon className="h-3 w-3" aria-hidden="true" />
                                      <span>{zh ? "预览" : "View"}</span>
                                    </button>
                                  ) : null}
                                  {!entry.isDir ? (
                                    <button
                                      type="button"
                                      className="ve-link-action inline-flex items-center gap-1"
                                      onClick={() => void handleDownload(entry)}
                                    >
                                      <DownloadIcon className="h-3 w-3" aria-hidden="true" />
                                      <span>{zh ? "下载" : "Download"}</span>
                                    </button>
                                  ) : null}
                                  {effectiveCanWrite ? (
                                    <button
                                      type="button"
                                      className="inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-destructive hover:underline"
                                      onClick={() => setDeleteTarget(entry)}
                                    >
                                      <Trash2Icon className="h-3 w-3" aria-hidden="true" />
                                      <span>{t("common.delete")}</span>
                                    </button>
                                  ) : null}
                                </div>
                              </TableCell>
                            </TableRow>
                          ))
                        )}
                      </TableBody>
                    </Table>
                  </DataTable>
                </div>
              ) : null}

              {preview ? (
                <div className="flex flex-col gap-2 rounded-lg border border-border bg-muted/30 p-3">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 font-mono text-xs font-semibold">
                      <span>{preview.name}</span>
                      {preview.truncated ? (
                        <Pill
                          label={zh ? `仅预览前 ${Math.round(MAX_PREVIEW_BYTES / 1024)} KiB` : `First ${Math.round(MAX_PREVIEW_BYTES / 1024)} KiB`}
                          tone="degraded"
                        />
                      ) : null}
                    </div>
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      aria-label={t("common.close")}
                      onClick={() => setPreview(null)}
                    >
                      <XIcon className="h-3.5 w-3.5" aria-hidden="true" />
                    </Button>
                  </div>
                  {preview.pending ? (
                    <span className="text-xs text-muted-foreground">
                      {zh ? "正在加载文件内容…" : "Loading preview…"}
                    </span>
                  ) : preview.error ? (
                    <span className="text-xs text-destructive">{preview.error}</span>
                  ) : (
                    <pre className="m-0 max-h-[260px] overflow-auto rounded border border-border bg-background p-3 font-mono text-xs leading-relaxed whitespace-pre text-foreground">
                      {preview.content || (zh ? "（空文件）" : "(empty file)")}
                    </pre>
                  )}
                </div>
              ) : null}
            </>
          ) : sessionPending ? (
            <div className="py-10 text-center text-xs text-muted-foreground">
              {zh ? "正在唤醒文件服务并签发短期访问令牌…" : "Waking FileServer and minting STS session…"}
            </div>
          ) : null}
        </SheetBody>

        <SheetFooter>
          <Button
            variant="outline"
            size="sm"
            disabled={sessionPending}
            onClick={() => void startSession(effectiveScope)}
          >
            {zh ? "重新检测 / 刷新会话" : "Retry / Renew Session"}
          </Button>
          <Button variant="outline" size="sm" onClick={onClose}>
            {t("common.close")}
          </Button>
        </SheetFooter>
      </ControlledSheet>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(v) => {
          if (!v) setDeleteTarget(null);
        }}
        title={zh ? `删除${deleteTarget?.isDir ? "目录" : "文件"}` : `Delete ${deleteTarget?.isDir ? "folder" : "file"}`}
        description={
          deleteTarget
            ? zh
              ? `确定删除「${deleteTarget.name}」？此操作不可撤销。`
              : `Delete "${deleteTarget.name}"? This cannot be undone.`
            : undefined
        }
        cancelLabel={t("common.cancel")}
        confirmLabel={mutating ? t("drawer.submitting") : t("common.delete")}
        destructive
        pending={mutating}
        onConfirm={() => {
          if (deleteTarget) void handleDelete(deleteTarget);
        }}
      />
    </>
  );
}
