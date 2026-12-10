package main

// MCP server for Claude and other MCP clients, served over Streamable HTTP at /mcp.
//
// The tools reuse what the website uses (savePreferences, loadUser,
// recentReports and surfservice's forecast), so both behave the same. Every
// request carries an OAuth access token (auth/oauth.go), and each tool acts on the
// account that token belongs to, never anyone else's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"swellwatch/shared"
	"swellwatch/surfservice/weekend"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.mongodb.org/mongo-driver/mongo"
)

const mcpInstructions = `SwellWatch plans surf weekends. It checks the forecast swell, wind and tide at the user's spot against the ranges they like, and sends a weekend report to their Telegram every day at their chosen time, plus an update whenever the weekend's outlook changes.
Start with get_my_settings to learn the user's spot and ranges. When the user names a spot, use list_spots to find its id. Times in results are local and labelled with their zone.`

func (a *app) mcpHandler() http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "swellwatch", Version: "0.1.0"},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_spots",
		Description: "List the surf spots SwellWatch covers, with their ids and time zones.",
		Annotations: readOnly,
	}, a.toolListSpots)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_my_settings",
		Description: "Get the user's spot, their swell, wind and tide ranges, when their daily report goes out and when the next one is due.",
		Annotations: readOnly,
	}, a.toolGetSettings)
	mcp.AddTool(s, &mcp.Tool{
		Name: "get_weekend_forecast",
		Description: "Check the coming weekend at a spot: the verdict (go, move to Saturday or Sunday, or postpone), the good surf windows each day, " +
			"hour-by-hour daylight conditions and upcoming tides, checked against the user's ranges. Uses the user's spot unless spot_id is given. " +
			"It fetches the newest data from the forecast sources first; set refresh to false for a faster answer from the copy fetched within the last 3 hours.",
		Annotations: readOnly,
	}, a.toolForecast)
	mcp.AddTool(s, &mcp.Tool{
		Name: "update_my_settings",
		Description: "Change the user's settings. Only the fields given change. A range replaces the whole range, so include both min and max " +
			"when the user wants both. After saving, SwellWatch sends a confirmation and the latest weekend report to the user's Telegram.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: new(false)},
	}, a.toolUpdateSettings)
	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_recent_reports",
		Description: "Get the weekend reports most recently sent to the user, newest first, with the text they received.",
		Annotations: readOnly,
	}, a.toolRecentReports)

	// Stateless: no sessions to lose when the container restarts.
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

// ---- list_spots ----

type noInput struct{}

type spotOut struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	TimeZone string `json:"time_zone"`
}

type spotsOut struct {
	Spots []spotOut `json:"spots"`
}

func (a *app) toolListSpots(context.Context, *mcp.CallToolRequest, noInput) (*mcp.CallToolResult, spotsOut, error) {
	out := spotsOut{Spots: []spotOut{}}
	for _, s := range sortedSpots() {
		out.Spots = append(out.Spots, spotOut{ID: s.ID, Name: s.Name, TimeZone: s.TZ})
	}
	return nil, out, nil
}

// sortedSpots lists every spot by id.
func sortedSpots() []shared.Spot {
	spots := make([]shared.Spot, 0, len(shared.Spots))
	for _, s := range shared.Spots {
		spots = append(spots, s)
	}
	sort.Slice(spots, func(i, j int) bool { return spots[i].ID < spots[j].ID })
	return spots
}

// ---- get_my_settings and update_my_settings ----

type settingsOut struct {
	UserID        string       `json:"user_id"`
	SpotID        string       `json:"spot_id"`
	SpotName      string       `json:"spot_name"`
	SwellFt       shared.Range `json:"swell_ft"`
	WindKt        shared.Range `json:"wind_kt"`
	TideFt        shared.Range `json:"tide_ft"`
	Ranges        string       `json:"ranges"`
	NotifyAt      string       `json:"notify_at"`
	TimeZone      string       `json:"timezone"`
	DailyReport   string       `json:"daily_report"`
	NextReport    string       `json:"next_daily_report,omitempty"`
	Notifications []string     `json:"notifications"`
	Note          string       `json:"note,omitempty"`
}

