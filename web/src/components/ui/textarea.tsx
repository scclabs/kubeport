import type { ComponentProps } from "react";
import { Textarea as UiTextarea } from "@ui-sdk/react/textarea";
import { cn } from "@/lib/utils";

type TextareaProps = ComponentProps<typeof UiTextarea>;

function Textarea({ className, ...props }: TextareaProps) {
  return (
    <UiTextarea
      className={cn(
        "flex min-h-[76px] w-full rounded-md border border-input bg-background px-3 py-2 text-[13px] leading-relaxed text-foreground shadow-xs transition-[color,box-shadow] outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:bg-input/30 dark:aria-invalid:ring-destructive/40 disabled:cursor-not-allowed disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export { Textarea, type TextareaProps };
