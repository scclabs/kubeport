import type { ComponentProps } from "react";
import { Input as UiInput, InputClear, InputGroup } from "@ui-sdk/react/input";
import { cn } from "@/lib/utils";

type InputProps = ComponentProps<typeof UiInput>;

function Input({ className, ...props }: InputProps) {
  return (
    <UiInput
      className={cn(
        "flex h-8 w-full rounded-md border border-input bg-background px-3 py-1 text-[13px] text-foreground shadow-xs transition-colors placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:border-ring disabled:cursor-not-allowed disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Input, InputClear, InputGroup, type InputProps };
