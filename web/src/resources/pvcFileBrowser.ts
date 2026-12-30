/**
 * Lightweight browser client for kubeport's `fileserver` data plane (`dufs`
 * HTTP + WebDAV with Ed25519 STS Bearer tokens from `:file-session`).
 *
 * Listing tries `dufs`'s JSON endpoint (`GET <dir>/?json`) first and falls back
 * to WebDAV `PROPFIND` XML when talking to a generic WebDAV server. Mutations
 * use standard HTTP/WebDAV verbs (`PUT`, `MKCOL`, `DELETE`).
 */

import type { FileSessionResult } from "../api";

export interface FileEntry {
  name: string;
  isDir: boolean;
  size: number | null;
  mtimeMs: number | null;
}

export interface FileSessionCommandSnippets {
  targetUrl: string;
  mountPath: string;
  kubectlFfs: string;
  curlList: string;
  curlUpload: string;
  curlDownload: string;
}

const PREVIEWABLE_EXTENSIONS = new Set([
  "txt",
  "log",
  "md",
  "markdown",
  "json",
  "jsonl",
  "yaml",
  "yml",
  "toml",
  "ini",
  "cfg",
  "conf",
  "env",
  "csv",
  "tsv",
  "py",
  "sh",
  "bash",
  "zsh",
  "js",
  "ts",
  "tsx",
  "jsx",
  "go",
  "rs",
  "c",
  "cc",
  "cpp",
  "h",
  "hpp",
  "java",
  "sql",
  "xml",
  "html",
  "css",
  "dockerfile",
  "makefile",
]);

export const MAX_PREVIEW_BYTES = 256 * 1024;

export function isTextPreviewable(filename: string): boolean {
  const base = filename.trim().toLowerCase();
  if (!base) return false;
  if (base === "dockerfile" || base === "makefile" || base === "readme" || base === "license") {
    return true;
  }
  const dot = base.lastIndexOf(".");
  if (dot < 0 || dot === base.length - 1) return false;
  return PREVIEWABLE_EXTENSIONS.has(base.slice(dot + 1));
}

/** Joins a base FileServer URL with clean path segments safely (prevents traversal). */
export function buildFileServerUrl(
  baseUrl: string,
  segments: string[],
  opts?: { trailingSlash?: boolean; query?: string },
): string {
  const cleanBase = baseUrl.trim().replace(/\/+$/, "");
  const cleanSegs = segments
    .flatMap((s) => s.split("/"))
    .map((s) => s.trim())
    .filter((s) => s && s !== "." && s !== "..")
    .map((s) => encodeURIComponent(s));
  const pathPart = cleanSegs.length > 0 ? `/${cleanSegs.join("/")}` : "";
  const slash = opts?.trailingSlash ? "/" : "";
  const query = opts?.query ? `?${opts.query}` : "";
  return `${cleanBase}${pathPart}${slash}${query}`;
}

/**
 * Resolves the browser-facing FileServer base URL.
 *
 * In local Vite dev (`localhost` / `127.0.0.1`), cluster-internal FileServer
 * URLs with a `/files/...` path (e.g. `https://files.bz1.local:8443/files/...`)
 * are routed through Vite's same-origin `/files` dev proxy (`KP_FILESERVER_PROXY`)
 * so browser requests avoid fake-IP DNS, self-signed TLS, and CORS errors.
 * Production builds always talk directly to `rawUrl`.
 */
export function resolveBrowserFileServerUrl(
  rawUrl: string,
  opts?: { origin?: string; isDev?: boolean },
): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) return "";
  const origin =
    opts?.origin ?? (typeof window !== "undefined" ? window.location.origin : "");
  const isDev =
    opts?.isDev ??
    Boolean(
      typeof import.meta !== "undefined" &&
        (import.meta as { env?: { DEV?: boolean } }).env?.DEV,
    );
  if (!isDev || !origin) return trimmed;
  try {
    const loc = new URL(origin);
    const isLocalHost =
      loc.hostname === "localhost" || loc.hostname === "127.0.0.1" || loc.hostname === "::1";
    if (!isLocalHost) return trimmed;
    const parsed = new URL(trimmed);
    if (parsed.origin !== loc.origin && parsed.pathname.startsWith("/files/")) {
      return `${loc.origin}${parsed.pathname}`;
    }
  } catch {
    return trimmed;
  }
  return trimmed;
}