func settingsView(p shared.UserPreferences, next time.Time) settingsOut {
	out := settingsOut{
		UserID:        p.UserID,
		SpotID:        p.SpotID,
		SpotName:      shared.Spots[p.SpotID].Name,
		SwellFt:       p.SwellFt,
		WindKt:        p.WindKt,
		TideFt:        p.TideFt,
		Ranges:        rangesText(p),
		NotifyAt:      p.NotifyAt,
		TimeZone:      p.TimeZone,
		DailyReport:   "every day at " + p.DailyTimeText(),
		Notifications: []string{},
	}
	if !next.IsZero() {
		out.NextReport = localTime(next, p.TimeZone)
	}
	for channel := range p.Contacts {
		out.Notifications = append(out.Notifications, channel)
	}
	sort.Strings(out.Notifications)
	return out
}

func (a *app) toolGetSettings(ctx context.Context, req *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, settingsOut, error) {
	userID, err := mcpUser(req)
	if err != nil {
		return nil, settingsOut{}, err
	}
	u, err := a.loadUser(ctx, userID)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		return nil, settingsOut{}, errors.New("the user has no settings yet: save them on the website, or with update_my_settings (spot_id is required the first time)")
	case err != nil:
		return nil, settingsOut{}, fmt.Errorf("load settings: %w", err)
	}
	return nil, settingsView(u.UserPreferences, u.NextDailyAt), nil
}

type settingsIn struct {
	SpotID   string        `json:"spot_id,omitempty" jsonschema:"spot id from list_spots"`
	SwellFt  *shared.Range `json:"swell_ft,omitempty" jsonschema:"swell height range in feet, with min and/or max"`
	WindKt   *shared.Range `json:"wind_kt,omitempty" jsonschema:"wind speed range in knots, with min and/or max"`
	TideFt   *shared.Range `json:"tide_ft,omitempty" jsonschema:"tide height range in feet, with min and/or max; may be negative"`
	NotifyAt string        `json:"notify_at,omitempty" jsonschema:"time of the daily report, 24-hour HH:MM, for example 07:30"`
	TimeZone string        `json:"timezone,omitempty" jsonschema:"IANA time zone of notify_at, for example America/New_York"`
}

func (a *app) toolUpdateSettings(ctx context.Context, req *mcp.CallToolRequest, in settingsIn) (*mcp.CallToolResult, settingsOut, error) {
	userID, err := mcpUser(req)
	if err != nil {
		return nil, settingsOut{}, err
	}
	u, err := a.loadUser(ctx, userID)
	switch {
	case errors.Is(err, mongo.ErrNoDocuments):
		u = userDoc{UserPreferences: shared.UserPreferences{UserID: userID}}
	case err != nil:
		return nil, settingsOut{}, fmt.Errorf("load settings: %w", err)
	}

	p := u.UserPreferences // contacts are kept as they are
	changed := false
	set := func(apply func()) { apply(); changed = true }
	if in.SpotID != "" {
		set(func() { p.SpotID = in.SpotID })
	}
	if in.SwellFt != nil {
		set(func() { p.SwellFt = *in.SwellFt })
	}
	if in.WindKt != nil {
		set(func() { p.WindKt = *in.WindKt })
	}
	if in.TideFt != nil {
		set(func() { p.TideFt = *in.TideFt })
	}
	if in.NotifyAt != "" {
		set(func() { p.NotifyAt = in.NotifyAt })
	}
	if in.TimeZone != "" {
		set(func() { p.TimeZone = in.TimeZone })
	}
	if !changed {
		return nil, settingsOut{}, errors.New("nothing to change: give at least one of spot_id, swell_ft, wind_kt, tide_ft, notify_at, timezone")
	}
	if err := checkSpot(p.SpotID); err != nil {
		return nil, settingsOut{}, err
	}

	saved, next, err := a.savePreferences(ctx, p)
	if err != nil {
		return nil, settingsOut{}, err // an inputError's message tells the model what to fix
	}
	out := settingsView(saved, next)
	if saved.Contacts[shared.ChannelTelegram] != "" {
		out.Note = "Saved. A confirmation and the latest weekend report are on their way to the user's Telegram."
	} else {
		out.Note = "Saved. The user has no Telegram connected, so the latest report is only in their report history."
	}
	return nil, out, nil
}

