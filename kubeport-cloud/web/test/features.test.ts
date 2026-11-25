/**
 * Unit tests for experimental feature toggles (RLJob & AI Sandboxes).
 */
import { beforeEach, describe, expect, it } from "bun:test";
import {
  DEFAULT_EXPERIMENTAL_FEATURES,
  EXPERIMENTAL_STORAGE,
  isExperimentalResourceEnabled,
  setExperimentalFeature,
  storeExperimentalFeatures,
  storedExperimentalFeatures,
} from "../src/features";

function installMockLocalStorage() {
  const map = new Map<string, string>();
  const storage: Storage = {
    get length() {
      return map.size;
    },
    clear() {
      map.clear();
    },
    getItem(key: string) {
      return map.has(key) ? (map.get(key) ?? null) : null;
    },
    key(index: number) {
      return Array.from(map.keys())[index] ?? null;
    },
    removeItem(key: string) {
      map.delete(key);
    },
    setItem(key: string, value: string) {
      map.set(key, String(value));
    },
  };
  Object.defineProperty(globalThis, "localStorage", {
    value: storage,
    configurable: true,
    writable: true,
  });
}

describe("experimental features", () => {
  beforeEach(() => {
    installMockLocalStorage();
  });

  it("disables RL and AI Sandboxes by default", () => {
    const flags = storedExperimentalFeatures();
    expect(flags).toEqual({ rljobs: false, sandboxes: false });
    expect(isExperimentalResourceEnabled("rljobs", flags)).toBe(false);
    expect(isExperimentalResourceEnabled("sandboxclaims", flags)).toBe(false);
    expect(isExperimentalResourceEnabled("sandboxpools", flags)).toBe(false);
    expect(isExperimentalResourceEnabled("sandboxes", flags)).toBe(false);
    // Core workload resources remain enabled
    expect(isExperimentalResourceEnabled("devboxes", flags)).toBe(true);
    expect(isExperimentalResourceEnabled("trainjobs", flags)).toBe(true);
    expect(isExperimentalResourceEnabled("inferservices", flags)).toBe(true);
  });

  it("enables and persists individual experimental features independently", () => {
    const afterRl = setExperimentalFeature("rljobs", true);
    expect(afterRl).toEqual({ rljobs: true, sandboxes: false });
    expect(storedExperimentalFeatures()).toEqual({ rljobs: true, sandboxes: false });
    expect(isExperimentalResourceEnabled("rljobs", afterRl)).toBe(true);
    expect(isExperimentalResourceEnabled("sandboxclaims", afterRl)).toBe(false);

    const afterBoth = setExperimentalFeature("sandboxes", true);
    expect(afterBoth).toEqual({ rljobs: true, sandboxes: true });
    expect(isExperimentalResourceEnabled("sandboxclaims", afterBoth)).toBe(true);
    expect(isExperimentalResourceEnabled("sandboxpools", afterBoth)).toBe(true);
    expect(isExperimentalResourceEnabled("sandboxes", afterBoth)).toBe(true);

    const afterReset = setExperimentalFeature("rljobs", false);
    expect(afterReset).toEqual({ rljobs: false, sandboxes: true });
    setExperimentalFeature("sandboxes", false);
    expect(localStorage.getItem(EXPERIMENTAL_STORAGE)).toBeNull();
  });

  it("handles malformed storage values safely", () => {
    localStorage.setItem(EXPERIMENTAL_STORAGE, "{not-valid-json");
    expect(storedExperimentalFeatures()).toEqual(DEFAULT_EXPERIMENTAL_FEATURES);

    storeExperimentalFeatures({ rljobs: true, sandboxes: false });
    expect(storedExperimentalFeatures()).toEqual({ rljobs: true, sandboxes: false });
  });
});
