import type { ComponentProps, HTMLAttributes, ReactNode } from "react";
import {
  Dialog as UiDialog,
  DialogBackdrop as UiDialogBackdrop,
  DialogClose as UiDialogClose,
  DialogContent as UiDialogContent,
  DialogDescription as UiDialogDescription,
  DialogTitle as UiDialogTitle,
  DialogTrigger as UiDialogTrigger,
} from "@ui-sdk/react/dialog";
import { XIcon } from "lucide-react";
import { cn } from "@/lib/utils";

const Dialog = UiDialog;
const DialogTrigger = UiDialogTrigger;
const DialogClose = UiDialogClose;

function DialogBackdrop({ className, ...props }: ComponentProps<typeof UiDialogBackdrop>) {
  return (
    <UiDialogBackdrop
      className={cn(
        "fixed inset-0 z-50 bg-black/50 backdrop-blur-[2px] transition-opacity duration-150 data-starting-style:opacity-0 data-ending-style:opacity-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function DialogContent({
  className,
  children,
  showClose = true,
  ...props
}: Omit<ComponentProps<typeof UiDialogContent>, "children"> & {
  children?: ReactNode;
  showClose?: boolean;
}) {
  return (
    <UiDialogContent
      className={cn(
        "fixed left-1/2 top-1/2 z-50 grid w-[min(480px,calc(100vw-2rem))] -translate-x-1/2 -translate-y-1/2 gap-4 rounded-xl border border-border bg-background p-6 text-foreground shadow-lg transition-[opacity,scale] duration-150 data-starting-style:scale-95 data-starting-style:opacity-0 data-ending-style:scale-95 data-ending-style:opacity-0 outline-none",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      {children}
      {showClose ? (
        <UiDialogClose
          aria-label="Close"
          className="absolute right-4 top-4 inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring cursor-pointer"
        >
          <XIcon className="h-4 w-4" aria-hidden="true" />
        </UiDialogClose>
      ) : null}
    </UiDialogContent>
  );
}

function DialogHeader({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-header"
      className={cn("flex flex-col gap-1.5 text-left", className)}
      {...props}
    />
  );
}

function DialogFooter({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn("flex flex-col-reverse gap-2 sm:flex-row sm:justify-end", className)}
      {...props}
    />
  );
}

function DialogTitle({ className, ...props }: ComponentProps<typeof UiDialogTitle>) {
  return (
    <UiDialogTitle
      className={cn(
        "text-base font-semibold leading-none tracking-tight text-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function DialogDescription({ className, ...props }: ComponentProps<typeof UiDialogDescription>) {
  return (
    <UiDialogDescription
      className={cn(
        "text-xs text-muted-foreground leading-relaxed",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export {
  Dialog,
  DialogBackdrop,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
};
