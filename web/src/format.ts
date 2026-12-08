// Formatting helpers. Forecast times are shown in the spot's time zone, the
// daily report time in the user's chosen zone, never in the browser's.
import type { Range, Span } from "./types";

/** At most one decimal, like the backend: 2, 2.5, 0.3. */
export const num = (v: number) => String(Math.round(v * 10) / 10);

export const span = (s: Span) => (s.min === s.max ? num(s.min) : `${num(s.min)}–${num(s.max)}`);

/** "2 to 4 ft", "up to 8 kt", "at least 1 ft" or "any", like Range.Describe in Go. */
export function describeRange(r: Range, unit: string): string {
  if (r.min !== undefined && r.max !== undefined) return `${num(r.min)} to ${num(r.max)} ${unit}`;
  if (r.max !== undefined) return `up to ${num(r.max)} ${unit}`;
  if (r.min !== undefined) return `at least ${num(r.min)} ${unit}`;
  return "any";
}

function parts(iso: string | Date, tz: string, opts: Intl.DateTimeFormatOptions) {
  const list = new Intl.DateTimeFormat("en-US", { ...opts, timeZone: tz }).formatToParts(new Date(iso));
  return (type: Intl.DateTimeFormatPartTypes) => list.find((p) => p.type === type)?.value ?? "";
}

/** "7 AM" or "6:30 AM" in tz. */
export function clock(iso: string | Date, tz: string): string {
  const get = parts(iso, tz, { hour: "numeric", minute: "2-digit" });
  const minute = get("minute");
  return `${get("hour")}${minute === "00" ? "" : ":" + minute} ${get("dayPeriod")}`;
}

/** "7a", "12p": a compact hour label for the hour strip. */
export function shortHour(iso: string, tz: string): string {
  const get = parts(iso, tz, { hour: "numeric" });
  return get("hour") + get("dayPeriod").charAt(0).toLowerCase();
}

/** "2026-12-12": the calendar date of a moment in tz. */
export const dateIn = (iso: string | Date, tz: string) =>
  new Intl.DateTimeFormat("en-CA", { timeZone: tz, year: "numeric", month: "2-digit", day: "2-digit" }).format(
    new Date(iso),
  );

/** Formats a plain YYYY-MM-DD date, e.g. "Sat, Dec 12". */
export const dayLabel = (date: string, opts: Intl.DateTimeFormatOptions = { weekday: "short", month: "short", day: "numeric" }) =>
  new Intl.DateTimeFormat("en-US", { ...opts, timeZone: "UTC" }).format(new Date(date + "T12:00:00Z"));

/** "Dec 12–13", or "Jan 31 – Feb 1" across months. */
export function weekendLabel(sat: string, sun: string): string {
  const satMonth = dayLabel(sat, { month: "short" });
  const sunMonth = dayLabel(sun, { month: "short" });
  if (satMonth === sunMonth) return `${satMonth} ${dayLabel(sat, { day: "numeric" })}–${dayLabel(sun, { day: "numeric" })}`;
  return `${dayLabel(sat, { month: "short", day: "numeric" })} – ${dayLabel(sun, { month: "short", day: "numeric" })}`;
}

/** "Thu, Dec 10, 6:00 AM" for a moment, in tz. */
export const dateTime = (iso: string, tz: string) =>
  new Intl.DateTimeFormat("en-US", {
    weekday: "short",
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
    timeZone: tz,
  }).format(new Date(iso));

/** "06:30" → "6:30 AM". */
export function clockFromHHMM(hhmm: string): string {
  const [h, m] = hhmm.split(":").map(Number);
  const period = h < 12 ? "AM" : "PM";
  return `${h % 12 === 0 ? 12 : h % 12}:${String(m).padStart(2, "0")} ${period}`;
}

/** "Pacific Time" for America/Los_Angeles; falls back to the zone's name. */
export function zoneName(tz: string): string {
  try {
    const get = parts(new Date(), tz, { timeZoneName: "longGeneric" });
    return get("timeZoneName") || tz;
  } catch {
    return tz;
  }
}

/** What a stored report was sent for. */
export const reportKindLabel = (kind: string) =>
  kind === "daily" ? "Daily report" : kind === "saved" ? "After saving settings" : "Forecast changed";

/** The browser's own zone, a sensible default for a new user. */
export const browserZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;
