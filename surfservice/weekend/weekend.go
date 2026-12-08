// Package weekend decides whether the coming weekend is worth a surf trip.
//
// The rule is deliberately simple: a forecast hour is good when swell, wind and
// tide are all inside the user's ranges; one value outside makes it not good. A
// weekend day is good when at least one daylight hour is good. The two days
// together give one of four verdicts.
package weekend

import (
	"fmt"
	"math"
	"strings"
	"time"

	"swellwatch/shared"
)

// Daylight hours used when sunrise and sunset are missing for a day.
const (
	fallbackFirstHour = 6
	fallbackLastHour  = 17 // the 17:00-18:00 hour is the last one counted
)

// Messages for each verdict.
var messages = map[string]string{
	shared.VerdictGo:       "Go ahead with your weekend plans!",
	shared.VerdictSunday:   "Consider moving your weekend plans to Sunday.",
	shared.VerdictSaturday: "Consider moving your weekend plans to Saturday.",
	shared.VerdictPostpone: "Postpone your weekend plans",
}

// Target returns the Saturday and Sunday to plan for, at midnight in now's time
// zone: this weekend from Monday through Saturday, and next weekend on Sunday,
// when this weekend's Saturday is already over.
func Target(now time.Time) (sat, sun time.Time) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	daysToSat := (int(time.Saturday) - int(now.Weekday()) + 7) % 7 // Mon 5 ... Sat 0, Sun 6
	sat = today.AddDate(0, 0, daysToSat)
	return sat, sat.AddDate(0, 0, 1)
}

// Plan judges the target weekend. now must be in the spot's time zone.
func Plan(cond shared.SpotConditions, prefs shared.UserPreferences, now time.Time) shared.WeekendPlan {
	sat, sun := Target(now)
	p := shared.WeekendPlan{
		Saturday: Day(cond, prefs, sat, now),
		Sunday:   Day(cond, prefs, sun, now),
	}
	switch {
	case p.Saturday.Good && p.Sunday.Good:
		p.Verdict = shared.VerdictGo
	case p.Sunday.Good:
		p.Verdict = shared.VerdictSunday
	case p.Saturday.Good:
		p.Verdict = shared.VerdictSaturday
	default:
		p.Verdict = shared.VerdictPostpone
	}
	p.Message = messages[p.Verdict]
	return p
}

// Day judges one day's remaining daylight hours: an hour that has already ended
// no longer counts. date is midnight of that day in the spot's time zone.
func Day(cond shared.SpotConditions, prefs shared.UserPreferences, date, now time.Time) shared.DayPlan {
	plan := shared.DayPlan{Date: date.Format("2006-01-02")}

	var checks []shared.HourCheck
	sawPast := false
	for _, h := range cond.Hours {
		t := h.Time.In(date.Location())
		if t.Format("2006-01-02") != plan.Date || !isDaylight(t, cond.Daylight) {
			continue
		}
		if !t.Add(time.Hour).After(now) {
			sawPast = true
			continue
		}
		checks = append(checks, Check(h, prefs, true))
		if h.TideFt == nil {
			plan.NoTide = true
		}
	}
	if len(checks) == 0 {
		plan.Over = sawPast
		plan.NoData = !sawPast
		return plan
	}

	// Every run of consecutive good hours becomes a window, in time order.
	var run []shared.HourCheck
	flush := func() {
		if len(run) > 0 {
			plan.Windows = append(plan.Windows, window(run))
			run = nil
		}
	}
	for _, c := range checks {
		if !c.Good {
			flush()
			continue
		}
		if len(run) > 0 && !c.Time.Equal(run[len(run)-1].Time.Add(time.Hour)) {
			flush() // a gap in the data breaks the run
		}
		run = append(run, c)
	}
	flush()
	if len(plan.Windows) > 0 {
		plan.Good = true
		return plan
	}

	// No good hour: show the one that comes closest, so the user sees what is off.
	closest := checks[0]
	for _, c := range checks[1:] {
		if len(c.Misses) < len(closest.Misses) {
			closest = c
		}
	}
	plan.Closest = &closest
	return plan
}

