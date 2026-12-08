import { Link } from "react-router";
import { ArrowDown, ArrowUp, Bell, Droplets, MapPin, Send, Waves, Wind } from "lucide-react";
import { useChannels, useForecast, usePreferences, useReports, useSpots } from "../api";
import { Card, ErrorNote, Loading, Page, PageHeader, StatusChip, VerdictChip, verdictStyle } from "../components/ui";
import { DayCard, DaySummary } from "../components/DayCard";
import { clock, clockFromHHMM, dateIn, dateTime, dayLabel, describeRange, num, reportKindLabel, weekendLabel, zoneName } from "../format";
import type { DayPlan, Forecast, UserDoc } from "../types";
import { useMe } from "../user";

function greeting() {
  const h = new Date().getHours();
  return h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening";
}

export function Weekend() {
  const me = useMe();
  const userId = me.user_id;
  const prefs = usePreferences(userId);
  const p = prefs.data;
  const forecast = useForecast(p?.spot_id, p ? { swell_ft: p.swell_ft, wind_kt: p.wind_kt, tide_ft: p.tide_ft } : undefined);
  const f = forecast.data;

  return (
    <>
      <PageHeader
        title={`${greeting()}, ${me.name}`}
        subtitle={f ? `Here is your weekend at ${f.spot.name}.` : "Here is your weekend."}
        aside={f && <SpotClock tz={f.spot.tz} />}
      />
      <Page>
        {prefs.isLoading ? (
          <Card>
            <Loading />
          </Card>
        ) : prefs.error ? (
          <Card>
            <ErrorNote error={prefs.error} />
          </Card>
        ) : !p ? (
          <SetupPrompt />
        ) : (
          <>
            <div className="grid gap-6 xl:grid-cols-3">
              <div className="xl:col-span-2">
                {f ? (
                  <VerdictCard f={f} />
                ) : (
                  <Card>{forecast.error ? <ErrorNote error={forecast.error} /> : <Loading label="Checking the waves" />}</Card>
                )}
              </div>
              <SetupCard p={p} />
            </div>
            {f && (
              <>
                <div className="grid gap-6 lg:grid-cols-2">
                  {[f.weekend.saturday, f.weekend.sunday].map((day) => (
                    <DayCard key={day.date} day={day} hours={hoursOn(f, day.date)} tz={f.spot.tz} />
                  ))}
                </div>
                <div className="grid gap-6 lg:grid-cols-2">
                  <TidesCard f={f} />
                  <RecentReports userId={userId} tz={p.timezone} />
                </div>
              </>
            )}
          </>
        )}
      </Page>
    </>
  );
}

const hoursOn = (f: Forecast, date: string) => (f.hours ?? []).filter((h) => h.daylight && dateIn(h.time, f.spot.tz) === date);

function SpotClock({ tz }: { tz: string }) {
  const now = new Date();
  return (
    <div className="rounded-2xl border border-line/80 bg-card/80 px-4 py-3 text-sm backdrop-blur">
      <p className="font-semibold">{dayLabel(dateIn(now, tz), { weekday: "long", month: "short", day: "numeric" })}</p>
      <p className="text-muted">
        {clock(now, tz)} at the spot · {zoneName(tz)}
      </p>
    </div>
  );
}

function SetupPrompt() {
  return (
    <Card title="Let's find your waves">
      <p className="text-muted">Choose a spot and the swell, wind and tide you enjoy. It takes a minute.</p>
      <Link
        to="/settings"
        className="mt-4 inline-block rounded-2xl bg-moss px-5 py-2.5 font-semibold text-cream transition hover:bg-forest"
      >
        Set up my spot
      </Link>
    </Card>
  );
}

const dayPillText = (d: DayPlan) => (d.over ? "over" : d.no_data ? "no forecast" : d.good ? "good" : "not good");