/** Resolves the mount subpath inside FileServer for a given PVC name. */
export function resolvePvcMountPath(session: FileSessionResult | null, pvcName: string): string {
  const mounts = session?.mounts ?? [];
  const exact = mounts.find((m) => (m.claimName || m.claim || m.name) === pvcName);
  if (exact?.path) {
    return exact.path.startsWith("/") ? exact.path : `/${exact.path}`;
  }
  if (pvcName.trim()) {
    return `/${pvcName.trim()}`;
  }
  return "/";
}

/** Resolves the Bearer token appropriate for the FileServer's authMode. */
export function resolveFileSessionToken(
  session: FileSessionResult,
  activeBearerToken?: string,
): { token: string; tokenSource: "sts" | "k8s" | "basic" } {
  const mode = (session.authMode ?? "").trim().toLowerCase();
  if (mode === "basic") {
    return { token: "", tokenSource: "basic" };
  }
  if (mode === "kubernetes") {
    return {
      token: (activeBearerToken ?? "").trim() || session.accessToken || "",
      tokenSource: "k8s",
    };
  }
  return { token: session.accessToken || "", tokenSource: "sts" };
}

/** Builds ready-to-copy `kubectl ffs` and `curl` commands for a PVC file session. */
export function buildFileSessionCommands(
  session: FileSessionResult,
  pvcName: string,
  namespace: string,
  currentSegments: string[],
  bearerTokenOverride?: string,
  mountedAtRoot = false,
): FileSessionCommandSnippets {
  const baseUrl = (session.url ?? "").trim().replace(/\/+$/, "");
  const segs = mountedAtRoot
    ? currentSegments
    : currentSegments.length > 0
      ? currentSegments
      : resolvePvcMountPath(session, pvcName).split("/").filter(Boolean);
  const mountPath = segs.length > 0 ? `/${segs.join("/")}` : "/";
  const targetUrl = baseUrl
    ? buildFileServerUrl(baseUrl, segs, { trailingSlash: true })
    : `<fileserver-url>${mountPath}/`;
  const resolved = resolveFileSessionToken(session, bearerTokenOverride);
  const token = resolved.token || "<TOKEN>";
  const authFlag =
    resolved.tokenSource === "basic"
      ? `-u "<username>:<password>"`
      : `-H "Authorization: Bearer ${token}"`;

  return {
    targetUrl,
    mountPath,
    kubectlFfs: `kubectl ffs ls -n ${namespace} ${pvcName}${segs.length > 1 ? `/${segs.slice(1).join("/")}` : ""}`,
    curlList: `curl -fsSL ${authFlag} -H "Accept: application/json" "${targetUrl}"`,
    curlUpload: `curl -fsSL -X PUT ${authFlag} --upload-file ./local-file.txt "${targetUrl}local-file.txt"`,
    curlDownload: `curl -fsSL ${authFlag} -o ./downloaded-file "${targetUrl}<filename>"`,
  };
}

/**
 * Parses `dufs` `?json` (`{ paths: [...] }`) as well as generic JSON directory
 * listings (`{ entries: [...] }` / `{ items: [...] }`) into FileEntry rows.
 */
