package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/douglasdemoura/chroncal/internal/config"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
)

func localDate(y int, mo time.Month, d int) time.Time {
	return time.Date(y, mo, d, 0, 0, 0, 0, time.Local)
}

func setLocal(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
}

// markedDays returns the marked dates of the year view as one string.
func markedDays(m Model) string {
	var out []string
	first := m.year.YearStart()
	for d := first; d.Year() == first.Year(); d = d.AddDate(0, 0, 1) {
		if k := d.Format(time.DateOnly); m.year.marked[k] {
			out = append(out, k)
		}
	}
	return strings.Join(out, " ")
}

func TestYearLayoutColumns(t *testing.T) {
	for _, c := range []struct {
		width   int
		numbers bool
		want    int
	}{
		{200, false, 4}, {116, false, 4}, {86, false, 4}, {85, false, 3},
		{76, false, 3}, {64, false, 3}, {63, false, 2}, {52, false, 2},
		{42, false, 2}, {41, false, 1}, {5, false, 1},
		{98, true, 4}, {97, true, 3}, {52, true, 2}, {47, true, 1},
	} {
		l := NewYearModel(localDate(2026, 5, 1)).SetSize(c.width, 37).SetShowWeekNumbers(c.numbers).layout()
		if l.cols != c.want {
			t.Errorf("width %d, week numbers %v: %d columns, want %d", c.width, c.numbers, l.cols, c.want)
		}
	}
}

// The view must never draw outside its box, and it must always show the
// month of the cursor.
func TestYearViewFitsAtEachSize(t *testing.T) {
	for _, numbers := range []bool{false, true} {
		for _, w := range []int{0, 1, 2, 5, 19, 20, 22, 23, 41, 42, 52, 63, 64, 85, 86, 130} {
			for _, h := range []int{0, 1, 2, 7, 8, 9, 10, 19, 21, 28, 120} {
				for month := time.January; month <= time.December; month += 2 {
					m := NewYearModel(localDate(2026, month, 28)).SetSize(w, h).SetShowWeekNumbers(numbers)
					view := m.View()
					if w == 0 || h == 0 {
						if view != "" {
							t.Fatalf("%dx%d: view = %q, want none", w, h, view)
						}
						continue
					}
					lines := strings.Split(ansi.Strip(view), "\n")
					if len(lines) > h {
						t.Fatalf("%dx%d %s: %d lines", w, h, month, len(lines))
					}
					for _, l := range lines {
						if lipgloss.Width(l) > w {
							t.Fatalf("%dx%d %s: line %q is %d wide", w, h, month, l, lipgloss.Width(l))
						}
					}
					if w >= 20 && h >= yearMonthRows && !strings.Contains(strings.Join(lines, "\n"), month.String()) {
						t.Fatalf("%dx%d: %s is not visible:\n%s", w, h, month, strings.Join(lines, "\n"))
					}
					if w >= 20 && !hitsCursor(m) {
						t.Fatalf("%dx%d %s: the cursor day is not visible", w, h, month)
					}
				}
			}
		}
	}
}

func hitsCursor(m YearModel) bool {
	for y := range m.height {
		for x := range m.width {
			if d, ok := m.DayAtPosition(x, y); ok && sameDay(d, m.cursor) {
				return true
			}
		}
	}
	return false
}

