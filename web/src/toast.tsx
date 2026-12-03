import {
  Toast,
  ToastClose,
  ToastRegion,
  ToastTitle,
  createToaster,
} from "@ui-sdk/react/toast";
import { CheckCircle2Icon, InfoIcon, XCircleIcon, XIcon } from "lucide-react";

export type ToastTone = "success" | "info" | "error";

const toaster = createToaster({ duration: 3400 });

export function notify(message: string, tone: ToastTone = "success"): void {
  if (tone === "error") {
    toaster.error(message);
  } else if (tone === "info") {
    toaster.info(message);
  } else {
    toaster.success(message);
  }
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
  return (
    <ToastRegion
      toaster={toaster}
      side="bottom"
      align="end"
      maxVisible={4}
      aria-label="Notifications"
      className="fixed bottom-5 right-5 z-90 flex w-[360px] max-w-[calc(100vw-2rem)] flex-col gap-2 pointer-events-none"
    >
      {(item) => (
        <Toast
          className="pointer-events-auto flex items-center gap-2.5 rounded-lg border border-border bg-popover px-3.5 py-2.5 text-[13px] text-popover-foreground shadow-lg transition-[opacity,transform] duration-150 data-starting-style:translate-y-2 data-starting-style:opacity-0 data-ending-style:opacity-0"
        >
          {item.type === "error" ? (
            <XCircleIcon className="h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
          ) : item.type === "info" ? (
            <InfoIcon className="h-4 w-4 shrink-0 text-blue-600 dark:text-blue-400" aria-hidden="true" />
          ) : (
            <CheckCircle2Icon className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          )}
          <ToastTitle className="flex-1 text-[13px] font-medium leading-snug text-popover-foreground" />
          <ToastClose
            aria-label="Dismiss notification"
            className="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground cursor-pointer"
          >
            <XIcon className="h-3.5 w-3.5" aria-hidden="true" />
          </ToastClose>
        </Toast>
      )}
    </ToastRegion>
  );
}
