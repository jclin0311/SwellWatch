package shared

import (
	"errors"
	"fmt"
	"time"
)

// Queue names shared by both services.
const (
	RequestQueue    = "surf_request_queue"
	ReportQueue     = "surf_report_queue"
	SpotUpdateQueue = "surf_spot_update_queue"
	DeadLetterQueue = "surf_dead_letter_queue"
)

// Request kinds.
const (
	KindDaily = "daily" // at the user's chosen time, always sent
	KindCheck = "check" // after the spot's forecast changed, sent only when the weekend verdict changes
	KindSaved = "saved" // right after the user saved settings: a confirmation, then the report; always sent
)

// SpotUpdate tells surfalert that a spot's forecast data changed, so the users of
// that spot should be re-checked.
type SpotUpdate struct {
	SpotID    string    `json:"spot_id"`
	FetchedAt time.Time `json:"fetched_at"`
}

// UserPreferences is what a surfer registers through POST /preferences.
// A forecast hour is good only when swell, wind and tide all fall inside these ranges.
type UserPreferences struct {
	UserID  string `json:"user_id" bson:"user_id"`
	SpotID  string `json:"spot_id" bson:"spot_id"`
	SwellFt Range  `json:"swell_ft" bson:"swell_ft"`
	WindKt  Range  `json:"wind_kt" bson:"wind_kt"`
	TideFt  Range  `json:"tide_ft" bson:"tide_ft"`
	// NotifyAt is when the daily report goes out: a 24-hour "HH:MM" in TimeZone.
	NotifyAt string `json:"notify_at" bson:"notify_at"`
	// TimeZone is an IANA name like America/Los_Angeles; it defaults to the spot's.
	TimeZone string `json:"timezone" bson:"timezone"`
	// Contacts maps a channel (telegram, email, sms) to the user's address on it.
	// No omitempty in bson: saving preferences without contacts clears them.
	Contacts map[string]string `json:"contacts,omitempty" bson:"contacts"`
}

// ApplyDefaults fills in what the user left out: a range with no min and no max,
// the daily report time (6:00) and the time zone (the spot's). Users saved
// before these fields existed get the defaults too.
func (p *UserPreferences) ApplyDefaults() {
	if p.NotifyAt == "" {
		p.NotifyAt = DefaultNotifyAt
	}
	if spot, ok := Spots[p.SpotID]; ok && p.TimeZone == "" {
		p.TimeZone = spot.TZ
	}
	if p.SwellFt.IsZero() {
		p.SwellFt = Range{Min: Ptr(2.0), Max: Ptr(4.0)}
	}
	if p.WindKt.IsZero() {
		p.WindKt = Range{Max: Ptr(8.0)}
	}
	if p.TideFt.IsZero() {
		p.TideFt = Range{Min: Ptr(1.0), Max: Ptr(4.5)}
	}
}

// ValidateRanges reports the first invalid range, if any.
func (p UserPreferences) ValidateRanges() error {
	if err := p.SwellFt.validate("swell_ft", true); err != nil {
		return err
	}
	if err := p.WindKt.validate("wind_kt", true); err != nil {
		return err
	}
	// Tides are measured from mean lower low water, so negative values are real.
	return p.TideFt.validate("tide_ft", false)
}

// Validate reports the first invalid field, if any.
func (p UserPreferences) Validate() error {
	if p.UserID == "" {
		return errors.New("user_id is required")
	}
	if _, ok := Spots[p.SpotID]; !ok {
		return fmt.Errorf("unknown spot_id %q", p.SpotID)
	}
	if err := p.ValidateRanges(); err != nil {
		return err
	}
	if err := p.validateSchedule(); err != nil {
		return err
	}
	for channel, addr := range p.Contacts {
		if err := ValidateContact(channel, addr); err != nil {
			return err
		}
	}
	return nil
}

// HourConditions is one forecast hour for a spot, merged from all sources.
// Values are rounded to one decimal, so what a message shows is what was compared.
type HourConditions struct {
	Time           time.Time `json:"time"`
	SwellFt        float64   `json:"swell_ft"` // Open-Meteo wave_height: modeled open-water size, not breaking surf height
	SwellPeriodS   float64   `json:"swell_period_s"`
	SwellDirection float64   `json:"swell_direction_deg"`
	WindKt         float64   `json:"wind_kt"`
	WindDirection  float64   `json:"wind_direction_deg"` // the direction the wind blows FROM
	TideFt         *float64  `json:"tide_ft"`            // nil when NOAA had no prediction for the hour
}

