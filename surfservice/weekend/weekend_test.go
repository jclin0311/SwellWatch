package weekend

import (
	"strings"
	"testing"
	"time"

	"swellwatch/shared"
)

var (
	pst   = time.FixedZone("PST", -8*3600)
	spot  = shared.Spot{ID: "test", Name: "Test Beach"}
	prefs = shared.UserPreferences{
		SwellFt: shared.Range{Min: shared.Ptr(2), Max: shared.Ptr(4)},
		WindKt:  shared.Range{Max: shared.Ptr(8)},
		TideFt:  shared.Range{Min: shared.Ptr(1), Max: shared.Ptr(4.5)},
	}
	// Saturday 2026-12-12 and Sunday 2026-12-13.
	sat      = time.Date(2026, 12, 12, 0, 0, 0, 0, pst)
	sun      = sat.AddDate(0, 0, 1)
	thursday = time.Date(2026, 12, 10, 6, 0, 0, 0, pst)
)

func hour(day time.Time, h int, swell, wind, tide float64) shared.HourConditions {
	return shared.HourConditions{Time: day.Add(time.Duration(h) * time.Hour), SwellFt: swell, WindKt: wind, TideFt: shared.Ptr(tide)}
}

// daylight from 7:00 to 17:00 on both weekend days.
func daylight() []shared.Daylight {
	var out []shared.Daylight
	for _, d := range []time.Time{sat, sun} {
		out = append(out, shared.Daylight{Date: d.Format("2006-01-02"), Sunrise: d.Add(7 * time.Hour), Sunset: d.Add(17 * time.Hour)})
	}
	return out
}

func TestTarget(t *testing.T) {
	cases := []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 12, 7, 9, 0, 0, 0, pst), "2026-12-12"},   // Monday: this weekend
		{time.Date(2026, 12, 11, 23, 0, 0, 0, pst), "2026-12-12"}, // Friday night
		{time.Date(2026, 12, 12, 18, 0, 0, 0, pst), "2026-12-12"}, // Saturday: today
		{time.Date(2026, 12, 13, 6, 0, 0, 0, pst), "2026-12-19"},  // Sunday: next weekend
	}
	for _, c := range cases {
		s, u := Target(c.now)
		if got := s.Format("2006-01-02"); got != c.want {
			t.Errorf("Target(%s) Saturday = %s, want %s", c.now.Weekday(), got, c.want)
		}
		if u.Weekday() != time.Sunday || u.Sub(s) != 24*time.Hour {
			t.Errorf("Target(%s) Sunday = %s, want the day after Saturday", c.now.Weekday(), u)
		}
	}
}

func TestCheckFailsWhenAnyValueIsOutOfRange(t *testing.T) {
	cases := []struct {
		name              string
		swell, wind, tide float64
		wantGood          bool
		wantMiss          string
	}{
		{"all inside", 3, 5, 2, true, ""},
		{"edges count as inside", 2, 8, 4.5, true, ""},
		{"swell too small", 1.6, 5, 2, false, "swell 1.6 ft (under 2)"},
		{"wind too strong", 3, 11, 2, false, "wind 11 kt (over 8)"},
		{"tide too low", 3, 5, 0.4, false, "tide 0.4 ft (under 1)"},
	}
	for _, c := range cases {
		got := Check(hour(sat, 9, c.swell, c.wind, c.tide), prefs, true)
		if got.Good != c.wantGood {
			t.Errorf("%s: good = %v, want %v (misses %v)", c.name, got.Good, c.wantGood, got.Misses)
		}
		if c.wantMiss != "" && (len(got.Misses) != 1 || got.Misses[0] != c.wantMiss) {
			t.Errorf("%s: misses = %v, want [%s]", c.name, got.Misses, c.wantMiss)
		}
	}
}

func TestCheckSkipsMissingTide(t *testing.T) {
	h := hour(sat, 9, 3, 5, 0)
	h.TideFt = nil
	if c := Check(h, prefs, true); !c.Good {
		t.Fatalf("hour without tide data should be judged on swell and wind only, misses %v", c.Misses)
	}
}