// ---- get_weekend_forecast ----

type forecastIn struct {
	SpotID  string `json:"spot_id,omitempty" jsonschema:"spot id from list_spots; defaults to the user's spot"`
	Refresh *bool  `json:"refresh,omitempty" jsonschema:"fetch the newest data from the forecast sources first; default true. Set false to use the copy fetched within the last 3 hours, which is faster. If the sources do not respond, the call fails with a timeout: tell the user to try again in a few minutes. If the data changed, users of the spot whose weekend verdict changed get the usual change alert"`
}

type refreshOut struct {
	Refreshed bool   `json:"refreshed"`
	Changed   bool   `json:"changed"`
	CheckedAt string `json:"checked_at,omitempty"`
	Note      string `json:"note"`
}

type hourOut struct {
	Time           string   `json:"time"`
	SwellFt        float64  `json:"swell_ft"`
	SwellPeriodS   float64  `json:"swell_period_s"`
	SwellDirection float64  `json:"swell_direction_deg"`
	WindKt         float64  `json:"wind_kt"`
	WindDirection  float64  `json:"wind_direction_deg"`
	TideFt         *float64 `json:"tide_ft"`
	Good           bool     `json:"good"`
	Misses         []string `json:"misses,omitempty"`
}

type tideOut struct {
	Time     string  `json:"time"`
	Type     string  `json:"type"`
	HeightFt float64 `json:"height_ft"`
}

type forecastOut struct {
	Refresh      *refreshOut `json:"refresh,omitempty"`
	Spot         string      `json:"spot"`
	SpotTimeZone string      `json:"spot_time_zone"`
	FetchedAt    string      `json:"forecast_fetched_at"`
	Ranges       string      `json:"ranges"`
	Verdict      string      `json:"verdict"`
	Report       string      `json:"report"`
	Hours        []hourOut   `json:"weekend_daylight_hours"`
	Tides        []tideOut   `json:"upcoming_tides"`
}