export function parseDufsListing(raw: unknown): FileEntry[] {
  if (!raw || typeof raw !== "object") return [];
  const obj = raw as { paths?: unknown; entries?: unknown; items?: unknown };
  const list = Array.isArray(obj.paths)
    ? obj.paths
    : Array.isArray(obj.entries)
      ? obj.entries
      : Array.isArray(obj.items)
        ? obj.items
        : null;
  if (!list) return [];
  const out: FileEntry[] = [];
  for (const item of list) {
    if (!item || typeof item !== "object") continue;
    const rec = item as Record<string, unknown>;
    const name = typeof rec.name === "string" ? rec.name.replace(/^\/+|\/+$/g, "") : "";
    if (!name || name === "." || name === "..") continue;
    const pt = String(rec.path_type ?? rec.type ?? "").toLowerCase();
    const isDir =
      rec.isDir === true ||
      rec.is_dir === true ||
      pt === "dir" ||
      pt === "directory" ||
      pt === "symlinkdir";
    const size = typeof rec.size === "number" && Number.isFinite(rec.size) ? rec.size : null;
    let mtimeMs: number | null = null;
    if (typeof rec.mtime === "number" && Number.isFinite(rec.mtime)) {
      mtimeMs = rec.mtime;
    } else if (typeof rec.modTime === "string" || typeof rec.modified === "string") {
      const parsed = Date.parse(String(rec.modTime ?? rec.modified));
      if (Number.isFinite(parsed)) mtimeMs = parsed;
    }
    out.push({ name, isDir, size, mtimeMs });
  }
  return sortFileEntries(out);
}

/** Parses a WebDAV `PROPFIND` (Depth: 1) XML response as fallback when `?json` is unsupported. */
export function parseWebDavPropfind(xmlText: string, requestPath: string): FileEntry[] {
  const normalizedReq = requestPath.replace(/\/+$/, "");
  const out: FileEntry[] = [];
  const responseBlocks = xmlText.match(/<(?:[A-Za-z0-9_-]+:)?response\b[\s\S]*?<\/(?:[A-Za-z0-9_-]+:)?response>/gi) ?? [];
  for (const block of responseBlocks) {
    const hrefMatch = block.match(/<(?:[A-Za-z0-9_-]+:)?href\b[^>]*>([\s\S]*?)<\/(?:[A-Za-z0-9_-]+:)?href>/i);
    if (!hrefMatch) continue;
    let rawHref = hrefMatch[1].trim();
    try {
      if (/^https?:\/\//i.test(rawHref)) {
        rawHref = new URL(rawHref).pathname;
      }
      rawHref = decodeURIComponent(rawHref);
    } catch {
      // Keep raw href on malformed URI escape.
    }
    const cleanHref = rawHref.replace(/\/+$/, "");
    if (!cleanHref || cleanHref === normalizedReq) continue;
    const parts = cleanHref.split("/").filter(Boolean);
    const name = parts[parts.length - 1] ?? "";
    if (!name || name === "." || name === "..") continue;
    const isDir =
      /<(?:[A-Za-z0-9_-]+:)?collection\b/i.test(block) || hrefMatch[1].trim().endsWith("/");
    const lenMatch = block.match(
      /<(?:[A-Za-z0-9_-]+:)?getcontentlength\b[^>]*>(\d+)<\/(?:[A-Za-z0-9_-]+:)?getcontentlength>/i,
    );
    const modMatch = block.match(
      /<(?:[A-Za-z0-9_-]+:)?getlastmodified\b[^>]*>([\s\S]*?)<\/(?:[A-Za-z0-9_-]+:)?getlastmodified>/i,
    );
    const parsedMod = modMatch ? Date.parse(modMatch[1].trim()) : Number.NaN;
    out.push({
      name,
      isDir,
      size: !isDir && lenMatch ? Number(lenMatch[1]) : null,
      mtimeMs: Number.isFinite(parsedMod) ? parsedMod : null,
    });
  }
  return sortFileEntries(out);
}

function sortFileEntries(entries: FileEntry[]): FileEntry[] {
  return [...entries].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    return a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" });
  });
}

function authHeaders(token: string): Record<string, string> {
  return token ? { Authorization: `Bearer ${token}` } : {};
}

export class FileBrowserError extends Error {
  readonly status?: number;
  readonly isNetworkOrCors: boolean;
  readonly isBackendStarting: boolean;
  readonly retryAfterSeconds?: number;
  constructor(
    message: string,
    opts?: {
      status?: number;
      isNetworkOrCors?: boolean;
      isBackendStarting?: boolean;
      retryAfterSeconds?: number;
    },
  ) {
    super(message);
    this.name = "FileBrowserError";
    this.status = opts?.status;
    this.isNetworkOrCors = Boolean(opts?.isNetworkOrCors);
    this.isBackendStarting = Boolean(opts?.isBackendStarting);
    this.retryAfterSeconds = opts?.retryAfterSeconds;
  }
}

