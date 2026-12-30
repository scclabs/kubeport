import {
  Meter as UiMeter,
  MeterIndicator as UiMeterIndicator,
  MeterLabel as UiMeterLabel,
  MeterTrack as UiMeterTrack,
  MeterValue as UiMeterValue,
} from "@ui-sdk/react/meter";
import { cn } from "@/lib/utils";

function CapacityMeter({
  label,
  used,
  total,
  valueLabel,
  className,
}: {
  label: string;
  used: number;
  total: number;
  valueLabel?: string;
  className?: string;
}) {
  const safeMax = total > 0 ? total : 1;
  const safeVal = total > 0 ? Math.min(used, total) : 0;
  const displayValue = valueLabel ?? `${used}/${total}`;
  return (
    <UiMeter
      value={safeVal}
      min={0}
      max={safeMax}
      getValueLabel={() => displayValue}
      className={cn("mt-2 flex flex-col gap-1.5", className)}
    >
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <UiMeterLabel className="text-muted-foreground">{label}</UiMeterLabel>
        <UiMeterValue className="font-mono font-medium text-foreground tabular-nums">
          {displayValue}
        </UiMeterValue>
      </div>
      <UiMeterTrack className="relative h-2 w-full overflow-hidden rounded-full bg-primary/20">
        <UiMeterIndicator className="h-full rounded-full bg-primary transition-[width] duration-200" />
      </UiMeterTrack>
    </UiMeter>
  );
}

export { CapacityMeter };
