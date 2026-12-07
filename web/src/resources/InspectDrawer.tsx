import { useCallback, useEffect, useState } from "react";
import { CopyIcon, PlayIcon, RefreshCwIcon, StethoscopeIcon } from "lucide-react";
import {
  diagnoseKind,
  execWorkload,
  fetchLogs,
  type DiagnoseResult,
  type ExecResult,
  type LogsResult,
} from "../api";
import { useAsync } from "../useAsync";
import { errorLine, useMutation } from "../useMutation";
import { Notice, Pill, StatusBadge } from "../ui";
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
                  ? zh
                    ? "（无匹配日志行）"
                    : "(no matching log lines)"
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
              ? "通过网关 8 跳 OwnerReference 拓扑聚合状态条件、关联 Pod 与 Kubernetes 事件（零裸 Pod 路由泄露）"
              : "8-hop owner-graph diagnostic summary across conditions, owned Pods, and Events"}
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
          {(diag.data.hints?.length ?? 0) > 0 ? (
            <div className="flex flex-col gap-2">
              {diag.data.hints!.map((hint, idx) => (
                <Notice key={idx} kind="info" message={hint} />
              ))}
            </div>
          ) : null}

          {(diag.data.pods?.length ?? 0) > 0 ? (
            <div className="flex flex-col gap-1.5">
              <div className="text-xs font-medium text-foreground">
                {zh ? "受管工作负载 Pod 状态" : "Managed Pod Status"}
              </div>
              <DataTable>
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Pod</TableHead>
                      <TableHead>{zh ? "阶段" : "Phase"}</TableHead>
                      <TableHead>{zh ? "就绪" : "Ready"}</TableHead>
                      <TableHead>{zh ? "重启次数" : "Restarts"}</TableHead>
                      <TableHead>{zh ? "原因 / 消息" : "Reason / Message"}</TableHead>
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
                      return (
                        <TableRow key={p.name}>
                          <TableCell className="font-mono text-xs">{p.name}</TableCell>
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
                          <TableCell className="font-mono text-xs text-muted-foreground">
                            {[p.reason, p.message].filter(Boolean).join(": ") || "—"}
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
  const lines = [`$ ${cmd}`];
  if (res.stdout) lines.push(res.stdout.replace(/\s+$/, ""));
  if (res.stderr) lines.push(`[stderr]\n${res.stderr.replace(/\s+$/, "")}`);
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
  const [command, setCommand] = useState("nvidia-smi || uname -a");
  const [container, setContainer] = useState("");
  const [history, setHistory] = useState<string[]>([]);

  const execMut = useMutation(
    async (rawCmd: string) => {
      const trimmed = rawCmd.trim();
      const needsShell = /[|&;<>()$`'"\\]/.test(trimmed);
      const argv = needsShell ? ["/bin/sh", "-c", trimmed] : parseArgv(trimmed);
      return execWorkload(kind, name, argv, workspace, {
        container: container.trim() || undefined,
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
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-[1fr_200px_auto] sm:items-end">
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
        <Button disabled={execMut.pending || !command.trim()} onClick={runCmd}>
          <PlayIcon className="h-3.5 w-3.5" aria-hidden="true" />
          <span>{execMut.pending ? (zh ? "执行中…" : "Running…") : zh ? "执行" : "Run"}</span>
        </Button>
      </div>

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