// Check tests one hour against the user's ranges. A missing tide is not held against the hour.
func Check(h shared.HourConditions, prefs shared.UserPreferences, daylight bool) shared.HourCheck {
	c := shared.HourCheck{HourConditions: h, Daylight: daylight}
	for _, m := range metrics(h, prefs) {
		if m.breach != "" {
			c.Misses = append(c.Misses, m.text())
		}
	}
	c.Good = len(c.Misses) == 0
	return c
}

// Hours checks every forecast hour from the current one on, for charting.
func Hours(cond shared.SpotConditions, prefs shared.UserPreferences, now time.Time) []shared.HourCheck {
	start := now.Truncate(time.Hour)
	out := make([]shared.HourCheck, 0, len(cond.Hours))
	for _, h := range cond.Hours {
		if h.Time.Before(start) {
			continue
		}
		out = append(out, Check(h, prefs, isDaylight(h.Time.In(now.Location()), cond.Daylight)))
	}
	return out
}

// UpcomingTides returns the next n highs and lows after now.
func UpcomingTides(tides []shared.Tide, now time.Time, n int) []shared.Tide {
	out := []shared.Tide{} // [] rather than null in JSON when there are none
	for _, t := range tides {
		if t.Time.After(now) {
			out = append(out, t)
			if len(out) == n {
				break
			}
		}
	}
	return out
}

// Summary renders the weekend plan as a short plain-text message, laid out for
// a phone: a header, the verdict, one block per day and the user's ranges.
//
//	SwellWatch | Doheny State Beach, CA | Weekend Dec 12-13
//	Go ahead with your weekend plans!
//
//	Sat, Dec 12 — good
//	• 7–8 AM: swell 3.7 ft, wind 5 kt, tide 4.1 ft
//	• 1–4 PM: swell 3.4–3.5 ft, wind 2–4 kt, tide 1.3–3.6 ft
//
//	Your ranges: swell 2–4 ft, wind up to 8 kt, tide 1–4.5 ft
func Summary(spot shared.Spot, prefs shared.UserPreferences, p shared.WeekendPlan) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "SwellWatch | %s | Weekend %s\n", spot.Name, weekendLabel(p))
	sb.WriteString(p.Message + "\n")
	for _, d := range []shared.DayPlan{p.Saturday, p.Sunday} {
		sb.WriteString("\n" + dayBlock(d, prefs) + "\n")
	}
	fmt.Fprintf(&sb, "\nYour ranges: swell %s, wind %s, tide %s",
		rangeText(prefs.SwellFt, "ft"), rangeText(prefs.WindKt, "kt"), rangeText(prefs.TideFt, "ft"))
	return sb.String()
}

// dayBlock is a day's heading line, then one bullet per good window, or the
// hour that came closest when none was good.
func dayBlock(d shared.DayPlan, prefs shared.UserPreferences) string {
	head := dayLabel(d.Date) + " — "
	switch {
	case d.Over:
		return head + "already over"
	case d.NoData:
		return head + "no forecast yet"
	}

	var lines []string
	if d.Good {
		lines = append(lines, head+"good")
		for _, w := range d.Windows {
			lines = append(lines, "• "+windowText(w))
		}
	} else {
		parts := make([]string, 0, 3)
		for _, m := range metrics(d.Closest.HourConditions, prefs) {
			parts = append(parts, m.text())
		}
		lines = append(lines, head+"not good",
			fmt.Sprintf("Closest at %s: %s", clock(d.Closest.Time), strings.Join(parts, ", ")))
	}
	if d.NoTide {
		lines = append(lines, "(no tide data for some hours)")
	}
	return strings.Join(lines, "\n")
}

// windowText renders a window like "7–9 AM: swell 2.4–2.9 ft, wind 3–6 kt, tide 1.8–3.2 ft".
// Wind is rounded to whole knots: a tenth of a knot is noise.
func windowText(w shared.Window) string {
	s := fmt.Sprintf("%s: swell %s ft, wind %s kt", hours(w.Start, w.End), span(w.SwellFt), span(roundSpan(w.WindKt)))
	if w.TideFt != nil {
		s += fmt.Sprintf(", tide %s ft", span(*w.TideFt))
	}
	return s
}

