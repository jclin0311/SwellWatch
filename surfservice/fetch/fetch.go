package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"swellwatch/shared"

	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

const (
	marineURL = "https://marine-api.open-meteo.com/v1/marine"
	windURL   = "https://api.open-meteo.com/v1/forecast"
	tideURL   = "https://api.tidesandcurrents.noaa.gov/api/prod/datagetter"

	// On a Sunday the next weekend is 6 and 7 days out, so 8 days (today included) always covers it.
	forecastDays = 8
	tideHours    = forecastDays * 24

	feetPerMetre = 3.28084
)

// Client fetches surf conditions, caching them in Redis per location.
type Client struct {
	http       *http.Client
	redis      *redis.Client
	ttl        time.Duration
	group      singleflight.Group
	retryDelay time.Duration // getJSON's wait before its first retry; doubles each time
}

// maxRetries is how many times getJSON retries a temporary failure. With the
// 10s per-attempt timeout and 1s, 2s, 4s waits, a source that keeps failing is
// given up on well within a refresh's 45 seconds.
const maxRetries = 3

func NewClient(rdb *redis.Client, ttl time.Duration) *Client {
	return &Client{
		http:       &http.Client{Timeout: 10 * time.Second},
		redis:      rdb,
		ttl:        ttl,
		retryDelay: time.Second,
	}
}

// Cache keys. v2: hours carry feet, knots and tide height; older entries have a
// different shape. The hash key holds a fingerprint of the cached conditions, so
// a refresh can tell whether new data differs from what is cached.
func conditionsKey(spotID string) string { return "surf:conditions:v2:" + spotID }
func hashKey(spotID string) string       { return "surf:hash:v2:" + spotID }

// fingerprint identifies the content of conditions, ignoring when they were fetched.
func fingerprint(cond shared.SpotConditions) string {
	cond.FetchedAt = time.Time{}
	body, _ := json.Marshal(cond) // plain structs, cannot fail
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// store caches conditions and their fingerprint, both expiring after the TTL.
func (c *Client) store(ctx context.Context, spotID string, cond shared.SpotConditions, sum string) {
	body, err := json.Marshal(cond)
	if err != nil {
		return
	}
	pipe := c.redis.TxPipeline()
	pipe.Set(ctx, conditionsKey(spotID), body, c.ttl)
	pipe.Set(ctx, hashKey(spotID), sum, c.ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		log.Printf("redis set %s failed: %v", conditionsKey(spotID), err)
	}
}

// Refresh fetches a spot's conditions from the APIs and compares them with the
// cached copy. If they differ (or nothing is cached), the cache is replaced and
// changed is true. If they are the same, the cached copy is kept and only its
// expiry is pushed back, so it stays warm until the next refresh.
func (c *Client) Refresh(ctx context.Context, spot shared.Spot) (changed bool, err error) {
	prev, _ := c.cached(ctx, spot.ID)
	cond, err := c.fetchAll(ctx, spot, prev)
	if err != nil {
		return false, err
	}
	sum := fingerprint(cond)

	old, err := c.redis.Get(ctx, hashKey(spot.ID)).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		log.Printf("redis get %s failed, treating %s as changed: %v", hashKey(spot.ID), spot.ID, err)
	}
	if err == nil && old == sum {
		kept, err := c.redis.Expire(ctx, conditionsKey(spot.ID), c.ttl).Result()
		if err == nil && kept {
			c.redis.Expire(ctx, hashKey(spot.ID), c.ttl)
			return false, nil
		}
		// The fingerprint outlived the data; store the data again. Nothing changed.
		c.store(ctx, spot.ID, cond, sum)
		return false, nil
	}
	c.store(ctx, spot.ID, cond, sum)
	return true, nil
}

// ForgetFingerprint makes the next Refresh of the spot report a change, even if
// the data is the same. Used when a change could not be announced.
func (c *Client) ForgetFingerprint(ctx context.Context, spotID string) {
	c.redis.Del(ctx, hashKey(spotID))
}

