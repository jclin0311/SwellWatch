// Mirrors shared/types.go. Keep the two in step when the API changes.

export type Range = { min?: number; max?: number };

/** The signed-in account, from GET /me. */
export type Account = {
  user_id: string;
  email: string;
  name: string;
  picture?: string;
};

export type Spot = {
  id: string;
  name: string;
  lat: number;
  lon: number;
  facing_deg: number;
  tide_station: string;
  tz: string;
};

export type Channel = "telegram" | "email" | "sms";
export type Contacts = Partial<Record<Channel, string>>;

export type Preferences = {
  user_id: string;
  spot_id: string;
  swell_ft: Range;
  wind_kt: Range;
  tide_ft: Range;
  notify_at: string; // "HH:MM", 24-hour
  timezone: string; // IANA, e.g. America/Los_Angeles
  contacts?: Contacts | null;
};

export type Verdict = "go" | "move_to_sunday" | "move_to_saturday" | "postpone";

/** A user as GET /me/preferences returns it. */
export type UserDoc = Preferences & {
  last_weekend?: string;
  last_verdict?: Verdict;
  next_daily_at?: string;
};

export type HourConditions = {
  time: string;
  swell_ft: number;
  swell_period_s: number;
  swell_direction_deg: number;
  wind_kt: number;
  wind_direction_deg: number;
  tide_ft: number | null;
};

export type HourCheck = HourConditions & {
  daylight: boolean;
  good: boolean;
  misses?: string[]; // e.g. "wind 11 kt (over 8)"
};

export type Span = { min: number; max: number };

export type Window = {
  start: string;
  end: string;
  swell_ft: Span;
  wind_kt: Span;
  tide_ft?: Span;
};

export type DayPlan = {
  date: string; // YYYY-MM-DD in the spot's time zone
  good: boolean;
  windows?: Window[];
  closest?: HourCheck;
  over?: boolean;
  no_data?: boolean;
  no_tide?: boolean;
};

export type WeekendPlan = {
  verdict: Verdict;
  message: string;
  saturday: DayPlan;
  sunday: DayPlan;
};

export type Tide = { time: string; height_ft: number; type: "H" | "L" };

export type Forecast = {
  spot: Spot;
  fetched_at: string;
  swell_ft: Range;
  wind_kt: Range;
  tide_ft: Range;
  hours: HourCheck[];
  tides: Tide[];
  weekend: WeekendPlan;
};

export type SurfReport = {
  spot_id: string;
  generated_at: string;
  weekend: WeekendPlan;
  summary: string;
};

export type StoredReport = {
  id: string;
  user_id: string;
  kind: "daily" | "check" | "saved";
  generated_at: string;
  report: SurfReport;
};

export type SaveResult = {
  saved: Preferences;
  next_daily_at: string;
  message: string;
};

export type Ranges = Pick<Preferences, "swell_ft" | "wind_kt" | "tide_ft">;
