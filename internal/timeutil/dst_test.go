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

// setLocal sets time.Local to the named zone for one test.
func setLocal(t *testing.T, zone string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
	return loc
}

// The start of a day whose midnight does not exist maps back to midnight
// UTC of its date. A range from that day then keeps a date-only value of
// the day.
func TestSkippedMidnightRangeBounds(t *testing.T) {
	loc := setLocal(t, "America/Santiago")
	day := time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC)
	start := StartOfDay(day, loc)

	if got := FloatingBound(start); !got.Equal(day) {
		t.Errorf("FloatingBound = %s, want %s", got, day)
	}
	if got := LocalDay(start.Add(5 * time.Hour)); !got.Equal(start) {
		t.Errorf("LocalDay = %s, want %s", got, start)
	}
	if !InWindow(day, true, start, AddDays(start, 1)) {
		t.Error("InWindow leaves out the date-only value of the day")
	}
	if InWindow(day.AddDate(0, 0, 1), true, start, AddDays(start, 1)) {
		t.Error("InWindow keeps the date-only value of the next day")
	}
}

// AddDays walks over the skipped midnight in both directions and comes
// back to midnight on the next day.
func TestAddDaysOverSkippedMidnight(t *testing.T) {
	loc := setLocal(t, "America/Santiago")
	day := StartOfDay(time.Date(2026, 9, 4, 0, 0, 0, 0, time.UTC), loc)
	for _, want := range []string{"2026-09-05 00:00", "2026-09-06 01:00", "2026-09-07 00:00"} {
		day = AddDays(day, 1)
		if got := day.Format("2006-01-02 15:04"); got != want {
			t.Errorf("forward = %s, want %s", got, want)
		}
	}
	if got := AddDays(day, -1).Format("2006-01-02 15:04"); got != "2026-09-06 01:00" {
		t.Errorf("back = %s, want 2026-09-06 01:00", got)
	}
	noon := time.Date(2026, 9, 5, 12, 30, 0, 0, loc)
	if got := AddDays(noon, 1).Format("2006-01-02 15:04"); got != "2026-09-06 12:30" {
		t.Errorf("a wall clock moves to %s, want 2026-09-06 12:30", got)
	}
}

// A clock change can also skip the last hour of a day (Asia/Dhaka,
// 2009-06-19 23:00). The result must stay within that night. It must not be
// the end of the new zone, which is months later.
func TestFloatingLocalSkippedLastHour(t *testing.T) {
	setLocal(t, "Asia/Dhaka")
	wall := time.Date(2009, 6, 19, 23, 30, 0, 0, time.UTC)
	got := FloatingLocal(wall)
	if want := time.Date(2009, 6, 20, 0, 30, 0, 0, time.Local); got.Sub(want).Abs() > 2*time.Hour {
		t.Errorf("FloatingLocal = %s, want about %s", got, want)
	}
}

// In America/Asuncion, 2023-10-01 00:00 does not exist. A month step must
// reach October from both sides.
func TestAddMonthsOverSkippedMidnight(t *testing.T) {
	loc := setLocal(t, "America/Asuncion")
	at := func(m time.Month) time.Time {
		return StartOfDay(time.Date(2023, m, 1, 0, 0, 0, 0, time.UTC), loc)
	}
	if got := AddMonths(at(time.September), 1); !got.Equal(at(time.October)) {
		t.Errorf("next month = %s, want %s", got, at(time.October))
	}
	if got := AddMonths(at(time.November), -1); !got.Equal(at(time.October)) {
		t.Errorf("previous month = %s, want %s", got, at(time.October))
	}
}
