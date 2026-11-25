/**
 * Lightweight global toast notification host.
 *
 * Any component can call `notify("Created DevBox ml-dev", "success")` without
 * threading callbacks through every drawer and form.
 */

import { useEffect, useState } from "react";

export type ToastTone = "success" | "info" | "error";

interface ToastItem {
  id: number;
  message: string;
  tone: ToastTone;
}

const EVENT_NAME = "kp:toast";
let seq = 1;

export function notify(message: string, tone: ToastTone = "success"): void {
  window.dispatchEvent(
    new CustomEvent<ToastItem>(EVENT_NAME, {
      detail: { id: seq++, message, tone },
    }),
  );
}

export async function copyText(text: string, label = "Copied to clipboard"): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    notify(label, "info");
  } catch {
    notify("Clipboard unavailable in this browser context", "error");
  }
}

export function ToastHost() {
  const [items, setItems] = useState<ToastItem[]>([]);

  useEffect(() => {
    const onToast = (ev: Event) => {
      const item = (ev as CustomEvent<ToastItem>).detail;
      if (!item) return;
      setItems((prev) => [...prev.slice(-3), item]);
      window.setTimeout(() => {
        setItems((prev) => prev.filter((t) => t.id !== item.id));
      }, 3400);
    };
    window.addEventListener(EVENT_NAME, onToast);
    return () => window.removeEventListener(EVENT_NAME, onToast);
  }, []);

  if (items.length === 0) {
    return null;
  }

  return (
    <div className="toast-host" role="status" aria-live="polite">
      {items.map((t) => (
        <div key={t.id} className={`toast toast-${t.tone}`}>
          <span className={`toast-dot ${t.tone}`} />
          <span className="toast-msg">{t.message}</span>
          <button
            type="button"
            className="toast-close"
            aria-label="Dismiss notification"
            onClick={() => setItems((prev) => prev.filter((x) => x.id !== t.id))}
          >
            ×
          </button>
        </div>
      ))}
    </div>
  );
}
