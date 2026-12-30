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
import { buttonVariants } from "@/components/ui/button";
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
        buttonVariants({ variant: "ghost", size: "icon-sm" }),
        "min-w-7 px-2 text-xs text-muted-foreground no-underline data-current:border data-current:border-input data-current:bg-background data-current:text-foreground data-current:shadow-xs dark:data-current:bg-input/30",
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
        buttonVariants({ variant: "outline", size: "icon-sm" }),
        "data-disabled:pointer-events-none data-disabled:opacity-40",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <ChevronLeftIcon className="size-3.5" aria-hidden="true" />
    </UiPaginationPrevious>
  );
}

function PaginationNext({ className, ...props }: ComponentProps<typeof UiPaginationNext>) {
  return (
    <UiPaginationNext
      aria-label="Next page"
      className={cn(
        buttonVariants({ variant: "outline", size: "icon-sm" }),
        "data-disabled:pointer-events-none data-disabled:opacity-40",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <ChevronRightIcon className="size-3.5" aria-hidden="true" />
    </UiPaginationNext>
  );
}

function PaginationEllipsis({ className, ...props }: ComponentProps<typeof UiPaginationEllipsis>) {
  return (
    <UiPaginationEllipsis
      className={cn(
        "inline-flex size-7 items-center justify-center text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <MoreHorizontalIcon className="size-3.5" aria-hidden="true" />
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
