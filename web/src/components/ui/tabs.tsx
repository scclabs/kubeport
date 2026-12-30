import type { ComponentProps } from "react";
import {
  Tabs as UiTabs,
  TabsIndicator,
  TabsList as UiTabsList,
  TabsPanel as UiTabsPanel,
  TabsTab as UiTabsTab,
} from "@ui-sdk/react/tabs";
import { cn } from "@/lib/utils";

function Tabs({ className, ...props }: ComponentProps<typeof UiTabs>) {
  return (
    <UiTabs
      className={cn("flex flex-col gap-2", typeof className === "string" ? className : undefined)}
      {...props}
    />
  );
}

function TabsList({ className, ...props }: ComponentProps<typeof UiTabsList>) {
  return (
    <UiTabsList
      className={cn(
        "inline-flex h-9 w-fit items-center justify-center rounded-lg bg-muted p-[3px] text-muted-foreground",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function TabsTrigger({ className, ...props }: ComponentProps<typeof UiTabsTab>) {
  return (
    <UiTabsTab
      className={cn(
        "inline-flex h-[calc(100%-1px)] flex-1 items-center justify-center gap-1.5 whitespace-nowrap rounded-md border border-transparent px-2.5 py-1 text-[13px] font-medium text-muted-foreground no-underline transition-[color,box-shadow] outline-none cursor-pointer hover:text-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 data-selected:bg-background data-selected:text-foreground data-selected:shadow-xs dark:data-selected:border-input dark:data-selected:bg-input/30 dark:data-selected:text-foreground data-disabled:pointer-events-none data-disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function TabsContent({ className, ...props }: ComponentProps<typeof UiTabsPanel>) {
  return (
    <UiTabsPanel
      className={cn("flex-1 outline-none", typeof className === "string" ? className : undefined)}
      {...props}
    />
  );
}

export { Tabs, TabsContent, TabsIndicator, TabsList, TabsTrigger };