func (a *app) toolForecast(ctx context.Context, req *mcp.CallToolRequest, in forecastIn) (*mcp.CallToolResult, forecastOut, error) {
	userID, err := mcpUser(req)
	if err != nil {
		return nil, forecastOut{}, err
	}
	u, err := a.loadUser(ctx, userID)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return nil, forecastOut{}, fmt.Errorf("load settings: %w", err)
	}
	p := u.UserPreferences
	if in.SpotID != "" {
		p.SpotID = in.SpotID
	}
	if p.SpotID == "" {
		return nil, forecastOut{}, errors.New("the user has no spot saved yet: pass spot_id (see list_spots)")
	}
	if err := checkSpot(p.SpotID); err != nil {
		return nil, forecastOut{}, err
	}
	p.ApplyDefaults()

	var refreshed *refreshOut
	if in.Refresh == nil || *in.Refresh {
		r, err := a.forceRefresh(ctx, p.SpotID)
		if err != nil {
			// The user asked for the newest data, so do not answer with older data.
			return nil, forecastOut{}, err
		}
		refreshed = &r
	}

	f, err := a.fetchForecast(ctx, p)
	if err != nil {
		return nil, forecastOut{}, err
	}
	ranges := shared.UserPreferences{SwellFt: f.SwellFt, WindKt: f.WindKt, TideFt: f.TideFt}
	out := forecastOut{
		Refresh:      refreshed,
		Spot:         f.Spot.Name,
		SpotTimeZone: f.Spot.TZ,
		FetchedAt:    localTime(f.FetchedAt, f.Spot.TZ),
		Ranges:       rangesText(ranges),
		Verdict:      f.Weekend.Verdict,
		Report:       weekend.Summary(f.Spot, ranges, f.Weekend),
		Hours:        []hourOut{},
		Tides:        []tideOut{},
	}
	loc, _ := time.LoadLocation(f.Spot.TZ) // a spot's zone is known to load
	for _, h := range f.Hours {
		day := h.Time.In(loc).Format("2006-01-02")
		if !h.Daylight || (day != f.Weekend.Saturday.Date && day != f.Weekend.Sunday.Date) {
			continue
		}
		out.Hours = append(out.Hours, hourOut{
			Time:           h.Time.In(loc).Format("Mon Jan 2 3 PM MST"),
			SwellFt:        h.SwellFt,
			SwellPeriodS:   h.SwellPeriodS,
			SwellDirection: h.SwellDirection,
			WindKt:         h.WindKt,
			WindDirection:  h.WindDirection,
			TideFt:         h.TideFt,
			Good:           h.Good,
			Misses:         h.Misses,
		})
	}
	for _, t := range f.Tides {
		kind := "low"
		if t.Type == "H" {
			kind = "high"
		}
		out.Tides = append(out.Tides, tideOut{Time: localTime(t.Time, f.Spot.TZ), Type: kind, HeightFt: t.HeightFt})
	}
	return nil, out, nil
}

// fetchForecast asks surfservice for a spot's forecast, checked against p's ranges.
func (a *app) fetchForecast(ctx context.Context, p shared.UserPreferences) (shared.Forecast, error) {
	var f shared.Forecast
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.forecastURL(p.SpotID, rangeQuery(p)), nil)
	if err != nil {
		return f, err
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return f, fmt.Errorf("forecast service unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var body struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return f, fmt.Errorf("forecast service: %s (status %d)", body.Error, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		return f, fmt.Errorf("read forecast: %w", err)
	}
	return f, nil
}

// errRefreshTimedOut is what the model sees when the newest data could not be
// fetched. It says what to tell the user, so the model does not retry at once.
var errRefreshTimedOut = errors.New("the request for the newest forecast timed out: the forecast sources did not respond after several retries. " +
	"Tell the user the request timed out and to try again in a few minutes. Do not retry right away")

// refreshWait is how long surfalert waits for a forced refresh. It must be longer
// than surfservice's 45-second refresh limit, so a slow refresh ends with
// surfservice's own answer instead of being cut off here, and shorter than the
// minute an MCP client typically waits for a tool.
const refreshWait = 50 * time.Second

// refreshClient has no timeout of its own: refreshWait, set on each request, applies.
var refreshClient = &http.Client{}

