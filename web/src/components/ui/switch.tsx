import type { ComponentProps } from "react";
import { Switch as UiSwitch, SwitchThumb } from "@ui-sdk/react/switch";
import { cn } from "@/lib/utils";

type SwitchProps = ComponentProps<typeof UiSwitch>;

function Switch({ className, ...props }: SwitchProps) {
  return (
    <UiSwitch
      className={cn(
        "peer inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full border-2 border-transparent bg-input shadow-xs transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background data-checked:bg-primary data-disabled:cursor-not-allowed data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <SwitchThumb className="pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm ring-0 transition-transform data-checked:translate-x-4 data-unchecked:translate-x-0" />
    </UiSwitch>
  );
}

export { Switch, type SwitchProps };
