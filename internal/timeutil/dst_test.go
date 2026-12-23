package timeutil

import (
	"testing"
	"time"
	_ "time/tzdata"
)

// TestDateOnlyKeepsDateOnDSTChange checks that a date-only value keeps its
// date when a daylight saving change skips local midnight (issue #1043). In
// America/Santiago, 2026-09-06 00:00 does not exist. The day starts at
// 01:00.
func TestDateOnlyKeepsDateOnDSTChange(t *testing.T) {
	tests := []struct {
		name     string
		zone     string
		date     string
		wantHour int
	}{
		{"skipped midnight", "America/Santiago", "2026-09-06", 1},
		{"day before the change", "America/Santiago", "2026-09-05", 0},
		{"day after the change", "America/Santiago", "2026-09-07", 0},
		{"normal date", "America/Santiago", "2026-10-28", 0},
		{"zone with no daylight saving", "Asia/Tokyo", "2026-09-06", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			prev := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = prev })

			stored, err := time.Parse(time.DateOnly, tc.date)
			if err != nil {
				t.Fatal(err)
			}
			for name, got := range map[string]time.Time{
				"FloatingLocal": FloatingLocal(stored),
				"Moment":        Moment(stored, true),
				"LocalMoment":   LocalMoment(tc.date),
				"StartOfDay":    StartOfDay(stored, loc),
			} {
				if got.Format(time.DateOnly) != tc.date || got.Hour() != tc.wantHour || got.Minute() != 0 {
					t.Errorf("%s = %s, want %s %02d:00", name, got, tc.date, tc.wantHour)
				}
			}
		})
	}
}
