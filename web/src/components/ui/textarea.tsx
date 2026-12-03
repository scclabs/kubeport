import type { ComponentProps } from "react";
import { Textarea as UiTextarea } from "@ui-sdk/react/textarea";
import { cn } from "@/lib/utils";

type TextareaProps = ComponentProps<typeof UiTextarea>;

function Textarea({ className, ...props }: TextareaProps) {
  return (
    <UiTextarea
      className={cn(
        "flex min-h-[76px] w-full rounded-md border border-input bg-background px-3 py-2 text-[13px] leading-relaxed text-foreground shadow-xs transition-colors placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30 focus-visible:outline-none disabled:cursor-not-allowed disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Textarea, type TextareaProps };
