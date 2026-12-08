import { useEffect, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Bell, Check, Droplets, LoaderCircle, MessageSquare, Send, Waves, Wind } from "lucide-react";
import { api, useChannels, useForecast, usePreferences, useSpots } from "../api";
import { DaySummary } from "../components/DayCard";
import { RangeInput, type RangeText } from "../components/RangeInput";
import { TimeZoneSelect } from "../components/TimeZoneSelect";
import { Card, ErrorNote, Loading, Page, PageHeader, VerdictChip } from "../components/ui";
import { browserZone, clockFromHHMM, dateTime, dayLabel, zoneName } from "../format";
import type { Contacts, Preferences, Range, Ranges, Spot, UserDoc } from "../types";
import { useUserId } from "../user";

type Form = {
  spot_id: string;
  swell_ft: RangeText;
  wind_kt: RangeText;
  tide_ft: RangeText;
  notify_at: string;
  timezone: string;
  telegram: string;
  sms: string;
};

const asText = (r: Range): RangeText => ({ min: r.min?.toString() ?? "", max: r.max?.toString() ?? "" });

function asRange(t: RangeText): Range {
  const r: Range = {};
  if (t.min.trim() !== "") r.min = Number(t.min);
  if (t.max.trim() !== "") r.max = Number(t.max);
  return r;
}

function rangeError(t: RangeText, nonNegative: boolean): string | null {
  const r = asRange(t);
  if ([r.min, r.max].some((v) => v !== undefined && !Number.isFinite(v))) return "Enter a number.";
  if (nonNegative && [r.min, r.max].some((v) => v !== undefined && v < 0)) return "Must not be negative.";
  if (r.min !== undefined && r.max !== undefined && r.min > r.max) return "The lower value must not be above the higher one.";
  return null;
}

/** The phone number as the API wants it: E.164, so +15551234567. Spaces, dashes and brackets are dropped. */
const normalizePhone = (s: string) => s.replace(/[\s\-().]/g, "");

function phoneError(s: string): string | null {
  const n = normalizePhone(s);
  if (n === "") return null;
  return /^\+[1-9]\d{6,14}$/.test(n) ? null : "Use the international format with country code, like +15551234567.";
}

function initialForm(p: UserDoc | null, spots: Spot[]): Form {
  return {
    spot_id: p?.spot_id ?? spots[0]?.id ?? "",
    swell_ft: asText(p?.swell_ft ?? { min: 2, max: 4 }),
    wind_kt: asText(p?.wind_kt ?? { max: 8 }),
    tide_ft: asText(p?.tide_ft ?? { min: 1, max: 4.5 }),
    notify_at: p?.notify_at ?? "06:00",
    timezone: p?.timezone ?? browserZone(),
    telegram: p?.contacts?.telegram ?? "",
    sms: p?.contacts?.sms ?? "",
  };
}

/** value, but only after it has stopped changing for ms: the preview waits for typing to settle. */
function useSettled<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value);
  const key = JSON.stringify(value);
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, ms]);
  return settled;
}

export function Settings() {
  const userId = useUserId();
  const prefs = usePreferences(userId);
  const spots = useSpots();
  const [form, setForm] = useState<Form | null>(null);

  // Fill the form once, when the saved preferences and the spots have loaded.
  useEffect(() => {
    if (form === null && prefs.isSuccess && spots.isSuccess) setForm(initialForm(prefs.data, spots.data));
  }, [form, prefs.isSuccess, prefs.data, spots.isSuccess, spots.data]);

  return (
    <>
      <PageHeader title="Settings" subtitle="Your spot, the waves you like, and when to hear from us." />
      <Page>
        {prefs.error || spots.error ? (
          <Card>
            <ErrorNote error={prefs.error ?? spots.error} />
          </Card>
        ) : !form || !spots.data ? (
          <Card>
            <Loading />
          </Card>
        ) : (
          <SettingsForm userId={userId} saved={prefs.data ?? null} spots={spots.data} form={form} setForm={setForm} />
        )}
      </Page>
    </>
  );
}

