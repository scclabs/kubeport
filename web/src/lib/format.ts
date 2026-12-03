import type { K8sObject } from "@/api";

export function ageOf(timestamp?: string): string {
  if (!timestamp) {
    return "—";
  }
  const then = new Date(timestamp).getTime();
  if (Number.isNaN(then)) {
    return "—";
  }
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) {
    return `${minutes}m`;
  }
  const hours = Math.round(minutes / 60);
  if (hours < 48) {
    return `${hours}h`;
  }
  const days = Math.round(hours / 24);
  if (days < 365) {
    return `${days}d`;
  }
  return `${Math.round(days / 365)}y`;
}

export function ageWords(timestamp: string | undefined, t: (key: string, vars?: Record<string, string | number>) => string): string {
  if (!timestamp) {
    return "—";
  }
  const then = new Date(timestamp).getTime();
  if (Number.isNaN(then)) {
    return "—";
  }
  const seconds = Math.max(0, Math.round((Date.now() - then) / 1000));
  if (seconds < 60) {
    return t("common.secondsAgo");
  }
  if (seconds < 3600) {
    return t("common.minutesAgo", { n: Math.round(seconds / 60) });
  }
  if (seconds < 86400) {
    return t("common.hoursAgo", { n: Math.round(seconds / 3600) });
  }
  return t("common.daysAgo", { n: Math.round(seconds / 86400) });
}

export type Tone = "success" | "warning" | "danger" | "info" | "muted";

export function phaseTone(phase: string | undefined): Tone {
  const p = (phase ?? "").toLowerCase();
  if (["running", "ready", "active", "succeeded", "bound", "available", "healthy", "true"].includes(p)) {
    return "success";
  }
  if (["pending", "progressing", "creating", "updating", "warning", "suspended", "terminating", "unknown"].includes(p)) {
    return "warning";
  }
  if (["failed", "error", "crashloopbackoff", "unhealthy", "false", "evicted"].includes(p)) {
    return "danger";
  }
  return "muted";
}

export function conditionsOf(obj: K8sObject | undefined): Array<{ type: string; status: string; reason?: string; message?: string; lastTransitionTime?: string }> {
  const raw = (obj?.status as { conditions?: unknown } | undefined)?.conditions;
  if (!Array.isArray(raw)) {
    return [];
  }
  return raw
    .filter((item): item is Record<string, unknown> => typeof item === "object" && item !== null)
    .map((item) => ({
      type: String(item.type ?? ""),
      status: String(item.status ?? ""),
      reason: item.reason ? String(item.reason) : undefined,
      message: item.message ? String(item.message) : undefined,
      lastTransitionTime: item.lastTransitionTime ? String(item.lastTransitionTime) : undefined,
    }))
    .filter((item) => item.type !== "");
}

export function phaseOf(obj: K8sObject | undefined): string | undefined {
  const status = obj?.status as { phase?: unknown } | undefined;
  if (status && typeof status.phase === "string") {
    return status.phase;
  }
  const ready = conditionsOf(obj).find((condition) => condition.type === "Ready");
  if (ready) {
    return ready.status === "True" ? "Ready" : "NotReady";
  }
  return undefined;
}

export function readyOf(obj: K8sObject | undefined): boolean | undefined {
  const ready = conditionsOf(obj).find((condition) => condition.type === "Ready");
  if (ready) {
    return ready.status === "True";
  }
  const phase = phaseOf(obj);
  if (!phase) {
    return undefined;
  }
  return phaseTone(phase) === "success";
}

export function specOf(obj: K8sObject | undefined): Record<string, unknown> {
  return (obj?.spec as Record<string, unknown> | undefined) ?? {};
}

export function numberAt(value: unknown): number | undefined {
  if (typeof value === "number" && Number.isFinite(value)) {
    return value;
  }
  if (typeof value === "string" && value.trim() !== "") {
    const n = Number(value);
    if (Number.isFinite(n)) {
      return n;
    }
  }
  return undefined;
}

export function stringAt(value: unknown): string | undefined {
  if (typeof value === "string" && value !== "") {
    return value;
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  return undefined;
}

export function humanNumber(value: number, digits = 1): string {
  if (!Number.isFinite(value)) {
    return "—";
  }
  if (Math.abs(value) >= 1_000_000) {
    return `${(value / 1_000_000).toFixed(digits)}M`;
  }
  if (Math.abs(value) >= 1_000) {
    return `${(value / 1_000).toFixed(digits)}k`;
  }
  if (Number.isInteger(value)) {
    return String(value);
  }
  return value.toFixed(digits);
}

export function formatDurationHours(hours: number): string {
  if (!Number.isFinite(hours)) {
    return "—";
  }
  if (hours < 1) {
    return `${Math.round(hours * 60)}m`;
  }
  if (hours < 48) {
    return `${hours.toFixed(1)}h`;
  }
  return `${(hours / 24).toFixed(1)}d`;
}

/** First replica / image / resource hint extracted from a workload spec. */
export function workloadSummary(obj: K8sObject): {
  replicas?: number;
  images: string[];
  gpu?: string;
} {
  const spec = specOf(obj);
  const search: Record<string, unknown>[] = [spec];
  const template = (spec.template as Record<string, unknown> | undefined) ?? undefined;
  if (template) {
    search.push(template);
    const podSpec = ((template.spec as Record<string, unknown> | undefined)?.containers ?? []) as unknown;
    if (Array.isArray(podSpec)) {
      search.push({ containers: podSpec });
    }
  }
  const replicas =
    numberAt(spec.replicas) ??
    numberAt((spec.scale as Record<string, unknown> | undefined)?.replicas) ??
    numberAt((spec.worker as Record<string, unknown> | undefined)?.replicas);

  const images = new Set<string>();
  for (const candidate of search) {
    const containers = (candidate.containers as unknown[] | undefined) ?? [];
    for (const container of containers) {
      if (typeof container === "object" && container) {
        const image = stringAt((container as Record<string, unknown>).image);
        if (image) {
          images.add(image);
        }
      }
    }
    const init = (candidate.initContainers as unknown[] | undefined) ?? [];
    for (const container of init) {
      if (typeof container === "object" && container) {
        const image = stringAt((container as Record<string, unknown>).image);
        if (image) {
          images.add(image);
        }
      }
    }
  }

  let gpu: string | undefined;
  for (const candidate of search) {
    const resources = (candidate.resources as Record<string, unknown> | undefined) ?? undefined;
    const limits = resources?.limits as Record<string, unknown> | undefined;
    if (limits) {
      const g = stringAt(limits["nvidia.com/gpu"]) ?? stringAt(limits["amd.com/gpu"]);
      if (g) {
        gpu = g;
        break;
      }
    }
  }

  return {
    replicas,
    images: [...images],
    gpu,
  };
}

export function deepGet(obj: unknown, path: string): unknown {
  let current: unknown = obj;
  for (const part of path.split(".")) {
    if (typeof current !== "object" || current === null) {
      return undefined;
    }
    current = (current as Record<string, unknown>)[part];
  }
  return current;
}

export function titleCase(value: string): string {
  return value
    .replace(/[-_]/g, " ")
    .replace(/\b\w/g, (char) => char.toUpperCase());
}