// forceRefresh asks surfservice to fetch a spot from the forecast sources now.
func (a *app) forceRefresh(ctx context.Context, spotID string) (refreshOut, error) {
	spot := shared.Spots[spotID]
	ctx, cancel := context.WithTimeout(ctx, refreshWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.surfserviceURL+"/refresh/"+url.PathEscape(spotID), nil)
	if err != nil {
		return refreshOut{}, err
	}
	resp, err := refreshClient.Do(req)
	if err != nil {
		log.Printf("forced refresh of %s: %v", spotID, err)
		return refreshOut{}, errRefreshTimedOut
	}
	defer resp.Body.Close()
	var res struct {
		Changed   bool      `json:"changed"`
		CheckedAt time.Time `json:"checked_at"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&res) != nil {
		log.Printf("forced refresh of %s: surfservice answered %d", spotID, resp.StatusCode)
		return refreshOut{}, errRefreshTimedOut
	}

	out := refreshOut{Refreshed: true, Changed: res.Changed, CheckedAt: localTime(res.CheckedAt, spot.TZ)}
	if res.Changed {
		out.Note = "Fetched the newest data, and the forecast changed since the last check, so the cache now holds the new data. Users of this spot whose weekend verdict changed will get the usual change alert."
	} else {
		out.Note = "Fetched the newest data: nothing changed since the last check, so the cached forecast is already current and was kept."
	}
	return out, nil
}

// rangeQuery turns p's ranges into surfservice's query parameters.
func rangeQuery(p shared.UserPreferences) url.Values {
	q := url.Values{}
	bounds := []*float64{p.SwellFt.Min, p.SwellFt.Max, p.WindKt.Min, p.WindKt.Max, p.TideFt.Min, p.TideFt.Max}
	for i, name := range shared.RangeParams {
		if bounds[i] != nil {
			q.Set(name, strconv.FormatFloat(*bounds[i], 'f', -1, 64))
		}
	}
	return q
}

// ---- get_recent_reports ----

type reportsIn struct {
	Limit int `json:"limit,omitempty" jsonschema:"how many reports to return, 1 to 10; default 3"`
}

type reportOut struct {
	Kind    string `json:"kind"`
	SentAt  string `json:"sent_at"`
	Verdict string `json:"verdict"`
	Text    string `json:"text"`
}

type reportsOut struct {
	Reports []reportOut `json:"reports"`
}

var reportKinds = map[string]string{
	shared.KindDaily: "daily report",
	shared.KindCheck: "forecast changed",
	shared.KindSaved: "after saving settings",
}

func (a *app) toolRecentReports(ctx context.Context, req *mcp.CallToolRequest, in reportsIn) (*mcp.CallToolResult, reportsOut, error) {
	userID, err := mcpUser(req)
	if err != nil {
		return nil, reportsOut{}, err
	}
	limit := in.Limit
	if limit == 0 {
		limit = 3
	}
	if limit < 1 || limit > 10 {
		return nil, reportsOut{}, errors.New("limit must be between 1 and 10")
	}
	tz := "UTC"
	if u, err := a.loadUser(ctx, userID); err == nil {
		tz = u.TimeZone
	}
	reports, err := a.recentReports(ctx, userID, limit)
	if err != nil {
		return nil, reportsOut{}, fmt.Errorf("load reports: %w", err)
	}
	out := reportsOut{Reports: []reportOut{}}
	for _, r := range reports {
		out.Reports = append(out.Reports, reportOut{
			Kind:    reportKinds[r.Kind],
			SentAt:  localTime(r.GeneratedAt, tz),
			Verdict: r.Report.Weekend.Verdict,
			Text:    r.Report.Summary,
		})
	}
	return nil, out, nil
}

// ---- helpers ----

// mcpUser is the user a tool call acts as: the owner of the request's access
// token, which the auth package checked before the call got here.
func mcpUser(req *mcp.CallToolRequest) (string, error) {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil && req.Extra.TokenInfo.UserID != "" {
		return req.Extra.TokenInfo.UserID, nil
	}
	return "", errors.New("not signed in: connect SwellWatch again")
}

// checkSpot rejects an unknown spot id, naming the valid ones.
func checkSpot(id string) error {
	if _, ok := shared.Spots[id]; ok {
		return nil
	}
	ids := make([]string, 0, len(shared.Spots))
	for _, s := range sortedSpots() {
		ids = append(ids, s.ID)
	}
	return fmt.Errorf("unknown spot_id %q; valid ids: %s", id, strings.Join(ids, ", "))
}

func rangesText(p shared.UserPreferences) string {
	return fmt.Sprintf("swell %s, wind %s, tide %s", p.SwellFt.Describe("ft"), p.WindKt.Describe("kt"), p.TideFt.Describe("ft"))
}

// localTime is t in zone tz, like "Mon Dec 7, 6:00 AM PST".
func localTime(t time.Time, tz string) string {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	return t.In(loc).Format("Mon Jan 2, 3:04 PM MST")
}