// Each day number on the screen must be at the position that the hit test
// gives for that day, and each day of the page must have a position.
func TestYearDayAtPositionMatchesView(t *testing.T) {
	for _, c := range []struct {
		w, h, days int
		numbers    bool
	}{{116, 37, 365, false}, {116, 37, 365, true}, {76, 21, 181, false}, {52, 21, 123, true}, {38, 17, 31, false}, {20, 4, 28, false}} {
		m := NewYearModel(localDate(2026, 5, 31)).SetWeekStart(time.Monday).SetSize(c.w, c.h).SetShowWeekNumbers(c.numbers)
		lines := strings.Split(ansi.Strip(m.View()), "\n")
		seen := map[string]bool{}
		for y := range c.h {
			for x := range c.w {
				d, ok := m.DayAtPosition(x, y)
				if !ok || seen[d.Format(time.DateOnly)] {
					continue
				}
				seen[d.Format(time.DateOnly)] = true
				cell := ansi.Cut(lines[y], x, x+2)
				if cell != fmt.Sprintf("%2d", d.Day()) {
					t.Fatalf("%dx%d: (%d,%d) shows %q, hit test gives %s", c.w, c.h, x, y, cell, d.Format(time.DateOnly))
				}
			}
		}
		if len(seen) != c.days {
			t.Errorf("%dx%d: %d days have a position, want %d", c.w, c.h, len(seen), c.days)
		}
		for _, p := range [][2]int{{-1, 5}, {5, -1}, {c.w, 5}, {5, c.h}} {
			if _, ok := m.DayAtPosition(p[0], p[1]); ok {
				t.Errorf("%dx%d: a day at %v", c.w, c.h, p)
			}
		}
	}
}

func TestYearViewWeekNumbersAndWeekStart(t *testing.T) {
	m := NewYearModel(localDate(2026, 5, 1)).SetSize(116, 37).SetWeekStart(time.Monday).SetShowWeekNumbers(true)
	view := ansi.Strip(m.View())
	for _, want := range []string{"Mo Tu We Th Fr Sa Su", " 1           1  2  3  4", "53 28 29 30 31"} {
		if !strings.Contains(view, want) {
			t.Errorf("the view does not contain %q:\n%s", want, view)
		}
	}
	if !strings.Contains(ansi.Strip(m.SetWeekStart(time.Sunday).View()), "Su Mo Tu We Th Fr Sa") {
		t.Error("the Sunday week start does not apply")
	}
}

func TestYearViewNavigation(t *testing.T) {
	for _, c := range []struct {
		from time.Time
		key  string
		want string
		load bool
	}{
		{localDate(2026, 5, 10), "left", "2026-05-09", false},
		{localDate(2026, 5, 10), "l", "2026-05-11", false},
		{localDate(2026, 5, 10), "k", "2026-05-03", false},
		{localDate(2026, 5, 10), "down", "2026-05-17", false},
		{localDate(2026, 12, 31), "right", "2027-01-01", true},
		{localDate(2026, 1, 3), "up", "2025-12-27", true},
		{localDate(2026, 5, 10), "[", "2025-05-10", true},
		{localDate(2026, 5, 10), "]", "2027-05-10", true},
		{localDate(2028, 2, 29), "]", "2029-02-28", true},
		{localDate(2028, 2, 29), "[", "2027-02-28", true},
		{localDate(2024, 5, 10), "t", "2026-03-04", true},
	} {
		m := NewYearModel(localDate(2026, 3, 4))
		m.cursor = c.from
		m, cmd := m.Update(keyPressMsg(c.key))
		if got := m.Cursor().Format(time.DateOnly); got != c.want {
			t.Errorf("%s from %s = %s, want %s", c.key, c.from.Format(time.DateOnly), got, c.want)
		}
		if (cmd != nil) != c.load {
			t.Errorf("%s from %s: load = %v, want %v", c.key, c.from.Format(time.DateOnly), cmd != nil, c.load)
		} else if cmd != nil {
			if _, ok := cmd().(YearChangedMsg); !ok {
				t.Errorf("%s: message = %T, want YearChangedMsg", c.key, cmd())
			}
		}
	}
}

