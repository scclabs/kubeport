import type { ComponentProps } from "react";
import {
  Checkbox as UiCheckbox,
  CheckboxGroup as UiCheckboxGroup,
  CheckboxIndicator as UiCheckboxIndicator,
} from "@ui-sdk/react/checkbox";
import { CheckIcon, MinusIcon } from "lucide-react";
import { cn } from "@/lib/utils";

const CheckboxGroup = UiCheckboxGroup;

function Checkbox({
  className,
  ...props
}: Omit<ComponentProps<typeof UiCheckbox>, "children">) {
  return (
    <UiCheckbox
      className={cn(
        "peer inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-[4px] border border-input bg-background shadow-xs transition-shadow outline-none hover:border-ring focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:bg-input/30 dark:aria-invalid:ring-destructive/40 data-checked:border-primary data-checked:bg-primary data-checked:text-primary-foreground data-indeterminate:border-primary data-indeterminate:bg-primary data-indeterminate:text-primary-foreground data-disabled:cursor-not-allowed data-disabled:opacity-50",
        typeof className === "string" ? className : undefined,
      )}
      {...props}
    >
      <UiCheckboxIndicator className="flex items-center justify-center text-current transition-transform duration-100 data-starting-style:scale-75 data-ending-style:scale-75">
        {(state) =>
          state.indeterminate ? (
            <MinusIcon className="size-3 stroke-[2.5]" aria-hidden="true" />
          ) : (
            <CheckIcon className="size-3 stroke-[2.5]" aria-hidden="true" />
          )
        }
      </UiCheckboxIndicator>
    </UiCheckbox>
  );
}

export { Checkbox, CheckboxGroup };