function VerdictCard({ f }: { f: Forecast }) {
  const w = f.weekend;
  const { icon: Icon, tone } = verdictStyle[w.verdict];
  return (
    <Card className="h-full">
      <div className="flex flex-col gap-5 sm:flex-row sm:items-start">
        <div className={`w-fit rounded-3xl p-5 ${tone}`}>
          <Icon className="size-9" />
        </div>
        <div>
          <p className="text-sm tracking-wide text-muted uppercase">Weekend · {weekendLabel(w.saturday.date, w.sunday.date)}</p>
          <h2 className="mt-1 text-2xl font-semibold md:text-3xl">{w.message}</h2>
          <p className="mt-2 text-muted">
            {f.spot.name} · forecast from {clock(f.fetched_at, f.spot.tz)}
          </p>
          <div className="mt-4 flex flex-wrap gap-2">
            <VerdictChip verdict={w.verdict} />
            {[w.saturday, w.sunday].map((d) => (
              <StatusChip key={d.date} good={d.good}>
                {dayLabel(d.date, { weekday: "short" })} · {dayPillText(d)}
              </StatusChip>
            ))}
          </div>
        </div>
      </div>
      <div className="mt-6 grid gap-4 border-t border-line/70 pt-5 sm:grid-cols-2">
        {[w.saturday, w.sunday].map((d) => (
          <div key={d.date}>
            <p className="mb-2 text-sm font-semibold text-muted">Best times {dayLabel(d.date, { weekday: "long" })}</p>
            <DaySummary day={d} tz={f.spot.tz} compact />
          </div>
        ))}
      </div>
    </Card>
  );
}

function SetupCard({ p }: { p: UserDoc }) {
  const channels = useChannels();
  const spots = useSpots();
  const enabled = channels.data ?? [];
  const sms = p.contacts?.sms;
  const telegram = p.contacts?.telegram;
  const connected = [sms && enabled.includes("sms") && `Texts to ${sms}`, telegram && enabled.includes("telegram") && "Telegram"].filter(Boolean);
  const offered = ["sms", "telegram"].filter((c) => enabled.includes(c));
  const rows = [
    { icon: MapPin, text: spots.data?.find((s) => s.id === p.spot_id)?.name ?? p.spot_id },
    { icon: Waves, text: `Swell ${describeRange(p.swell_ft, "ft")}` },
    { icon: Wind, text: `Wind ${describeRange(p.wind_kt, "kt")}` },
    { icon: Droplets, text: `Tide ${describeRange(p.tide_ft, "ft")}` },
    { icon: Bell, text: `Daily at ${clockFromHHMM(p.notify_at)} ${zoneName(p.timezone)}` },
    {
      icon: Send,
      text: connected.length
        ? `Sent by ${connected.join(" and ")}`
        : offered.length
          ? "No phone or Telegram connected: reports kept in History"
          : "Reports kept in History",
    },
  ];
  return (
    <Card
      title="Your setup"
      action={
        <Link to="/settings" className="text-sm font-semibold text-moss hover:text-forest">
          Edit
        </Link>
      }
    >
      <ul className="space-y-2.5">
        {rows.map(({ icon: Icon, text }) => (
          <li key={text} className="flex items-center gap-3 text-sm">
            <Icon className="size-4 shrink-0 text-moss" /> {text}
          </li>
        ))}
      </ul>
      {p.next_daily_at && (
        <p className="mt-4 rounded-2xl bg-sea-soft px-3 py-2 text-sm text-sea">
          Next report: {dateTime(p.next_daily_at, p.timezone)}
        </p>
      )}
    </Card>
  );
}

function TidesCard({ f }: { f: Forecast }) {
  return (
    <Card title="Coming tides">
      {!f.tides?.length ? (
        <p className="text-sm text-muted">
          Tide predictions are unavailable right now. They will be back with the next forecast refresh.
        </p>
      ) : (
        <ul className="divide-y divide-line/70">
          {f.tides.map((t) => (
            <li key={t.time} className="flex items-center justify-between py-2 text-sm">
              <span className="flex items-center gap-2">
                {t.type === "H" ? <ArrowUp className="size-4 text-sea" /> : <ArrowDown className="size-4 text-wood" />}
                {t.type === "H" ? "High" : "Low"}
              </span>
              <span className="text-muted">{dateTime(t.time, f.spot.tz)}</span>
              <span className="w-14 text-right font-semibold">{num(t.height_ft)} ft</span>
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}

function RecentReports({ userId, tz }: { userId: string; tz: string }) {
  const reports = useReports(userId, 4);
  return (
    <Card
      title="Recent reports"
      action={
        <Link to="/history" className="text-sm font-semibold text-moss hover:text-forest">
          See all
        </Link>
      }
    >
      {reports.isLoading ? (
        <Loading />
      ) : !reports.data?.length ? (
        <p className="text-muted">No reports yet.</p>
      ) : (
        <ul className="divide-y divide-line/70">
          {reports.data.map((r) => (
            <li key={r.id} className="flex items-center justify-between gap-3 py-2.5 text-sm">
              <span>
                <span className="font-semibold">{reportKindLabel(r.kind)}</span>
                <span className="block text-muted">{dateTime(r.generated_at, tz)}</span>
              </span>
              <VerdictChip verdict={r.report.weekend?.verdict} />
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}
