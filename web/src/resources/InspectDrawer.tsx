import { useCallback, useEffect, useRef, useState } from "react";
import { CopyIcon, PlayIcon, RefreshCwIcon, StethoscopeIcon } from "lucide-react";
import {
  describe,
  diagnoseKind,
  execWorkload,
  fetchLogs,
  streamLogs,
  type DiagnoseResult,
  type ExecResult,
  type LogsResult,
} from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { Notice, Pill, StatusBadge, timeAgo } from "../ui";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import {
  DataTable,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/console/table";
import { copyText } from "../toast";
import { useI18n } from "../i18n";
import { parseArgv } from "./definitions";

const MULTI_POD_KINDS = new Set([
  "traintasks",
  "inferenceservices",
]);

function parseOptionalNonNegInt(raw: string): number | undefined {
  const trimmed = raw.trim();
  if (!trimmed) return undefined;
  const n = Number(trimmed);
  return Number.isInteger(n) && n >= 0 ? n : undefined;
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
  const isMultiPod = MULTI_POD_KINDS.has(kind);
  const [tailLines, setTailLines] = useState(200);
  const [container, setContainer] = useState("");
  const [pod, setPod] = useState("");
  const [role, setRole] = useState("");
  const [rankText, setRankText] = useState("");
  const [replicaText, setReplicaText] = useState("");
  const [previous, setPrevious] = useState(false);
  const [search, setSearch] = useState("");
  const [wrap, setWrap] = useState(true);
  const [autoFollow, setAutoFollow] = useState(false);
  const [streamText, setStreamText] = useState("");
  const [streamMeta, setStreamMeta] = useState<{ pod?: string; container?: string }>({});
  const [streamError, setStreamError] = useState<unknown>(null);
  const [streaming, setStreaming] = useState(false);
  const logBoxRef = useRef<HTMLPreElement | null>(null);

  const parsedRank = parseOptionalNonNegInt(rankText);
  const parsedReplica = parseOptionalNonNegInt(replicaText);

  const load = useCallback((): Promise<LogsResult> => {
    if (autoFollow) {
      return Promise.resolve({ text: "" });
    }
    return fetchLogs(kind, name, workspace, {
      tailLines,
      container: container.trim() || undefined,
      pod: pod.trim() || undefined,
      role: role.trim() || undefined,
      rank: parsedRank,
      replica: parsedReplica,
      previous,
      cluster,
    });
  }, [kind, name, workspace, tailLines, container, pod, role, parsedRank, parsedReplica, previous, cluster, autoFollow]);

  const state = useAsync(load, [load]);

  useEffect(() => {
    if (!autoFollow) {
      setStreaming(false);
      setStreamError(null);
      return;
    }
    const ctrl = new AbortController();
    setStreamText("");
    setStreamError(null);
    setStreaming(true);
    void streamLogs(
      kind,
      name,
      workspace,
      {
        tailLines,
        container: container.trim() || undefined,
        pod: pod.trim() || undefined,
        role: role.trim() || undefined,
        rank: parsedRank,
        replica: parsedReplica,
        previous,
        cluster,
      },
      {
        signal: ctrl.signal,
        onMeta: (meta) => setStreamMeta(meta),
        onChunk: (chunk) => {
          setStreamText((prev) => {
            const next = prev + chunk;
            return next.length > 512_000 ? next.slice(-512_000) : next;
          });
        },
      },
    )
      .catch((err) => {
        if (!ctrl.signal.aborted) {
          setStreamError(err);
        }
      })
      .finally(() => {
        if (!ctrl.signal.aborted) {
          setStreaming(false);
        }
      });
    return () => {
      ctrl.abort();
    };
  }, [autoFollow, kind, name, workspace, tailLines, container, pod, role, parsedRank, parsedReplica, previous, cluster]);

  useEffect(() => {
    if (autoFollow && logBoxRef.current) {
      logBoxRef.current.scrollTop = logBoxRef.current.scrollHeight;
    }
  }, [autoFollow, streamText]);

  const rawText = autoFollow ? streamText : state.data?.text ?? "";
  const activePod = autoFollow ? streamMeta.pod : state.data?.pod;
  const activeContainer = autoFollow ? streamMeta.container : state.data?.container;
  const activeError = autoFollow ? streamError : state.error;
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
            placeholder={zh ? "默认主容器" : "default main container"}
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

      {isMultiPod ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="log-pod">{zh ? "指定 Pod（可选）" : "Pod (optional)"}</Label>
            <Input
              id="log-pod"
              value={pod}
              placeholder="pod-name"
              spellCheck={false}
              className="font-mono text-xs"
              onChange={(ev) => setPod(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="log-role">{zh ? "角色 role（可选）" : "Role (optional)"}</Label>
            <Input
              id="log-role"
              value={role}
              placeholder={kind === "inferenceservices" ? "prefill / decode" : "worker / master"}
              spellCheck={false}
              className="font-mono text-xs"
              onChange={(ev) => setRole(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="log-rank">{zh ? "训练 Rank（可选）" : "Rank (optional)"}</Label>
            <Input
              id="log-rank"
              type="number"
              min={0}
              value={rankText}
              placeholder="0"
              className="font-mono text-xs"
              onChange={(ev) => setRankText(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="log-replica">{zh ? "副本 Replica（可选）" : "Replica (optional)"}</Label>
            <Input
              id="log-replica"
              type="number"
              min={0}
              value={replicaText}
              placeholder="0"
              className="font-mono text-xs"
              onChange={(ev) => setReplicaText(ev.target.value)}
            />
          </div>
        </div>
      ) : null}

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
            <span>{zh ? "流式跟踪 (follow)" : "Follow stream"}</span>
          </label>
          {streaming ? <Pill label={zh ? "流式连接中" : "Streaming"} tone="live" /> : null}
          {activePod ? (
            <span className="font-mono text-muted-foreground">
              {activePod}
              {activeContainer ? `/${activeContainer}` : ""}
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
          {!autoFollow ? (
            <Button variant="outline" size="sm" disabled={state.pending} onClick={() => state.reload()}>
              <RefreshCwIcon
                className={`h-3.5 w-3.5 ${state.pending ? "animate-spin" : ""}`.trim()}
                aria-hidden="true"
              />
              <span>{t("common.refresh")}</span>
            </Button>
          ) : null}
        </div>
      </div>

      {activeError ? (
        <Notice
          kind="error"
          message={zh ? "无法加载容器日志" : "Could not load logs."}
          hint={
            typeof activeError === "object" && activeError !== null && "code" in activeError && "message" in activeError
              ? errorLine(activeError as { code: string; message: string; hint?: string })
              : describe(activeError).message
          }
        />
      ) : (
        <pre
          ref={logBoxRef}
          className="log-screen mono"
          style={{
            whiteSpace: wrap ? "pre-wrap" : "pre",
            wordBreak: wrap ? "break-word" : "normal",
          }}
        >
          {!autoFollow && state.pending && !state.data ? (
            zh ? "正在加载日志…" : "Loading logs…"
          ) : (
            displayedText || (
              <span className="muted">
                {search
                  ? zh
                    ? "（无匹配日志行）"
                    : "(no matching log lines)"
                  : streaming
                    ? zh
                      ? "（已连接日志流，等待新输出…）"
                      : "(connected to log stream, waiting for output…)"
                    : zh
                      ? "（暂无日志输出）"
                      : "(no log output yet)"}
              </span>
            )
          )}
        </pre>
      )}
    </div>
  );
}

export function DiagnosePanel({
  kind,
  name,
  workspace,
}: {
  kind: string;
  name: string;
  workspace: string;
}) {
  const { t, locale } = useI18n();
  const zh = locale === "zh";
  const diag = useAsync(
    (): Promise<DiagnoseResult | null> =>
      workspace ? diagnoseKind(kind, name, workspace) : Promise.resolve(null),
    [kind, name, workspace],
  );

  if (!workspace) {
    return (
      <Notice
        kind="warning"
        message={zh ? "缺少所属工作空间，无法执行诊断" : "Workspace is required for :diagnose"}
      />
    );
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-xs text-muted-foreground">
          <StethoscopeIcon className="h-4 w-4 text-primary" aria-hidden="true" />
          <span>
            {zh
              ? "通过网关 8 跳 OwnerReference 拓扑聚合状态条件、Kueue 队列准入、受管 Pod/容器崩溃日志与 Kubernetes 事件（零裸 Pod 路由泄露）"
              : "8-hop owner-graph diagnostic summary across conditions, Kueue queue admission, owned Pods/crash logs, and Events"}
          </span>
        </div>
        <Button variant="outline" size="sm" disabled={diag.pending} onClick={diag.reload}>
          <RefreshCwIcon
            className={`h-3.5 w-3.5 ${diag.pending ? "animate-spin" : ""}`.trim()}
            aria-hidden="true"
          />
          <span>{t("common.refresh")}</span>
        </Button>
      </div>

      {diag.error ? (
        <Notice
          kind="error"
          message={zh ? "诊断查询失败" : "Diagnostic query failed"}
          hint={errorLine(diag.error)}
        />
      ) : diag.pending && !diag.data ? (
        <div className="py-6 text-center text-xs text-muted-foreground">
          {zh ? "正在收集诊断信息…" : "Collecting diagnostics…"}
        </div>
      ) : diag.data ? (
        <>
          {diag.data.phase || diag.data.reason || diag.data.message ? (
            <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border/80 bg-muted/25 px-3 py-2 text-xs">
              {diag.data.phase ? <StatusBadge phase={diag.data.phase} /> : null}
              {diag.data.reason ? (
                <Badge variant="outline" className="font-mono text-[11px]">
                  {diag.data.reason}
                </Badge>
              ) : null}
              {diag.data.message ? (
                <span className="text-muted-foreground">{diag.data.message}</span>
              ) : null}
            </div>
          ) : null}

          {(diag.data.hints?.length ?? 0) > 0 ? (
            <div className="flex flex-col gap-2">
              {diag.data.hints!.map((hint, idx) => (
                <Notice key={idx} kind="info" message={hint} />
              ))}
            </div>
          ) : null}

          {diag.data.queue ? (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-medium text-foreground">
                {zh ? "Kueue 队列准入状态" : "Kueue Queue Admission"}
              </div>
              <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border/80 bg-card px-3 py-2 text-xs">
                <Pill
                  label={
                    diag.data.queue.admitted
                      ? zh
                        ? "已准入 (Admitted)"
                        : "Admitted"
                      : zh
                        ? "排队中 (Pending)"
                        : "Pending"
                  }
                  tone={diag.data.queue.admitted ? "ready" : "degraded"}
                />
                {diag.data.queue.queueName ? (
                  <Badge variant="secondary" className="font-mono text-[11px]">
                    queue={diag.data.queue.queueName}
                  </Badge>
                ) : null}
                <span className="font-mono text-muted-foreground">
                  {diag.data.queue.workloadName}
                </span>
                {diag.data.queue.reason || diag.data.queue.message ? (
                  <span className="text-muted-foreground">
                    — {[diag.data.queue.reason, diag.data.queue.message].filter(Boolean).join(": ")}
                  </span>
                ) : null}
              </div>
            </div>
          ) : null}

          {(diag.data.conditions?.length ?? 0) > 0 ? (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-medium text-foreground">
                {zh ? "状态条件 (Conditions)" : "Conditions"}
              </div>
              <DataTable>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{zh ? "类型" : "Type"}</TableHead>
                      <TableHead>{zh ? "状态" : "Status"}</TableHead>
                      <TableHead>{zh ? "原因 / 消息" : "Reason / Message"}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {diag.data.conditions!.map((c, idx) => (
                      <TableRow key={`${c.type}-${idx}`}>
                        <TableCell className="font-mono text-xs">{c.type}</TableCell>
                        <TableCell>
                          <Pill
                            label={c.status}
                            tone={c.status === "True" ? "ready" : c.status === "False" ? "degraded" : ""}
                          />
                        </TableCell>
                        <TableCell className="whitespace-normal font-mono text-xs text-muted-foreground">
                          {[c.reason, c.message].filter(Boolean).join(": ") || "—"}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTable>
            </div>
          ) : null}

          {(diag.data.pods?.length ?? 0) > 0 ? (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-medium text-foreground">
                {zh ? "受管工作负载 Pod 与容器状态" : "Managed Pod & Container Status"}
              </div>
              <DataTable>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Pod / Node</TableHead>
                      <TableHead>{zh ? "阶段" : "Phase"}</TableHead>
                      <TableHead>{zh ? "就绪" : "Ready"}</TableHead>
                      <TableHead>{zh ? "重启次数" : "Restarts"}</TableHead>
                      <TableHead>{zh ? "容器状态 / 原因" : "Containers / Reason"}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {diag.data.pods!.map((p) => {
                      const podReady =
                        typeof p.ready === "boolean"
                          ? p.ready
                          : Boolean(p.containers && p.containers.length > 0 && p.containers.every((c) => c.ready));
                      const podRestarts =
                        typeof p.restarts === "number"
                          ? p.restarts
                          : (p.containers ?? []).reduce((sum, c) => sum + (c.restartCount ?? 0), 0);
                      const nodeLabel = p.nodeName || p.node;
                      return (
                        <TableRow key={p.name}>
                          <TableCell className="font-mono text-xs">
                            <div>{p.name}</div>
                            {nodeLabel ? (
                              <div className="text-[11px] text-muted-foreground">node: {nodeLabel}</div>
                            ) : null}
                          </TableCell>
                          <TableCell>
                            <StatusBadge phase={p.phase || "Unknown"} />
                          </TableCell>
                          <TableCell>
                            <Pill
                              label={podReady ? (zh ? "就绪" : "Ready") : zh ? "未就绪" : "NotReady"}
                              tone={podReady ? "ready" : "degraded"}
                            />
                          </TableCell>
                          <TableCell className="font-mono text-xs">{podRestarts}</TableCell>
                          <TableCell className="whitespace-normal font-mono text-xs text-muted-foreground">
                            <div className="flex flex-col gap-1">
                              {p.reason || p.message ? (
                                <div>{[p.reason, p.message].filter(Boolean).join(": ")}</div>
                              ) : null}
                              {(p.containers ?? []).map((c) => (
                                <div key={c.name} className="flex flex-col gap-1">
                                  <div>
                                    <span className="text-foreground">{c.name}</span>
                                    {c.state ? ` (${c.state})` : ""}
                                    {c.reason ? `: ${c.reason}` : ""}
                                    {c.exitCode !== undefined ? ` [exit ${c.exitCode}]` : ""}
                                  </div>
                                  {c.previousCrashLog && c.previousCrashLog.length > 0 ? (
                                    <details className="rounded border border-destructive/30 bg-destructive/5 p-2">
                                      <summary className="cursor-pointer text-[11px] font-medium text-destructive">
                                        {zh
                                          ? `上次崩溃日志（${c.previousCrashLog.length} 行）`
                                          : `Previous crash log (${c.previousCrashLog.length} lines)`}
                                      </summary>
                                      <pre className="mt-1.5 max-h-48 overflow-auto whitespace-pre-wrap break-words text-[11px] text-foreground">
                                        {c.previousCrashLog.join("\n")}
                                      </pre>
                                    </details>
                                  ) : null}
                                </div>
                              ))}
                              {!p.reason && !p.message && (p.containers?.length ?? 0) === 0 ? "—" : null}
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

          {(diag.data.events?.length ?? 0) > 0 ? (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-medium text-foreground">
                {zh ? "近期关联事件 (Events)" : "Recent Events"}
              </div>
              <DataTable>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{zh ? "对象" : "Object"}</TableHead>
                      <TableHead>{zh ? "原因" : "Reason"}</TableHead>
                      <TableHead>{zh ? "次数" : "Count"}</TableHead>
                      <TableHead>{zh ? "最近时间" : "Last Seen"}</TableHead>
                      <TableHead>{zh ? "详情" : "Message"}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {diag.data.events!.map((ev, idx) => (
                      <TableRow key={`${ev.reason ?? ""}-${idx}`}>
                        <TableCell className="font-mono text-xs text-muted-foreground">
                          {[ev.involvedKind, ev.involvedName].filter(Boolean).join("/") || "—"}
                        </TableCell>
                        <TableCell>
                          <Badge variant="secondary" className="font-mono text-xs">
                            {ev.reason || "—"}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono text-xs">{ev.count ?? 1}</TableCell>
                        <TableCell className="font-mono text-xs text-muted-foreground">
                          <span title={ev.lastSeen ?? ""}>{timeAgo(ev.lastSeen)}</span>
                        </TableCell>
                        <TableCell className="whitespace-normal text-xs text-muted-foreground">
                          {ev.message || "—"}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTable>
            </div>
          ) : (
            <div className="text-xs text-muted-foreground">
              {zh ? "暂无异常事件记录。" : "No recent events recorded."}
            </div>
          )}
        </>
      ) : null}
    </div>
  );
}

function formatExecOutput(cmd: string, res: ExecResult): string {
  const header = res.pod ? `[${res.pod}] $ ${cmd}` : `$ ${cmd}`;
  const lines = [header];
  if (res.stdout) lines.push(res.stdout.replace(/\s+$/, ""));
  if (res.stderr) lines.push(`[stderr]\n${res.stderr.replace(/\s+$/, "")}`);
  if (res.truncated) lines.push("[output truncated]");
  if (res.exitCode !== 0) lines.push(`[exit ${res.exitCode}]`);
  return lines.join("\n");
}

export function ExecPanel({
  kind,
  name,
  workspace,
}: {
  kind: string;
  name: string;
  workspace: string;
}) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const isMultiPod = MULTI_POD_KINDS.has(kind);
  const [command, setCommand] = useState("nvidia-smi || uname -a");
  const [container, setContainer] = useState("");
  const [pod, setPod] = useState("");
  const [role, setRole] = useState("");
  const [rankText, setRankText] = useState("");
  const [replicaText, setReplicaText] = useState("");
  const [timeoutText, setTimeoutText] = useState("30");
  const [history, setHistory] = useState<string[]>([]);

  const execMut = useMutation(
    async (rawCmd: string) => {
      const trimmed = rawCmd.trim();
      const needsShell = /[|&;<>()$`'"\\]/.test(trimmed);
      const argv = needsShell ? ["/bin/sh", "-c", trimmed] : parseArgv(trimmed);
      const timeoutSeconds = parseOptionalNonNegInt(timeoutText);
      return execWorkload(kind, name, argv, workspace, {
        container: container.trim() || undefined,
        pod: pod.trim() || undefined,
        role: role.trim() || undefined,
        rank: parseOptionalNonNegInt(rankText),
        replica: parseOptionalNonNegInt(replicaText),
        timeoutSeconds: timeoutSeconds && timeoutSeconds > 0 ? timeoutSeconds : undefined,
      });
    },
    (res, rawCmd) => {
      setHistory((prev) => [...prev, formatExecOutput(rawCmd, res)]);
    },
  );

  const runCmd = () => {
    if (!command.trim() || !workspace) return;
    execMut.run(`exec on ${name}`, command.trim());
  };

  return (
    <div className="flex flex-col gap-3">
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-[1fr_180px_110px_auto] sm:items-end">
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="exec-cmd">{zh ? "在工作负载容器内执行单次命令 (:exec)" : "Command (:exec)"}</Label>
          <Input
            id="exec-cmd"
            className="font-mono"
            value={command}
            spellCheck={false}
            autoComplete="off"
            disabled={execMut.pending}
            onChange={(ev) => setCommand(ev.target.value)}
            onKeyDown={(ev) => {
              if (ev.key === "Enter") {
                ev.preventDefault();
                runCmd();
              }
            }}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="exec-container">{zh ? "容器名称（可选）" : "Container (optional)"}</Label>
          <Input
            id="exec-container"
            className="font-mono"
            value={container}
            placeholder={zh ? "默认主容器" : "default"}
            disabled={execMut.pending}
            onChange={(ev) => setContainer(ev.target.value)}
          />
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor="exec-timeout">{zh ? "超时(秒)" : "Timeout (s)"}</Label>
          <Input
            id="exec-timeout"
            type="number"
            min={1}
            max={300}
            className="font-mono"
            value={timeoutText}
            disabled={execMut.pending}
            onChange={(ev) => setTimeoutText(ev.target.value)}
          />
        </div>
        <Button disabled={execMut.pending || !command.trim()} onClick={runCmd}>
          <PlayIcon className="h-3.5 w-3.5" aria-hidden="true" />
          <span>{execMut.pending ? (zh ? "执行中…" : "Running…") : zh ? "执行" : "Run"}</span>
        </Button>
      </div>

      {isMultiPod ? (
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="exec-pod">{zh ? "指定 Pod（可选）" : "Pod (optional)"}</Label>
            <Input
              id="exec-pod"
              className="font-mono text-xs"
              value={pod}
              placeholder="pod-name"
              disabled={execMut.pending}
              onChange={(ev) => setPod(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="exec-role">{zh ? "角色 role（可选）" : "Role (optional)"}</Label>
            <Input
              id="exec-role"
              className="font-mono text-xs"
              value={role}
              placeholder={kind === "inferenceservices" ? "prefill / decode" : "worker / master"}
              disabled={execMut.pending}
              onChange={(ev) => setRole(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="exec-rank">{zh ? "训练 Rank（可选）" : "Rank (optional)"}</Label>
            <Input
              id="exec-rank"
              type="number"
              min={0}
              className="font-mono text-xs"
              value={rankText}
              placeholder="0"
              disabled={execMut.pending}
              onChange={(ev) => setRankText(ev.target.value)}
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor="exec-replica">{zh ? "副本 Replica（可选）" : "Replica (optional)"}</Label>
            <Input
              id="exec-replica"
              type="number"
              min={0}
              className="font-mono text-xs"
              value={replicaText}
              placeholder="0"
              disabled={execMut.pending}
              onChange={(ev) => setReplicaText(ev.target.value)}
            />
          </div>
        </div>
      ) : null}

      {execMut.error ? (
        <Notice
          kind="error"
          message={zh ? "命令执行失败" : "Command execution failed"}
          hint={errorLine(execMut.error)}
        />
      ) : null}

      <pre className="log-screen mono" style={{ whiteSpace: "pre-wrap", wordBreak: "break-word" }}>
        {history.length > 0 ? (
          history.join("\n\n")
        ) : (
          <span className="muted">
            {zh
              ? "输入命令并点击「执行」查看标准输出与退出码（通过网关 :exec 转发至受管 Pod）。"
              : "Enter a command and click Run to execute inside the workload container via :exec."}
          </span>
        )}
      </pre>
    </div>
  );
}
