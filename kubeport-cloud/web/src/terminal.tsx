/**
 * The web terminal drawer.
 *
 * The design puts an "always one keystroke away" web terminal in the sidebar.
 * The API server does not serve `GET /api/v1/sandboxclaims/{name}:exec` yet — the
 * semantic API answers `exec` with a coded hint pointing at `kpctl exec` — so
 * the drawer's job for now is to be honest about that:
 *
 *   - dial the socket, because an API server that gains the route should light
 *     this up with no console change;
 *   - wait at most a few seconds for the handshake, because a missing route
 *     fails by closing the socket, not by never answering;
 *   - on close, error or timeout, render "terminal endpoint not available on
 *     this server" with the exact URL it tried and the CLI that works today.
 *
 * A drawer that sat on "connecting…" forever would be indistinguishable from a
 * hung server, which is the failure mode this state exists to prevent.
 */

import { useEffect, useRef, useState } from "react";
import { sandboxExecURL, type ManagedCluster } from "./api";
import { Notice, Pill } from "./ui";
import { CloseIcon } from "./icons";
import { useI18n } from "./i18n";

/** How long a handshake may take before we call the route absent. */
const HANDSHAKE_TIMEOUT_MS = 6_000;

type Phase = "idle" | "connecting" | "open" | "unavailable";

function useTerminal(claim: string, workspace: string, cluster: string, attempt: number) {
  const [phase, setPhase] = useState<Phase>("idle");
  const [detail, setDetail] = useState<string>("");
  const socket = useRef<WebSocket | null>(null);

  useEffect(() => {
    const name = claim.trim();
    if (!name) {
      setPhase("idle");
      return;
    }

    const url = sandboxExecURL(name, workspace || undefined, cluster || undefined);
    let closed = false;
    let opened = false;
    setPhase("connecting");
    setDetail("");

    let ws: WebSocket;
    try {
      ws = new WebSocket(url);
    } catch (err) {
      setPhase("unavailable");
      setDetail(err instanceof Error ? err.message : String(err));
      return;
    }
    socket.current = ws;

    // A socket whose route does not exist closes without an `open`; the
    // timeout is the safety net for a proxy that swallows the upgrade
    // instead of refusing it.
    const timer = window.setTimeout(() => {
      if (!opened && !closed) {
        closed = true;
        ws.close();
        setPhase("unavailable");
        setDetail(`no answer within ${HANDSHAKE_TIMEOUT_MS / 1000}s`);
      }
    }, HANDSHAKE_TIMEOUT_MS);

    ws.onopen = () => {
      if (closed) {
        return;
      }
      opened = true;
      window.clearTimeout(timer);
      setPhase("open");
    };
    ws.onerror = () => {
      if (closed) {
        return;
      }
      opened = false;
    };
    ws.onclose = (ev) => {
      window.clearTimeout(timer);
      if (closed) {
        return;
      }
      closed = true;
      if (opened) {
        setPhase("unavailable");
        setDetail(`connection closed (${ev.code}${ev.reason ? `: ${ev.reason}` : ""})`);
      } else {
        setPhase("unavailable");
        setDetail("the API server refused the WebSocket upgrade");
      }
    };

    return () => {
      closed = true;
      window.clearTimeout(timer);
      ws.close();
      socket.current = null;
    };
  }, [claim, workspace, cluster, attempt]);

  const close = () => {
    socket.current?.close();
    socket.current = null;
    setPhase("idle");
    setDetail("");
  };

  return { phase, detail, close };
}

export interface TerminalDrawerProps {
  open: boolean;
  onClose: () => void;
  workspace: string;
  clusters?: ManagedCluster[];
}

