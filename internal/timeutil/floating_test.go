package timeutil

import (
	"testing"
	"time"
)

// floatingZones holds a zone west of UTC, UTC, and a zone east of UTC
// (issue #875). testutil.LocalZones holds the same set. This package
// cannot import testutil, because testutil imports storage.
var floatingZones = []*time.Location{
	time.FixedZone("America/Sao_Paulo", -3*60*60),
	time.UTC,
	time.FixedZone("Asia/Tokyo", 9*60*60),
}

func forEachZone(t *testing.T, fn func(t *testing.T)) {
	t.Helper()
	for _, loc := range floatingZones {
		t.Run(loc.String(), func(t *testing.T) {
			prev := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = prev })
			fn(t)
		})
	}
}

// TestFloatingLocal checks that a date-only value starts at local midnight
// of its own date in every zone (issue #875). A conversion with .Local()
// puts it on the day before, west of UTC.
func TestFloatingLocal(t *testing.T) {
	forEachZone(t, func(t *testing.T) {
		stored := time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)
		got := FloatingLocal(stored)
		want := time.Date(2026, 10, 28, 0, 0, 0, 0, time.Local)
		if !got.Equal(want) || got.Location() != time.Local {
			t.Fatalf("FloatingLocal(%s) = %s, want %s", stored, got, want)
		}
		if back := FloatingBound(got); !back.Equal(stored) {
			t.Fatalf("FloatingBound(%s) = %s, want %s", got, back, stored)
		}
	})
}

// TestWindowFor checks the window of each kind of value. The local day of
// October 27 holds the date-only value of October 27, and not the one of
// October 28.
func TestWindowFor(t *testing.T) {
	forEachZone(t, func(t *testing.T) {
		from := time.Date(2026, 10, 27, 0, 0, 0, 0, time.Local)
		to := time.Date(2026, 10, 28, 0, 0, 0, 0, time.Local)

		f, tt := WindowFor(false, from, to)
		if !f.Equal(from) || !tt.Equal(to) {
			t.Fatalf("timed window = [%s, %s), want [%s, %s)", f, tt, from, to)
		}

		f, tt = WindowFor(true, from, to)
		wantFrom := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
		wantTo := time.Date(2026, 10, 28, 0, 0, 0, 0, time.UTC)
		if !f.Equal(wantFrom) || !tt.Equal(wantTo) {
			t.Fatalf("date-only window = [%s, %s), want [%s, %s)", f, tt, wantFrom, wantTo)
		}

		cf, ct := CoverWindow(from, to)
		if cf.After(from) || cf.After(wantFrom) || ct.Before(to) || ct.Before(wantTo) {
			t.Fatalf("CoverWindow = [%s, %s), does not hold both windows", cf, ct)
		}
	})
}

// TestCoverWindowKeepsZeroBounds checks that a zero bound stays open.
func TestCoverWindowKeepsZeroBounds(t *testing.T) {
	forEachZone(t, func(t *testing.T) {
		to := time.Date(2026, 10, 28, 0, 0, 0, 0, time.Local)
		f, tt := CoverWindow(time.Time{}, to)
		if !f.IsZero() {
			t.Fatalf("from = %s, want zero", f)
		}
		if tt.Before(to) {
			t.Fatalf("to = %s, before %s", tt, to)
		}
		if f, _ := WindowFor(true, time.Time{}, to); !f.IsZero() {
			t.Fatalf("date-only from = %s, want zero", f)
		}
	})
}

// TestFloatingLocalKeepsZero checks that the zero time stays zero, so an
// IsZero test of the caller still works outside UTC.
func TestFloatingLocalKeepsZero(t *testing.T) {
	forEachZone(t, func(t *testing.T) {
		if got := FloatingLocal(time.Time{}); !got.IsZero() {
			t.Fatalf("FloatingLocal(zero) = %s, want zero", got)
		}
		if got := Moment(time.Time{}, true); !got.IsZero() {
			t.Fatalf("Moment(zero, true) = %s, want zero", got)
		}
	})
}

// TestCoverDateBounds checks the date text bounds of a range of one local
// day. The bounds hold the RFC 3339 UTC text and the date text of the day.
// A zero bound gives "", and CoverDateRange gives the open bounds.
func TestCoverDateBounds(t *testing.T) {
	forEachZone(t, func(t *testing.T) {
		from := time.Date(2026, 4, 22, 0, 0, 0, 0, time.Local)
		to := from.AddDate(0, 0, 1)
		lo, hi := CoverDateBounds(from, to)
		inside := []string{
			"2026-04-22",
			from.UTC().Format(time.RFC3339),
			to.Add(-time.Minute).UTC().Format(time.RFC3339),
		}
		for _, v := range inside {
			if v < lo || v >= hi {
				t.Fatalf("%q is not in [%q, %q)", v, lo, hi)
			}
		}

		if lo, hi := CoverDateBounds(time.Time{}, time.Time{}); lo != "" || hi != "" {
			t.Fatalf("zero bounds = %q, %q, want empty", lo, hi)
		}
		if lo, hi := CoverDateRange(time.Time{}, to); lo != OpenDateFrom || hi == OpenDateTo {
			t.Fatalf("CoverDateRange(zero, to) = %q, %q", lo, hi)
		}
		if _, hi := CoverDateRange(from, time.Time{}); hi != OpenDateTo {
			t.Fatalf("CoverDateRange(from, zero) to = %q, want %q", hi, OpenDateTo)
		}
		for _, v := range []string{"9999-12-31", "9999-12-31T23:59:59Z"} {
			if v >= OpenDateTo {
				t.Fatalf("%q does not sort before OpenDateTo", v)
			}
		}
	})
}

// TestCoverDateBoundsMidnightUTC checks that an upper bound at midnight
// UTC stays on its date, so the bound does not grow a day. The local zone
// is UTC, so the date-only window is the same window.
func TestCoverDateBoundsMidnightUTC(t *testing.T) {
	prev := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = prev })
	from := time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC)
	lo, hi := CoverDateBounds(from, from.AddDate(0, 0, 1))
	if lo != "2026-04-22" || hi != "2026-04-23" {
		t.Fatalf("CoverDateBounds = %q, %q, want 2026-04-22, 2026-04-23", lo, hi)
	}
}

// TestInWindow checks the window of a timed value and of a date-only
// value near the local day edges, and the open bounds.
func TestInWindow(t *testing.T) {
	forEachZone(t, func(t *testing.T) {
		from := time.Date(2026, 4, 22, 0, 0, 0, 0, time.Local)
		to := from.AddDate(0, 0, 1)
		date := time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC)
		if !InWindow(date, true, from, to) {
			t.Fatal("date-only value of the day is not in the window")
		}
		if InWindow(date.AddDate(0, 0, 1), true, from, to) {
			t.Fatal("date-only value of the next day is in the window")
		}
		if !InWindow(from, false, from, to) || InWindow(to, false, from, to) {
			t.Fatal("timed window is not half-open")
		}
		if !InWindow(to, false, from, time.Time{}) || !InWindow(from.Add(-time.Hour), false, time.Time{}, to) {
			t.Fatal("zero bound is not open")
		}
	})
}