// The mark must show without color, and it must keep the style of the
// cursor and of today.
func TestYearDayCellMark(t *testing.T) {
	underlined := func(s string) bool {
		return strings.Contains(s, "\x1b[4m") || strings.Contains(s, ";4m") || strings.Contains(s, ";4;") || strings.Contains(s, "[4;")
	}
	for _, c := range []struct{ cursor, today bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		plain, marked := yearDayCell(5, c.cursor, c.today, false), yearDayCell(5, c.cursor, c.today, true)
		if underlined(plain) || !underlined(marked) {
			t.Errorf("%+v: plain = %q, marked = %q, want an underline on the marked cell only", c, plain, marked)
		}
		if ansi.Strip(marked) != " 5" {
			t.Errorf("%+v: marked text = %q", c, ansi.Strip(marked))
		}
	}
	if got, want := yearDayCell(15, true, true, false), miniCursorStyle().Render("15"); got != want {
		t.Errorf("cursor on today = %q, want the cursor style %q", got, want)
	}
}

func yearDBModel(t *testing.T, year int) (Model, func(event.CreateParams) event.Event, func(Model) Model) {
	t.Helper()
	m, a := newDBBackedModel(t)
	m.viewMode = viewYear
	m.year.cursor = localDate(year, 6, 15)
	create := func(p event.CreateParams) event.Event {
		t.Helper()
		if p.CalendarID == 0 {
			p.CalendarID = 1
		}
		e, err := a.Events.Create(context.Background(), p)
		require.NoError(t, err)
		return e
	}
	load := func(m Model) Model {
		t.Helper()
		m, _ = step(t, m, m.loadEvents()())
		require.NoError(t, m.err)
		return m
	}
	return m, create, load
}

// Each day of an all-day event has a mark on its own date, west of UTC too.
// A late timed event marks its local day. A series marks each occurrence.
func TestYearViewMarksEventDays(t *testing.T) {
	setLocal(t, time.FixedZone("UTC-8", -8*60*60))
	m, create, load := yearDBModel(t, 2026)
	utc := func(mo time.Month, d, h int) time.Time { return time.Date(2026, mo, d, h, 0, 0, 0, time.UTC) }

	create(event.CreateParams{Title: "New Year", AllDay: true, StartTime: utc(1, 1, 0), EndTime: utc(1, 2, 0)})
	create(event.CreateParams{Title: "Trip", AllDay: true, StartTime: utc(7, 30, 0), EndTime: utc(8, 2, 0)})
	late := time.Date(2026, 12, 31, 22, 0, 0, 0, time.Local)
	create(event.CreateParams{Title: "Party", StartTime: late.UTC(), EndTime: late.Add(time.Hour).UTC()})
	weekly := time.Date(2026, 3, 3, 20, 0, 0, 0, time.Local)
	create(event.CreateParams{Title: "Class", StartTime: weekly.UTC(), EndTime: weekly.Add(time.Hour).UTC(), RecurrenceRule: "FREQ=WEEKLY;COUNT=3"})
	create(event.CreateParams{Title: "Next year", AllDay: true, StartTime: utc(13, 1, 0), EndTime: utc(13, 2, 0)})

	m = load(m)
	want := "2026-01-01 2026-03-03 2026-03-10 2026-03-17 2026-07-30 2026-07-31 2026-08-01 2026-12-31"
	if got := markedDays(m); got != want {
		t.Fatalf("marked days = %s, want %s", got, want)
	}
}

