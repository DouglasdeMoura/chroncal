package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/config"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/recurrence"
)

func TestWeekGridHideWeekends(t *testing.T) {
	// Sunday-start week containing Sun 5 Apr 2026 through Sat 11 Apr 2026.
	anchor := time.Date(2026, 4, 5, 0, 0, 0, 0, time.Local)
	opts := WeekOptions{
		WeekStart:  anchor,
		Width:      80,
		Height:     20,
		ShowHeader: false,
	}

	full := WeekGrid(opts)
	if !strings.Contains(full, "sat") || !strings.Contains(full, "sun") {
		t.Fatalf("7-column grid missing weekend headers:\n%s", stripANSI(full))
	}

	hidden := opts
	hidden.HideWeekends = true
	got := WeekGrid(hidden)
	if strings.Contains(stripANSI(got), "sat") || strings.Contains(stripANSI(got), "sun") {
		t.Fatalf("weekend-hidden grid still shows weekend headers:\n%s", stripANSI(got))
	}
	if !strings.Contains(stripANSI(got), "mon") || !strings.Contains(stripANSI(got), "fri") {
		t.Fatalf("weekend-hidden grid missing weekday headers:\n%s", stripANSI(got))
	}
}

func TestWeekModelDayAtPositionWeekends(t *testing.T) {
	cursor := time.Date(2026, 4, 8, 12, 0, 0, 0, time.Local)
	m := NewWeekModel(cursor).SetSize(80, 20).SetShowWeekends(false)
	days := m.visibleDays()
	if len(days) != 5 {
		t.Fatalf("visible days = %d, want 5", len(days))
	}
	for _, d := range days {
		if isWeekend(d) {
			t.Fatalf("visible day %s is a weekend", d.Format("Mon 2006-01-02"))
		}
	}
	// First visible column must be Monday 6 Apr 2026 for Sunday-start week.
	if got := days[0].Format("2006-01-02"); got != "2026-04-06" {
		t.Fatalf("first visible day = %s, want 2026-04-06", got)
	}
	// A Saturday event maps to no column when weekends are hidden.
	if got := weekColForDay(days, time.Date(2026, 4, 11, 9, 0, 0, 0, time.Local)); got != -1 {
		t.Fatalf("Saturday col = %d, want -1", got)
	}
}

func TestToggleWeekendsPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)

	m := NewModel(nil, "")
	if !m.showWeekends {
		t.Fatal("default showWeekends = false, want true")
	}
	next, _ := m.toggleWeekends()
	m = next.(Model)
	if m.showWeekends {
		t.Fatal("toggled showWeekends = true, want false")
	}
	if got := config.LoadUIState().ShowWeekends; got {
		t.Fatalf("persisted show_weekends = %v, want false", got)
	}
	reloaded := NewModel(nil, "")
	if reloaded.showWeekends {
		t.Fatal("reloaded showWeekends = true, want false")
	}
}

func TestToggleDeclinedPersists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)

	m := NewModel(nil, "")
	if !m.showDeclined {
		t.Fatal("default showDeclined = false, want true")
	}
	next, cmd := m.toggleDeclined()
	m = next.(Model)
	if m.showDeclined {
		t.Fatal("toggled showDeclined = true, want false")
	}
	if cmd == nil {
		t.Fatal("declined toggle must reload events")
	}
	if got := config.LoadUIState().ShowDeclinedEvents; got {
		t.Fatalf("persisted show_declined = %v, want false", got)
	}
}

