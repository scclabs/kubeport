import type { ComponentProps } from "react";
import { Label as UiLabel } from "@ui-sdk/react/label";
import { cn } from "@/lib/utils";

type LabelProps = ComponentProps<typeof UiLabel>;

function Label({ className, ...props }: LabelProps) {
  return (
    <UiLabel
      className={cn(
        "flex items-center gap-1.5 text-[13px] font-medium leading-none text-foreground select-none group-data-[disabled=true]:pointer-events-none group-data-[disabled=true]:opacity-50 peer-disabled:cursor-not-allowed peer-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Label, type LabelProps };
