import { useEffect, useMemo, useState } from "react";
import { BookOpenIcon, CopyIcon, PlayIcon, RefreshCwIcon, SearchIcon } from "lucide-react";
import { apiFetch, fetchOpenAPISpec, storedKey } from "../api";
import { useI18n } from "../i18n";
import { navigate } from "../router";
import { copyText } from "../toast";
import { Empty, Notice, PageHeader, Pill } from "../ui";
import { useAsync } from "../useAsync";
import type { ViewProps } from "../viewprops";
import { Page, PageBody, PageSection, PageToolbar } from "@/components/console/page";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";

const HTTP_METHODS = ["get", "post", "put", "patch", "delete"] as const;
type HttpMethod = (typeof HTTP_METHODS)[number];

interface OpenAPIParam {
  name: string;
  in: string;
  required?: boolean;
  description?: string;
  schema?: Record<string, unknown>;
}

interface ParsedOperation {
  id: string;
  method: Uppercase<HttpMethod>;
  path: string;
  summary: string;
  description?: string;
  operationId?: string;
  tags: string[];
  feature?: string;
  parameters: OpenAPIParam[];
  requestSchema?: unknown;
  responseSchemas: Array<{ status: string; description?: string; schema?: unknown }>;
}

function resolveRef(doc: Record<string, unknown>, node: unknown, depth = 0): unknown {
  if (!node || typeof node !== "object" || depth > 4) {
    return node;
  }
  if (Array.isArray(node)) {
    return node.map((item) => resolveRef(doc, item, depth + 1));
  }
  const obj = node as Record<string, unknown>;
  if (typeof obj.$ref === "string" && obj.$ref.startsWith("#/")) {
    const parts = obj.$ref.slice(2).split("/");
    let target: unknown = doc;
    for (const part of parts) {
      const key = part.replace(/~1/g, "/").replace(/~0/g, "~");
      target = (target as Record<string, unknown> | undefined)?.[key];
    }
    return target ? resolveRef(doc, target, depth + 1) : obj;
  }
  const copy: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(obj)) {
    copy[k] = resolveRef(doc, v, depth + 1);
  }
  return copy;
}

function parseOperations(doc: Record<string, unknown> | undefined): ParsedOperation[] {
  if (!doc || typeof doc.paths !== "object" || !doc.paths) {
    return [];
  }
  const out: ParsedOperation[] = [];
  const paths = doc.paths as Record<string, Record<string, unknown>>;
  for (const [pathKey, item] of Object.entries(paths)) {
    if (!item || typeof item !== "object") continue;
    const sharedParams = Array.isArray(item.parameters) ? (item.parameters as OpenAPIParam[]) : [];
    for (const m of HTTP_METHODS) {
      const op = item[m] as Record<string, unknown> | undefined;
      if (!op || typeof op !== "object") continue;
      const opParams = Array.isArray(op.parameters) ? (op.parameters as OpenAPIParam[]) : [];
      const mergedParams = [...sharedParams, ...opParams].map(
        (p) => resolveRef(doc, p, 0) as OpenAPIParam,
      );
      const tags = Array.isArray(op.tags) && op.tags.length > 0 ? op.tags.map(String) : ["General"];
      const reqContent = (
        (resolveRef(doc, op.requestBody, 0) as Record<string, unknown> | undefined)?.content ?? {}
      ) as Record<string, { schema?: unknown }>;
      const firstReqMedia = Object.values(reqContent)[0];
      const requestSchema = firstReqMedia?.schema ? resolveRef(doc, firstReqMedia.schema, 0) : undefined;

      const responsesObj = (op.responses ?? {}) as Record<string, Record<string, unknown>>;
      const responseSchemas = Object.entries(responsesObj).map(([status, resp]) => {
        const resolved = resolveRef(doc, resp, 0) as Record<string, unknown>;
        const content = (resolved?.content ?? {}) as Record<string, { schema?: unknown }>;
        const media = Object.values(content)[0];
        return {
          status,
          description: typeof resolved?.description === "string" ? resolved.description : undefined,
          schema: media?.schema ? resolveRef(doc, media.schema, 0) : undefined,
        };
      });

      out.push({
        id: `${m.toUpperCase()} ${pathKey}`,
        method: m.toUpperCase() as Uppercase<HttpMethod>,
        path: pathKey,
        summary: typeof op.summary === "string" ? op.summary : `${m.toUpperCase()} ${pathKey}`,
        description: typeof op.description === "string" ? op.description : undefined,
        operationId: typeof op.operationId === "string" ? op.operationId : undefined,
        tags,
        feature: typeof op["x-feature"] === "string" ? op["x-feature"] : undefined,
        parameters: mergedParams,
        requestSchema,
        responseSchemas,
      });
    }
  }
  return out;
}

