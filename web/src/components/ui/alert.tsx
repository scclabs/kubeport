import type { HTMLAttributes } from "react";
import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "@/lib/utils";

const alertVariants = cva(
  "relative w-full rounded-lg border px-3.5 py-2.5 text-[13px] flex items-start gap-2.5",
  {
    variants: {
      variant: {
        default: "border-border bg-card text-card-foreground",
        info: "border-blue-500/20 bg-blue-500/8 text-foreground dark:bg-blue-500/12",
        warning: "border-amber-500/25 bg-amber-500/8 text-foreground dark:bg-amber-500/12",
        destructive: "border-destructive/25 bg-destructive/8 text-foreground dark:bg-destructive/15",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  },
);

type AlertProps = HTMLAttributes<HTMLDivElement> & VariantProps<typeof alertVariants>;

function Alert({ className, variant, ...props }: AlertProps) {
  return (
    <div
      role="alert"
      data-slot="alert"
      className={cn(alertVariants({ variant }), className)}
      {...props}
    />
  );
}

function AlertTitle({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("font-medium leading-snug text-foreground", className)} {...props} />;
}

function AlertDescription({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn("mt-0.5 text-xs text-muted-foreground", className)} {...props} />;
}

export { Alert, AlertDescription, AlertTitle, alertVariants };
