import type { ReactNode } from "react";
import { Clock } from "lucide-react";
import type { DayPlan, HourCheck } from "../types";
import { clock, dayLabel, num, shortHour, span } from "../format";
import { Card, StatusChip } from "./ui";

/** Which metric an hour missed on, from strings like "wind 11 kt (over 8)". */
const missed = (h: HourCheck, metric: string) => h.misses?.some((m) => m.startsWith(metric)) ?? false;

function status(day: DayPlan) {
  if (day.over) return { good: false, text: "Already over" };
  if (day.no_data) return { good: false, text: "No forecast yet" };
  return day.good ? { good: true, text: "Good" } : { good: false, text: "Not good" };
}

export function DayCard({ day, hours, tz }: { day: DayPlan; hours: HourCheck[]; tz: string }) {
  const { good, text } = status(day);
  return (
    <Card
      className="min-w-0"
      title={
        <span>
          {dayLabel(day.date, { weekday: "long" })}
          <span className="ml-2 font-sans text-sm font-normal text-muted">{dayLabel(day.date, { month: "short", day: "numeric" })}</span>
        </span>
      }
      action={<StatusChip good={good}>{text}</StatusChip>}
    >
      <DaySummary day={day} tz={tz} />
      {hours.length > 0 && <HourStrip hours={hours} tz={tz} />}
    </Card>
  );
}

/** The day's windows, or why it is not good. Also used by the settings preview. */
export function DaySummary({ day, tz, compact = false }: { day: DayPlan; tz: string; compact?: boolean }) {
  if (day.over) return <p className="text-muted">Daylight has passed for this day.</p>;
  if (day.no_data) return <p className="text-muted">No forecast yet. Check back closer to the day.</p>;

  if (day.good && day.windows) {
    return (
      <ul className="space-y-2">
        {day.windows.map((w) => (
          <li key={w.start} className="rounded-2xl bg-sage-soft/70 px-4 py-2.5">
            <p className="flex items-center gap-2 font-semibold text-forest-deep">
              <Clock className="size-4" /> {clock(w.start, tz)} – {clock(w.end, tz)}
            </p>
            {!compact && (
              <p className="mt-0.5 text-sm text-ink/75">
                swell {span(w.swell_ft)} ft · wind {span(w.wind_kt)} kt
                {w.tide_ft && <> · tide {span(w.tide_ft)} ft</>}
              </p>
            )}
          </li>
        ))}
        {day.no_tide && <li className="text-xs text-muted">Tide was not checked for some hours (no data).</li>}
      </ul>
    );
  }

  const c = day.closest;
  if (!c) return null;
  return (
    <div className="rounded-2xl bg-sand/60 px-4 py-2.5">
      <p className="text-sm text-muted">Closest at {clock(c.time, tz)}</p>
      <div className="mt-1.5 flex flex-wrap gap-1.5">
        {c.misses?.map((m) => (
          <span key={m} className="rounded-full bg-clay-soft px-2.5 py-0.5 text-xs font-semibold text-clay">
            {m}
          </span>
        ))}
      </div>
    </div>
  );
}

/** One column per daylight hour: green when everything is in range, the missing value in clay. */
function HourStrip({ hours, tz }: { hours: HourCheck[]; tz: string }) {
  const rows: { label: string; metric: string; value: (h: HourCheck) => string }[] = [
    { label: "swell ft", metric: "swell", value: (h) => num(h.swell_ft) },
    { label: "wind kt", metric: "wind", value: (h) => num(h.wind_kt) },
    { label: "tide ft", metric: "tide", value: (h) => (h.tide_ft === null ? "–" : num(h.tide_ft)) },
  ];
  return (
    <div className="mt-5 overflow-x-auto">
      <div
        className="grid items-center gap-x-1 gap-y-1 text-center text-xs"
        style={{ gridTemplateColumns: `3.75rem repeat(${hours.length}, minmax(2.1rem, 1fr))` }}
      >
        <span />
        {hours.map((h) => (
          <span key={h.time} className="text-muted">
            {shortHour(h.time, tz)}
          </span>
        ))}

        <span />
        {hours.map((h) => (
          <span
            key={h.time}
            title={h.good ? "All in range" : h.misses?.join(", ")}
            className={`h-6 rounded-lg ${h.good ? "bg-sage" : "bg-sand"}`}
          />
        ))}

        {rows.map((row) => (
          <Row key={row.label} label={row.label}>
            {hours.map((h) => (
              <span key={h.time} className={missed(h, row.metric) ? "font-semibold text-clay" : "text-ink/70"}>
                {row.value(h)}
              </span>
            ))}
          </Row>
        ))}
      </div>
    </div>
  );
}

const Row = ({ label, children }: { label: string; children: ReactNode }) => (
  <>
    <span className="text-left text-muted">{label}</span>
    {children}
  </>
);
