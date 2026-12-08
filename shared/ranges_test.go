package shared

import (
	"net/url"
	"testing"
)

func TestRangeContainsAndBreach(t *testing.T) {
	r := Range{Min: Ptr(2), Max: Ptr(4)}
	if !r.Contains(2) || !r.Contains(4) || r.Contains(1.9) || r.Contains(4.1) {
		t.Fatal("bounds should be inclusive")
	}
	if got := r.Breach(1.5); got != "under 2" {
		t.Errorf("Breach(1.5) = %q", got)
	}
	if got := (Range{Max: Ptr(8)}).Breach(100); got != "over 8" {
		t.Errorf("open-ended Breach = %q", got)
	}
	if got := (Range{Max: Ptr(8)}).Describe("kt"); got != "up to 8 kt" {
		t.Errorf("Describe = %q", got)
	}
}

func TestApplyDefaultsFillsOnlyMissingRanges(t *testing.T) {
	p := UserPreferences{WindKt: Range{Max: Ptr(12)}}
	p.ApplyDefaults()
	if *p.WindKt.Max != 12 || p.WindKt.Min != nil {
		t.Errorf("wind range was overwritten: %+v", p.WindKt)
	}
	if *p.SwellFt.Min != 2 || *p.SwellFt.Max != 4 || *p.TideFt.Min != 1 || *p.TideFt.Max != 4.5 {
		t.Errorf("defaults not applied: swell %+v tide %+v", p.SwellFt, p.TideFt)
	}
}

func TestValidateRanges(t *testing.T) {
	bad := []UserPreferences{
		{SwellFt: Range{Min: Ptr(5), Max: Ptr(3)}},
		{WindKt: Range{Max: Ptr(-1)}},
	}
	for _, p := range bad {
		p.ApplyDefaults()
		if p.ValidateRanges() == nil {
			t.Errorf("expected an error for %+v", p)
		}
	}
	negativeTide := UserPreferences{TideFt: Range{Min: Ptr(-0.5), Max: Ptr(3)}}
	negativeTide.ApplyDefaults()
	if err := negativeTide.ValidateRanges(); err != nil {
		t.Errorf("negative tides are real, got %v", err)
	}
}

func TestRangesFromQuery(t *testing.T) {
	p, err := RangesFromQuery(url.Values{"wind_max_kt": {"10"}, "swell_min_ft": {"1"}, "swell_max_ft": {"3"}})
	if err != nil {
		t.Fatal(err)
	}
	if *p.WindKt.Max != 10 || *p.SwellFt.Min != 1 || *p.TideFt.Max != 4.5 {
		t.Errorf("got swell %+v wind %+v tide %+v", p.SwellFt, p.WindKt, p.TideFt)
	}
	for _, q := range []url.Values{{"wind_max_kt": {"lots"}}, {"tide_min_ft": {"NaN"}}} {
		if _, err := RangesFromQuery(q); err == nil {
			t.Errorf("expected an error for %v", q)
		}
	}
}