func TestDayListsEveryGoodRunInDaylight(t *testing.T) {
	cond := shared.SpotConditions{Daylight: daylight(), Hours: []shared.HourConditions{
		hour(sat, 5, 3, 2, 2),  // good but dark
		hour(sat, 6, 3, 2, 2),  // good but dark (midpoint 6:30 is before 7:00 sunrise)
		hour(sat, 7, 3, 2, 2),  // good
		hour(sat, 8, 3, 12, 2), // windy
		hour(sat, 9, 2.5, 3, 2),
		hour(sat, 10, 3, 4, 3),
		hour(sat, 11, 3.5, 6, 4),
		hour(sat, 12, 5, 6, 4), // too big
		hour(sat, 15, 3, 5, 2), // good again, after a gap in the data
		hour(sat, 18, 3, 5, 2), // good but dark (after 17:00 sunset)
	}}
	d := Day(cond, prefs, sat, thursday)
	if !d.Good {
		t.Fatalf("day = %+v, want good", d)
	}
	var got []string
	for _, w := range d.Windows {
		got = append(got, hours(w.Start, w.End))
	}
	if want := "7–8 AM 9 AM–12 PM 3–4 PM"; strings.Join(got, " ") != want {
		t.Fatalf("windows %v, want %s", got, want)
	}
	w := d.Windows[1]
	if w.SwellFt != (shared.Span{Min: 2.5, Max: 3.5}) || w.TideFt == nil || *w.TideFt != (shared.Span{Min: 2, Max: 4}) {
		t.Fatalf("window spans = %+v", w)
	}
}

func TestSummaryListsSeveralWindowsOnePerLine(t *testing.T) {
	cond := shared.SpotConditions{Daylight: daylight(), Hours: []shared.HourConditions{
		hour(sun, 7, 2.4, 3, 1.8),
		hour(sun, 8, 2.9, 6, 3.2),
		hour(sun, 9, 2.9, 6, 5), // tide too high
		hour(sun, 15, 3, 4, 2),
	}}
	got := Summary(spot, prefs, Plan(cond, prefs, thursday))
	want := "Sun, Dec 13 — good\n" +
		"• 7–9 AM: swell 2.4–2.9 ft, wind 3–6 kt, tide 1.8–3.2 ft\n" +
		"• 3–4 PM: swell 3 ft, wind 4 kt, tide 2 ft\n"
	if !strings.Contains(got, want) {
		t.Fatalf("summary missing\n%s\ngot:\n%s", want, got)
	}
}

func TestDayNotGoodShowsClosestHour(t *testing.T) {
	cond := shared.SpotConditions{Daylight: daylight(), Hours: []shared.HourConditions{
		hour(sat, 8, 1, 12, 0),  // three misses
		hour(sat, 9, 3, 12, 2),  // only wind
		hour(sat, 10, 3, 10, 0), // wind and tide
	}}
	d := Day(cond, prefs, sat, thursday)
	if d.Good || d.Closest == nil || d.Closest.Time.Hour() != 9 {
		t.Fatalf("day = %+v, want not good, closest at 9", d)
	}
}

func TestDayWithoutDataIsNotGood(t *testing.T) {
	d := Day(shared.SpotConditions{Daylight: daylight()}, prefs, sun, thursday)
	if d.Good || !d.NoData {
		t.Fatalf("day = %+v, want no data and not good", d)
	}
}

