import type { ComponentProps } from "react";
import {
  Menu as UiMenu,
  MenuContent as UiMenuContent,
  MenuGroup as UiMenuGroup,
  MenuGroupLabel as UiMenuGroupLabel,
  MenuItem as UiMenuItem,
  MenuItemIcon as UiMenuItemIcon,
  MenuSeparator as UiMenuSeparator,
  MenuTrigger as UiMenuTrigger,
} from "@ui-sdk/react/menu";
import { cn } from "@/lib/utils";

const DropdownMenu = UiMenu;
const DropdownMenuTrigger = UiMenuTrigger;
const DropdownMenuGroup = UiMenuGroup;
const DropdownMenuItemIcon = UiMenuItemIcon;

function DropdownMenuContent({ className, ...props }: ComponentProps<typeof UiMenuContent>) {
  return (
    <UiMenuContent
      sideOffset={6}
      className={cn(
        "z-50 min-w-[14rem] max-h-[min(420px,var(--available-height,420px))] overflow-x-hidden overflow-y-auto rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-md outline-none origin-(--transform-origin) transition-[opacity,scale] duration-120 data-starting-style:scale-95 data-starting-style:opacity-0 data-ending-style:scale-95 data-ending-style:opacity-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function DropdownMenuItem({ className, ...props }: ComponentProps<typeof UiMenuItem>) {
  return (
    <UiMenuItem
      className={cn(
        "relative flex cursor-default select-none items-center gap-2 rounded-sm px-2 py-1.5 text-[13px] text-popover-foreground no-underline outline-none transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50 data-destructive:text-destructive data-destructive:data-highlighted:bg-destructive/10 dark:data-destructive:data-highlighted:bg-destructive/20 data-destructive:data-highlighted:text-destructive [&_svg]:pointer-events-none [&_svg]:shrink-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function DropdownMenuLabel({ className, ...props }: ComponentProps<typeof UiMenuGroupLabel>) {
  return (
    <UiMenuGroupLabel
      className={cn(
        "px-2 py-1.5 text-xs font-medium text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function DropdownMenuSeparator({ className, ...props }: ComponentProps<typeof UiMenuSeparator>) {
  return (
    <UiMenuSeparator
      className={cn(
        "-mx-1 my-1 h-px bg-border",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuItemIcon,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
};
