import type { ComponentProps } from "react";
import {
  SegmentedControl as UiSegmentedControl,
  SegmentedControlIndicator,
  SegmentedControlItem as UiSegmentedControlItem,
} from "@ui-sdk/react/segmented-control";
import { cn } from "@/lib/utils";

function SegmentedControlRoot({
  className,
  ...props
}: ComponentProps<typeof UiSegmentedControl>) {
  return (
    <UiSegmentedControl
      className={cn(
        "relative isolate inline-flex h-8 items-center rounded-lg bg-muted p-[3px] text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SegmentedControlThumb({
  className,
  ...props
}: ComponentProps<typeof SegmentedControlIndicator>) {
  return (
    <SegmentedControlIndicator
      className={cn(
        "pointer-events-none absolute -z-1 rounded-md border border-transparent bg-background shadow-xs transition-[top,left,width,height] duration-150 dark:border-input dark:bg-input/30 data-[activation-direction=none]:transition-none",
        typeof className === "string" ? className : undefined,
      )}
      style={{
        top: "var(--segmented-control-indicator-top)",
        left: "var(--segmented-control-indicator-left)",
        width: "var(--segmented-control-indicator-width)",
        height: "var(--segmented-control-indicator-height)",
      }}
      {...props}
    />
  );
}

function SegmentedControlOption({
  className,
  ...props
}: ComponentProps<typeof UiSegmentedControlItem>) {
  return (
    <UiSegmentedControlItem
      className={cn(
        "inline-flex h-[calc(100%-1px)] items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-2.5 text-xs font-medium text-muted-foreground transition-colors outline-none cursor-pointer hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 data-checked:text-foreground data-disabled:pointer-events-none data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { SegmentedControlOption, SegmentedControlRoot, SegmentedControlThumb };
