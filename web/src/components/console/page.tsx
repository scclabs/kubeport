import { createContext, useContext, type HTMLAttributes, type ReactNode } from "react";
import { MenuIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

interface MobileNavContextValue {
  openMobileSidebar?: () => void;
}

const MobileNavContext = createContext<MobileNavContextValue>({});

export function MobileNavProvider({
  openMobileSidebar,
  children,
}: {
  openMobileSidebar?: () => void;
  children: ReactNode;
}) {
  return (
    <MobileNavContext value={{ openMobileSidebar }}>{children}</MobileNavContext>
  );
}

/**
 * Page anatomy shared by every console screen.
 *
 * Page          -> flex column that owns the viewport height
 * PageHeader    -> title / description / badges / actions, pinned above the scroll area
 * PageBody      -> the only scrolling region
 * PageSection   -> hairline card that groups related content
 * PageFooterBar -> sticky action bar (create / edit flows)
 */

function Page({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="page"
      className={cn("flex h-full min-h-0 w-full flex-col bg-background", className)}
      {...props}
    />
  );
}

function PageHeader({
  className,
  title,
  description,
  badges,
  breadcrumb,
  actions,
  ...props
}: Omit<HTMLAttributes<HTMLDivElement>, "title"> & {
  title: ReactNode;
  description?: ReactNode;
  badges?: ReactNode;
  breadcrumb?: ReactNode;
  actions?: ReactNode;
}) {
  const { openMobileSidebar } = useContext(MobileNavContext);

  return (
    <header
      data-slot="page-header"
      className={cn(
        "sticky top-0 z-20 flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-border/80 bg-card/85 px-6 py-3.5 backdrop-blur-md max-md:px-4",
        className,
      )}
      {...props}
    >
      <div className="flex min-w-0 items-start gap-2.5">
        {openMobileSidebar ? (
          <Button
            variant="ghost"
            size="icon-sm"
            className="mt-0.5 shrink-0 md:hidden"
            onClick={openMobileSidebar}
            aria-label="Open navigation menu"
          >
            <MenuIcon className="h-4 w-4" aria-hidden="true" />
          </Button>
        ) : null}
        <div className="flex min-w-0 flex-col gap-0.5">
          {breadcrumb ? (
            <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
              {breadcrumb}
            </div>
          ) : null}
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <h1 className="truncate text-[15px] font-semibold leading-6 tracking-tight text-foreground">
              {title}
            </h1>
            {badges ? <div className="flex flex-wrap items-center gap-1.5">{badges}</div> : null}
          </div>
          {description ? (
            <div className="text-xs leading-relaxed text-muted-foreground">{description}</div>
          ) : null}
        </div>
      </div>
      {actions ? <div className="flex shrink-0 flex-wrap items-center gap-2">{actions}</div> : null}
    </header>
  );
}

function PageBody({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="page-body"
      className={cn(
        "flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto bg-background px-6 py-5 max-md:px-4",
        className,
      )}
      {...props}
    />
  );
}

function PageToolbar({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="page-toolbar"
      className={cn("flex flex-wrap items-center justify-between gap-3", className)}
      {...props}
    />
  );
}

function PageSection({
  className,
  title,
  description,
  actions,
  noPadding = false,
  children,
  ...props
}: Omit<HTMLAttributes<HTMLDivElement>, "title"> & {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  noPadding?: boolean;
}) {
  return (
    <section
      data-slot="page-section"
      className={cn("rounded-xl border border-border/80 bg-card shadow-xs", className)}
      {...props}
    >
      {title || actions ? (
        <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border/60 px-5 py-3.5">
          <div className="flex min-w-0 flex-col gap-0.5">
            {title ? (
              <h2 className="text-[13.5px] font-semibold leading-5 tracking-tight text-foreground">
                {title}
              </h2>
            ) : null}
            {description ? (
              <p className="text-xs leading-relaxed text-muted-foreground">{description}</p>
            ) : null}
          </div>
          {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
        </div>
      ) : null}
      <div className={cn(!noPadding && "px-5 py-4")}>{children}</div>
    </section>
  );
}

function PageFooterBar({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="page-footer-bar"
      className={cn(
        "flex shrink-0 flex-wrap items-center justify-between gap-3 border-t border-border/80 bg-card/85 px-6 py-3 backdrop-blur-md max-md:px-4",
        className,
      )}
      {...props}
    />
  );
}

export { Page, PageHeader, PageBody, PageToolbar, PageSection, PageFooterBar };
