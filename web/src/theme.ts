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

export function detectSystemTheme(): "light" | "dark" {
  try {
    return window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  } catch {
    return "light";
  }
}

export function applyTheme(mode: ThemeMode): void {
  const root = document.documentElement;
  const resolved = mode === "system" ? detectSystemTheme() : mode;
  if (mode === "system") {
    root.removeAttribute("data-theme");
  } else {
    root.setAttribute("data-theme", mode);
  }
  root.classList.toggle("dark", resolved === "dark");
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

export function useTheme(): [ThemeMode, (mode: ThemeMode) => void] {
  const [mode, setMode] = useState<ThemeMode>(() => {
    const initial = storedTheme();
    applyTheme(initial);
    return initial;
  });

  useEffect(() => {
    applyTheme(mode);
    const mq = window.matchMedia?.("(prefers-color-scheme: dark)");
    const onMedia = () => {
      if (storedTheme() === "system") {
        applyTheme("system");
      }
    };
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
    mq?.addEventListener("change", onMedia);
    window.addEventListener(EVENT_NAME, onChange);
    window.addEventListener("storage", onStorage);
    return () => {
      mq?.removeEventListener("change", onMedia);
      window.removeEventListener(EVENT_NAME, onChange);
      window.removeEventListener("storage", onStorage);
    };
  }, [mode]);

  return [mode, setThemeMode];
}
