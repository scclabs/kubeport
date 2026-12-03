import type { ComponentProps } from "react";
import { Label as UiLabel } from "@ui-sdk/react/label";
import { cn } from "@/lib/utils";

type LabelProps = ComponentProps<typeof UiLabel>;

function Label({ className, ...props }: LabelProps) {
  return (
    <UiLabel
      className={cn(
        "text-[13px] font-medium leading-none text-foreground select-none peer-disabled:cursor-not-allowed peer-disabled:opacity-70",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Label, type LabelProps };
