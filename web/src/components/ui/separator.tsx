import type { ComponentProps } from "react";
import { Separator as UiSeparator } from "@ui-sdk/react/separator";
import { cn } from "@/lib/utils";

function Separator({ className, ...props }: ComponentProps<typeof UiSeparator>) {
  return (
    <UiSeparator
      className={cn(
        "shrink-0 bg-border data-[orientation=horizontal]:h-px data-[orientation=horizontal]:w-full data-[orientation=vertical]:h-full data-[orientation=vertical]:w-px",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Separator };