// metric is one checked value of an hour.
type metric struct {
	name, unit string
	value      float64
	breach     string // "" when inside the range
}

func (m metric) text() string {
	s := fmt.Sprintf("%s %s %s", m.name, shared.Num(m.value), m.unit)
	if m.breach != "" {
		s += " (" + m.breach + ")"
	}
	return s
}

func metrics(h shared.HourConditions, prefs shared.UserPreferences) []metric {
	ms := []metric{
		{"swell", "ft", h.SwellFt, prefs.SwellFt.Breach(h.SwellFt)},
		{"wind", "kt", h.WindKt, prefs.WindKt.Breach(h.WindKt)},
	}
	if h.TideFt != nil {
		ms = append(ms, metric{"tide", "ft", *h.TideFt, prefs.TideFt.Breach(*h.TideFt)})
	}
	return ms
}

// isDaylight counts an hour when its midpoint falls between sunrise and sunset.
func isDaylight(t time.Time, days []shared.Daylight) bool {
	date := t.Format("2006-01-02")
	for _, d := range days {
		if d.Date == date {
			mid := t.Add(30 * time.Minute)
			return !mid.Before(d.Sunrise) && !mid.After(d.Sunset)
		}
	}
	return t.Hour() >= fallbackFirstHour && t.Hour() <= fallbackLastHour
}

func window(run []shared.HourCheck) shared.Window {
	first := run[0]
	w := shared.Window{
		Start:   first.Time,
		End:     run[len(run)-1].Time.Add(time.Hour),
		SwellFt: shared.Span{Min: first.SwellFt, Max: first.SwellFt},
		WindKt:  shared.Span{Min: first.WindKt, Max: first.WindKt},
	}
	tide := first.TideFt != nil
	if tide {
		w.TideFt = &shared.Span{Min: *first.TideFt, Max: *first.TideFt}
	}
	for _, c := range run[1:] {
		widen(&w.SwellFt, c.SwellFt)
		widen(&w.WindKt, c.WindKt)
		if c.TideFt == nil {
			tide = false
		} else if tide {
			widen(w.TideFt, *c.TideFt)
		}
	}
	if !tide {
		w.TideFt = nil
	}
	return w
}

func widen(s *shared.Span, v float64) {
	s.Min = min(s.Min, v)
	s.Max = max(s.Max, v)
}

func span(s shared.Span) string {
	lo, hi := shared.Num(s.Min), shared.Num(s.Max)
	if lo == hi {
		return lo
	}
	return lo + "–" + hi
}

func roundSpan(s shared.Span) shared.Span {
	return shared.Span{Min: math.Round(s.Min), Max: math.Round(s.Max)}
}

// rangeText is a user's range in the same style as the windows: "2–4 ft", "up to 8 kt".
func rangeText(r shared.Range, unit string) string {
	if r.Min != nil && r.Max != nil {
		return span(shared.Span{Min: *r.Min, Max: *r.Max}) + " " + unit
	}
	return r.Describe(unit)
}

// clock formats an on-the-hour time like "7 AM".
func clock(t time.Time) string { return t.Format("3 PM") }

// hours formats a window: "7–9 AM", or "11 AM–1 PM" across noon.
func hours(start, end time.Time) string {
	if start.Format("PM") == end.Format("PM") {
		return start.Format("3") + "–" + clock(end)
	}
	return clock(start) + "–" + clock(end)
}

// dayLabel turns 2026-12-12 into "Sat, Dec 12".
func dayLabel(date string) string {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return date
	}
	return t.Format("Mon, Jan 2")
}

// weekendLabel is "Dec 12-13", or "Jan 31-Feb 1" across a month boundary.
func weekendLabel(p shared.WeekendPlan) string {
	sat, err1 := time.Parse("2006-01-02", p.Saturday.Date)
	sun, err2 := time.Parse("2006-01-02", p.Sunday.Date)
	if err1 != nil || err2 != nil {
		return p.Saturday.Date
	}
	if sat.Month() == sun.Month() {
		return sat.Format("Jan 2") + "-" + sun.Format("2")
	}
	return sat.Format("Jan 2") + "-" + sun.Format("Jan 2")
}