function SettingsForm({
  userId,
  saved,
  spots,
  form,
  setForm,
}: {
  userId: string;
  saved: UserDoc | null;
  spots: Spot[];
  form: Form;
  setForm: (f: Form) => void;
}) {
  const channels = useChannels();
  const queryClient = useQueryClient();
  const set = <K extends keyof Form>(key: K, value: Form[K]) => setForm({ ...form, [key]: value });

  const errors = {
    swell_ft: rangeError(form.swell_ft, true),
    wind_kt: rangeError(form.wind_kt, true),
    tide_ft: rangeError(form.tide_ft, false),
    sms: phoneError(form.sms),
  };
  const valid = !errors.swell_ft && !errors.wind_kt && !errors.tide_ft && !errors.sms;
  const ranges: Ranges = { swell_ft: asRange(form.swell_ft), wind_kt: asRange(form.wind_kt), tide_ft: asRange(form.tide_ft) };

  const save = useMutation({
    mutationFn: () => {
      // Keep the contacts this page does not edit (email), set or clear Telegram and SMS.
      const contacts: Contacts = { ...saved?.contacts };
      if (form.telegram.trim()) contacts.telegram = form.telegram.trim();
      else delete contacts.telegram;
      const sms = normalizePhone(form.sms);
      if (sms) contacts.sms = sms;
      else delete contacts.sms;
      const payload: Preferences = { user_id: userId, spot_id: form.spot_id, ...ranges, notify_at: form.notify_at, timezone: form.timezone, contacts };
      return api.savePreferences(payload);
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ["preferences", userId] });
      queryClient.invalidateQueries({ queryKey: ["reports", userId] });
    },
  });

  const hasTelegram = channels.data?.includes("telegram") ?? false;
  const hasSMS = channels.data?.includes("sms") ?? false;

  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_24rem]">
      <div className="space-y-6">
        <Card title="Your spot">
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
            {spots.map((s) => {
              const [name, region] = s.name.split(", ");
              const active = s.id === form.spot_id;
              return (
                <button
                  key={s.id}
                  type="button"
                  onClick={() => set("spot_id", s.id)}
                  className={`rounded-2xl border px-4 py-3 text-left transition ${
                    active ? "border-moss bg-sage-soft shadow-sm" : "border-line bg-[#fffdf8] hover:border-sage"
                  }`}
                >
                  <p className="flex items-center justify-between font-semibold">
                    {name} {active && <Check className="size-4 text-moss" />}
                  </p>
                  <p className="text-xs text-muted">{region}</p>
                </button>
              );
            })}
          </div>
        </Card>

        <Card title="The waves you like">
          <p className="text-sm text-muted">
            An hour is good when all three are inside your ranges. Leave a box empty for no limit on that side.
          </p>
          <RangeInput
            label="Swell"
            hint="Open-water wave height"
            icon={<Waves className="size-4" />}
            unit="ft"
            step={0.5}
            value={form.swell_ft}
            onChange={(v) => set("swell_ft", v)}
            error={errors.swell_ft}
          />
          <RangeInput
            label="Wind"
            hint="Wind speed"
            icon={<Wind className="size-4" />}
            unit="kt"
            step={1}
            value={form.wind_kt}
            onChange={(v) => set("wind_kt", v)}
            error={errors.wind_kt}
          />
          <RangeInput
            label="Tide"
            hint="Height above low water; can be negative"
            icon={<Droplets className="size-4" />}
            unit="ft"
            step={0.5}
            value={form.tide_ft}
            onChange={(v) => set("tide_ft", v)}
            error={errors.tide_ft}
          />
        </Card>

        <Card title="Daily report">
          <div className="grid gap-4 sm:grid-cols-[10rem_1fr]">
            <label className="text-sm font-semibold">
              Time
              <input type="time" value={form.notify_at} onChange={(e) => set("notify_at", e.target.value)} className="field mt-1.5" required />
            </label>
            <label className="text-sm font-semibold">
              Time zone
              <div className="mt-1.5">
                <TimeZoneSelect value={form.timezone} onChange={(tz) => set("timezone", tz)} />
              </div>
            </label>
          </div>
          <p className="mt-4 flex items-center gap-2 rounded-2xl bg-sea-soft px-4 py-2.5 text-sm text-sea">
            <Bell className="size-4 shrink-0" />
            Every day at {clockFromHHMM(form.notify_at || "06:00")} {zoneName(form.timezone)}. Between reports, you only hear from us
            when the weekend's outlook changes.
          </p>
        </Card>

        <Card title="Where to send it">
          {hasSMS && (
            <label className="block text-sm font-semibold">
              <span className="flex items-center gap-2">
                <MessageSquare className="size-4 text-moss" /> Phone number for text messages
              </span>
              <input
                value={form.sms}
                onChange={(e) => set("sms", e.target.value)}
                placeholder="e.g. +15551234567"
                type="tel"
                autoComplete="tel"
                className="field mt-1.5"
              />
              {errors.sms ? (
                <span className="mt-1.5 block font-normal text-clay">{errors.sms}</span>
              ) : (
                <span className="mt-1.5 block font-normal text-muted">
                  Include the country code. Reply STOP to any text to stop them. Leave it empty to keep reports in History only.
                </span>
              )}
            </label>
          )}
          {hasTelegram && (
            <label className={`block text-sm font-semibold ${hasSMS ? "mt-5" : ""}`}>
              <span className="flex items-center gap-2">
                <Send className="size-4 text-moss" /> Telegram chat id
              </span>
              <input
                value={form.telegram}
                onChange={(e) => set("telegram", e.target.value)}
                placeholder="e.g. 8126442436"
                inputMode="numeric"
                className="field mt-1.5"
              />
              <span className="mt-1.5 block font-normal text-muted">
                Send your bot any message, then find your chat id at api.telegram.org/bot&lt;token&gt;/getUpdates. Leave it empty to
                keep reports in History only.
              </span>
            </label>
          )}
          {!hasSMS && !hasTelegram && (
            <p className="text-sm text-muted">No notification channel is set up on this server yet. Your reports are kept in History.</p>
          )}
        </Card>
      </div>

      <div className="space-y-6 lg:sticky lg:top-6 lg:self-start">
        <Preview spotId={form.spot_id} ranges={ranges} valid={valid} />
        <Card>
          <button
            type="button"
            disabled={!valid || save.isPending}
            onClick={() => save.mutate()}
            className="inline-flex w-full items-center justify-center gap-2 rounded-2xl bg-moss px-5 py-3 font-semibold text-cream transition hover:bg-forest disabled:opacity-50"
          >
            {save.isPending && <LoaderCircle className="size-4 animate-spin" />}
            Save settings
          </button>
          {save.isSuccess && (
            <p className="mt-3 text-sm text-forest-deep">
              Saved.{" "}
              {!save.data.saved.contacts?.telegram && !save.data.saved.contacts?.sms && "The latest report is in History. "}
              Next daily update: {dateTime(save.data.next_daily_at, form.timezone)}.
            </p>
          )}
          {save.error && (
            <div className="mt-3">
              <ErrorNote error={save.error} />
            </div>
          )}
        </Card>
      </div>
    </div>
  );
}

