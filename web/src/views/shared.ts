/**
 * Shared view pieces: status pills, notices and small formatting helpers.
 *
 * They live here rather than inline so every page spells a phase the same way.
 * A cluster that says "Ready" on one page and "ready" on another is a bug an
 * operator notices before they notice anything else.
 */

import type { Cluster } from "../api";
import { h } from "../dom";

export type Tone = "ready" | "degraded" | "failed" | "live" | "";

/** phaseTone maps a ManagedCluster phase onto a visual tone. */
export function phaseTone(phase: string): Tone {
  switch (phase) {
    case "Ready":
      return "ready";
    case "Degraded":
    case "Pending":
      return "degraded";
    case "Unhealthy":
    case "Failed":
      return "failed";
    default:
      return "";
  }
}

export function pill(label: string, tone: Tone = ""): HTMLElement {
  return h("span", { class: `pill ${tone}`.trim() }, h("span", { class: "dot" }), label);
}

/** clusterPill prefers live agent state over the last probed phase. */
export function clusterPill(c: Cluster): HTMLElement {
  if (c.connectMode === "Tunnel" && !c.agentConnected) {
    return pill("agent offline", "degraded");
  }
  if (c.connectMode === "Tunnel" && c.agentConnected) {
    return pill("agent live", "live");
  }
  return pill(c.phase || "Unknown", phaseTone(c.phase));
}

export function notice(message: string, hint?: string, kind: "warning" | "error" = "warning"): HTMLElement {
  return h(
    "div",
    { class: `notice ${kind === "error" ? "error" : ""}`.trim() },
    h("div", {}, message),
    hint ? h("div", { class: "mono muted", style: "margin-top:6px" }, hint) : null,
  );
}

export function empty(title: string, body?: string): HTMLElement {
  return h("div", { class: "empty" }, h("div", { style: "font-weight:500;color:var(--ink)" }, title), body ? h("div", { style: "margin-top:6px" }, body) : null);
}

export function metric(label: string, value: string, foot?: string): HTMLElement {
  return h(
    "div",
    { class: "card" },
    h("div", { class: "metric-value" }, value),
    h("div", { class: "metric-label eyebrow" }, label),
    foot ? h("div", { class: "mono faint", style: "margin-top:8px" }, foot) : null,
  );
}

export function meter(label: string, used: number, total: number): HTMLElement {
  const pct = total > 0 ? Math.min(100, Math.round((used / total) * 100)) : 0;
  return h(
    "div",
    {},
    h("div", { class: "meter-row" }, h("span", { class: "label" }, label), h("span", { class: "value" }, `${used}/${total}`)),
    h("div", { class: "meter" }, h("span", { style: `width:${pct}%` })),
  );
}

export function timeAgo(iso?: string): string {
  if (!iso) {
    return "—";
  }
  const then = new Date(iso).getTime();
  if (Number.isNaN(then)) {
    return "—";
  }
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) {
    return `${seconds}s ago`;
  }
  if (seconds < 3600) {
    return `${Math.round(seconds / 60)}m ago`;
  }
  if (seconds < 86400) {
    return `${Math.round(seconds / 3600)}h ago`;
  }
  return `${Math.round(seconds / 86400)}d ago`;
}

/** pageHead is the standard title block so every page starts identically. */
export function pageHead(title: string, lede: string, actions?: HTMLElement[]): HTMLElement {
  return h(
    "header",
    { class: "page-head" },
    h("div", {}, h("h1", {}, title), h("p", { class: "lede" }, lede)),
    actions && actions.length ? h("div", { class: "row" }, ...actions) : null,
  );
}
