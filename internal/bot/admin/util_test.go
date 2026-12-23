package adminbot

import (
	"testing"
	"time"

	"github.com/azzimoda/raspishika-gx/internal/dashboard"
)

func TestParsePeriodSpecRelative(t *testing.T) {
	spec, ok := dashboard.ParsePeriodSpec("7d")
	if !ok {
		t.Fatalf("ParsePeriodSpec(7d) ok = false")
	}
	if !spec.IsRelative {
		t.Fatalf("expected relative")
	}
	wantDur := 7 * 24 * time.Hour
	if got := spec.End.Sub(spec.Start); got != wantDur {
		t.Fatalf("window = %v, want %v", got, wantDur)
	}

	if _, ok := dashboard.ParsePeriodSpec("48h"); !ok {
		t.Fatalf("ParsePeriodSpec(48h) ok = false")
	}
	if _, ok := dashboard.ParsePeriodSpec("2w"); !ok {
		t.Fatalf("ParsePeriodSpec(2w) ok = false")
	}
	if _, ok := dashboard.ParsePeriodSpec("1m"); !ok {
		t.Fatalf("ParsePeriodSpec(1m) ok = false")
	}
}

func TestParsePeriodSpecRange(t *testing.T) {
	spec, ok := dashboard.ParsePeriodSpec("2026-08-20..2026-08-27")
	if !ok {
		t.Fatalf("ParsePeriodSpec(range) ok = false")
	}
	if spec.IsRelative {
		t.Fatalf("range must not be relative")
	}
	wantStart := time.Date(2026, 8, 20, 0, 0, 0, 0, dashboard.StatsTZ)
	wantEnd := time.Date(2026, 8, 27, 23, 59, 59, 999000000, dashboard.StatsTZ)
	if !spec.Start.Equal(wantStart) {
		t.Fatalf("start = %v, want %v", spec.Start, wantStart)
	}
	if !spec.End.Equal(wantEnd) {
		t.Fatalf("end = %v, want %v", spec.End, wantEnd)
	}
	if spec.Label == "" {
		t.Fatalf("expected a non-empty range label")
	}
}

func TestParsePeriodSpecSinceOffset(t *testing.T) {
	spec, ok := dashboard.ParsePeriodSpec("48h@2026-08-20 12:00")
	if !ok {
		t.Fatalf("ParsePeriodSpec(since) ok = false")
	}
	if spec.IsRelative {
		t.Fatalf("since-offset must not be relative")
	}
	wantStart := time.Date(2026, 8, 20, 12, 0, 0, 0, dashboard.StatsTZ)
	wantEnd := time.Date(2026, 8, 22, 12, 0, 0, 0, dashboard.StatsTZ)
	if !spec.Start.Equal(wantStart) {
		t.Fatalf("start = %v, want %v", spec.Start, wantStart)
	}
	if !spec.End.Equal(wantEnd) {
		t.Fatalf("end = %v, want %v", spec.End, wantEnd)
	}
	// Both bounds must be normalized to UTC for DB comparison.
	zStart, _ := spec.Start.Zone()
	zEnd, _ := spec.End.Zone()
	if zStart != "UTC" || zEnd != "UTC" {
		t.Fatalf("bounds must be UTC for DB query, got zones %q, %q", zStart, zEnd)
	}
}

func TestParsePeriodSpecInvalid(t *testing.T) {
	for _, s := range []string{"", "abc", "..", "2026-08-20..", "..2026-08-27", "abc@12:00", "0h"} {
		if _, ok := dashboard.ParsePeriodSpec(s); ok {
			t.Fatalf("ParsePeriodSpec(%q) ok = true, want false", s)
		}
	}

	// Reversed range must be rejected.
	if _, ok := dashboard.ParsePeriodSpec("2026-08-27..2026-08-20"); ok {
		t.Fatalf("reversed range accepted")
	}
}
