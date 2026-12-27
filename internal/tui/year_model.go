package tui

import (
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// YearDaySelectedMsg asks the host model to open the day view on Day.
type YearDaySelectedMsg struct{ Day time.Time }

// YearChangedMsg reports that the cursor moved to another year, so the host
// model can load the events of that year.
type YearChangedMsg struct{ Year int }

// yearDoubleClick is the maximum time between the two clicks of a double
// click on a day.
const yearDoubleClick = 500 * time.Millisecond

type yearKeyMap struct {
	Up       key.Binding
	Down     key.Binding
	Left     key.Binding
	Right    key.Binding
	PrevYear key.Binding
	NextYear key.Binding
	Today    key.Binding
	Select   key.Binding
}

func defaultYearKeys() yearKeyMap {
	return yearKeyMap{
		Up:       key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "previous week")),
		Down:     key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "next week")),
		Left:     key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/h", "previous day")),
		Right:    key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("→/l", "next day")),
		PrevYear: key.NewBinding(key.WithKeys("[", "pgup"), key.WithHelp("[", "previous year")),
		NextYear: key.NewBinding(key.WithKeys("]", "pgdown"), key.WithHelp("]", "next year")),
		Today:    key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "today")),
		Select:   key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open day")),
	}
}

// YearModel is the year view: 12 compact months with a mark on each day
// that has an event.
type YearModel struct {
	cursor time.Time
	today  time.Time
	// marked holds the calendar dates (YYYY-MM-DD) that have an event.
	marked          map[string]bool
	keys            yearKeyMap
	width           int
	height          int
	weekStart       time.Weekday
	showWeekNumbers bool
	// clickDay and clickAt hold the last click, for the double click.
	clickDay time.Time
	clickAt  time.Time
}

func NewYearModel(today time.Time) YearModel {
	t := today.Local()
	return YearModel{cursor: t, today: t, keys: defaultYearKeys()}
}

func (m YearModel) SetSize(w, h int) YearModel {
	m.width = w
	m.height = h
	return m
}

// SetEvents marks each day that events covers. The caller leaves out the
// events of the hidden calendars.
func (m YearModel) SetEvents(events []CalendarEvent) YearModel {
	m.marked = make(map[string]bool)
	for _, ev := range events {
		m.marked[ev.Day.Format(time.DateOnly)] = true
	}
	return m
}

func (m YearModel) SetWeekStart(w time.Weekday) YearModel {
	m.weekStart = w
	return m
}

func (m YearModel) SetShowWeekNumbers(show bool) YearModel {
	m.showWeekNumbers = show
	return m
}

func (m YearModel) Cursor() time.Time { return m.cursor }

// YearStart returns the first day of the year of the cursor.
func (m YearModel) YearStart() time.Time {
	return m.monthStart(time.January)
}

// monthStart returns the first day of a month in the year of the cursor.
// Month 13 is January of the next year.
func (m YearModel) monthStart(month time.Month) time.Time {
	return timeutil.StartOfMonth(time.Date(m.cursor.Year(), month, 1, 0, 0, 0, 0, time.UTC), m.cursor.Location())
}

// moveCursor moves the cursor to day. It returns a YearChangedMsg command
// when day is in another year.
func (m YearModel) moveCursor(day time.Time) (YearModel, tea.Cmd) {
	prev := m.cursor.Year()
	m.cursor = day
	year := day.Year()
	if year == prev {
		return m, nil
	}
	return m, func() tea.Msg { return YearChangedMsg{Year: year} }
}

func (m YearModel) Update(msg tea.Msg) (YearModel, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(keyMsg, m.keys.Up):
		return m.moveCursor(timeutil.AddDays(m.cursor, -7))
	case key.Matches(keyMsg, m.keys.Down):
		return m.moveCursor(timeutil.AddDays(m.cursor, 7))
	case key.Matches(keyMsg, m.keys.Left):
		return m.moveCursor(timeutil.AddDays(m.cursor, -1))
	case key.Matches(keyMsg, m.keys.Right):
		return m.moveCursor(timeutil.AddDays(m.cursor, 1))
	case key.Matches(keyMsg, m.keys.PrevYear):
		return m.moveCursor(addMonthClamped(m.cursor, -12))
	case key.Matches(keyMsg, m.keys.NextYear):
		return m.moveCursor(addMonthClamped(m.cursor, 12))
	case key.Matches(keyMsg, m.keys.Today):
		return m.moveCursor(m.today)
	case key.Matches(keyMsg, m.keys.Select):
		return m, m.openDay()
	}
	return m, nil
}

func (m YearModel) openDay() tea.Cmd {
	day := m.cursor
	return func() tea.Msg { return YearDaySelectedMsg{Day: day} }
}

// HandleClick selects the day at (x, y). A second click on the same day
// within yearDoubleClick opens the day.
func (m YearModel) HandleClick(x, y int, now time.Time) (YearModel, tea.Cmd) {
	day, ok := m.DayAtPosition(x, y)
	if !ok {
		m.clickAt = time.Time{}
		return m, nil
	}
	double := !m.clickAt.IsZero() && sameDay(day, m.clickDay) && now.Sub(m.clickAt) <= yearDoubleClick
	m.cursor = day
	m.clickDay, m.clickAt = day, now
	if !double {
		return m, nil
	}
	m.clickAt = time.Time{}
	return m, m.openDay()
}

// ScrollPage moves the cursor by delta pages of months when the year does
// not fit in the view. The page of the cursor is always the page on the
// screen, so the cursor moves with it. It stays in the same year.
func (m YearModel) ScrollPage(delta int) YearModel {
	l := m.layout()
	perPage := l.rowsPerPage * l.cols
	month := int(m.cursor.Month())
	page := (month-1)/perPage + delta
	if page < 0 || page*perPage >= 12 {
		return m
	}
	target := min(month+delta*perPage, 12)
	m.cursor = addMonthClamped(m.cursor, target-month)
	return m
}
