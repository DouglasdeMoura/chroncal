package tui

import (
	"fmt"
	"strings"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

const (
	// yearMonthRows is the height of one month: the name, the weekday
	// row, and the day rows.
	yearMonthRows = 2 + miniMonthGridRows
	// yearRowPitch is yearMonthRows plus the blank line below it.
	yearRowPitch = yearMonthRows + 1
	// yearHeaderRows holds the year and one blank line.
	yearHeaderRows = 2
	// yearWeekGutter is the width of the week number column.
	yearWeekGutter = 3
	yearMinGap     = 2
	yearMaxGap     = 6
	yearMaxCols    = 4
)

// yearLayout is the geometry of the year grid. The renderer and the mouse
// hit test share it.
type yearLayout struct {
	header int // rows of the header, 0 in a very low view
	gutter int // width of the week number column, 0 when it is off
	cols   int // months in one row
	blockW int // width of one month, with the gutter
	gap    int // columns between two months
	left   int // columns before the first month
	bodyH  int // rows below the header

	// The view shows whole pages of months. The page of the cursor is on
	// the screen, so the month of the cursor is always visible.
	rowsPerPage int
	firstRow    int // first month row of the page
	// skip is the number of lines cut from the top of a month that is
	// higher than the body. The week of the cursor then stays visible.
	skip int
}

func (m YearModel) layout() yearLayout {
	var l yearLayout
	if m.height >= yearHeaderRows+yearMonthRows {
		l.header = yearHeaderRows
	}
	l.bodyH = max(m.height-l.header, 0)
	if m.showWeekNumbers && m.width >= yearWeekGutter+miniMonthHeaderWidth {
		l.gutter = yearWeekGutter
	}
	l.blockW = l.gutter + miniMonthHeaderWidth
	// 12 months fill a grid of 4, 3, 2, or 1 columns.
	l.cols = min(max((m.width+yearMinGap)/(l.blockW+yearMinGap), 1), yearMaxCols)
	free := max(m.width-l.cols*l.blockW, 0)
	if l.cols > 1 {
		l.gap = min(free/(l.cols-1), yearMaxGap)
		free -= l.gap * (l.cols - 1)
	}
	l.left = free / 2

	l.rowsPerPage = min(max((l.bodyH+1)/yearRowPitch, 1), 12/l.cols)
	row := (int(m.cursor.Month()) - 1) / l.cols
	l.firstRow = row / l.rowsPerPage * l.rowsPerPage
	if l.bodyH < yearMonthRows {
		first := m.monthStart(m.cursor.Month())
		week := (weekdayOffset(first, m.weekStart) + m.cursor.Day() - 1) / 7
		l.skip = max(2+week-l.bodyH+1, 0)
	}
	return l
}

// DayAtPosition maps a position relative to the top-left corner of the view
// to the day at that position.
func (m YearModel) DayAtPosition(x, y int) (time.Time, bool) {
	l := m.layout()
	x -= l.left
	y -= l.header
	if x < 0 || x+l.left >= m.width || y < 0 || y >= l.bodyH {
		return time.Time{}, false
	}
	y += l.skip
	row, line := y/yearRowPitch, y%yearRowPitch
	col, cellX := x, 0
	if pitch := l.blockW + l.gap; pitch > 0 {
		col, cellX = x/pitch, x%pitch-l.gutter
	}
	month := (l.firstRow+row)*l.cols + col + 1
	if row >= l.rowsPerPage || col >= l.cols || month > 12 {
		return time.Time{}, false
	}
	if line < 2 || line >= yearMonthRows || cellX < 0 || cellX >= miniMonthHeaderWidth {
		return time.Time{}, false
	}
	return miniMonthDay(m.monthStart(time.Month(month)), m.weekStart, line-2, cellX/3)
}

// View renders the year in m.width by m.height cells. It never draws more.
func (m YearModel) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	l := m.layout()
	lines := make([]string, 0, m.height)
	margin := strings.Repeat(" ", l.left)
	if l.header > 0 {
		lines = append(lines, margin+m.headerLine(l), "")
	}

	body := make([]string, 0, l.rowsPerPage*yearRowPitch)
	gap := strings.Repeat(" ", l.gap)
	for row := l.firstRow; row < min(l.firstRow+l.rowsPerPage, 12/l.cols); row++ {
		if row > l.firstRow {
			body = append(body, "")
		}
		blocks := make([][]string, l.cols)
		for col := range blocks {
			blocks[col] = m.monthLines(time.Month(row*l.cols+col+1), l)
		}
		for i := range yearMonthRows {
			parts := make([]string, l.cols)
			for col := range blocks {
				parts[col] = blocks[col][i]
			}
			body = append(body, margin+strings.Join(parts, gap))
		}
	}
	body = body[min(l.skip, len(body)):]
	lines = append(lines, body[:min(l.bodyH, len(body))]...)
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "")
	}
	return strings.Join(lines, "\n")
}