async function safeFetch(url: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, init);
  } catch (err) {
    throw new FileBrowserError(
      err instanceof Error ? err.message : "Network or CORS error contacting FileServer",
      { isNetworkOrCors: true },
    );
  }
}

/**
 * Lists entries in a FileServer directory:
 * 1. `fileserver 0.8+` native HTTP+JSON (`GET <dir>/` with `Accept: application/json`)
 * 2. `dufs` (`fileserver 0.6.x`) JSON (`GET <dir>/?json`)
 * 3. Standard WebDAV `PROPFIND` Depth: 1 fallback.
 */
export async function listRemoteDirectory(
  baseUrl: string,
  token: string,
  segments: string[],
): Promise<FileEntry[]> {
  const dirUrl = buildFileServerUrl(baseUrl, segments, { trailingSlash: true });
  const res = await safeFetch(dirUrl, {
    method: "GET",
    headers: {
      ...authHeaders(token),
      Accept: "application/json",
    },
  });
  const ct = res.headers.get("content-type") ?? "";
  if (res.ok && ct.includes("json")) {
    const data = (await res.json()) as unknown;
    return parseDufsListing(data);
  }
  if (res.status === 503) {
    let msg = "FileServer backend is starting, retry shortly";
    let isStarting = true;
    if (ct.includes("json")) {
      try {
        const errBody = (await res.json()) as { error?: { code?: string; message?: string } };
        if (errBody?.error?.message) msg = errBody.error.message;
        isStarting = errBody?.error?.code === "BACKEND_STARTING" || /starting/i.test(msg);
      } catch {
        // Keep default starting message on malformed body.
      }
    }
    const retryAfter = Number(res.headers.get("retry-after") ?? "");
    throw new FileBrowserError(msg, {
      status: 503,
      isBackendStarting: isStarting,
      retryAfterSeconds: Number.isFinite(retryAfter) && retryAfter > 0 ? retryAfter : 5,
    });
  }
  if (res.status === 401 || res.status === 403 || res.status === 404) {
    throw new FileBrowserError(`HTTP ${res.status} ${res.statusText || ""}`.trim(), {
      status: res.status,
    });
  }

  // Fallback for dufs (fileserver 0.6.x) which returns HTML for GET <dir>/ and JSON for ?json.
  const dufsUrl = buildFileServerUrl(baseUrl, segments, { trailingSlash: true, query: "json" });
  const dufsRes = await safeFetch(dufsUrl, {
    method: "GET",
    headers: {
      ...authHeaders(token),
      Accept: "application/json",
    },
  });
  if (dufsRes.ok && (dufsRes.headers.get("content-type") ?? "").includes("json")) {
    const data = (await dufsRes.json()) as unknown;
    return parseDufsListing(data);
  }

  // Final fallback to standard WebDAV PROPFIND Depth: 1.
  const davRes = await safeFetch(dirUrl, {
    method: "PROPFIND",
    headers: {
      ...authHeaders(token),
      Depth: "1",
    },
  });
  if (!davRes.ok) {
    throw new FileBrowserError(`HTTP ${davRes.status} ${davRes.statusText || ""}`.trim(), {
      status: davRes.status,
    });
  }
  const xml = await davRes.text();
  const reqPath = new URL(dirUrl, "http://localhost").pathname;
  return parseWebDavPropfind(xml, reqPath);
}

/** Uploads a browser File into the current directory via HTTP PUT. */
export async function uploadRemoteFile(
  baseUrl: string,
  token: string,
  segments: string[],
  file: File,
): Promise<void> {
  const targetUrl = buildFileServerUrl(baseUrl, [...segments, file.name]);
  const res = await safeFetch(targetUrl, {
    method: "PUT",
    headers: {
      ...authHeaders(token),
      "Content-Type": file.type || "application/octet-stream",
    },
    body: file,
  });
  if (!res.ok) {
    throw new FileBrowserError(`Upload failed (HTTP ${res.status})`, { status: res.status });
  }
}

