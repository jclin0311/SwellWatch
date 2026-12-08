package fetch

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"swellwatch/shared"
)

// serveStatuses answers with the given statuses in turn (200 with {"ok":true}),
// repeating the last one, and counts the requests.
func serveStatuses(t *testing.T, statuses ...int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1)) - 1
		status := statuses[min(n, len(statuses)-1)]
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestGetJSONRetriesTemporaryErrorsUpToThreeTimes(t *testing.T) {
	cases := []struct {
		name      string
		statuses  []int
		wantErr   bool
		wantCalls int32
	}{
		{"504 then OK", []int{504, 200}, false, 2},
		{"429 then OK", []int{429, 200}, false, 2},
		{"OK on the last retry", []int{504, 502, 503, 200}, false, 4},
		{"always 504 gives up after 3 retries", []int{504}, true, 4},
		{"400 is not retried", []int{400}, true, 1},
		{"OK first time", []int{200}, false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := serveStatuses(t, tc.statuses...)
			c := &Client{http: srv.Client(), retryDelay: time.Millisecond}
			var out struct{ OK bool }
			err := c.getJSON(context.Background(), srv.URL, &out)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error: %v", err, tc.wantErr)
			}
			if got := calls.Load(); got != tc.wantCalls {
				t.Fatalf("%d requests, want %d", got, tc.wantCalls)
			}
			if !tc.wantErr && !out.OK {
				t.Fatal("body not decoded")
			}
		})
	}
}

func TestGetJSONStopsWaitingWhenTheCallerGivesUp(t *testing.T) {
	srv, calls := serveStatuses(t, 504)
	c := &Client{http: srv.Client(), retryDelay: time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := c.getJSON(ctx, srv.URL, &struct{}{}); err == nil {
		t.Fatal("want the 504 error")
	}
	if time.Since(start) > time.Second || calls.Load() != 1 {
		t.Fatalf("waited %s and made %d requests; want to return at the deadline after 1", time.Since(start), calls.Load())
	}
}

func TestHourlyTidesFromCachedConditions(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	cond := shared.SpotConditions{Hours: []shared.HourConditions{
		{Time: time.Date(2026, 12, 12, 7, 0, 0, 0, la), TideFt: shared.Ptr(4.1)},
		{Time: time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)}, // no tide that hour
	}}
	got := hourlyTidesFrom(cond, la)
	// Keyed in the spot's local time, like Open-Meteo's hourly timestamps.
	if len(got) != 1 || got["2026-12-12T07:00"] != 4.1 {
		t.Fatalf("got %v, want only 2026-12-12T07:00 = 4.1", got)
	}
}

func TestFingerprintIgnoresFetchTimeButNotData(t *testing.T) {
	base := shared.SpotConditions{
		SpotID:    "doheny",
		FetchedAt: time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC),
		Hours:     []shared.HourConditions{{Time: time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC), SwellFt: 2.8, WindKt: 3}},
	}
	later := base
	later.FetchedAt = base.FetchedAt.Add(3 * time.Hour)
	if fingerprint(base) != fingerprint(later) {
		t.Fatal("refetching the same data must not count as a change")
	}

	windier := base
	windier.Hours = []shared.HourConditions{base.Hours[0]}
	windier.Hours[0].WindKt = 3.2
	if fingerprint(base) == fingerprint(windier) {
		t.Fatal("a different wind forecast must count as a change")
	}
}
