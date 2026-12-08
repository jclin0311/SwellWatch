// Every call to the backend goes through here. "/api" is forwarded to surfalert
// by Vite in development and by Caddy in the container.
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import type { Forecast, Preferences, Ranges, SaveResult, Spot, StoredReport, UserDoc } from "./types";

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch("/api" + path, {
    ...init,
    headers: { "Content-Type": "application/json", ...init?.headers },
  });
  const body = res.status === 204 ? null : await res.json().catch(() => null);
  if (!res.ok) {
    throw new ApiError(res.status, body?.error ?? `Request failed (${res.status})`);
  }
  return body as T;
}

/** Turns ranges into the forecast query string, e.g. swell_min_ft=2&swell_max_ft=4. */
export function rangeQuery(r: Ranges): string {
  const q = new URLSearchParams();
  const add = (name: string, v?: number) => v !== undefined && q.set(name, String(v));
  add("swell_min_ft", r.swell_ft.min);
  add("swell_max_ft", r.swell_ft.max);
  add("wind_min_kt", r.wind_kt.min);
  add("wind_max_kt", r.wind_kt.max);
  add("tide_min_ft", r.tide_ft.min);
  add("tide_max_ft", r.tide_ft.max);
  return q.toString();
}

export const api = {
  spots: () => request<Spot[]>("/spots"),
  channels: () => request<string[]>("/channels"),
  forecast: (spotId: string, ranges: Ranges) =>
    request<Forecast>(`/spots/${encodeURIComponent(spotId)}/forecast?${rangeQuery(ranges)}`),
  preferences: (userId: string) => request<UserDoc>(`/preferences/${encodeURIComponent(userId)}`),
  savePreferences: (p: Preferences) =>
    request<SaveResult>("/preferences", { method: "POST", body: JSON.stringify(p) }),
  reports: (userId: string, limit: number) =>
    request<{ reports: StoredReport[] }>(`/reports/${encodeURIComponent(userId)}?limit=${limit}`),
};

// Query hooks shared by the pages.

export const useSpots = () => useQuery({ queryKey: ["spots"], queryFn: api.spots, staleTime: Infinity });

export const useChannels = () => useQuery({ queryKey: ["channels"], queryFn: api.channels, staleTime: Infinity });

/** The user's saved preferences, or null for someone who has not saved any yet. */
export const usePreferences = (userId: string) =>
  useQuery({
    queryKey: ["preferences", userId],
    queryFn: async () => {
      try {
        return await api.preferences(userId);
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) return null;
        throw e;
      }
    },
  });

export const useForecast = (spotId: string | undefined, ranges: Ranges | undefined) =>
  useQuery({
    queryKey: ["forecast", spotId, ranges && rangeQuery(ranges)],
    queryFn: () => api.forecast(spotId!, ranges!),
    enabled: !!spotId && !!ranges,
    placeholderData: keepPreviousData, // keep the last answer on screen while ranges change
  });

export const useReports = (userId: string, limit: number) =>
  useQuery({
    queryKey: ["reports", userId, limit],
    queryFn: async () => (await api.reports(userId, limit)).reports,
  });