func TestYearViewMarksFollowVisibilityAndDeclined(t *testing.T) {
	m, create, load := yearDBModel(t, 2026)
	ctx := context.Background()
	owner, err := m.app.Calendars.Create(ctx, "Owner", "#00ff00", "")
	require.NoError(t, err)
	_, err = m.app.DB.ExecContext(ctx, "UPDATE calendars SET owner_email = 'owner@example.com' WHERE id = ?", owner.ID)
	require.NoError(t, err)

	at := func(d int) time.Time { return time.Date(2026, 5, d, 12, 0, 0, 0, time.Local).UTC() }
	create(event.CreateParams{Title: "Visible", StartTime: at(5), EndTime: at(5).Add(time.Hour)})
	declined := create(event.CreateParams{CalendarID: owner.ID, Title: "Declined", StartTime: at(6), EndTime: at(6).Add(time.Hour)})
	require.NoError(t, m.app.Events.ReplaceAttendees(ctx, declined.ID, []model.Attendee{{Email: "owner@example.com", RSVPStatus: "DECLINED"}}))

	m = load(m)
	if got := markedDays(m); got != "2026-05-05 2026-05-06" {
		t.Fatalf("marked days = %s", got)
	}
	next, cmd := m.toggleDeclined()
	m, _ = step(t, next.(Model), cmd())
	if got := markedDays(m); got != "2026-05-05" {
		t.Fatalf("declined hidden: marked days = %s", got)
	}
	m.hiddenCalendars[1] = true
	m = m.refreshCalendarViews()
	if got := markedDays(m); got != "" {
		t.Fatalf("calendar hidden: marked days = %s, want none", got)
	}
}

// The weekends toggle applies to the week view only, as in the month view.
func TestYearViewKeepsWeekends(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := NewModel(nil, "")
	m.year = m.year.SetSize(116, 37)
	before := m.year.View()
	next, _ := m.toggleWeekends()
	if next.(Model).year.View() != before {
		t.Fatal("the weekends toggle changed the year view")
	}
}

func TestYearViewKeyStateAndEnter(t *testing.T) {
	m, _ := newDBBackedModel(t)
	m.calendar.cursor = localDate(2028, 2, 29)
	m, _ = step(t, m, keyPressMsg("y"))
	if m.viewMode != viewYear || !sameDay(m.year.cursor, localDate(2028, 2, 29)) {
		t.Fatalf("y: view = %v, cursor = %v", m.viewMode, m.year.cursor)
	}
	if got := config.LoadUIState().ViewMode; got != "year" {
		t.Fatalf("saved view mode = %q, want year", got)
	}
	if got := NewModel(nil, "").viewMode; got != viewYear {
		t.Fatalf("restored view = %v, want year", got)
	}
	if got := m.currentFooterContext(); got != FooterYear {
		t.Fatalf("footer context = %v, want FooterYear", got)
	}

	// The load of the new year lands in the view of that year.
	m, msg := step(t, m, keyPressMsg("]"))
	m, msg = step(t, m, msg)
	loaded, ok := msg.(eventsLoadedMsg)
	from, to := m.expectedEventRange()
	if !ok || !loaded.from.Equal(from) || !loaded.to.Equal(to) || m.year.cursor.Year() != 2029 {
		t.Fatalf("] gave %T for %v, want the load of 2029", msg, m.year.cursor)
	}

	m, msg = step(t, m, keyPressMsg("enter"))
	m, _ = step(t, m, msg)
	if m.viewMode != viewDay || !sameDay(m.day.cursor, localDate(2029, 2, 28)) {
		t.Fatalf("enter: view = %v, day = %v", m.viewMode, m.day.cursor)
	}
}

func TestYearIsInTheViewCycle(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := NewModel(nil, "")
	m.viewMode = viewAgenda
	for _, want := range []viewMode{viewYear, viewMonth} {
		next, _ := m.cycleView()
		if m = next.(Model); m.viewMode != want {
			t.Fatalf("view = %v, want %v", m.viewMode, want)
		}
	}
}

