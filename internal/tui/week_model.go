package tui

import (
	"image/color"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

type WeekChangedMsg struct{ Week time.Time }

type weekKeyMap struct {
	ScrollUp   key.Binding
	ScrollDown key.Binding
	Left       key.Binding
	Right      key.Binding
	PrevWeek   key.Binding
	NextWeek   key.Binding
	Today      key.Binding
	Select     key.Binding
}

func (k weekKeyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.ScrollUp, k.ScrollDown, k.Left, k.Right, k.PrevWeek, k.NextWeek, k.Today, k.Select}
}

func (k weekKeyMap) FullHelp() [][]key.Binding {
	left, right := k.Left, k.Right
	left.SetHelp("←/h", "previous day")
	right.SetHelp("→/l", "next day")
	prev, next := k.PrevWeek, k.NextWeek
	prev.SetHelp("[", "previous week")
	next.SetHelp("]", "next week")
	return [][]key.Binding{
		{k.ScrollUp, k.ScrollDown, left, right},
		{prev, next, k.Today, k.Select},
	}
}

func defaultWeekKeys() weekKeyMap {
	return weekKeyMap{
		ScrollUp:   key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "scroll up")),
		ScrollDown: key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "scroll down")),
		Left:       key.NewBinding(key.WithKeys("left", "h"), key.WithHelp("←/h", "previous")),
		Right:      key.NewBinding(key.WithKeys("right", "l"), key.WithHelp("→/l", "next")),
		PrevWeek:   key.NewBinding(key.WithKeys("[", "pgup"), key.WithHelp("[", "previous")),
		NextWeek:   key.NewBinding(key.WithKeys("]", "pgdown"), key.WithHelp("]", "next")),
		Today:      key.NewBinding(key.WithKeys("t"), key.WithHelp("t", "today")),
		Select:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "select day")),
	}
}

type WeekModel struct {
	cursor          time.Time
	today           time.Time
	events          []CalendarEvent
	keys            weekKeyMap
	width           int
	height          int
	weekStart       time.Weekday
	selectedColor   color.Color
	scrollOffset    int
	linesPerHour    int
	showWeekNumbers bool
	hideHourLines   bool
	showWeekends    bool
}

func NewWeekModel(today time.Time) WeekModel {
	t := today.Local()
	now := time.Now().Local()
	initialScroll := max(now.Hour()*defaultLinesPerHour-4, 0)
	return WeekModel{
		cursor:       t,
		today:        t,
		keys:         defaultWeekKeys(),
		weekStart:    time.Sunday,
		linesPerHour: defaultLinesPerHour,
		scrollOffset: initialScroll,
		showWeekends: true,
	}
}

func (m WeekModel) WeekStartDate() time.Time {
	d := m.cursor
	return timeutil.AddDays(timeutil.StartOfDay(d, d.Location()), -weekdayOffset(d, m.weekStart))
}

// Cursor returns the selected day. With weekends hidden, a cursor on a
// weekend day gives the nearest shown day of the same week.
func (m WeekModel) Cursor() time.Time { return m.visibleCursor() }

// visibleCursor moves a cursor on a hidden weekend day to the nearest
// shown day of the same week. The week of the cursor stays, so the grid
// does not jump to another week.
func (m WeekModel) visibleCursor() time.Time {
	if m.showWeekends || !isWeekend(m.cursor) {
		return m.cursor
	}
	best := m.cursor
	bestDist := 8
	for _, d := range m.visibleDays() {
		dist := int(d.Sub(m.cursor).Hours() / 24)
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist {
			best, bestDist = d, dist
		}
	}
	return best
}

// stepCursor moves the cursor one shown day in the direction of step
// (1 or -1). With weekends hidden it skips Saturday and Sunday.
func (m WeekModel) stepCursor(step int) time.Time {
	d := timeutil.AddDays(m.cursor, step)
	for i := 0; i < 2 && !m.showWeekends && isWeekend(d); i++ {
		d = timeutil.AddDays(d, step)
	}
	return d
}

func (m WeekModel) SetSize(w, h int) WeekModel {
	m.width = w
	m.height = h
	return m
}

func (m WeekModel) SetEvents(events []CalendarEvent) WeekModel {
	m.events = events
	return m
}

func (m WeekModel) SetSelectedColor(c color.Color) WeekModel {
	m.selectedColor = c
	return m
}

func (m WeekModel) SetShowWeekNumbers(show bool) WeekModel {
	m.showWeekNumbers = show
	return m
}

// SetHideHourLines turns the hour lines of the grid off or on.
func (m WeekModel) SetHideHourLines(hide bool) WeekModel {
	m.hideHourLines = hide
	return m
}

// SetShowWeekends shows or hides Saturday and Sunday in the week view.
// NewWeekModel shows them. A cursor on a day that the grid hides moves to
// the nearest shown day of the same week.
func (m WeekModel) SetShowWeekends(show bool) WeekModel {
	m.showWeekends = show
	m.cursor = m.visibleCursor()
	return m
}

// SetWeekStart sets the first day of the displayed week. Sunday is the default.
func (m WeekModel) SetWeekStart(w time.Weekday) WeekModel {
	m.weekStart = w
	return m
}

func (m WeekModel) WeekStart() time.Weekday { return m.weekStart }

func (m WeekModel) visibleDays() []time.Time {
	return weekDays(m.WeekStartDate(), !m.showWeekends)
}

func (m WeekModel) allDayRowCount() int {
	anchor := m.WeekStartDate()
	days := weekDays(anchor, !m.showWeekends)
	maxPerCol := 0
	for col := range len(days) {
		d := days[col]
		dayKey := d.Format("2006-01-02")
		count := 0
		for _, ev := range m.events {
			if ev.AllDay && ev.Day.Format("2006-01-02") == dayKey {
				count++
			}
		}
		maxPerCol = max(maxPerCol, count)
	}
	return maxPerCol
}

