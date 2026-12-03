import type { SelectHTMLAttributes } from "react";
import { cn } from "@/lib/utils";

const nativeSelectClassName =
  "h-8 rounded-md border border-input bg-background px-2.5 text-[13px] text-foreground shadow-xs transition-colors outline-none focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30 disabled:cursor-not-allowed disabled:opacity-50";

function NativeSelect({ className, ...props }: SelectHTMLAttributes<HTMLSelectElement>) {
  return <select data-slot="native-select" className={cn(nativeSelectClassName, className)} {...props} />;
}

export { NativeSelect, nativeSelectClassName };