function methodBadgeClass(method: string): string {
  switch (method) {
    case "GET":
      return "border-sky-500/40 bg-sky-500/10 text-sky-600 dark:text-sky-400";
    case "POST":
      return "border-emerald-500/40 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400";
    case "PUT":
    case "PATCH":
      return "border-amber-500/40 bg-amber-500/10 text-amber-600 dark:text-amber-400";
    case "DELETE":
      return "border-rose-500/40 bg-rose-500/10 text-rose-600 dark:text-rose-400";
    default:
      return "";
  }
}

function fillPathTemplate(path: string, workspace?: string): string {
  return path
    .replace(/\{namespace\}/g, workspace || "default")
    .replace(/\{name\}/g, "example")
    .replace(/\{robotId\}/g, "1");
}

export function ApiDocsView({
  workspace,
  standalone = false,
}: Partial<ViewProps> & { standalone?: boolean }) {
  const { locale } = useI18n();
  const zh = locale === "zh";
  const hasAuth = Boolean(storedKey());
  const [installedOnly, setInstalledOnly] = useState(false);
  const [query, setQuery] = useState("");
  const [activeTag, setActiveTag] = useState<string>("__all__");
  const [selectedId, setSelectedId] = useState<string>("");

  const [tryPath, setTryPath] = useState("");
  const [tryBody, setTryBody] = useState("{}");
  const [tryPending, setTryPending] = useState(false);
  const [tryResult, setTryResult] = useState<{
    status: number;
    durationMs: number;
    body: string;
  } | null>(null);

  const spec = useAsync(() => fetchOpenAPISpec(installedOnly && hasAuth), [installedOnly, hasAuth]);

  const operations = useMemo(() => parseOperations(spec.data), [spec.data]);

  const tags = useMemo(() => {
    const counts = new Map<string, number>();
    for (const op of operations) {
      for (const tag of op.tags) {
        counts.set(tag, (counts.get(tag) ?? 0) + 1);
      }
    }
    return [...counts.entries()].sort((a, b) => a[0].localeCompare(b[0]));
  }, [operations]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return operations.filter((op) => {
      if (activeTag !== "__all__" && !op.tags.includes(activeTag)) {
        return false;
      }
      if (!q) return true;
      return (
        op.path.toLowerCase().includes(q) ||
        op.method.toLowerCase().includes(q) ||
        op.summary.toLowerCase().includes(q) ||
        (op.operationId ?? "").toLowerCase().includes(q) ||
        op.tags.some((t) => t.toLowerCase().includes(q))
      );
    });
  }, [operations, activeTag, query]);

  const selected = useMemo(
    () => filtered.find((op) => op.id === selectedId) ?? filtered[0],
    [filtered, selectedId],
  );

  useEffect(() => {
    if (!selected) return;
    setTryPath(fillPathTemplate(selected.path, workspace));
    setTryResult(null);
  }, [selected?.id, workspace]);

  const info = (spec.data?.info ?? {}) as { title?: string; version?: string; description?: string };
  const origin = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:8080";
  const curlSnippet = useMemo(() => {
    if (!selected) return "";
    const url = `${origin}${tryPath || fillPathTemplate(selected.path, workspace)}`;
    const lines = [`curl -sS -X ${selected.method} "${url}"`];
    lines.push('  -H "Authorization: Bearer $KUBEPORT_TOKEN"');
    lines.push('  -H "Accept: application/json"');
    if (selected.method !== "GET" && selected.method !== "DELETE") {
      const contentType =
        selected.method === "PATCH" ? "application/merge-patch+json" : "application/json";
      lines.push(`  -H "Content-Type: ${contentType}"`);
      lines.push(`  -d '${tryBody.trim() || "{}"}'`);
    }
    return lines.join(" \\\n");
  }, [selected, origin, tryPath, tryBody, workspace]);

  const runLiveRequest = async () => {
    if (!selected || !tryPath.trim()) return;
    setTryPending(true);
    const started = performance.now();
    try {
      const hasBody = selected.method !== "GET" && selected.method !== "DELETE";
      const headers: Record<string, string> = { Accept: "application/json, text/plain" };
      if (hasBody) {
        headers["Content-Type"] =
          selected.method === "PATCH" ? "application/merge-patch+json" : "application/json";
      }
      const res = await apiFetch(tryPath.trim(), {
        method: selected.method,
        headers,
        body: hasBody ? tryBody : undefined,
      });
      const rawText = await res.text();
      let formatted = rawText;
      try {
        formatted = JSON.stringify(JSON.parse(rawText), null, 2);
      } catch {
        /* keep raw text */
      }
      setTryResult({
        status: res.status,
        durationMs: Math.round(performance.now() - started),
        body: formatted,
      });
    } catch (err) {
      setTryResult({
        status: 0,
        durationMs: Math.round(performance.now() - started),
        body: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setTryPending(false);
    }
  };

  return (
    <Page>
      <PageHeader
        title={info.title || (zh ? "KubePort OpenAPI 3.1 接口规范" : "KubePort OpenAPI 3.1 Reference")}
        badges={
          <>
            <Pill label={`OpenAPI ${String(spec.data?.openapi ?? "3.1.0")}`} tone="ready" />
            {info.version ? <Badge variant="outline" className="font-mono">{info.version}</Badge> : null}
            <Badge variant="secondary">
              {zh ? `${filtered.length}/${operations.length} 个端点` : `${filtered.length}/${operations.length} operations`}
            </Badge>
          </>
        }
        extra={
          <div className="flex flex-wrap items-center gap-2">
            {standalone ? (
              <Button variant="default" size="sm" onClick={() => navigate({ view: "overview" })}>
                {zh ? "登录控制台" : "Sign In to Console"}
              </Button>
            ) : null}
            <Button
              variant="outline"
              size="sm"
              onClick={() => window.open("/v1/openapi.json", "_blank", "noopener,noreferrer")}
            >
              <BookOpenIcon className="h-3.5 w-3.5" aria-hidden="true" />
              <span>/v1/openapi.json</span>
            </Button>
            <Button variant="outline" size="sm" disabled={spec.pending} onClick={() => spec.reload()}>
              <RefreshCwIcon className={spec.pending ? "h-3.5 w-3.5 animate-spin" : "h-3.5 w-3.5"} />
              <span>{zh ? "刷新" : "Refresh"}</span>
            </Button>
          </div>
        }
      />

      <PageBody>
        <PageToolbar>
          <div className="relative min-w-[240px] flex-1 max-w-md">
            <SearchIcon className="pointer-events-none absolute top-2.5 left-2.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input
              className="h-8 pl-8 text-xs"
              placeholder={zh ? "搜索路径、方法、Tag 或摘要（如 devboxes, :diagnose, sts）…" : "Filter paths, methods, tags, or operationIds…"}
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
          </div>
          {hasAuth ? (
            <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-muted-foreground">
              <Checkbox
                checked={installedOnly}
                onCheckedChange={(c) => setInstalledOnly(Boolean(c))}
              />
              <span>{zh ? "仅显示集群已安装 CRD (?installed=true)" : "Installed CRDs only (?installed=true)"}</span>
            </label>
          ) : null}
        </PageToolbar>

        {tags.length > 0 ? (
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              className={`ve-pill-btn ${activeTag === "__all__" ? "active" : ""}`.trim()}
              onClick={() => setActiveTag("__all__")}
            >
              <span>{zh ? `全部 (${operations.length})` : `All (${operations.length})`}</span>
            </button>
            {tags.map(([tag, count]) => (
              <button
                key={tag}
                type="button"
                className={`ve-pill-btn ${activeTag === tag ? "active" : ""}`.trim()}
                onClick={() => setActiveTag(tag)}
              >
                <span>{`${tag} (${count})`}</span>
              </button>
            ))}
          </div>
        ) : null}

        {spec.error ? <Notice kind="error" message={spec.error.message} hint={spec.error.hint} /> : null}

        {filtered.length === 0 && !spec.pending ? (
          <Empty
            title={zh ? "未找到匹配的 OpenAPI 端点" : "No matching OpenAPI operations"}
            body={zh ? "请尝试清空关键字或切换分类标签。" : "Clear the search query or switch tag filters."}
          />
        ) : (
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
            <div className="flex max-h-[72vh] flex-col gap-1 overflow-y-auto rounded-xl border border-border bg-card p-2 lg:col-span-5">
              {filtered.map((op) => {
                const isActive = selected?.id === op.id;
                return (
                  <button
                    key={op.id}
                    type="button"
                    onClick={() => setSelectedId(op.id)}
                    className={`flex flex-col gap-1 rounded-lg border px-2.5 py-2 text-left transition-colors ${
                      isActive
                        ? "border-primary/50 bg-accent text-foreground"
                        : "border-transparent hover:bg-muted/60"
                    }`}
                  >
                    <div className="flex items-center gap-2">
                      <span
                        className={`inline-flex w-14 shrink-0 justify-center rounded border px-1.5 py-0.5 font-mono text-[10.5px] font-semibold ${methodBadgeClass(op.method)}`}
                      >
                        {op.method}
                      </span>
                      <span className="truncate font-mono text-xs">{op.path}</span>
                    </div>
                    <div className="truncate pl-16 text-[11.5px] text-muted-foreground">
                      {op.summary}
                    </div>
                  </button>
                );
              })}
            </div>

            <div className="flex flex-col gap-4 lg:col-span-7">
              {selected ? (
                <>
                  <PageSection
                    title={
                      <span className="inline-flex flex-wrap items-center gap-2">
                        <span
                          className={`inline-flex rounded border px-2 py-0.5 font-mono text-xs font-semibold ${methodBadgeClass(selected.method)}`}
                        >
                          {selected.method}
                        </span>
                        <code className="font-mono text-sm">{selected.path}</code>
                      </span>
                    }
                    actions={
                      <div className="flex items-center gap-1.5">
                        {selected.tags.map((t) => (
                          <Badge key={t} variant="secondary" className="text-[11px]">
                            {t}
                          </Badge>
                        ))}
                        {selected.feature ? (
                          <Badge variant="outline" className="font-mono text-[11px]">
                            feature:{selected.feature}
                          </Badge>
                        ) : null}
                      </div>
                    }
                  >
                    <div className="flex flex-col gap-3 text-xs">
                      <p className="m-0 text-sm font-medium text-foreground">{selected.summary}</p>
                      {selected.description ? (
                        <p className="m-0 leading-relaxed text-muted-foreground">{selected.description}</p>
                      ) : null}

                      {selected.parameters.length > 0 ? (
                        <div className="flex flex-col gap-1.5">
                          <div className="font-semibold text-foreground">
                            {zh ? "请求参数 (Parameters)" : "Parameters"}
                          </div>
                          <div className="divide-y divide-border/60 rounded-lg border border-border/80">
                            {selected.parameters.map((p, idx) => (
                              <div key={`${p.in}-${p.name}-${idx}`} className="flex flex-wrap items-baseline justify-between gap-2 px-3 py-2">
                                <div className="flex items-center gap-2">
                                  <code className="font-mono font-semibold text-foreground">{p.name}</code>
                                  <Badge variant="outline" className="font-mono text-[10px]">
                                    {p.in}
                                  </Badge>
                                  {p.required ? (
                                    <span className="text-[10.5px] font-medium text-destructive">required</span>
                                  ) : null}
                                </div>
                                <span className="text-[11.5px] text-muted-foreground">
                                  {p.description || String(p.schema?.type ?? "string")}
                                </span>
                              </div>
                            ))}
                          </div>
                        </div>
                      ) : null}

                      <div className="flex flex-col gap-1.5">
                        <div className="flex items-center justify-between">
                          <span className="font-semibold text-foreground">cURL</span>
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() => void copyText(curlSnippet, "Copied cURL")}
                          >
                            <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                            <span>{zh ? "复制" : "Copy"}</span>
                          </Button>
                        </div>
                        <pre className="m-0 overflow-x-auto rounded-lg border border-border bg-muted/40 p-3 font-mono text-[11.5px] leading-relaxed">
                          {curlSnippet}
                        </pre>
                      </div>
                    </div>
                  </PageSection>

                  <PageSection title={zh ? "在线调试 (Try It)" : "Interactive Request Runner"}>
                    <div className="flex flex-col gap-3">
                      <div className="flex flex-wrap items-end gap-2">
                        <div className="flex min-w-[240px] flex-1 flex-col gap-1">
                          <Label htmlFor="apidocs-path" className="text-xs">
                            {zh ? "请求路径（自动携带当前登录 Bearer 凭证）" : "Request Path (uses active Bearer credential)"}
                          </Label>
                          <Input
                            id="apidocs-path"
                            className="h-8 font-mono text-xs"
                            value={tryPath}
                            onChange={(e) => setTryPath(e.target.value)}
                          />
                        </div>
                        <Button size="sm" disabled={tryPending} onClick={() => void runLiveRequest()}>
                          <PlayIcon className="h-3.5 w-3.5" aria-hidden="true" />
                          <span>{tryPending ? (zh ? "请求中…" : "Sending…") : zh ? "发送请求" : "Send"}</span>
                        </Button>
                      </div>

                      {selected.method !== "GET" && selected.method !== "DELETE" ? (
                        <div className="flex flex-col gap-1">
                          <Label htmlFor="apidocs-body" className="text-xs">
                            {zh ? "JSON 请求体" : "Request JSON Body"}
                          </Label>
                          <Textarea
                            id="apidocs-body"
                            rows={5}
                            className="font-mono text-xs"
                            spellCheck={false}
                            value={tryBody}
                            onChange={(e) => setTryBody(e.target.value)}
                          />
                        </div>
                      ) : null}

                      {tryResult ? (
                        <div className="flex flex-col gap-1.5">
                          <div className="flex items-center justify-between text-xs">
                            <Pill
                              label={`HTTP ${tryResult.status} · ${tryResult.durationMs} ms`}
                              tone={tryResult.status >= 200 && tryResult.status < 300 ? "ready" : "failed"}
                            />
                            <Button
                              variant="ghost"
                              size="sm"
                              onClick={() => void copyText(tryResult.body, "Copied response")}
                            >
                              <CopyIcon className="h-3.5 w-3.5" aria-hidden="true" />
                              <span>{zh ? "复制响应" : "Copy"}</span>
                            </Button>
                          </div>
                          <pre className="m-0 max-h-80 overflow-auto rounded-lg border border-border bg-muted/40 p-3 font-mono text-[11.5px] leading-relaxed">
                            {tryResult.body || "(empty body)"}
                          </pre>
                        </div>
                      ) : null}
                    </div>
                  </PageSection>

                  {selected.requestSchema || selected.responseSchemas.some((r) => Boolean(r.schema)) ? (
                    <PageSection title={zh ? "OpenAPI JSON Schema" : "OpenAPI JSON Schemas"}>
                      <div className="flex flex-col gap-3 text-xs">
                        {selected.requestSchema ? (
                          <div className="flex flex-col gap-1">
                            <div className="font-semibold text-foreground">Request Body Schema</div>
                            <pre className="m-0 max-h-72 overflow-auto rounded-lg border border-border bg-muted/35 p-2.5 font-mono text-[11px]">
                              {JSON.stringify(selected.requestSchema, null, 2)}
                            </pre>
                          </div>
                        ) : null}
                        {selected.responseSchemas.map((r) => (
                          <div key={r.status} className="flex flex-col gap-1">
                            <div className="font-semibold text-foreground">
                              Response {r.status}
                              {r.description ? ` — ${r.description}` : ""}
                            </div>
                            {r.schema ? (
                              <pre className="m-0 max-h-72 overflow-auto rounded-lg border border-border bg-muted/35 p-2.5 font-mono text-[11px]">
                                {JSON.stringify(r.schema, null, 2)}
                              </pre>
                            ) : null}
                          </div>
                        ))}
                      </div>
                    </PageSection>
                  ) : null}
                </>
              ) : null}
            </div>
          </div>
        )}
      </PageBody>
    </Page>
  );
}
