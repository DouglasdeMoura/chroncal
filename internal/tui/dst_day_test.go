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

// A save with no change must keep the times of an event that ends at the
// start of a day whose midnight a clock change skips (issue #1043).
func TestEventFormNoOpSaveKeepsEndOnSkippedMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })

	for _, span := range [][2]time.Time{
		{time.Date(2026, 9, 4, 10, 0, 0, 0, loc), time.Date(2026, 9, 6, 1, 0, 0, 0, loc)},
		{time.Date(2026, 9, 5, 22, 0, 0, 0, loc), time.Date(2026, 9, 6, 1, 0, 0, 0, loc)},
		{time.Date(2026, 9, 6, 22, 0, 0, 0, loc), time.Date(2026, 9, 7, 0, 0, 0, 0, loc)},
		{time.Date(2026, 9, 6, 22, 0, 0, 0, loc), time.Date(2026, 9, 7, 0, 30, 0, 0, loc)},
	} {
		start, end := span[0], span[1]
		m, _ := NewEventFormModelForEdit(event.Event{
			ID: 1, CalendarID: 1, Title: "Trip", Timezone: "America/Santiago",
			StartTime: start.UTC(), EndTime: end.UTC(),
		}, testEventFormCalendars(), Theme{})
		cmd := m.save(&m.form)
		if cmd == nil {
			t.Fatal("save gave no command")
		}
		msg, ok := cmd().(EventFormSaveMsg)
		if !ok {
			t.Fatal("save gave no EventFormSaveMsg")
		}
		if !msg.StartTime.Equal(start) || !msg.EndTime.Equal(end) {
			t.Errorf("saved %s to %s, want %s to %s", msg.StartTime.In(loc), msg.EndTime.In(loc), start, end)
		}
	}
}

// The mini calendar reaches a month whose first midnight does not exist
// from both sides.
func TestMiniMonthShiftOverSkippedMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Asuncion")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		from  time.Month
		delta int
	}{{time.September, 1}, {time.November, -1}} {
		m := NewMiniMonthModel(time.Date(2023, tc.from, 10, 0, 0, 0, 0, loc))
		m, _ = m.shiftMonth(tc.delta)
		if got := m.displayMonth.Month(); got != time.October {
			t.Errorf("%s %+d = %s, want October", tc.from, tc.delta, got)
		}
	}
}

// Times that the clock change skips keep the typed duration.
func TestEventFormSaveInSkippedHour(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := NewEventFormModelForEdit(event.Event{
		ID: 1, CalendarID: 1, Title: "Night", Timezone: "America/Santiago",
		StartTime: time.Date(2026, 9, 6, 10, 0, 0, 0, loc).UTC(),
		EndTime:   time.Date(2026, 9, 6, 11, 0, 0, 0, loc).UTC(),
	}, testEventFormCalendars(), Theme{})
	m.timeField.SetStartValue("00:00")
	m.timeField.SetEndValue("00:30")
	msg, ok := m.save(&m.form)().(EventFormSaveMsg)
	if !ok {
		t.Fatal("save gave no EventFormSaveMsg")
	}
	want := time.Date(2026, 9, 6, 1, 0, 0, 0, loc)
	if !msg.StartTime.Equal(want) || msg.EndTime.Sub(msg.StartTime) != 30*time.Minute {
		t.Errorf("saved %s to %s, want 01:00 to 01:30", msg.StartTime.In(loc), msg.EndTime.In(loc))
	}
}

// The start of a day is no slot choice, also when the day starts at 01:00.
func TestSlotStartFromCursorAtSkippedMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	if got := slotStartFromCursor(time.Date(2026, 9, 6, 1, 0, 0, 0, loc), viewDay); !got.IsZero() {
		t.Errorf("slot = %s, want none", got)
	}
	if got := slotStartFromCursor(time.Date(2026, 9, 7, 1, 0, 0, 0, loc), viewDay); got.IsZero() {
		t.Error("01:00 on a usual day is a slot choice")
	}
}
