import type { ComponentProps } from "react";
import {
  Command as UiCommand,
  CommandEmpty as UiCommandEmpty,
  CommandGroup as UiCommandGroup,
  CommandGroupLabel as UiCommandGroupLabel,
  CommandInput as UiCommandInput,
  CommandItem as UiCommandItem,
  CommandItemIcon as UiCommandItemIcon,
  CommandList as UiCommandList,
  CommandSeparator as UiCommandSeparator,
  CommandShortcut as UiCommandShortcut,
} from "@ui-sdk/react/command";
import { SearchIcon } from "lucide-react";
import { cn } from "@/lib/utils";

function Command({ className, ...props }: ComponentProps<typeof UiCommand>) {
  return (
    <UiCommand
      className={cn(
        "flex h-full w-full flex-col overflow-hidden rounded-xl bg-popover text-popover-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function CommandInput({ className, ...props }: ComponentProps<typeof UiCommandInput>) {
  return (
    <div className="flex items-center gap-2 border-b border-border px-3.5" data-slot="command-input-wrapper">
      <SearchIcon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <UiCommandInput
        className={cn(
          "flex h-11 w-full bg-transparent py-2.5 text-sm text-foreground outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-50 border-0 shadow-none focus-visible:ring-0",
          typeof className === "string" ? className : undefined,
        )}
        {...props}
      />
      <kbd className="inline-flex h-5 items-center rounded border border-border bg-muted px-1.5 font-sans text-[10px] font-medium text-muted-foreground">
        ESC
      </kbd>
    </div>
  );
}

function CommandList({ className, ...props }: ComponentProps<typeof UiCommandList>) {
  return (
    <UiCommandList
      className={cn(
        "max-h-[min(420px,55vh)] overflow-y-auto overflow-x-hidden p-1.5",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function CommandEmpty({ className, ...props }: ComponentProps<typeof UiCommandEmpty>) {
  return (
    <UiCommandEmpty
      className={cn(
        "py-8 text-center text-sm text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function CommandGroup({ className, ...props }: ComponentProps<typeof UiCommandGroup>) {
  return (
    <UiCommandGroup
      className={cn(
        "overflow-hidden py-1 text-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function CommandGroupLabel({ className, ...props }: ComponentProps<typeof UiCommandGroupLabel>) {
  return (
    <UiCommandGroupLabel
      className={cn(
        "px-2.5 py-1.5 text-[11px] font-medium text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function CommandSeparator({ className, ...props }: ComponentProps<typeof UiCommandSeparator>) {
  return (
    <UiCommandSeparator
      className={cn(
        "-mx-1 my-1 h-px bg-border",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function CommandItem({ className, ...props }: ComponentProps<typeof UiCommandItem>) {
  return (
    <UiCommandItem
      className={cn(
        "relative flex cursor-pointer select-none items-center gap-2.5 rounded-md px-2.5 py-2 text-[13px] outline-none transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

const CommandItemIcon = UiCommandItemIcon;

function CommandShortcut({ className, ...props }: ComponentProps<typeof UiCommandShortcut>) {
  return (
    <UiCommandShortcut
      className={cn(
        "ml-auto text-[11px] tracking-widest text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

export {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandGroupLabel,
  CommandInput,
  CommandItem,
  CommandItemIcon,
  CommandList,
  CommandSeparator,
  CommandShortcut,
};