func TestPaletteWeekendsAndDeclined(t *testing.T) {
	m := Model{keys: defaultAppKeys(), showWeekends: true, showDeclined: true}
	cmds := buildPaletteCommands(m)
	for _, id := range []string{"ui.weekends", "ui.declined_events"} {
		found := false
		for _, c := range cmds {
			if c.ID == id {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("palette missing %s", id)
		}
	}
}

func ownerDeclinedTestEvent(rsvp string) recurrence.ExpandedEvent {
	var evt event.Event
	evt.Attendees = []model.Attendee{{Email: "owner@example.com", RSVPStatus: rsvp}}
	return recurrence.ExpandedEvent{Event: evt}
}

func TestOwnerDeclinedExpanded(t *testing.T) {
	e := ownerDeclinedTestEvent("DECLINED")
	if !ownerDeclinedExpanded(e, "owner@example.com") {
		t.Fatal("DECLINED owner should match")
	}
	e2 := ownerDeclinedTestEvent("ACCEPTED")
	if ownerDeclinedExpanded(e2, "owner@example.com") {
		t.Fatal("ACCEPTED owner should not match")
	}
	if ownerDeclinedExpanded(e, "") {
		t.Fatal("empty owner should not match")
	}
	if ownerDeclinedExpanded(e, "other@example.com") {
		t.Fatal("other owner should not match")
	}
	if !ownerDeclinedExpanded(e, "mailto:owner@example.com") {
		t.Fatal("mailto prefix should match")
	}
}

// TestWeekCursorSkipsHiddenWeekends checks that the arrow keys step over
// Saturday and Sunday when the grid hides them, and that a cursor on a
// hidden day shows on the nearest shown day of the same week.
func TestWeekCursorSkipsHiddenWeekends(t *testing.T) {
	fri := time.Date(2026, 4, 10, 0, 0, 0, 0, time.Local)
	m := NewWeekModel(fri).SetSize(80, 20).SetShowWeekends(false)
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if got := m.Cursor().Format("Mon 2006-01-02"); got != "Mon 2026-04-13" {
		t.Fatalf("right from Friday = %s, want Mon 2026-04-13", got)
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if got := m.Cursor().Format("Mon 2006-01-02"); got != "Fri 2026-04-10" {
		t.Fatalf("left from Monday = %s, want Fri 2026-04-10", got)
	}

	sat := time.Date(2026, 4, 11, 0, 0, 0, 0, time.Local)
	sun := time.Date(2026, 4, 12, 0, 0, 0, 0, time.Local)
	cases := []struct {
		name  string
		start time.Weekday
		day   time.Time
		want  string
	}{
		{"sunday week, saturday", time.Sunday, sat, "2026-04-10"},
		{"sunday week, sunday", time.Sunday, sun, "2026-04-13"},
		{"monday week, sunday", time.Monday, sun, "2026-04-10"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wm := NewWeekModel(tc.day).SetWeekStart(tc.start).SetSize(80, 20).SetShowWeekends(false)
			if got := wm.Cursor().Format(time.DateOnly); got != tc.want {
				t.Fatalf("cursor = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestNextEventSkipsHiddenWeekends checks that Next Event in the week view
// skips an event on a hidden weekend day and goes on to Monday.
func TestNextEventSkipsHiddenWeekends(t *testing.T) {
	fri := time.Date(2026, 4, 10, 9, 0, 0, 0, time.Local)
	sat := time.Date(2026, 4, 11, 10, 0, 0, 0, time.Local)
	mon := time.Date(2026, 4, 13, 9, 0, 0, 0, time.Local)
	m := Model{
		viewMode: viewWeek,
		week:     NewWeekModel(fri).SetShowWeekends(false),
		events: []event.Event{
			{Title: "Sat", StartTime: sat.UTC(), EndTime: sat.Add(time.Hour).UTC()},
			{Title: "Mon", StartTime: mon.UTC(), EndTime: mon.Add(time.Hour).UTC()},
		},
	}
	got := m.nextPrevEventStart(true)
	if got == nil || !got.Equal(mon) {
		t.Fatalf("next = %v, want %v", got, mon)
	}
}

// TestNextEventFromAHiddenDay checks Next and Previous Event with the
// cursor on a hidden day. The grid shows a hidden Saturday on Friday, so
// both directions find the Friday event. From a hidden Sunday, an all-day
// event on Monday is next.
func TestNextEventFromAHiddenDay(t *testing.T) {
	fri := time.Date(2026, 4, 10, 10, 0, 0, 0, time.Local)
	mon := time.Date(2026, 4, 13, 0, 0, 0, 0, time.Local)
	m := Model{viewMode: viewWeek, events: []event.Event{
		{Title: "Fri", StartTime: fri.UTC(), EndTime: fri.Add(time.Hour).UTC()},
		{Title: "Mon", StartTime: mon.UTC(), EndTime: mon.Add(time.Hour).UTC()},
	}}
	m.week = NewWeekModel(fri).SetWeekStart(time.Monday).SetShowWeekends(false)
	m.week.cursor = time.Date(2026, 4, 11, 0, 0, 0, 0, time.Local)
	for _, next := range []bool{true, false} {
		if got := m.nextPrevEventStart(next); got == nil || !got.Equal(fri) {
			t.Fatalf("Saturday, next=%v = %v, want %v", next, got, fri)
		}
	}
	m.week = NewWeekModel(fri).SetWeekStart(time.Sunday).SetShowWeekends(false)
	m.week.cursor = time.Date(2026, 4, 12, 0, 0, 0, 0, time.Local)
	if got := m.nextPrevEventStart(true); got == nil || !got.Equal(mon) {
		t.Fatalf("Sunday next = %v, want %v", got, mon)
	}
}

// TestDeclinedToggleDropsAnOlderLoad checks that a load from before the
// toggle does not bring the declined events back.
func TestDeclinedToggleDropsAnOlderLoad(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := NewModel(nil, "")
	from, to := m.expectedEventRange()
	old := eventsLoadedMsg{from: from, to: to, events: []event.Event{{ID: 1, Title: "Declined", StartTime: from, EndTime: from.Add(time.Hour)}}}
	next, _ := m.toggleDeclined()
	next, _ = next.(Model).handleEventsLoaded(old)
	if got := next.(Model).events; len(got) != 0 {
		t.Fatalf("events = %v, want the older load dropped", got)
	}
	old.hideDeclined, old.events = true, nil
	next, _ = next.(Model).handleEventsLoaded(old)
	if next.(Model).loadedFrom != from {
		t.Fatal("the load of the toggle did not land")
	}
}
