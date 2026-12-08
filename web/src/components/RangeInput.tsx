import type { ReactNode } from "react";

/** The text in the two boxes; an empty box means no limit on that side. */
export type RangeText = { min: string; max: string };

export function RangeInput({
  label,
  hint,
  icon,
  unit,
  step,
  value,
  onChange,
  error,
}: {
  label: string;
  hint: string;
  icon: ReactNode;
  unit: string;
  step: number;
  value: RangeText;
  onChange: (v: RangeText) => void;
  error?: string | null;
}) {
  const box = (side: "min" | "max", placeholder: string) => (
    <label className="relative flex-1">
      <span className="sr-only">
        {label} {side}
      </span>
      <input
        type="number"
        inputMode="decimal"
        step={step}
        placeholder={placeholder}
        value={value[side]}
        onChange={(e) => onChange({ ...value, [side]: e.target.value })}
        className="field pr-10"
      />
      <span className="pointer-events-none absolute top-1/2 right-3 -translate-y-1/2 text-sm text-muted">{unit}</span>
    </label>
  );

  return (
    <div className="grid gap-3 border-b border-line/70 py-4 last:border-0 sm:grid-cols-[12rem_1fr] sm:items-center">
      <div className="flex items-start gap-3">
        <span className="mt-0.5 rounded-xl bg-sea-soft p-2 text-sea">{icon}</span>
        <div>
          <p className="font-semibold">{label}</p>
          <p className="text-xs text-muted">{hint}</p>
        </div>
      </div>
      <div>
        <div className="flex items-center gap-2">
          {box("min", "no min")}
          <span className="text-muted">to</span>
          {box("max", "no max")}
        </div>
        {error && <p className="mt-1.5 text-sm text-clay">{error}</p>}
      </div>
    </div>
  );
}
