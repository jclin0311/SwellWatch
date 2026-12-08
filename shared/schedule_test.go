package shared

import (
	"strings"
	"testing"
	"time"
)

func TestApplyDefaultsUsesSpotTimeZoneAndSixAM(t *testing.T) {
	p := UserPreferences{UserID: "u", SpotID: "doheny"}
	p.ApplyDefaults()
	if p.NotifyAt != "06:00" || p.TimeZone != "America/Los_Angeles" {
		t.Fatalf("got %q %q, want 06:00 America/Los_Angeles", p.NotifyAt, p.TimeZone)
	}
	p = UserPreferences{UserID: "u", SpotID: "doheny", NotifyAt: "07:15", TimeZone: "America/New_York"}
	p.ApplyDefaults()
	if p.NotifyAt != "07:15" || p.TimeZone != "America/New_York" {
		t.Fatalf("defaults overwrote the user's choice: %q %q", p.NotifyAt, p.TimeZone)
	}
}

func TestValidateSchedule(t *testing.T) {
	cases := []struct {
		at, tz, wantErr string
	}{
		{"06:30", "America/Los_Angeles", ""},
		{"23:59", "Asia/Tokyo", ""},
		{"6:30pm", "America/Los_Angeles", "notify_at"},
		{"24:00", "America/Los_Angeles", "notify_at"},
		{"06:30", "PST", "timezone"},
		{"06:30", "Local", "timezone"},
		{"06:30", "Mars/Olympus", "timezone"},
	}
	for _, c := range cases {
		p := UserPreferences{UserID: "u", SpotID: "doheny", NotifyAt: c.at, TimeZone: c.tz}
		p.ApplyDefaults()
		err := p.Validate()
		if c.wantErr == "" && err != nil {
			t.Errorf("%s %s: unexpected error %v", c.at, c.tz, err)
		}
		if c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s %s: error %v, want one about %s", c.at, c.tz, err, c.wantErr)
		}
	}
}

func TestDailyTimeText(t *testing.T) {
	cases := map[[2]string]string{
		{"06:30", "America/Los_Angeles"}:            "6:30 AM Los Angeles time",
		{"18:00", "America/New_York"}:               "6:00 PM New York time",
		{"00:05", "Asia/Tokyo"}:                     "12:05 AM Tokyo time",
		{"07:00", "America/Argentina/Buenos_Aires"}: "7:00 AM Buenos Aires time",
		{"07:00", "UTC"}:                            "7:00 AM UTC time",
	}
	for in, want := range cases {
		p := UserPreferences{NotifyAt: in[0], TimeZone: in[1]}
		if got := p.DailyTimeText(); got != want {
			t.Errorf("%v: got %q, want %q", in, got, want)
		}
	}
}

func TestNextDaily(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	p := UserPreferences{NotifyAt: "06:30", TimeZone: "America/Los_Angeles"}
	cases := []struct {
		name  string
		after time.Time
		want  time.Time
	}{
		{"later today", time.Date(2026, 12, 6, 5, 0, 0, 0, la), time.Date(2026, 12, 6, 6, 30, 0, 0, la)},
		{"already passed today", time.Date(2026, 12, 6, 9, 0, 0, 0, la), time.Date(2026, 12, 7, 6, 30, 0, 0, la)},
		{"exactly now counts as passed", time.Date(2026, 12, 6, 6, 30, 0, 0, la), time.Date(2026, 12, 7, 6, 30, 0, 0, la)},
		// 3 AM UTC on Dec 7 is still 7 PM on Dec 6 in Los Angeles.
		{"uses the user's date, not UTC's", time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC), time.Date(2026, 12, 7, 6, 30, 0, 0, la)},
		{"across daylight saving", time.Date(2027, 3, 13, 7, 0, 0, 0, la), time.Date(2027, 3, 14, 6, 30, 0, 0, la)},
	}
	for _, c := range cases {
		got, err := p.NextDaily(c.after)
		if err != nil || !got.Equal(c.want) {
			t.Errorf("%s: got %s (%v), want %s", c.name, got.In(la), err, c.want)
		}
	}

	// The same wall-clock time in New York is three hours earlier in absolute time.
	ny := UserPreferences{NotifyAt: "06:30", TimeZone: "America/New_York"}
	got, _ := ny.NextDaily(time.Date(2026, 12, 6, 0, 0, 0, 0, la))
	if want := time.Date(2026, 12, 6, 3, 30, 0, 0, la); !got.Equal(want) {
		t.Errorf("New York 6:30 = %s in Los Angeles, want %s", got.In(la), want)
	}
}
