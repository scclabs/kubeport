import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * Read-only key/value presentation shared by the detail drawer and the
 * resource detail page. Keeps label tone, value weight and column rhythm
 * identical everywhere an object is described.
 */

function DetailGrid({
  className,
  columns = 3,
  ...props
}: HTMLAttributes<HTMLDivElement> & { columns?: 1 | 2 | 3 | 4 }) {
  return (
    <div
      data-slot="detail-grid"
      className={cn(
        "grid gap-x-6 gap-y-3.5",
        columns === 1 && "grid-cols-1",
        columns === 2 && "grid-cols-1 sm:grid-cols-2",
        columns === 3 && "grid-cols-1 sm:grid-cols-2 lg:grid-cols-3",
        columns === 4 && "grid-cols-2 lg:grid-cols-4",
        className,
      )}
      {...props}
    />
  );
}

function DetailItem({
  className,
  label,
  value,
  mono,
  ...props
}: HTMLAttributes<HTMLDivElement> & {
  label: ReactNode;
  value: ReactNode;
  mono?: boolean;
}) {
  const empty = value === undefined || value === null || value === "";
  return (
    <div data-slot="detail-item" className={cn("flex min-w-0 flex-col gap-0.5", className)} {...props}>
      <span className="text-[11.5px] font-medium text-muted-foreground">{label}</span>
      <span
        className={cn(
          "break-words text-[13px] leading-relaxed text-foreground",
          mono && "font-mono text-xs tabular-nums",
          empty && "text-muted-foreground",
        )}
      >
        {empty ? "—" : value}
      </span>
    </div>
  );
}

function DetailBlock({
  className,
  label,
  children,
  ...props
}: HTMLAttributes<HTMLDivElement> & { label: ReactNode }) {
  return (
    <div data-slot="detail-block" className={cn("flex min-w-0 flex-col gap-1.5", className)} {...props}>
      <span className="text-[11.5px] font-medium text-muted-foreground">{label}</span>
      <div className="min-w-0 text-[13px] text-foreground">{children}</div>
    </div>
  );
}

export { DetailGrid, DetailItem, DetailBlock };
