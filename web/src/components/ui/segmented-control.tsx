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
        "relative isolate inline-flex h-8 items-center rounded-md bg-muted p-0.5 text-muted-foreground",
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
        "pointer-events-none absolute -z-1 rounded-sm bg-background shadow-xs transition-[top,left,width,height] duration-150 data-[activation-direction=none]:transition-none",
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
        "inline-flex h-7 items-center justify-center gap-1.5 whitespace-nowrap rounded-sm px-2.5 text-xs font-medium text-muted-foreground transition-colors outline-none cursor-pointer hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-checked:text-foreground data-disabled:pointer-events-none data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { SegmentedControlOption, SegmentedControlRoot, SegmentedControlThumb };