// Conditions returns cached conditions for a spot, or fetches them.
// The cache key is the spot, not the user, so every user of a spot shares one fetch.
// singleflight collapses concurrent misses for the same key into one upstream call,
// which matters when the daily job enqueues every user at the same moment.
// Normally the refresher keeps the cache warm and this only reads it.
func (c *Client) Conditions(ctx context.Context, spot shared.Spot) (shared.SpotConditions, error) {
	key := conditionsKey(spot.ID)

	cached, err := c.redis.Get(ctx, key).Bytes()
	switch {
	case err == nil:
		var cond shared.SpotConditions
		if jsonErr := json.Unmarshal(cached, &cond); jsonErr == nil {
			log.Printf("cache hit %s", key)
			return cond, nil
		}
	case !errors.Is(err, redis.Nil):
		// A Redis outage should slow us down, not break reports.
		log.Printf("redis get %s failed, fetching directly: %v", key, err)
	}

	v, err, shared_ := c.group.Do(key, func() (any, error) {
		log.Printf("cache miss %s, fetching from APIs", key)
		cond, err := c.fetchAll(ctx, spot, nil) // nothing cached to fall back on
		if err != nil {
			return nil, err
		}
		c.store(ctx, spot.ID, cond, fingerprint(cond))
		return cond, nil
	})
	if err != nil {
		return shared.SpotConditions{}, err
	}
	if shared_ {
		log.Printf("singleflight shared result for %s", key)
	}
	return v.(shared.SpotConditions), nil
}

// fetchAll fetches a spot from every source. prev is the cached copy, if any.
//
// Tide predictions are astronomical, so they never change between fetches. When
// NOAA fails (it sometimes answers 504), the tides in prev are used instead, so a
// passing outage neither drops the tides from the cache nor counts as a change.
// With nothing cached, the forecast goes without tides: the tide range is then
// not checked, and the report says so.
func (c *Client) fetchAll(ctx context.Context, spot shared.Spot, prev *shared.SpotConditions) (shared.SpotConditions, error) {
	loc, err := time.LoadLocation(spot.TZ)
	if err != nil {
		return shared.SpotConditions{}, fmt.Errorf("load timezone %s: %w", spot.TZ, err)
	}

	tideByHour, err := c.fetchHourlyTides(ctx, spot, loc)
	if err != nil {
		if prev != nil {
			tideByHour = hourlyTidesFrom(*prev, loc)
			log.Printf("hourly tide fetch failed for %s, using the cached tides: %v", spot.ID, err)
		} else {
			log.Printf("hourly tide fetch failed for %s: %v", spot.ID, err)
		}
	}
	hours, daylight, err := c.fetchHours(ctx, spot, loc, tideByHour)
	if err != nil {
		return shared.SpotConditions{}, err
	}
	tides, err := c.fetchHighLowTides(ctx, spot, loc)
	if err != nil {
		if prev != nil {
			tides = prev.Tides
			log.Printf("high/low tide fetch failed for %s, using the cached tides: %v", spot.ID, err)
		} else {
			log.Printf("high/low tide fetch failed for %s: %v", spot.ID, err)
		}
	}

	return shared.SpotConditions{
		SpotID:    spot.ID,
		FetchedAt: time.Now(),
		Hours:     hours,
		Tides:     tides,
		Daylight:  daylight,
	}, nil
}

type marineResponse struct {
	Hourly struct {
		Time               []string   `json:"time"`
		WaveHeight         []*float64 `json:"wave_height"`
		SwellWavePeriod    []*float64 `json:"swell_wave_period"`
		SwellWaveDirection []*float64 `json:"swell_wave_direction"`
	} `json:"hourly"`
}

type windResponse struct {
	Hourly struct {
		Time             []string   `json:"time"`
		WindSpeed10m     []*float64 `json:"wind_speed_10m"`
		WindDirection10m []*float64 `json:"wind_direction_10m"`
	} `json:"hourly"`
	Daily struct {
		Time    []string `json:"time"`
		Sunrise []string `json:"sunrise"`
		Sunset  []string `json:"sunset"`
	} `json:"daily"`
}

// hourlyTidesFrom rebuilds the hourly tide lookup that fetchHours takes (keyed
// like Open-Meteo's local "2006-01-02T15:04") from already fetched conditions.
func hourlyTidesFrom(cond shared.SpotConditions, loc *time.Location) map[string]float64 {
	out := make(map[string]float64, len(cond.Hours))
	for _, h := range cond.Hours {
		if h.TideFt != nil {
			out[h.Time.In(loc).Format("2006-01-02T15:04")] = *h.TideFt
		}
	}
	return out
}

