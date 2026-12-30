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
import { Kbd } from "@/components/ui/kbd";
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
    <div
      className="flex h-11 items-center gap-2 border-b border-border px-3"
      data-slot="command-input-wrapper"
    >
      <SearchIcon className="size-4 shrink-0 text-muted-foreground opacity-60" aria-hidden="true" />
      <UiCommandInput
        className={cn(
          "flex h-10 w-full rounded-md border-0 bg-transparent py-2.5 text-[13px] text-foreground shadow-none outline-none placeholder:text-muted-foreground focus-visible:ring-0 disabled:cursor-not-allowed disabled:opacity-50",
          typeof className === "string" ? className : undefined,
        )}
        {...props}
      />
      <Kbd>ESC</Kbd>
    </div>
  );
}

function CommandList({ className, ...props }: ComponentProps<typeof UiCommandList>) {
  return (
    <UiCommandList
      className={cn(
        "max-h-[min(420px,55vh)] scroll-py-1 overflow-x-hidden overflow-y-auto p-1",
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
        "py-8 text-center text-[13px] text-muted-foreground",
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
        "overflow-hidden p-1 text-foreground",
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
        "px-2 py-1.5 text-xs font-medium text-muted-foreground",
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
        "relative flex cursor-default select-none items-center gap-2 rounded-sm px-2 py-1.5 text-[13px] outline-none transition-colors data-highlighted:bg-accent data-highlighted:text-accent-foreground data-disabled:pointer-events-none data-disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0",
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
        "ml-auto text-xs tracking-widest text-muted-foreground",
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
