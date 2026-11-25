/**
 * Persistent appearance theme manager (`system` | `light` | `dark`).
 *
 * Sets `data-theme` on `<html>` when overridden so CSS variables switch
 * instantaneously without page reload, while clearing the attribute in
 * `system` mode to honor OS `prefers-color-scheme`.
 */

import { useEffect, useState } from "react";

export type ThemeMode = "system" | "light" | "dark";

const STORAGE_KEY = "kp.theme";
const EVENT_NAME = "kp:theme-changed";

export function storedTheme(): ThemeMode {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === "light" || raw === "dark" || raw === "system") {
      return raw;
    }
  } catch {
    /* ignore storage errors */
  }
  return "system";
}

export function applyTheme(mode: ThemeMode): void {
  const root = document.documentElement;
  if (mode === "system") {
    root.removeAttribute("data-theme");
  } else {
    root.setAttribute("data-theme", mode);
  }
}

export function setThemeMode(mode: ThemeMode): void {
  try {
    localStorage.setItem(STORAGE_KEY, mode);
  } catch {
    /* ignore storage errors */
  }
  applyTheme(mode);
  window.dispatchEvent(new CustomEvent<ThemeMode>(EVENT_NAME, { detail: mode }));
}

export function nextThemeMode(cur: ThemeMode): ThemeMode {
  if (cur === "system") return "light";
  if (cur === "light") return "dark";
  return "system";
}

export function detectSystemTheme(): "light" | "dark" {
  try {
    return window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  } catch {
    return "light";
  }
}

export function useTheme(): [ThemeMode, (mode: ThemeMode) => void] {
  const [mode, setMode] = useState<ThemeMode>(() => {
    const initial = storedTheme();
    applyTheme(initial);
    return initial;
  });

  useEffect(() => {
    applyTheme(mode);
    const onChange = (ev: Event) => {
      const next = (ev as CustomEvent<ThemeMode>).detail ?? storedTheme();
      setMode(next);
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === STORAGE_KEY) {
        const next = storedTheme();
        applyTheme(next);
        setMode(next);
      }
    };
    window.addEventListener(EVENT_NAME, onChange);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener(EVENT_NAME, onChange);
      window.removeEventListener("storage", onStorage);
    };
  }, [mode]);

  return [mode, setThemeMode];
}

