package shared

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// WriteJSON sends v as a JSON response.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError sends {"error": msg}, so clients can always parse error bodies as JSON.
func WriteError(w http.ResponseWriter, status int, msg string) {
	WriteJSON(w, status, map[string]string{"error": msg})
}

// RangeParams are the query parameters RangesFromQuery reads, in the order
// swell min/max, wind min/max, tide min/max.
var RangeParams = []string{"swell_min_ft", "swell_max_ft", "wind_min_kt", "wind_max_kt", "tide_min_ft", "tide_max_ft"}

// RangesFromQuery reads the swell, wind and tide ranges from a query string,
// applying the same defaults and checks as UserPreferences. A metric with
// neither bound given gets the default range.
func RangesFromQuery(q url.Values) (UserPreferences, error) {
	var p UserPreferences
	dst := []**float64{&p.SwellFt.Min, &p.SwellFt.Max, &p.WindKt.Min, &p.WindKt.Max, &p.TideFt.Min, &p.TideFt.Max}
	for i, name := range RangeParams {
		raw := q.Get(name)
		if raw == "" {
			continue
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return p, fmt.Errorf("%s must be a number", name)
		}
		*dst[i] = &v
	}
	p.ApplyDefaults()
	return p, p.ValidateRanges()
}

// NewID returns a random 128-bit hex id.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return hex.EncodeToString(b)
}
