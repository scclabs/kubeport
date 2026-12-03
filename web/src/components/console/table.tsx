import type { HTMLAttributes, ReactNode, TdHTMLAttributes, ThHTMLAttributes } from "react";
import { cn } from "@/lib/utils";

/**
 * Presentational table primitives for every console list.
 * Views keep their own data logic; only the chrome is shared here so
 * header weight, row rhythm, hairlines and hover states stay identical.
 */

function DataTable({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="data-table"
      className={cn(
        "w-full overflow-x-auto rounded-xl border border-border/80 bg-card shadow-xs",
        className,
      )}
      {...props}
    />
  );
}

function Table({ className, ...props }: HTMLAttributes<HTMLTableElement>) {
  return (
    <table
      data-slot="table"
      className={cn("w-full caption-bottom border-collapse text-[13px] tabular-nums", className)}
      {...props}
    />
  );
}

function TableHeader({ className, ...props }: HTMLAttributes<HTMLTableSectionElement>) {
  return (
    <thead
      data-slot="table-header"
      className={cn("bg-muted/50 [&_tr]:border-b [&_tr]:border-border/70", className)}
      {...props}
    />
  );
}

function TableBody({ className, ...props }: HTMLAttributes<HTMLTableSectionElement>) {
  return (
    <tbody
      data-slot="table-body"
      className={cn("[&_tr:last-child]:border-0", className)}
      {...props}
    />
  );
}

function TableRow({ className, ...props }: HTMLAttributes<HTMLTableRowElement>) {
  return (
    <tr
      data-slot="table-row"
      className={cn(
        "group/row border-b border-border/50 bg-card transition-colors hover:bg-muted/40 data-[state=selected]:bg-primary/[0.06]",
        className,
      )}
      {...props}
    />
  );
}

function TableHead({ className, ...props }: ThHTMLAttributes<HTMLTableCellElement>) {
  return (
    <th
      data-slot="table-head"
      className={cn(
        "h-9 whitespace-nowrap px-3.5 text-left align-middle text-xs font-medium text-muted-foreground select-none",
        className,
      )}
      {...props}
    />
  );
}

function TableCell({ className, ...props }: TdHTMLAttributes<HTMLTableCellElement>) {
  return (
    <td
      data-slot="table-cell"
      className={cn("px-3.5 py-3 align-middle text-[13px] text-foreground whitespace-nowrap", className)}
      {...props}
    />
  );
}

function TableActionHead({ className, ...props }: ThHTMLAttributes<HTMLTableCellElement>) {
  return (
    <TableHead
      className={cn(
        "sticky right-0 z-10 bg-muted/95 backdrop-blur-xs text-right shadow-[-6px_0_10px_-6px_rgba(9,9,11,0.06)] dark:shadow-[-6px_0_12px_-6px_rgba(0,0,0,0.5)]",
        className,
      )}
      {...props}
    />
  );
}

function TableActionCell({ className, ...props }: TdHTMLAttributes<HTMLTableCellElement>) {
  return (
    <TableCell
      className={cn(
        "sticky right-0 z-10 bg-card text-right transition-colors group-hover/row:bg-muted/60 group-data-[state=selected]/row:bg-accent shadow-[-6px_0_10px_-6px_rgba(9,9,11,0.06)] dark:shadow-[-6px_0_12px_-6px_rgba(0,0,0,0.5)]",
        className,
      )}
      {...props}
    />
  );
}

function TableEmpty({ children, colSpan }: { children: ReactNode; colSpan: number }) {
  return (
    <TableRow className="hover:bg-transparent">
      <TableCell colSpan={colSpan} className="p-0 whitespace-normal">
        {children}
      </TableCell>
    </TableRow>
  );
}

export {
  DataTable,
  Table,
  TableActionCell,
  TableActionHead,
  TableBody,
  TableCell,
  TableEmpty,
  TableHead,
  TableHeader,
  TableRow,
};