func (m WeekModel) viewportHeight() int {
	allDayRows := max(m.allDayRowCount(), 1)
	fixedLines := 2 + 1 + 1 + allDayRows + 1
	return max(m.height-fixedLines, 1)
}

func (m WeekModel) maxScroll() int {
	totalRows := totalHours * m.linesPerHour
	return max(totalRows-m.viewportHeight(), 0)
}

func (m WeekModel) selectDay(day time.Time) (WeekModel, tea.Cmd) {
	prevWeek := m.WeekStartDate()
	m.cursor = day

	var cmds []tea.Cmd
	if m.WeekStartDate() != prevWeek {
		week := m.WeekStartDate()
		cmds = append(cmds, func() tea.Msg { return WeekChangedMsg{Week: week} })
	}
	cursor := m.cursor
	cmds = append(cmds, func() tea.Msg { return CalendarDaySelectedMsg{Day: cursor} })
	return m, tea.Batch(cmds...)
}

func (m WeekModel) DayAtPosition(x, y int) (time.Time, bool) {
	if m.width <= 0 || m.height <= 0 {
		return time.Time{}, false
	}

	if y < 2 {
		return time.Time{}, false
	}

	anchor := m.WeekStartDate()
	gridX := x - timeLabelWidth - 1
	if gridX < 0 {
		return time.Time{}, false
	}

	days := weekDays(anchor, !m.showWeekends)
	colWs := calcWeekColWidths(m.width, len(days))
	col := -1
	posX := 0
	for j := range len(days) {
		if gridX >= posX && gridX < posX+colWs[j] {
			col = j
			break
		}
		posX += colWs[j] + 1
	}
	if col < 0 {
		return time.Time{}, false
	}

	return days[col], true
}

func (m WeekModel) EventAtPosition(x, y int) int64 {
	anchor := m.WeekStartDate()

	gridX := x - timeLabelWidth - 1
	if gridX < 0 {
		return 0
	}
	days := weekDays(anchor, !m.showWeekends)
	colWs := calcWeekColWidths(m.width, len(days))
	col := -1
	colStart := 0
	for j := range len(days) {
		if gridX >= colStart && gridX < colStart+colWs[j] {
			col = j
			break
		}
		colStart += colWs[j] + 1
	}
	if col < 0 {
		return 0
	}

	allDayRows := max(m.allDayRowCount(), 1)
	fixedLines := 2 + 1 + 1 + allDayRows + 1
	if y < fixedLines {
		return 0
	}

	scrollOffset := min(max(m.scrollOffset, 0), m.maxScroll())
	row := scrollOffset + (y - fixedLines)

	lph := m.linesPerHour
	if lph < 1 {
		lph = defaultLinesPerHour
	}
	placed := placeWeekEvents(m.events, anchor, !m.showWeekends, lph)
	resolveOverlaps(placed)
	matches := findPlacedEvents(placed, row, col)
	if len(matches) == 0 {
		return 0
	}
	xInCol := gridX - colStart
	return hitSubCol(matches, xInCol, colWs[col])
}

func (m WeekModel) Update(msg tea.Msg) (WeekModel, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}

	// Another view can set the cursor on a hidden weekend day. Start
	// from the shown day, so each key moves the selection the user sees.
	m.cursor = m.visibleCursor()
	prevWeek := m.WeekStartDate()
	switch {
	case key.Matches(keyMsg, m.keys.ScrollUp):
		m.scrollOffset = max(m.scrollOffset-m.linesPerHour, 0)
	case key.Matches(keyMsg, m.keys.ScrollDown):
		m.scrollOffset = min(m.scrollOffset+m.linesPerHour, m.maxScroll())
	case key.Matches(keyMsg, m.keys.Left):
		m.cursor = m.stepCursor(-1)
	case key.Matches(keyMsg, m.keys.Right):
		m.cursor = m.stepCursor(1)
	case key.Matches(keyMsg, m.keys.PrevWeek):
		m.cursor = timeutil.AddDays(m.cursor, -7)
	case key.Matches(keyMsg, m.keys.NextWeek):
		m.cursor = timeutil.AddDays(m.cursor, 7)
	case key.Matches(keyMsg, m.keys.Today):
		m.cursor = m.today
		m.cursor = m.visibleCursor()
		now := time.Now().Local()
		targetRow := nowRowFor(now, m.linesPerHour)
		m.scrollOffset = min(max(targetRow-m.viewportHeight()/2, 0), m.maxScroll())
	case key.Matches(keyMsg, m.keys.Select):
		cursor := m.cursor
		return m, func() tea.Msg { return CalendarDaySelectedMsg{Day: cursor} }
	default:
		return m, nil
	}

	if m.WeekStartDate() != prevWeek {
		week := m.WeekStartDate()
		return m, func() tea.Msg { return WeekChangedMsg{Week: week} }
	}
	return m, nil
}

func (m WeekModel) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	scrollOffset := min(max(m.scrollOffset, 0), m.maxScroll())
	return WeekGrid(WeekOptions{
		WeekStart:       m.WeekStartDate(),
		Events:          m.events,
		Today:           m.today,
		Selected:        m.visibleCursor(),
		Width:           m.width,
		Height:          m.height,
		ShowHeader:      true,
		ShowWeekNumbers: m.showWeekNumbers,
		HideWeekends:    !m.showWeekends,
		SelectedColor:   m.selectedColor,
		ScrollOffset:    scrollOffset,
		LinesPerHour:    m.linesPerHour,
		HideHourLines:   m.hideHourLines,
	})
}
