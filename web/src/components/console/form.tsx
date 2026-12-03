import type { HTMLAttributes, ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * Form layout primitives.
 *
 * FormSection → titled hairline card that groups related fields
 * FormRow     → fixed label column + flexible control column (the console standard)
 * Field       → label / hint / error wrapper for a single control
 */

function FormSection({
  className,
  title,
  description,
  actions,
  children,
  ...props
}: Omit<HTMLAttributes<HTMLDivElement>, "title"> & {
  title?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <section
      data-slot="form-section"
      className={cn("rounded-xl border border-border/70 bg-card shadow-xs", className)}
      {...props}
    >
      {title || actions ? (
        <div className="flex flex-wrap items-start justify-between gap-2 border-b border-border/60 px-5 py-3.5">
          <div className="flex min-w-0 flex-col gap-0.5">
            <h3 className="text-[13.5px] font-semibold leading-5 tracking-tight text-foreground">
              {title}
            </h3>
            {description ? (
              <p className="text-xs leading-relaxed text-muted-foreground">{description}</p>
            ) : null}
          </div>
          {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
        </div>
      ) : null}
      <div className="flex flex-col gap-0.5 px-5 py-3">{children}</div>
    </section>
  );
}

function FormRow({
  className,
  label,
  required,
  hint,
  error,
  htmlFor,
  children,
  ...props
}: HTMLAttributes<HTMLDivElement> & {
  label: ReactNode;
  required?: boolean;
  hint?: ReactNode;
  error?: ReactNode;
  htmlFor?: string;
}) {
  return (
    <div
      data-slot="form-row"
      className={cn(
        "grid grid-cols-1 items-start gap-x-6 gap-y-1.5 py-2.5 md:grid-cols-[148px_minmax(0,1fr)]",
        className,
      )}
      {...props}
    >
      <label
        htmlFor={htmlFor}
        className="pt-1.5 text-[13px] font-medium leading-snug text-foreground"
      >
        {label}
        {required ? <span className="ml-0.5 text-destructive">*</span> : null}
      </label>
      <div className="flex min-w-0 flex-col gap-1.5">
        {children}
        {error ? (
          <p className="text-xs text-destructive">{error}</p>
        ) : hint ? (
          <p className="text-xs leading-relaxed text-muted-foreground">{hint}</p>
        ) : null}
      </div>
    </div>
  );
}

function FormGrid({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="form-grid"
      className={cn("grid grid-cols-1 gap-x-4 gap-y-3 sm:grid-cols-2", className)}
      {...props}
    />
  );
}

export { FormSection, FormRow, FormGrid };
