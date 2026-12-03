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
        "flex h-8 w-full min-w-0 items-center justify-between gap-2 rounded-md border border-input bg-background px-2.5 text-[13px] text-foreground shadow-xs transition-colors outline-none cursor-pointer hover:bg-accent/40 focus-visible:ring-2 focus-visible:ring-ring data-disabled:cursor-not-allowed data-disabled:opacity-50 [&>[data-slot=select-value]]:truncate",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      {children}
      <ChevronDownIcon className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
    </UiSelectTrigger>
  );
}

function SelectContent({ className, ...props }: ComponentProps<typeof UiSelectContent>) {
  return (
    <UiSelectContent
      sideOffset={4}
      className={cn(
        "z-50 min-w-(--anchor-width) max-h-[min(320px,var(--available-height,320px))] overflow-y-auto rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-md outline-none origin-(--transform-origin) transition-[opacity,scale] duration-120 data-starting-style:scale-95 data-starting-style:opacity-0 data-ending-style:scale-95 data-ending-style:opacity-0",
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
        "px-2 py-1 text-[11px] font-medium text-muted-foreground",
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
        "relative flex w-full cursor-pointer select-none items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-[13px] text-popover-foreground outline-none transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-selected:font-medium data-disabled:pointer-events-none data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      {children}
      <UiSelectItemIndicator className="ml-auto inline-flex items-center text-primary">
        <CheckIcon className="h-3.5 w-3.5" aria-hidden="true" />
      </UiSelectItemIndicator>
    </UiSelectItem>
  );
}

function SelectSeparator({ className, ...props }: ComponentProps<typeof UiSelectSeparator>) {
  return (
    <UiSelectSeparator
      className={cn(
        "-mx-1 my-1 h-px bg-border",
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