func TestPastHoursNoLongerCount(t *testing.T) {
	cond := shared.SpotConditions{Daylight: daylight(), Hours: []shared.HourConditions{
		hour(sat, 8, 3, 5, 2),   // good, but over by Saturday afternoon
		hour(sat, 14, 3, 12, 2), // windy
		hour(sun, 9, 3, 5, 2),   // good
	}}

	// Saturday 2:30 PM: the morning window is gone, the windy 2 PM hour still counts.
	p := Plan(cond, prefs, sat.Add(14*time.Hour+30*time.Minute))
	if p.Saturday.Good || p.Saturday.Closest == nil || p.Saturday.Closest.Time.Hour() != 14 {
		t.Fatalf("saturday = %+v, want not good, closest at 2 PM", p.Saturday)
	}
	if p.Verdict != shared.VerdictSunday {
		t.Fatalf("verdict = %s, want %s", p.Verdict, shared.VerdictSunday)
	}

	// Saturday 9 PM: Saturday's daylight is over.
	p = Plan(cond, prefs, sat.Add(21*time.Hour))
	if !p.Saturday.Over || p.Saturday.NoData || p.Verdict != shared.VerdictSunday {
		t.Fatalf("plan = %+v, want Saturday over and a move to Sunday", p)
	}
	if got := Summary(spot, prefs, p); !strings.Contains(got, "Sat, Dec 12 — already over") {
		t.Fatalf("summary should say Saturday is over:\n%s", got)
	}
}

func TestPlanVerdicts(t *testing.T) {
	good, bad := 5.0, 15.0                          // wind in knots
	now := time.Date(2026, 12, 10, 6, 0, 0, 0, pst) // Thursday
	cases := []struct {
		satWind, sunWind float64
		want, message    string
	}{
		{good, good, shared.VerdictGo, "Go ahead with your weekend plans!"},
		{bad, good, shared.VerdictSunday, "Consider moving your weekend plans to Sunday."},
		{good, bad, shared.VerdictSaturday, "Consider moving your weekend plans to Saturday."},
		{bad, bad, shared.VerdictPostpone, "Postpone your weekend plans"},
	}
	for _, c := range cases {
		cond := shared.SpotConditions{Daylight: daylight(), Hours: []shared.HourConditions{
			hour(sat, 9, 3, c.satWind, 2),
			hour(sun, 9, 3, c.sunWind, 2),
		}}
		p := Plan(cond, prefs, now)
		if p.Verdict != c.want || p.Message != c.message {
			t.Errorf("sat wind %v, sun wind %v: got %s %q, want %s %q", c.satWind, c.sunWind, p.Verdict, p.Message, c.want, c.message)
		}
	}
}

func TestSummary(t *testing.T) {
	cond := shared.SpotConditions{Daylight: daylight(), Hours: []shared.HourConditions{
		hour(sat, 9, 1.6, 11, 2.3),
		hour(sun, 7, 2.4, 3, 1.8),
		hour(sun, 8, 2.9, 6, 3.2),
	}}
	p := Plan(cond, prefs, time.Date(2026, 12, 10, 6, 0, 0, 0, pst))
	got := Summary(spot, prefs, p)
	for _, want := range []string{
		"SwellWatch | Test Beach | Weekend Dec 12-13\nConsider moving your weekend plans to Sunday.\n\n",
		"Sat, Dec 12 — not good\nClosest at 9 AM: swell 1.6 ft (under 2), wind 11 kt (over 8), tide 2.3 ft\n\n",
		"Sun, Dec 13 — good\n• 7–9 AM: swell 2.4–2.9 ft, wind 3–6 kt, tide 1.8–3.2 ft\n\n",
		"Your ranges: swell 2–4 ft, wind up to 8 kt, tide 1–4.5 ft",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q:\n%s", want, got)
		}
	}
}

func TestWeekendLabelAcrossMonths(t *testing.T) {
	p := shared.WeekendPlan{Saturday: shared.DayPlan{Date: "2027-01-30"}, Sunday: shared.DayPlan{Date: "2027-01-31"}}
	if got := weekendLabel(p); got != "Jan 30-31" {
		t.Errorf("label = %q", got)
	}
	p = shared.WeekendPlan{Saturday: shared.DayPlan{Date: "2026-10-31"}, Sunday: shared.DayPlan{Date: "2026-11-01"}}
	if got := weekendLabel(p); got != "Oct 31-Nov 1" {
		t.Errorf("label = %q", got)
	}
}
