import type { ComponentProps, HTMLAttributes, ReactNode } from "react";
import {
  Drawer as UiDrawer,
  DrawerBackdrop as UiDrawerBackdrop,
  DrawerClose as UiDrawerClose,
  DrawerContent as UiDrawerContent,
  DrawerDescription as UiDrawerDescription,
  DrawerTitle as UiDrawerTitle,
  DrawerTrigger as UiDrawerTrigger,
} from "@ui-sdk/react/drawer";
import { XIcon } from "lucide-react";
import { cn } from "@/lib/utils";

function Sheet({ side = "right", ...props }: ComponentProps<typeof UiDrawer>) {
  return <UiDrawer side={side} {...props} />;
}

const SheetTrigger = UiDrawerTrigger;
const SheetClose = UiDrawerClose;

function SheetBackdrop({ className, ...props }: ComponentProps<typeof UiDrawerBackdrop>) {
  return (
    <UiDrawerBackdrop
      className={cn(
        "fixed inset-0 z-50 bg-black/50 transition-opacity duration-150 data-starting-style:opacity-0 data-ending-style:opacity-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SheetContent({
  className,
  wide = false,
  side = "right",
  ...props
}: ComponentProps<typeof UiDrawerContent> & {
  wide?: boolean;
  side?: "left" | "right" | "top" | "bottom";
}) {
  return (
    <UiDrawerContent
      className={cn(
        "relative flex h-dvh max-h-dvh flex-col gap-0 bg-background p-0 text-foreground shadow-lg outline-none",
        side === "left" ? "border-r border-border" : "border-l border-border",
        side === "left"
          ? "w-[min(272px,88vw)]"
          : wide
            ? "w-[min(760px,100vw)]"
            : "w-[min(560px,100vw)]",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SheetHeader({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="sheet-header"
      className={cn(
        "flex shrink-0 items-start justify-between gap-3 border-b border-border px-5 py-4",
        className,
      )}
      {...props}
    />
  );
}

function SheetBody({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="sheet-body"
      className={cn("flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-5 py-4", className)}
      {...props}
    />
  );
}

function SheetFooter({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="sheet-footer"
      className={cn(
        "flex shrink-0 items-center justify-end gap-2 border-t border-border bg-background px-5 py-3",
        className,
      )}
      {...props}
    />
  );
}

function SheetTitle({ className, ...props }: ComponentProps<typeof UiDrawerTitle>) {
  return (
    <UiDrawerTitle
      className={cn(
        "text-[15px] font-semibold tracking-tight text-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SheetDescription({ className, ...props }: ComponentProps<typeof UiDrawerDescription>) {
  return (
    <UiDrawerDescription
      className={cn(
        "text-xs text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SheetCloseButton({ label = "Close" }: { label?: string }) {
  return (
    <UiDrawerClose
      aria-label={label}
      className="inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground opacity-70 transition-opacity outline-none hover:bg-accent hover:text-accent-foreground hover:opacity-100 focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
    >
      <XIcon className="size-4" aria-hidden="true" />
    </UiDrawerClose>
  );
}

function ControlledSheet({
  open,
  onClose,
  wide,
  side = "right",
  ariaLabel,
  className,
  children,
}: {
  open: boolean;
  onClose: () => void;
  wide?: boolean;
  side?: "left" | "right" | "top" | "bottom";
  ariaLabel?: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <Sheet side={side} open={open} onOpenChange={(next) => (!next ? onClose() : undefined)}>
      <SheetBackdrop />
      <SheetContent side={side} wide={wide} aria-label={ariaLabel} className={className}>
        {children}
      </SheetContent>
    </Sheet>
  );
}

export {
  ControlledSheet,
  Sheet,
  SheetBackdrop,
  SheetBody,
  SheetClose,
  SheetCloseButton,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
};
