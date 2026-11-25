/**
 * Experimental feature flags persisted per browser (`kp.experimentalFeatures`).
 *
 * Experimental surfaces — Reinforcement Learning (`rljobs`) and AI Sandboxes
 * (`sandboxclaims`, `sandboxpools`, `sandboxes`) — are hidden by default and
 * only shown in navigation / command palette once explicitly enabled by the
 * user in Global Config (`#/settings`).
 */

import { useEffect, useState } from "react";

export interface ExperimentalFeatures {
  rljobs: boolean;
  sandboxes: boolean;
}

export type ExperimentalFeatureKey = keyof ExperimentalFeatures;

export const EXPERIMENTAL_STORAGE = "kp.experimentalFeatures";
export const EXPERIMENTAL_EVENT = "kp:experimental-changed";

export const DEFAULT_EXPERIMENTAL_FEATURES: ExperimentalFeatures = {
  rljobs: false,
  sandboxes: false,
};

const SANDBOX_RESOURCE_IDS = new Set(["sandboxclaims", "sandboxpools", "sandboxes"]);

function parseFeatures(raw: string | null): ExperimentalFeatures {
  if (!raw) {
    return { ...DEFAULT_EXPERIMENTAL_FEATURES };
  }
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      const rec = parsed as Record<string, unknown>;
      return {
        rljobs: rec.rljobs === true,
        sandboxes: rec.sandboxes === true,
      };
    }
  } catch {
    /* ignore malformed storage */
  }
  return { ...DEFAULT_EXPERIMENTAL_FEATURES };
}

export function storedExperimentalFeatures(): ExperimentalFeatures {
  try {
    return parseFeatures(localStorage.getItem(EXPERIMENTAL_STORAGE));
  } catch {
    return { ...DEFAULT_EXPERIMENTAL_FEATURES };
  }
}

export function storeExperimentalFeatures(next: ExperimentalFeatures): void {
  const normalized: ExperimentalFeatures = {
    rljobs: next.rljobs === true,
    sandboxes: next.sandboxes === true,
  };
  try {
    if (!normalized.rljobs && !normalized.sandboxes) {
      localStorage.removeItem(EXPERIMENTAL_STORAGE);
    } else {
      localStorage.setItem(EXPERIMENTAL_STORAGE, JSON.stringify(normalized));
    }
  } catch {
    /* storage unavailable */
  }
  if (typeof window !== "undefined") {
    window.dispatchEvent(
      new CustomEvent<ExperimentalFeatures>(EXPERIMENTAL_EVENT, { detail: normalized }),
    );
  }
}

export function setExperimentalFeature(key: ExperimentalFeatureKey, enabled: boolean): ExperimentalFeatures {
  const cur = storedExperimentalFeatures();
  const next: ExperimentalFeatures = { ...cur, [key]: enabled };
  storeExperimentalFeatures(next);
  return next;
}

/** Reports whether a resource ID is allowed by the current experimental flags. */
export function isExperimentalResourceEnabled(
  resourceId: string,
  features: ExperimentalFeatures,
): boolean {
  if (resourceId === "rljobs") {
    return features.rljobs;
  }
  if (SANDBOX_RESOURCE_IDS.has(resourceId)) {
    return features.sandboxes;
  }
  return true;
}

export function useExperimentalFeatures(): [
  ExperimentalFeatures,
  (key: ExperimentalFeatureKey, enabled: boolean) => void,
] {
  const [features, setFeatures] = useState<ExperimentalFeatures>(() =>
    storedExperimentalFeatures(),
  );

  useEffect(() => {
    const onLocal = (ev: Event) => {
      const detail = (ev as CustomEvent<ExperimentalFeatures>).detail;
      setFeatures(detail ? { rljobs: detail.rljobs === true, sandboxes: detail.sandboxes === true } : storedExperimentalFeatures());
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === EXPERIMENTAL_STORAGE) {
        setFeatures(storedExperimentalFeatures());
      }
    };
    window.addEventListener(EXPERIMENTAL_EVENT, onLocal);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener(EXPERIMENTAL_EVENT, onLocal);
      window.removeEventListener("storage", onStorage);
    };
  }, []);

  const update = (key: ExperimentalFeatureKey, enabled: boolean) => {
    setFeatures(setExperimentalFeature(key, enabled));
  };

  return [features, update];
}
