import type { ComponentProps } from "react";
import {
  Pagination as UiPagination,
  PaginationEllipsis as UiPaginationEllipsis,
  PaginationItem as UiPaginationItem,
  PaginationLink as UiPaginationLink,
  PaginationList as UiPaginationList,
  PaginationNext as UiPaginationNext,
  PaginationPrevious as UiPaginationPrevious,
} from "@ui-sdk/react/pagination";
import { ChevronLeftIcon, ChevronRightIcon, MoreHorizontalIcon } from "lucide-react";
import { cn } from "@/lib/utils";

function Pagination({ className, ...props }: ComponentProps<typeof UiPagination>) {
  return (
    <UiPagination
      className={cn(
        "flex items-center",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function PaginationList({ className, ...props }: ComponentProps<typeof UiPaginationList>) {
  return (
    <UiPaginationList
      className={cn(
        "m-0 flex list-none items-center gap-1 p-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

const PaginationItem = UiPaginationItem;

function PaginationLink({ className, ...props }: ComponentProps<typeof UiPaginationLink>) {
  return (
    <UiPaginationLink
      className={cn(
        "inline-flex h-7 min-w-7 items-center justify-center rounded-md border border-transparent px-2 text-xs font-medium text-muted-foreground transition-colors outline-none cursor-pointer hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring data-current:border-border data-current:bg-background data-current:text-foreground data-current:shadow-xs",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function PaginationPrevious({ className, ...props }: ComponentProps<typeof UiPaginationPrevious>) {
  return (
    <UiPaginationPrevious
      aria-label="Previous page"
      className={cn(
        "inline-flex h-7 w-7 items-center justify-center rounded-md border border-input bg-background text-foreground shadow-xs transition-colors outline-none cursor-pointer hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring data-disabled:pointer-events-none data-disabled:opacity-40",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <ChevronLeftIcon className="h-3.5 w-3.5" aria-hidden="true" />
    </UiPaginationPrevious>
  );
}

function PaginationNext({ className, ...props }: ComponentProps<typeof UiPaginationNext>) {
  return (
    <UiPaginationNext
      aria-label="Next page"
      className={cn(
        "inline-flex h-7 w-7 items-center justify-center rounded-md border border-input bg-background text-foreground shadow-xs transition-colors outline-none cursor-pointer hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring data-disabled:pointer-events-none data-disabled:opacity-40",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <ChevronRightIcon className="h-3.5 w-3.5" aria-hidden="true" />
    </UiPaginationNext>
  );
}

function PaginationEllipsis({ className, ...props }: ComponentProps<typeof UiPaginationEllipsis>) {
  return (
    <UiPaginationEllipsis
      className={cn(
        "inline-flex h-7 w-7 items-center justify-center text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <MoreHorizontalIcon className="h-3.5 w-3.5" aria-hidden="true" />
    </UiPaginationEllipsis>
  );
}

export {
  Pagination,
  PaginationEllipsis,
  PaginationItem,
  PaginationLink,
  PaginationList,
  PaginationNext,
  PaginationPrevious,
};