// A click in the full window selects the day under the pointer, with and
// without the sidebar. A double click opens that day.
func TestYearViewMouse(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, sidebar := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			m := NewModel(nil, "")
			m.viewMode, m.showSidebar = viewYear, sidebar
			next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			m = next.(Model)
			m.year.cursor = localDate(2026, 5, 10)

			// Find October 31, 2026 on the screen: the last day number
			// below the month name.
			lines := strings.Split(ansi.Strip(m.View().Content), "\n")
			x, y := -1, -1
			for i, l := range lines {
				if at := strings.Index(l, "October"); at >= 0 {
					x = lipgloss.Width(l[:at]) + 18
					for y = i + 2; ansi.Cut(lines[y], x, x+2) != "31"; y++ {
					}
				}
			}
			if x < 0 {
				t.Fatalf("October is not on the screen:\n%s", strings.Join(lines, "\n"))
			}
			click := func(x int) tea.Cmd {
				next, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				m = next.(Model)
				return cmd
			}
			for _, dx := range []int{0, 1} {
				m.year.cursor = localDate(2026, 5, 10)
				if cmd := click(x + dx); cmd != nil || !sameDay(m.year.cursor, localDate(2026, 10, 31)) {
					t.Fatalf("sidebar %v, click +%d: cursor = %v", sidebar, dx, m.year.cursor)
				}
				time.Sleep(yearDoubleClick + time.Millisecond)
			}
			// Two slow clicks do not open the day.
			if cmd := click(x); cmd != nil {
				t.Fatal("a slow second click opened the day")
			}
			time.Sleep(yearDoubleClick / 2)
			cmd := click(x)
			if cmd == nil {
				t.Fatal("a double click did not open the day")
			}
			if msg, ok := cmd().(YearDaySelectedMsg); !ok || !sameDay(msg.Day, localDate(2026, 10, 31)) {
				t.Fatalf("double click = %#v", cmd())
			}
		})
	}
}

// The wheel turns the page of a view that does not show the whole year. It
// stays in the year.
func TestYearViewWheel(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := NewModel(nil, "")
	m.viewMode = viewYear
	m.year = m.year.SetSize(76, 21)
	m.year.cursor = localDate(2026, 5, 31)
	wheel := func(b tea.MouseButton) string {
		next, _ := m.Update(tea.MouseWheelMsg{Button: b})
		m = next.(Model)
		return m.year.cursor.Format(time.DateOnly)
	}
	m.width, m.height = 80, 24
	for _, c := range []struct {
		b    tea.MouseButton
		want string
	}{{tea.MouseWheelUp, "2026-05-31"}, {tea.MouseWheelDown, "2026-11-30"}, {tea.MouseWheelDown, "2026-11-30"}, {tea.MouseWheelUp, "2026-05-30"}} {
		if got := wheel(c.b); got != c.want {
			t.Fatalf("wheel = %s, want %s", got, c.want)
		}
	}
	m.year = m.year.SetSize(116, 37)
	if got := wheel(tea.MouseWheelDown); got != "2026-05-30" {
		t.Fatalf("the wheel moved the cursor of a full year to %s", got)
	}
}

// With y on another action, the override keeps the key. The year view has
// no key, and the palette still opens it.
func TestYearViewWithoutKeyWhenOverrideTakesY(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	keys := map[string][]string{"sync": {"y"}}
	require.NoError(t, config.ValidateKeys(keys))
	m := NewModel(nil, "").withKeys(newAppKeys(keys))
	m.width, m.height = 120, 40
	next, cmd := m.Update(keyPressMsg("y"))
	if m = next.(Model); m.viewMode == viewYear {
		t.Fatal("y opened the year view, want the sync action")
	}
	if _, ok := cmd().(SyncAllRequestedMsg); !ok {
		t.Fatalf("y = %T, want SyncAllRequestedMsg", cmd())
	}
	c := paletteCommandByID(t, buildPaletteCommands(m), "view.year")
	if msg, ok := c.Action().(SwitchViewMsg); !ok || msg.Mode != viewYear || c.Shortcut != "" {
		t.Fatalf("palette command = %+v, message %#v", c, msg)
	}
	help := NewHelpDialogModel(NewTheme(true)).SetKeys(m.keys).sections()
	for _, e := range help[0].entries {
		if strings.Contains(e.desc, "year view") {
			if e.keys != "m · w · d · a · none" {
				t.Fatalf("help keys = %q", e.keys)
			}
			return
		}
	}
	t.Fatal("no help entry for the year view")
}
