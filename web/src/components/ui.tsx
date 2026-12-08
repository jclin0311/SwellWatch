// Small building blocks shared by the pages.
import type { ReactNode } from "react";
import { CalendarDays, Coffee, Leaf, LoaderCircle, Sun } from "lucide-react";
import { Scenery } from "./Scenery";
import type { Verdict } from "../types";

export function PageHeader({ title, subtitle, aside }: { title: string; subtitle?: ReactNode; aside?: ReactNode }) {
  return (
    <header className="relative overflow-hidden">
      <Scenery className="absolute inset-0 h-full w-full" />
      <div className="relative flex min-h-[15rem] flex-wrap items-start justify-between gap-4 px-6 pt-8 pb-20 md:min-h-[17rem] md:px-10 md:pt-10">
        <div>
          <h1 className="flex items-center gap-3 text-3xl font-semibold text-ink md:text-4xl">
            <Leaf className="size-7 text-moss" />
            {title}
          </h1>
          {subtitle && <p className="mt-2 text-muted">{subtitle}</p>}
        </div>
        {aside}
      </div>
    </header>
  );
}

/** The content area, pulled up a little over the header like cards on a table. */
export const Page = ({ children }: { children: ReactNode }) => (
  <div className="relative -mt-12 space-y-6 px-4 pb-12 md:px-10">{children}</div>
);

export function Card({
  title,
  action,
  children,
  className = "",
}: {
  title?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={`card p-5 sm:p-6 ${className}`}>
      {title && (
        <header className="mb-4 flex items-center justify-between gap-3">
          <h2 className="flex items-center gap-2 text-lg font-semibold text-ink">
            <Leaf className="size-4 text-moss" />
            {title}
          </h2>
          {action}
        </header>
      )}
      {children}
    </section>
  );
}

export const Loading = ({ label = "Loading" }: { label?: string }) => (
  <p className="flex items-center gap-2 text-muted">
    <LoaderCircle className="size-4 animate-spin" /> {label}…
  </p>
);

export const ErrorNote = ({ error }: { error: unknown }) => (
  <p className="rounded-2xl bg-clay-soft px-4 py-3 text-sm text-clay">
    {error instanceof Error ? error.message : "Something went wrong."}
  </p>
);

export const verdictStyle: Record<Verdict, { label: string; icon: typeof Sun; tone: string }> = {
  go: { label: "Both days look good", icon: Sun, tone: "bg-sage-soft text-forest-deep" },
  move_to_sunday: { label: "Sunday is the day", icon: CalendarDays, tone: "bg-sea-soft text-sea" },
  move_to_saturday: { label: "Saturday is the day", icon: CalendarDays, tone: "bg-sea-soft text-sea" },
  postpone: { label: "A weekend to rest", icon: Coffee, tone: "bg-clay-soft text-clay" },
};

/** Renders nothing for reports from before verdicts existed. */
export function VerdictChip({ verdict }: { verdict?: Verdict }) {
  const style = verdict && verdictStyle[verdict];
  if (!style) return null;
  const { label, icon: Icon, tone } = style;
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-full px-3 py-1 text-xs font-semibold ${tone}`}>
      <Icon className="size-3.5" /> {label}
    </span>
  );
}

export function StatusChip({ good, children }: { good: boolean; children: ReactNode }) {
  return (
    <span
      className={`rounded-full px-3 py-1 text-xs font-semibold ${good ? "bg-sage-soft text-forest-deep" : "bg-sand text-muted"}`}
    >
      {children}
    </span>
  );
}
