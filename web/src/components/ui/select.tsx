import type { ComponentProps, ReactNode } from "react";
import {
  Select as UiSelect,
  SelectContent as UiSelectContent,
  SelectGroup as UiSelectGroup,
  SelectGroupLabel as UiSelectGroupLabel,
  SelectItem as UiSelectItem,
  SelectItemIndicator as UiSelectItemIndicator,
  SelectSeparator as UiSelectSeparator,
  SelectTrigger as UiSelectTrigger,
  SelectValue as UiSelectValue,
} from "@ui-sdk/react/select";
import { CheckIcon, ChevronDownIcon } from "lucide-react";
import { cn } from "@/lib/utils";

const Select = UiSelect;
const SelectGroup = UiSelectGroup;
const SelectValue = UiSelectValue;

function SelectTrigger({
  className,
  children,
  ...props
}: Omit<ComponentProps<typeof UiSelectTrigger>, "children"> & { children?: ReactNode }) {
  return (
    <UiSelectTrigger
      className={cn(
        "flex h-8 w-full min-w-0 items-center justify-between gap-2 rounded-md border border-input bg-background px-2.5 text-[13px] whitespace-nowrap text-foreground shadow-xs transition-[color,box-shadow] outline-none cursor-pointer hover:bg-accent/40 focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:bg-input/30 dark:hover:bg-input/50 dark:aria-invalid:ring-destructive/40 data-disabled:cursor-not-allowed data-disabled:opacity-50 [&>[data-slot=select-value]]:truncate [&>[data-slot=select-value][data-placeholder]]:text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      {children}
      <ChevronDownIcon className="size-3.5 shrink-0 text-muted-foreground opacity-60" aria-hidden="true" />
    </UiSelectTrigger>
  );
}

function SelectContent({ className, ...props }: ComponentProps<typeof UiSelectContent>) {
  return (
    <UiSelectContent
      sideOffset={4}
      className={cn(
        "z-50 min-w-(--anchor-width) max-h-[min(320px,var(--available-height,320px))] overflow-x-hidden overflow-y-auto rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-md outline-none origin-(--transform-origin) transition-[opacity,scale] duration-120 data-starting-style:scale-95 data-starting-style:opacity-0 data-ending-style:scale-95 data-ending-style:opacity-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SelectGroupLabel({ className, ...props }: ComponentProps<typeof UiSelectGroupLabel>) {
  return (
    <UiSelectGroupLabel
      className={cn(
        "px-2 py-1.5 text-xs font-medium text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function SelectItem({
  className,
  children,
  ...props
}: Omit<ComponentProps<typeof UiSelectItem>, "children"> & { children?: ReactNode }) {
  return (
    <UiSelectItem
      className={cn(
        "relative flex w-full cursor-default select-none items-center gap-2 rounded-sm py-1.5 pr-8 pl-2 text-[13px] text-popover-foreground outline-none transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-selected:font-medium data-disabled:pointer-events-none data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <span className="truncate">{children}</span>
      <UiSelectItemIndicator className="absolute right-2 flex size-3.5 items-center justify-center text-primary">
        <CheckIcon className="size-3.5" aria-hidden="true" />
      </UiSelectItemIndicator>
    </UiSelectItem>
  );
}

function SelectSeparator({ className, ...props }: ComponentProps<typeof UiSelectSeparator>) {
  return (
    <UiSelectSeparator
      className={cn(
        "pointer-events-none -mx-1 my-1 h-px bg-border",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export {
  Select,
  SelectContent,
  SelectGroup,
  SelectGroupLabel,
  SelectItem,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
};
