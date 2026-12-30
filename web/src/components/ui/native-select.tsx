import type { SelectHTMLAttributes } from "react";
import { ChevronDownIcon } from "lucide-react";
import { cn } from "@/lib/utils";

const nativeSelectClassName =
  "h-full w-full appearance-none rounded-md border border-input bg-background py-1 pr-8 pl-2.5 text-[13px] text-foreground shadow-xs transition-[color,box-shadow] outline-none selection:bg-primary selection:text-primary-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:bg-input/30 dark:hover:bg-input/50 dark:aria-invalid:ring-destructive/40 disabled:pointer-events-none disabled:cursor-not-allowed";

function NativeSelect({
  className,
  style,
  ...props
}: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <div
      data-slot="native-select-wrapper"
      className={cn(
        "group/native-select relative inline-flex h-8 w-fit max-w-full items-center has-[select:disabled]:opacity-50",
        className,
      )}
      style={style}
    >
      <select data-slot="native-select" className={nativeSelectClassName} {...props} />
      <ChevronDownIcon
        className="pointer-events-none absolute right-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground opacity-60 select-none"
        aria-hidden="true"
        data-slot="native-select-icon"
      />
    </div>
  );
}

export { NativeSelect, nativeSelectClassName };
