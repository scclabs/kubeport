import type { ComponentProps, ReactNode } from "react";
import {
  Tooltip as UiTooltip,
  TooltipArrow as UiTooltipArrow,
  TooltipContent as UiTooltipContent,
  TooltipShortcut as UiTooltipShortcut,
  TooltipTrigger as UiTooltipTrigger,
} from "@ui-sdk/react/tooltip";
import { cn } from "@/lib/utils";

function Tooltip({ delay = 350, ...props }: ComponentProps<typeof UiTooltip>) {
  return <UiTooltip delay={delay} {...props} />;
}

const TooltipTrigger = UiTooltipTrigger;
const TooltipArrow = UiTooltipArrow;
const TooltipShortcut = UiTooltipShortcut;

function TooltipContent({
  className,
  sideOffset = 6,
  ...props
}: ComponentProps<typeof UiTooltipContent>) {
  return (
    <UiTooltipContent
      sideOffset={sideOffset}
      className={cn(
        "z-50 max-w-[260px] rounded-md border border-border/80 bg-foreground px-2.5 py-1 text-xs font-medium text-background shadow-md outline-none origin-(--transform-origin) transition-[opacity,scale] duration-120 data-starting-style:scale-95 data-starting-style:opacity-0 data-ending-style:scale-95 data-ending-style:opacity-0 data-instant:transition-none",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SimpleTooltip({
  content,
  side = "top",
  disabled,
  children,
}: {
  content: ReactNode;
  side?: "top" | "right" | "bottom" | "left";
  disabled?: boolean;
  children: ReactNode;
}) {
  if (!content || disabled) {
    return <>{children}</>;
  }
  return (
    <Tooltip>
      <TooltipTrigger render={children as React.ReactElement} />
      <TooltipContent side={side}>{content}</TooltipContent>
    </Tooltip>
  );
}

export {
  SimpleTooltip,
  Tooltip,
  TooltipArrow,
  TooltipContent,
  TooltipShortcut,
  TooltipTrigger,
};