/** What the weekend would look like with these settings, before saving. */
function Preview({ spotId, ranges, valid }: { spotId: string; ranges: Ranges; valid: boolean }) {
  const settled = useSettled({ spotId, ranges }, 400);
  const forecast = useForecast(valid ? settled.spotId : undefined, settled.ranges);
  const f = forecast.data;
  return (
    <Card
      title="Preview"
      action={forecast.isFetching && <LoaderCircle className="size-4 animate-spin text-muted" />}
      className={forecast.isPlaceholderData ? "opacity-70 transition" : "transition"}
    >
      {!valid ? (
        <p className="text-sm text-muted">Fix the ranges to see a preview.</p>
      ) : forecast.error ? (
        <ErrorNote error={forecast.error} />
      ) : !f ? (
        <Loading label="Checking the waves" />
      ) : (
        <div className="space-y-4">
          <div>
            <p className="text-xs text-muted">{f.spot.name}</p>
            <p className="mt-1 font-serif text-xl font-semibold">{f.weekend.message}</p>
            <div className="mt-2">
              <VerdictChip verdict={f.weekend.verdict} />
            </div>
          </div>
          {[f.weekend.saturday, f.weekend.sunday].map((d) => (
            <div key={d.date}>
              <p className="mb-1.5 text-sm font-semibold">{dayLabel(d.date)}</p>
              <DaySummary day={d} tz={f.spot.tz} compact />
            </div>
          ))}
        </div>
      )}
    </Card>
  );
}