/**
 * Creates a subdirectory using `fileserver 0.8+` (`POST <path>?op=mkdir`),
 * falling back to WebDAV `MKCOL` for `dufs` (`fileserver 0.6.x`).
 */
export async function createRemoteDirectory(
  baseUrl: string,
  token: string,
  segments: string[],
  folderName: string,
): Promise<void> {
  const clean = folderName.trim();
  if (!clean || clean.includes("/") || clean === "." || clean === "..") {
    throw new FileBrowserError("Invalid folder name");
  }
  const postUrl = buildFileServerUrl(baseUrl, [...segments, clean], { query: "op=mkdir" });
  const postRes = await safeFetch(postUrl, {
    method: "POST",
    headers: authHeaders(token),
  });
  if (postRes.ok) return;
  if (postRes.status !== 405 && postRes.status !== 400 && postRes.status !== 404) {
    throw new FileBrowserError(`Create folder failed (HTTP ${postRes.status})`, {
      status: postRes.status,
    });
  }

  const mkcolUrl = buildFileServerUrl(baseUrl, [...segments, clean], { trailingSlash: true });
  const mkcolRes = await safeFetch(mkcolUrl, {
    method: "MKCOL",
    headers: authHeaders(token),
  });
  if (!mkcolRes.ok) {
    throw new FileBrowserError(`Create folder failed (HTTP ${mkcolRes.status})`, {
      status: mkcolRes.status,
    });
  }
}

/** Deletes a file or directory via HTTP DELETE. */
export async function deleteRemoteEntry(
  baseUrl: string,
  token: string,
  segments: string[],
  entry: FileEntry,
): Promise<void> {
  const targetUrl = buildFileServerUrl(baseUrl, [...segments, entry.name], {
    trailingSlash: entry.isDir,
  });
  const res = await safeFetch(targetUrl, {
    method: "DELETE",
    headers: authHeaders(token),
  });
  if (!res.ok && res.status !== 404) {
    throw new FileBrowserError(`Delete failed (HTTP ${res.status})`, { status: res.status });
  }
}

/** Fetches a remote file with Bearer auth and triggers a browser download. */
export async function downloadRemoteFile(
  baseUrl: string,
  token: string,
  segments: string[],
  filename: string,
): Promise<void> {
  const targetUrl = buildFileServerUrl(baseUrl, [...segments, filename]);
  const res = await safeFetch(targetUrl, {
    method: "GET",
    headers: authHeaders(token),
  });
  if (!res.ok) {
    throw new FileBrowserError(`Download failed (HTTP ${res.status})`, { status: res.status });
  }
  const blob = await res.blob();
  const objectUrl = URL.createObjectURL(blob);
  try {
    const a = document.createElement("a");
    a.href = objectUrl;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
  } finally {
    URL.revokeObjectURL(objectUrl);
  }
}

/** Fetches a small text/log file (capped at MAX_PREVIEW_BYTES) for inline preview. */
export async function previewRemoteTextFile(
  baseUrl: string,
  token: string,
  segments: string[],
  filename: string,
): Promise<{ content: string; truncated: boolean }> {
  const targetUrl = buildFileServerUrl(baseUrl, [...segments, filename]);
  const res = await safeFetch(targetUrl, {
    method: "GET",
    headers: {
      ...authHeaders(token),
      Range: `bytes=0-${MAX_PREVIEW_BYTES - 1}`,
    },
  });
  if (!res.ok && res.status !== 206) {
    throw new FileBrowserError(`Preview failed (HTTP ${res.status})`, { status: res.status });
  }
  const text = await res.text();
  const truncated = res.status === 206 || text.length >= MAX_PREVIEW_BYTES;
  return { content: text.slice(0, MAX_PREVIEW_BYTES), truncated };
}
