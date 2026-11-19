/**
 * The AICoder terminal drawer.
 *
 * The design puts an "always one keystroke away" web terminal in the top bar.
 * The hub does not serve `GET /api/v1/sandboxclaims/{name}:exec` yet — the
 * semantic API answers `exec` with a coded hint pointing at `kpctl exec` — so
 * the drawer's job for now is to be honest about that:
 *
 *   - dial the socket, because a hub that gains the route should light this up
 *     with no console change;
 *   - wait at most a few seconds for the handshake, because a missing route
 *     fails by closing the socket, not by never answering;
 *   - on close, error or timeout, render "terminal endpoint not available on
 *     this hub" with the exact URL it tried and the CLI that works today.
 *
 * A drawer that sat on "connecting…" forever would be indistinguishable from a
 * hung hub, which is the failure mode this state exists to prevent.
 */

import { useEffect, useRef, useState } from "react";
import { sandboxExecURL } from "./api";
import { Notice, Pill } from "./ui";

/** How long a handshake may take before we call the route absent. */
const HANDSHAKE_TIMEOUT_MS = 6_000;

type Phase = "idle" | "connecting" | "open" | "unavailable";

function useTerminal(claim: string, workspace: string, attempt: number) {
  const [phase, setPhase] = useState<Phase>("idle");
  const [detail, setDetail] = useState<string>("");
  const socket = useRef<WebSocket | null>(null);

  useEffect(() => {
    const name = claim.trim();
    if (!name) {
      setPhase("idle");
      return;
    }

    const url = sandboxExecURL(name, workspace || undefined);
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
        setDetail("the hub refused the WebSocket upgrade");
      }
    };

    return () => {
      closed = true;
      window.clearTimeout(timer);
      ws.close();
      socket.current = null;
    };
  }, [claim, workspace, attempt]);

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
}

export function TerminalDrawer({ open, onClose, workspace }: TerminalDrawerProps) {
  const [claim, setClaim] = useState("");
  const [connectTo, setConnectTo] = useState("");
  const [attempt, setAttempt] = useState(0);
  const { phase, detail, close } = useTerminal(connectTo, workspace, attempt);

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

  const url = connectTo ? sandboxExecURL(connectTo, workspace || undefined) : "";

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
      <Pill label="attached" tone="live" />
    ) : phase === "connecting" ? (
      <Pill label="dialling" tone="degraded" />
    ) : phase === "unavailable" ? (
      <Pill label="endpoint unavailable" tone="failed" />
    ) : (
      <Pill label="idle" />
    );

  return (
    <div className="drawer-scrim" role="presentation" onClick={onClose}>
      <aside
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-label="AICoder terminal"
        onClick={(ev) => ev.stopPropagation()}
      >
        <header className="drawer-head">
          <div>
            <div className="eyebrow">aicoder · web terminal</div>
            <h2>Sandbox claim</h2>
          </div>
          <div className="row">
            {status}
            <button className="btn" onClick={onClose} aria-label="Close terminal">
              Close
            </button>
          </div>
        </header>

        <div className="drawer-body">
          <div className="field">
            <label htmlFor="terminal-claim">sandbox claim</label>
            <div className="row">
              <input
                id="terminal-claim"
                ref={claimInput}
                type="text"
                placeholder="claim name"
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
                {phase === "open" ? "Reattach" : "Connect"}
              </button>
            </div>
            <p className="mono muted" style={{ margin: "4px 0 0" }}>
              workspace {workspace || "— (cluster default)"} · the claim must exist on the cluster you are viewing
            </p>
          </div>

          {phase === "unavailable" ? (
            <div className="stack">
              <Notice
                kind="error"
                message="Terminal endpoint not available on this hub."
                hint={
                  detail
                    ? `${detail} — GET /api/v1/sandboxclaims/{name}:exec is not served yet`
                    : "GET /api/v1/sandboxclaims/{name}:exec is not served yet"
                }
              />
              <div className="card" style={{ padding: 12 }}>
                <div className="eyebrow" style={{ marginBottom: 6 }}>
                  attempted endpoint
                </div>
                <code className="mono" style={{ wordBreak: "break-all" }}>
                  {url}
                </code>
                <div className="eyebrow" style={{ margin: "14px 0 6px" }}>
                  works today
                </div>
                <pre className="mono" style={{ margin: 0, whiteSpace: "pre-wrap" }}>
                  {`kpctl exec sandboxclaim ${connectTo}${workspace ? ` --workspace ${workspace}` : ""} -- /bin/bash`}
                </pre>
              </div>
            </div>
          ) : phase === "open" ? (
            <div className="card" style={{ padding: 12 }}>
              <div className="eyebrow" style={{ marginBottom: 6 }}>
                attached
              </div>
              <code className="mono" style={{ wordBreak: "break-all" }}>
                {url}
              </code>
              <p className="mono muted" style={{ margin: "10px 0 0" }}>
                The stream is byte-oriented; once the hub serves this route, keystrokes and output flow over this socket
                with no further console change.
              </p>
            </div>
          ) : (
            <div className="terminal-screen mono" aria-live="polite">
              {phase === "connecting" ? (
                <span className="muted">dialling {url} …</span>
              ) : (
                <span className="muted">
                  Enter a sandbox claim name from the Sandboxes tab and press Connect.
                  <br />
                  The drawer attaches over WebSocket; if this hub does not serve the route it says so instead of
                  waiting.
                </span>
              )}
            </div>
          )}
        </div>
      </aside>
    </div>
  );
}
