package shared

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // every IANA time zone, so any zone a user picks works in slim containers
)

// DefaultNotifyAt is when the daily report goes out unless the user picks another time.
const DefaultNotifyAt = "06:00"

// parseClock reads a 24-hour "HH:MM".
func parseClock(s string) (hour, minute int, err error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, 0, fmt.Errorf("notify_at must be a 24-hour time like 06:30, got %q", s)
	}
	return t.Hour(), t.Minute(), nil
}

// loadZone reads an IANA time zone name such as America/Los_Angeles.
func loadZone(name string) (*time.Location, error) {
	loc, err := time.LoadLocation(name)
	if name == "" || name == "Local" || err != nil {
		return nil, fmt.Errorf("timezone must be an IANA time zone like America/Los_Angeles, got %q", name)
	}
	return loc, nil
}

// validateSchedule checks NotifyAt and TimeZone.
func (p UserPreferences) validateSchedule() error {
	if _, _, err := parseClock(p.NotifyAt); err != nil {
		return err
	}
	_, err := loadZone(p.TimeZone)
	return err
}

// DailyTimeText describes when the daily report goes out, like "6:30 AM Los Angeles time".
// The city of the time zone reads the same in summer and winter, unlike PST and PDT.
func (p UserPreferences) DailyTimeText() string {
	hour, minute, err := parseClock(p.NotifyAt)
	if err != nil {
		return p.NotifyAt + " " + p.TimeZone
	}
	clock := time.Date(2000, 1, 1, hour, minute, 0, 0, time.UTC).Format("3:04 PM")
	city := p.TimeZone[strings.LastIndex(p.TimeZone, "/")+1:]
	return clock + " " + strings.ReplaceAll(city, "_", " ") + " time"
}

// NextDaily returns the first moment after `after` when the clock in the user's
// time zone reads NotifyAt. On the day daylight saving starts, a time that does
// not exist (2:30 AM) moves forward by the gap (to 3:30 AM).
func (p UserPreferences) NextDaily(after time.Time) (time.Time, error) {
	hour, minute, err := parseClock(p.NotifyAt)
	if err != nil {
		return time.Time{}, err
	}
	loc, err := loadZone(p.TimeZone)
	if err != nil {
		return time.Time{}, err
	}
	local := after.In(loc)
	next := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if !next.After(after) {
		next = time.Date(local.Year(), local.Month(), local.Day()+1, hour, minute, 0, 0, loc)
	}
	return next, nil
}