export function TerminalDrawer({ open, onClose, workspace, clusters }: TerminalDrawerProps) {
  const { locale, t } = useI18n();
  const zh = locale === "zh";
  const clusterOptions = clusters ?? [];
  const [claim, setClaim] = useState("");
  const [connectTo, setConnectTo] = useState("");
  const [targetCluster, setTargetCluster] = useState(() => clusterOptions[0]?.name || "");
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!targetCluster && clusterOptions.length > 0) {
      setTargetCluster(clusterOptions[0].name);
    }
  }, [clusterOptions, targetCluster]);
  const effectiveCluster = targetCluster || clusterOptions[0]?.name || "";
  const { phase, detail, close } = useTerminal(connectTo, workspace, effectiveCluster, attempt);

  // Closing the drawer must also drop the socket: an operator who shuts the
  // panel expects the connection to be gone, not detached in a background tab.
  // Only the open→closed edge acts, so mounting an already-open drawer does
  // not tear down the socket it just created.
  const wasOpen = useRef(false);
  useEffect(() => {
    if (wasOpen.current && !open) {
      close();
    }
    wasOpen.current = open;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // Escape is the second way out of a modal, and the one a keyboard user
  // reaches for first.
  useEffect(() => {
    if (!open) {
      return;
    }
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        onClose();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  const claimInput = useRef<HTMLInputElement | null>(null);
  useEffect(() => {
    if (open) {
      claimInput.current?.focus();
    }
  }, [open]);

  if (!open) {
    return null;
  }

  const url = connectTo
    ? sandboxExecURL(connectTo, workspace || undefined, effectiveCluster || undefined)
    : "";

  const dial = () => {
    const name = claim.trim();
    if (!name) {
      return;
    }
    setConnectTo(name);
    setAttempt((n) => n + 1);
  };

  const status =
    phase === "open" ? (
      <Pill label={zh ? "已连接" : "attached"} tone="live" />
    ) : phase === "connecting" ? (
      <Pill label={zh ? "连接中" : "dialling"} tone="degraded" />
    ) : phase === "unavailable" ? (
      <Pill label={zh ? "端点未开放" : "endpoint unavailable"} tone="failed" />
    ) : (
      <Pill label={zh ? "待连接" : "idle"} />
    );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <aside
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-label={t("shell.openTerminal")}
        onClick={(ev) => ev.stopPropagation()}
      >
        <header className="drawer-head">
          <div>
            <div className="eyebrow">{zh ? "Web 终端 (Sandbox Exec)" : "Web terminal"}</div>
            <h2>{zh ? "连接沙箱实例" : "Sandbox claim"}</h2>
          </div>
          <div className="row" style={{ gap: 8 }}>
            {status}
            <button type="button" className="drawer-close-btn" onClick={onClose} aria-label={t("common.close")}>
              <CloseIcon />
            </button>
          </div>
        </header>

        <div className="drawer-body">
          {clusterOptions.length > 1 ? (
            <div className="field">
              <label htmlFor="terminal-cluster">{zh ? "目标集群" : "Target cluster"}</label>
              <select
                id="terminal-cluster"
                value={effectiveCluster}
                disabled={phase === "connecting"}
                onChange={(ev) => setTargetCluster(ev.target.value)}
              >
                {clusterOptions.map((c) => (
                  <option key={c.name} value={c.name}>
                    {c.region ? `[${c.region}] ` : ""}
                    {c.displayName ? `${c.displayName} (${c.name})` : c.name}
                  </option>
                ))}
              </select>
            </div>
          ) : null}
          <div className="field">
            <label htmlFor="terminal-claim">{zh ? "沙箱申请名称 (SandboxClaim)" : "Sandbox claim"}</label>
            <div className="row">
              <input
                id="terminal-claim"
                ref={claimInput}
                type="text"
                placeholder={zh ? "输入 SandboxClaim 名称" : "claim name"}
                value={claim}
                spellCheck={false}
                autoComplete="off"
                style={{ flex: "1 1 180px" }}
                onChange={(ev) => setClaim(ev.target.value)}
                onKeyDown={(ev) => {
                  if (ev.key === "Enter") {
                    dial();
                  }
                }}
              />
              <button className="btn primary" onClick={dial} disabled={phase === "connecting"}>
                {phase === "open" ? (zh ? "重新连接" : "Reattach") : zh ? "连接" : "Connect"}
              </button>
            </div>
            <p className="muted" style={{ margin: "4px 0 0", fontSize: 12 }}>
              {zh
                ? `工作空间：${workspace || "—（集群默认）"}${effectiveCluster ? ` · 目标集群：${effectiveCluster}` : ""}`
                : `workspace ${workspace || "— (cluster default)"}${effectiveCluster ? ` · cluster ${effectiveCluster}` : ""}`}
            </p>
          </div>

          {phase === "unavailable" ? (
            <div className="stack">
              <Notice
                kind="error"
                message={zh ? "当前 API Server 暂未开放 WebSocket 终端直连端点。" : "Terminal endpoint not available on this API server."}
                hint={
                  detail
                    ? `${detail} — GET /api/v1/sandboxclaims/{name}:exec is not served yet`
                    : "GET /api/v1/sandboxclaims/{name}:exec is not served yet"
                }
              />
              <div className="card" style={{ padding: 12 }}>
                <div className="eyebrow" style={{ marginBottom: 6 }}>
                  {zh ? "尝试握手的端点" : "attempted endpoint"}
                </div>
                <code className="mono" style={{ wordBreak: "break-all" }}>
                  {url}
                </code>
                <div className="eyebrow" style={{ margin: "14px 0 6px" }}>
                  {zh ? "当前可用 CLI 命令" : "works today"}
                </div>
                <pre className="mono" style={{ margin: 0, whiteSpace: "pre-wrap" }}>
                  {`kpctl sandbox exec ${connectTo}${workspace ? ` --workspace ${workspace}` : ""} -- /bin/bash`}
                </pre>
              </div>
            </div>
          ) : phase === "open" ? (
            <div className="card" style={{ padding: 12 }}>
              <div className="eyebrow" style={{ marginBottom: 6 }}>
                {zh ? "已建立连接" : "attached"}
              </div>
              <code className="mono" style={{ wordBreak: "break-all" }}>
                {url}
              </code>
              <p className="muted" style={{ margin: "10px 0 0", fontSize: 12 }}>
                {zh
                  ? "WebSocket 字节流已就绪；当服务端启用该路由后，终端按键与标准输出将直接通过此连接双向传输。"
                  : "The stream is byte-oriented; once kp-apiserver serves this route, keystrokes and output flow over this socket with no further console change."}
              </p>
            </div>
          ) : (
            <div className="terminal-screen mono" aria-live="polite">
              {phase === "connecting" ? (
                <span className="muted">dialling {url} …</span>
              ) : (
                <span className="muted">
                  {zh ? (
                    <>
                      请在上方输入「AI 沙箱 → 沙箱申请」中的实例名称并点击「连接」。
                      <br />
                      抽屉将发起 WebSocket 握手；若当前 API Server 未暴露该路由，将在数秒内明确提示并给出等效 `kpctl` 命令。
                    </>
                  ) : (
                    <>
                      Enter a sandbox claim name from the Sandboxes tab and press Connect.
                      <br />
                      The drawer attaches over WebSocket; if kp-apiserver does not serve the route it says so instead of
                      waiting.
                    </>
                  )}
                </span>
              )}
            </div>
          )}
        </div>
      </aside>
    </div>
  );
}
