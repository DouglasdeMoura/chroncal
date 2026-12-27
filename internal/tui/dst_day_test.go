package tui

import (
	"testing"
	"time"
	_ "time/tzdata"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/event"
)

// In America/Santiago, a daylight saving change skips 2026-09-06 00:00. Each
// view must still have one cell for that day, and an all-day event of the
// day must be in that cell (issue #1043).
func TestViewsKeepDayWithSkippedMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })

	const day = "2026-09-06"
	count := func(days []time.Time) int {
		n := 0
		for _, d := range days {
			if d.Format(time.DateOnly) == day {
				n++
			}
		}
		return n
	}

	// The month cursor stops once on each day.
	cal := NewCalendarModel(time.Date(2026, 9, 5, 0, 0, 0, 0, loc))
	for _, want := range []string{day, "2026-09-07"} {
		cal, _ = cal.Update(tea.KeyPressMsg{Code: tea.KeyRight})
		if got := cal.Cursor().Format(time.DateOnly); got != want {
			t.Fatalf("month cursor = %s, want %s", got, want)
		}
	}

	week := NewWeekModel(time.Date(2026, 9, 7, 9, 0, 0, 0, loc))
	if n := count(week.visibleDays()); n != 1 {
		t.Errorf("week grid has %d columns for %s, want 1", n, day)
	}

	mini := addMonthClamped(time.Date(2026, 8, 6, 0, 0, 0, 0, loc), 1)
	if got := mini.Format(time.DateOnly); got != day {
		t.Errorf("mini calendar month step = %s, want %s", got, day)
	}

	allDay := event.Event{
		AllDay:    true,
		StartTime: time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC),
		EndTime:   time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC),
	}
	if got := spanDays(allDay); len(got) != 1 || got[0].Format(time.DateOnly) != day {
		t.Errorf("all-day event spans %v, want %s only", got, day)
	}
	timed := event.Event{
		StartTime: time.Date(2026, 9, 5, 22, 0, 0, 0, loc).UTC(),
		EndTime:   time.Date(2026, 9, 7, 2, 0, 0, 0, loc).UTC(),
	}
	if got := spanDays(timed); len(got) != 3 || count(got) != 1 {
		t.Errorf("a timed event over the change spans %v, want 5, 6 and 7 September", got)
	}
}