// cached returns the cached conditions for a spot, or nil.
func (c *Client) cached(ctx context.Context, spotID string) (*shared.SpotConditions, error) {
	body, err := c.redis.Get(ctx, conditionsKey(spotID)).Bytes()
	if err != nil {
		return nil, err
	}
	var cond shared.SpotConditions
	if err := json.Unmarshal(body, &cond); err != nil {
		return nil, err
	}
	return &cond, nil
}

// fetchHours merges waves, wind and tide into one row per hour. tideByHour is
// keyed like Open-Meteo's times ("2006-01-02T15:04") and may be empty.
func (c *Client) fetchHours(ctx context.Context, spot shared.Spot, loc *time.Location, tideByHour map[string]float64) ([]shared.HourConditions, []shared.Daylight, error) {
	common := url.Values{}
	common.Set("latitude", strconv.FormatFloat(spot.Lat, 'f', 4, 64))
	common.Set("longitude", strconv.FormatFloat(spot.Lon, 'f', 4, 64))
	common.Set("timezone", spot.TZ)
	common.Set("forecast_days", strconv.Itoa(forecastDays))

	mq := cloneValues(common)
	mq.Set("hourly", "wave_height,swell_wave_period,swell_wave_direction")
	var marine marineResponse
	if err := c.getJSON(ctx, marineURL+"?"+mq.Encode(), &marine); err != nil {
		return nil, nil, fmt.Errorf("marine forecast: %w", err)
	}

	wq := cloneValues(common)
	wq.Set("hourly", "wind_speed_10m,wind_direction_10m")
	wq.Set("wind_speed_unit", "kn")
	wq.Set("daily", "sunrise,sunset")
	var wind windResponse
	if err := c.getJSON(ctx, windURL+"?"+wq.Encode(), &wind); err != nil {
		return nil, nil, fmt.Errorf("wind forecast: %w", err)
	}

	var daylight []shared.Daylight
	for i, date := range wind.Daily.Time {
		if i >= len(wind.Daily.Sunrise) || i >= len(wind.Daily.Sunset) {
			break
		}
		rise, err1 := time.ParseInLocation("2006-01-02T15:04", wind.Daily.Sunrise[i], loc)
		set, err2 := time.ParseInLocation("2006-01-02T15:04", wind.Daily.Sunset[i], loc)
		if err1 != nil || err2 != nil {
			continue // that day falls back to fixed daylight hours
		}
		daylight = append(daylight, shared.Daylight{Date: date, Sunrise: rise, Sunset: set})
	}

	type windAt struct{ speed, dir float64 }
	windByTime := make(map[string]windAt, len(wind.Hourly.Time))
	for i, t := range wind.Hourly.Time {
		if at(wind.Hourly.WindSpeed10m, i) == nil || at(wind.Hourly.WindDirection10m, i) == nil {
			continue
		}
		windByTime[t] = windAt{*wind.Hourly.WindSpeed10m[i], *wind.Hourly.WindDirection10m[i]}
	}

	var hours []shared.HourConditions
	for i, ts := range marine.Hourly.Time {
		wave := at(marine.Hourly.WaveHeight, i)
		w, ok := windByTime[ts]
		if wave == nil || !ok {
			continue // skip hours missing the essentials
		}
		t, err := time.ParseInLocation("2006-01-02T15:04", ts, loc)
		if err != nil {
			continue
		}
		h := shared.HourConditions{
			Time:           t,
			SwellFt:        shared.Round1(*wave * feetPerMetre),
			SwellPeriodS:   shared.Round1(valueOr(at(marine.Hourly.SwellWavePeriod, i))),
			SwellDirection: valueOr(at(marine.Hourly.SwellWaveDirection, i)),
			WindKt:         shared.Round1(w.speed),
			WindDirection:  w.dir,
		}
		if tide, ok := tideByHour[ts]; ok {
			h.TideFt = shared.Ptr(shared.Round1(tide))
		}
		hours = append(hours, h)
	}
	if len(hours) == 0 {
		return nil, nil, errors.New("no usable forecast hours returned")
	}
	return hours, daylight, nil
}