// Tide is a predicted high or low tide.
type Tide struct {
	Time     time.Time `json:"time"`
	HeightFt float64   `json:"height_ft"`
	Type     string    `json:"type"` // "H" or "L"
}

// Daylight is one day's sunrise and sunset at a spot.
type Daylight struct {
	Date    string    `json:"date"` // YYYY-MM-DD in the spot's time zone
	Sunrise time.Time `json:"sunrise"`
	Sunset  time.Time `json:"sunset"`
}

// SpotConditions is everything fetched for one spot; this is what gets cached.
type SpotConditions struct {
	SpotID    string           `json:"spot_id"`
	FetchedAt time.Time        `json:"fetched_at"`
	Hours     []HourConditions `json:"hours"`
	Tides     []Tide           `json:"tides"`
	Daylight  []Daylight       `json:"daylight"`
}

// HourCheck is one forecast hour tested against a user's ranges.
type HourCheck struct {
	HourConditions
	Daylight bool     `json:"daylight"`
	Good     bool     `json:"good"`
	Misses   []string `json:"misses,omitempty"` // e.g. "wind 11 kt (over 8)"
}

// Span is the lowest and highest value seen over a window.
type Span struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// Window is a run of consecutive good daylight hours.
type Window struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	SwellFt Span      `json:"swell_ft"`
	WindKt  Span      `json:"wind_kt"`
	TideFt  *Span     `json:"tide_ft,omitempty"` // nil when some hour had no tide data
}

// DayPlan is the verdict for one weekend day.
type DayPlan struct {
	Date    string     `json:"date"` // YYYY-MM-DD in the spot's time zone
	Good    bool       `json:"good"`
	Windows []Window   `json:"windows,omitempty"` // every run of good daylight hours, in time order
	Closest *HourCheck `json:"closest,omitempty"` // when not good: the daylight hour that misses the fewest ranges
	Over    bool       `json:"over,omitempty"`    // the day's daylight has already passed
	NoData  bool       `json:"no_data,omitempty"` // no daylight forecast for the day yet
	NoTide  bool       `json:"no_tide,omitempty"` // some daylight hours had no tide data, so tide was not checked for them
}

// Weekend verdicts.
const (
	VerdictGo       = "go"               // both days good
	VerdictSunday   = "move_to_sunday"   // Saturday not good, Sunday good
	VerdictSaturday = "move_to_saturday" // Sunday not good, Saturday good
	VerdictPostpone = "postpone"         // neither day good
)

// WeekendPlan is the verdict for the coming weekend.
type WeekendPlan struct {
	Verdict  string  `json:"verdict"`
	Message  string  `json:"message"`
	Saturday DayPlan `json:"saturday"`
	Sunday   DayPlan `json:"sunday"`
}

// SurfReport is the per-user result surfService sends back to surfAlert.
type SurfReport struct {
	SpotID      string      `json:"spot_id"`
	GeneratedAt time.Time   `json:"generated_at"`
	Weekend     WeekendPlan `json:"weekend"`
	Summary     string      `json:"summary"`
}

// Request asks surfService to build a report for one user.
type Request struct {
	Kind  string          `json:"kind"`
	Prefs UserPreferences `json:"prefs"`
}

// ReportMessage carries a finished report back to surfAlert.
// ID is set once by surfService, so a redelivered message is stored only once.
type ReportMessage struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"`
	Prefs  UserPreferences `json:"prefs"`
	Report SurfReport      `json:"report"`
}

// Forecast is the hour-by-hour view served by GET /spots/{spot_id}/forecast,
// checked against the ranges in the query string.
type Forecast struct {
	Spot      Spot        `json:"spot"`
	FetchedAt time.Time   `json:"fetched_at"`
	SwellFt   Range       `json:"swell_ft"`
	WindKt    Range       `json:"wind_kt"`
	TideFt    Range       `json:"tide_ft"`
	Hours     []HourCheck `json:"hours"` // from the current hour on
	Tides     []Tide      `json:"tides"` // upcoming highs and lows
	Weekend   WeekendPlan `json:"weekend"`
}
