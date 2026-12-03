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
        "inline-flex h-9 w-fit items-center justify-center rounded-lg bg-muted p-1 text-muted-foreground",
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
        "inline-flex h-7 items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-3 text-[13px] font-medium text-muted-foreground transition-all outline-none cursor-pointer hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-selected:bg-background data-selected:text-foreground data-selected:shadow-xs data-disabled:pointer-events-none data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    />
  );
}

function TabsContent({ className, ...props }: ComponentProps<typeof UiTabsPanel>) {
  return (
    <UiTabsPanel
      className={cn("outline-none", typeof className === "string" ? className : undefined)}
      {...props}
    />
  );
}

export { Tabs, TabsContent, TabsIndicator, TabsList, TabsTrigger };