type tideResponse struct {
	Predictions []struct {
		T    string `json:"t"`
		V    string `json:"v"`
		Type string `json:"type"`
	} `json:"predictions"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// fetchHighLowTides returns the predicted highs and lows, in feet.
func (c *Client) fetchHighLowTides(ctx context.Context, spot shared.Spot, loc *time.Location) ([]shared.Tide, error) {
	resp, err := c.tidePredictions(ctx, spot, loc, "hilo")
	if err != nil {
		return nil, err
	}
	tides := make([]shared.Tide, 0, len(resp.Predictions))
	for _, p := range resp.Predictions {
		t, err := time.ParseInLocation("2006-01-02 15:04", p.T, loc)
		if err != nil {
			continue
		}
		h, err := strconv.ParseFloat(p.V, 64)
		if err != nil {
			continue
		}
		tides = append(tides, shared.Tide{Time: t, HeightFt: shared.Round1(h), Type: p.Type})
	}
	return tides, nil
}

// fetchHourlyTides returns the predicted tide height in feet for each hour,
// keyed like Open-Meteo's times so it merges straight into the forecast hours.
func (c *Client) fetchHourlyTides(ctx context.Context, spot shared.Spot, loc *time.Location) (map[string]float64, error) {
	resp, err := c.tidePredictions(ctx, spot, loc, "h")
	if err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(resp.Predictions))
	for _, p := range resp.Predictions {
		h, err := strconv.ParseFloat(p.V, 64)
		if err != nil {
			continue
		}
		// NOAA "2006-01-02 15:04" -> Open-Meteo "2006-01-02T15:04"
		out[strings.Replace(p.T, " ", "T", 1)] = h
	}
	return out, nil
}

// tidePredictions asks NOAA CO-OPS for predictions in feet above mean lower low water,
// in the station's local time, from today through the whole forecast period.
func (c *Client) tidePredictions(ctx context.Context, spot shared.Spot, loc *time.Location, interval string) (tideResponse, error) {
	q := url.Values{}
	q.Set("product", "predictions")
	q.Set("application", "swellwatch")
	q.Set("begin_date", time.Now().In(loc).Format("20060102"))
	q.Set("range", strconv.Itoa(tideHours))
	q.Set("datum", "MLLW")
	q.Set("station", spot.TideStation)
	q.Set("time_zone", "lst_ldt")
	q.Set("units", "english")
	q.Set("interval", interval)
	q.Set("format", "json")

	var resp tideResponse
	if err := c.getJSON(ctx, tideURL+"?"+q.Encode(), &resp); err != nil {
		return resp, err
	}
	if resp.Error != nil {
		return resp, errors.New(resp.Error.Message)
	}
	return resp, nil
}

// getJSON GETs u and decodes the JSON body into out. A failure that is likely
// to pass (a network error, a timeout, a 5xx such as NOAA's occasional 504, or a
// 429) is retried up to maxRetries times, waiting retryDelay, then twice that,
// and so on. Anything else, such as a 400, fails at once, since asking again
// would get the same answer. It also stops when ctx ends.
func (c *Client) getJSON(ctx context.Context, u string, out any) error {
	delay := c.retryDelay
	for retries := 0; ; retries++ {
		retry, err := c.tryGetJSON(ctx, u, out)
		if err == nil || !retry {
			return err
		}
		if retries == maxRetries {
			return fmt.Errorf("%w (gave up after %d retries)", err, maxRetries)
		}
		log.Printf("%v; retry %d of %d in %s", err, retries+1, maxRetries, delay)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay *= 2
	}
}

// tryGetJSON makes one attempt. retry tells whether another attempt may succeed.
func (c *Client) tryGetJSON(ctx context.Context, u string, out any) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Network errors and timeouts may pass, unless the caller has given up.
		return ctx.Err() == nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		temporary := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
		return temporary, fmt.Errorf("GET %s: status %d", req.URL.Host, resp.StatusCode)
	}
	return false, json.NewDecoder(resp.Body).Decode(out)
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vals := range v {
		out[k] = append([]string(nil), vals...)
	}
	return out
}

func at(s []*float64, i int) *float64 {
	if i < len(s) {
		return s[i]
	}
	return nil
}

func valueOr(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}
