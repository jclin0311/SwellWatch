package shared

import (
	"fmt"
	"math"
	"strconv"
)

// Range is an inclusive band of acceptable values. A missing bound means no
// limit on that side, so {"max": 8} accepts anything up to 8.
type Range struct {
	Min *float64 `json:"min,omitempty" bson:"min,omitempty"`
	Max *float64 `json:"max,omitempty" bson:"max,omitempty"`
}

// Ptr returns a pointer to v, for building a Range.
func Ptr(v float64) *float64 { return &v }

// IsZero reports whether neither bound is set.
func (r Range) IsZero() bool { return r.Min == nil && r.Max == nil }

// Contains reports whether v is inside the range.
func (r Range) Contains(v float64) bool {
	return (r.Min == nil || v >= *r.Min) && (r.Max == nil || v <= *r.Max)
}

// Breach says how v falls outside the range, like "under 2" or "over 8", or "" when it is inside.
func (r Range) Breach(v float64) string {
	switch {
	case r.Min != nil && v < *r.Min:
		return "under " + Num(*r.Min)
	case r.Max != nil && v > *r.Max:
		return "over " + Num(*r.Max)
	}
	return ""
}

// Describe renders the range for people, like "2 to 4 ft" or "up to 8 kt".
func (r Range) Describe(unit string) string {
	switch {
	case r.Min != nil && r.Max != nil:
		return fmt.Sprintf("%s to %s %s", Num(*r.Min), Num(*r.Max), unit)
	case r.Max != nil:
		return fmt.Sprintf("up to %s %s", Num(*r.Max), unit)
	case r.Min != nil:
		return fmt.Sprintf("at least %s %s", Num(*r.Min), unit)
	}
	return "any"
}

func (r Range) validate(name string, nonNegative bool) error {
	for _, b := range []*float64{r.Min, r.Max} {
		if b == nil {
			continue
		}
		if math.IsNaN(*b) || math.IsInf(*b, 0) {
			return fmt.Errorf("%s bounds must be finite numbers", name)
		}
		if nonNegative && *b < 0 {
			return fmt.Errorf("%s bounds must not be negative", name)
		}
	}
	if r.Min != nil && r.Max != nil && *r.Min > *r.Max {
		return fmt.Errorf("%s: min must not be greater than max", name)
	}
	return nil
}

// Round1 rounds to one decimal place.
func Round1(v float64) float64 { return math.Round(v*10) / 10 }

// Num formats a number with at most one decimal and no trailing zeros: 2, 4.5.
func Num(v float64) string { return strconv.FormatFloat(Round1(v), 'f', -1, 64) }