// headerLine shows the year. When the view shows a part of the year, it
// also names the first and the last month on the screen.
func (m YearModel) headerLine(l yearLayout) string {
	title := lipgloss.NewStyle().Bold(true).Render(m.YearStart().Format("2006"))
	if l.rowsPerPage*l.cols >= 12 {
		return title
	}
	first := time.Month(l.firstRow*l.cols + 1)
	last := time.Month(min((l.firstRow+l.rowsPerPage)*l.cols, 12))
	span := first.String()[:3]
	if last != first {
		span += "–" + last.String()[:3]
	}
	return title + lipgloss.NewStyle().Foreground(activeTheme.Muted).Render("  "+span)
}

// monthLines renders one month as yearMonthRows lines of l.blockW cells.
func (m YearModel) monthLines(month time.Month, l yearLayout) []string {
	muted := lipgloss.NewStyle().Foreground(activeTheme.Muted)
	first := m.monthStart(month)
	name := first.Format("January")
	if l.header == 0 {
		// No header names the year.
		name = first.Format("January 2006")
	}
	indent := strings.Repeat(" ", l.gutter)
	lines := make([]string, 0, yearMonthRows)
	lines = append(lines,
		indent+lipgloss.NewStyle().Bold(true).Render(name)+strings.Repeat(" ", miniMonthHeaderWidth-lipgloss.Width(name)),
		indent+muted.Render(miniWeekdayHeader(m.weekStart)))

	anchor := timeutil.AddDays(first, -weekdayOffset(first, m.weekStart))
	for week := range miniMonthGridRows {
		cells := make([]string, 7)
		empty := true
		for col := range cells {
			day, ok := miniMonthDay(first, m.weekStart, week, col)
			if !ok {
				cells[col] = "  "
				continue
			}
			empty = false
			cells[col] = yearDayCell(day.Day(), sameDay(day, m.cursor), sameDay(day, m.today), m.marked[day.Format(time.DateOnly)])
		}
		gutter := indent
		if l.gutter > 0 && !empty {
			gutter = muted.Render(fmt.Sprintf("%2d", isoWeekForRow(anchor, m.weekStart, week))) + " "
		}
		lines = append(lines, gutter+strings.Join(cells, " "))
	}
	return lines
}

// yearDayCell renders a day number in two cells. A day with an event has an
// underline, so the mark is readable without color. The cursor and today
// keep their fill, and the underline shows on it.
func yearDayCell(day int, isCursor, isToday, hasEvent bool) string {
	style := lipgloss.NewStyle()
	switch {
	case isCursor:
		style = miniCursorStyle()
	case isToday:
		style = miniTodayStyle()
	case hasEvent:
		style = style.Foreground(activeTheme.Primary)
	}
	if hasEvent {
		style = style.Underline(true).UnderlineSpaces(false)
	}
	return style.Render(fmt.Sprintf("%2d", day))
}
