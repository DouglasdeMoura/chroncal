package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	lipgloss "charm.land/lipgloss/v2"
)

type WeekOptions struct {
	WeekStart       time.Time
	Events          []CalendarEvent
	Today           time.Time
	Selected        time.Time
	Width           int
	Height          int
	ShowHeader      bool
	ShowWeekNumbers bool
	// HideWeekends hides Saturday and Sunday. The zero value shows them.
	HideWeekends  bool
	SelectedColor color.Color
	ScrollOffset  int
	LinesPerHour  int
	// HideHourLines turns off the lines at each full hour. The now line
	// still shows.
	HideHourLines bool
	// Now is the current time. A zero value means time.Now().
	Now time.Time
}

// weekDays returns the calendar days in the week in display order.
// When hideWeekends is true, Saturday and Sunday are skipped.
func weekDays(anchor time.Time, hideWeekends bool) []time.Time {
	days := make([]time.Time, 0, 7)
	for i := range 7 {
		d := anchor.AddDate(0, 0, i)
		if hideWeekends && isWeekend(d) {
			continue
		}
		days = append(days, d)
	}
	return days
}

func isWeekend(d time.Time) bool {
	wd := d.Local().Weekday()
	return wd == time.Saturday || wd == time.Sunday
}

func calcWeekColWidths(width int, n int) []int {
	if n < 1 {
		n = 1
	}
	separators := n + 1
	availW := max(width-timeLabelWidth-separators, n)
	colW := availW / n
	remW := availW - colW*n
	colWs := make([]int, n)
	for i := range n {
		colWs[i] = colW
		if i < remW {
			colWs[i]++
		}
	}
	return colWs
}

func placeWeekEvents(events []CalendarEvent, anchor time.Time, hideWeekends bool, lph int) []placedEvent {
	days := weekDays(anchor, hideWeekends)
	return placeEvents(events, func(ev CalendarEvent) int {
		return weekColForDay(days, ev.Day)
	}, lph)
}

func WeekGrid(opts WeekOptions) string {
	if opts.Width <= 0 || opts.Height <= 0 {
		return ""
	}

	lph := opts.LinesPerHour
	if lph < 1 {
		lph = defaultLinesPerHour
	}
	totalRows := totalHours * lph
	anchor := opts.WeekStart

	days := weekDays(anchor, opts.HideWeekends)
	nCols := len(days)

	todayKey := ""
	if !opts.Today.IsZero() {
		todayKey = opts.Today.Local().Format("2006-01-02")
	}
	selectedKey := ""
	selectedCol := -1
	if !opts.Selected.IsZero() {
		selectedKey = opts.Selected.Local().Format("2006-01-02")
		selectedCol = weekColForDay(days, opts.Selected)
	}

	colWs := calcWeekColWidths(opts.Width, nCols)
	placed := placeWeekEvents(opts.Events, anchor, opts.HideWeekends, lph)
	resolveOverlaps(placed)

	allDayRows := max(weekAllDayRowCount(opts.Events, days), 1)

	headerLines := 0
	if opts.ShowHeader {
		headerLines = 2
	}
	fixedLines := headerLines + 1 + 1 + allDayRows + 1
	viewportHeight := max(opts.Height-fixedLines, 1)

	maxScroll := max(totalRows-viewportHeight, 0)
	scrollOffset := min(max(opts.ScrollOffset, 0), maxScroll)

	// Reserve one line for the bottom rule when end of day is visible.
	showBottomRule := scrollOffset+viewportHeight >= totalRows
	if showBottomRule && viewportHeight > 1 {
		viewportHeight--
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.Local()
	nowRow := nowRowFor(now, lph)
	nowTimeLabel := now.Format("15:04")
	nowCol := weekColForDay(days, now)

	faint := lipgloss.NewStyle().Faint(true)
	hourStyle := hourLineStyle()
	nowStyle := lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true)
	cells := newGridCells(colWs, hourStyle, nowStyle)
	faintSep := faint.Render("│")
	nowLeftSep := nowStyle.Render("├")
	nowRightSep := nowStyle.Render("┤")

	var selSep string
	hasSel := opts.SelectedColor != nil && selectedCol >= 0
	if hasSel {
		selSep = lipgloss.NewStyle().Foreground(opts.SelectedColor).Bold(true).Faint(false).Render("│")
	}

	var out strings.Builder

	if opts.ShowHeader {
		endDay := anchor.AddDate(0, 0, 6)
		var title string
		if anchor.Month() == endDay.Month() {
			title = fmt.Sprintf("%s %d – %d, %d",
				anchor.Format("January"), anchor.Day(), endDay.Day(), anchor.Year())
		} else if anchor.Year() == endDay.Year() {
			title = fmt.Sprintf("%s %d – %s %d, %d",
				anchor.Format("Jan"), anchor.Day(), endDay.Format("Jan"), endDay.Day(), anchor.Year())
		} else {
			title = fmt.Sprintf("%s %d, %d – %s %d, %d",
				anchor.Format("Jan"), anchor.Day(), anchor.Year(), endDay.Format("Jan"), endDay.Day(), endDay.Year())
		}
		out.WriteString(lipgloss.NewStyle().Bold(true).Width(opts.Width).Align(lipgloss.Left).Render(title))
		out.WriteString("\n\n")
	}

	weekNumLabel := ""
	if opts.ShowWeekNumbers {
		thursdayOffset := (int(time.Thursday) - int(anchor.Weekday()) + 7) % 7
		_, wn := anchor.AddDate(0, 0, thursdayOffset).ISOWeek()
		weekNumLabel = fmt.Sprintf("W%d", wn)
	}
	out.WriteString(renderWeekColumnHeaders(days, colWs, todayKey, selectedKey, opts.SelectedColor, weekNumLabel))
	out.WriteString("\n")

	out.WriteString(renderWeekHRule(colWs, "┌", "┬", "", true, selectedCol, opts.SelectedColor))
	out.WriteString("\n")

	out.WriteString(renderWeekAllDayRows(opts.Events, days, colWs, allDayRows, selectedCol, opts.SelectedColor))

	out.WriteString(renderWeekHRule(colWs, "├", "┼", "╮", true, selectedCol, opts.SelectedColor))
	out.WriteString("\n")

	for row := scrollOffset; row < scrollOffset+viewportHeight && row < totalRows; row++ {
		if row > scrollOffset {
			out.WriteString("\n")
		}

		isNowRow := row == nowRow
		isHourRow := isHourLineRow(row, scrollOffset, lph, opts.HideHourLines)
		out.WriteString(renderTimeLabel(row, lph, isNowRow, nowTimeLabel))

		// The now line joins a border only where it touches the border.
		// An event at the edge of the cell of today hides the line there.
		nowLeft, nowRight := false, false
		if isNowRow && nowCol >= 0 {
			nowLeft, nowRight = edgesFree(findPlacedEvents(placed, row, nowCol), colWs[nowCol])
		}

		for i := 0; i <= nCols; i++ {
			highlighted := hasSel && (i == selectedCol || i == selectedCol+1)
			// The selection border wins over the now line, so the
			// selected day keeps its frame on every row.
			switch {
			case highlighted:
				out.WriteString(selSep)
			case nowLeft && i == nowCol:
				out.WriteString(nowLeftSep)
			case nowRight && i == nowCol+1:
				out.WriteString(nowRightSep)
			default:
				out.WriteString(faintSep)
			}

			if i < nCols {
				matches := findPlacedEvents(placed, row, i)
				background := cells[i].background(isNowRow && i == nowCol, isHourRow)
				out.WriteString(renderOverlappingCells(matches, row, colWs[i], background))
			}
		}
	}

	if showBottomRule {
		out.WriteString("\n")
		out.WriteString(renderWeekHRule(colWs, "╰", "┴", "╯", false, selectedCol, opts.SelectedColor))
	}

	return out.String()
}

func renderWeekColumnHeaders(days []time.Time, colWs []int, todayKey, selectedKey string, selectedColor color.Color, weekNumLabel string) string {
	var b strings.Builder
	if weekNumLabel != "" {
		b.WriteString(lipgloss.NewStyle().Faint(true).Width(timeLabelWidth).Align(lipgloss.Center).Render(weekNumLabel))
	} else {
		b.WriteString(strings.Repeat(" ", timeLabelWidth))
	}
	b.WriteString(" ")
	for i := range len(days) {
		if i > 0 {
			b.WriteString(" ")
		}
		d := days[i]
		dayKey := d.Format("2006-01-02")
		dayName := strings.ToLower(d.Format("Mon"))
		dayNum := fmt.Sprintf("%d", d.Day())
		style := lipgloss.NewStyle().Faint(true)
		numStyle := lipgloss.NewStyle().Faint(true)
		if dayKey == todayKey {
			// Today number is always the filled pill — the cursor never
			// overrides today's identity on the number itself.
			style = style.Faint(false).Bold(true)
			numStyle = numStyle.
				Faint(false).
				Bold(true).
				Background(activeTheme.Today).
				Foreground(activeTheme.Surface).
				Padding(0, 1)
		}
		if dayKey == selectedKey && selectedColor != nil {
			// The weekday label picks up the cursor accent in both cases,
			// but we skip the number when it's also today so the filled
			// pill keeps its today colors.
			style = style.Foreground(selectedColor).Bold(true).Faint(false)
			if dayKey != todayKey {
				numStyle = numStyle.Foreground(selectedColor).Bold(true).Faint(false)
			}
		}
		label := style.Render(dayName) + " " + numStyle.Render(dayNum)
		colStyle := lipgloss.NewStyle().Width(colWs[i]).Align(lipgloss.Center)
		b.WriteString(colStyle.Render(label))
	}
	b.WriteString(" ")
	return b.String()
}

func renderWeekHRule(colWs []int, left, mid, right string, timeCol bool, selectedCol int, selectedColor color.Color) string {
	faint := lipgloss.NewStyle().Faint(true)
	var selStyle lipgloss.Style
	hasSel := selectedColor != nil && selectedCol >= 0
	if hasSel {
		selStyle = lipgloss.NewStyle().Foreground(selectedColor).Bold(true).Faint(false)
	}

	renderJunction := func(s string, sepIdx int) string {
		if hasSel && (sepIdx == selectedCol || sepIdx == selectedCol+1) {
			return selStyle.Render(s)
		}
		return faint.Render(s)
	}

	var b strings.Builder
	if timeCol {
		b.WriteString(faint.Render("────────"))
		b.WriteString(renderJunction(left, 0))
	} else {
		b.WriteString("        ")
		b.WriteString(renderJunction(left, 0))
	}
	for i, w := range colWs {
		seg := strings.Repeat("─", w)
		if hasSel && i == selectedCol {
			b.WriteString(selStyle.Render(seg))
		} else {
			b.WriteString(faint.Render(seg))
		}
		if i < len(colWs)-1 {
			b.WriteString(renderJunction(mid, i+1))
		}
	}
	b.WriteString(renderJunction(right, len(colWs)))
	return b.String()
}

func weekAllDayRowCount(events []CalendarEvent, days []time.Time) int {
	maxPerCol := 0
	for col := range len(days) {
		dayKey := days[col].Format("2006-01-02")
		count := 0
		for _, ev := range events {
			if ev.AllDay && ev.Day.Format("2006-01-02") == dayKey {
				count++
			}
		}
		if count > maxPerCol {
			maxPerCol = count
		}
	}
	return maxPerCol
}

func renderWeekAllDayRows(events []CalendarEvent, days []time.Time, colWs []int, numRows int, selectedCol int, selectedColor color.Color) string {
	eventsByCol := make([][]CalendarEvent, len(days))
	for _, ev := range events {
		if !ev.AllDay {
			continue
		}
		col := weekColForDay(days, ev.Day)
		if col >= 0 {
			eventsByCol[col] = append(eventsByCol[col], ev)
		}
	}

	faint := lipgloss.NewStyle().Faint(true)
	faintSep := faint.Render("│")
	var selSep string
	if selectedColor != nil && selectedCol >= 0 {
		selStyle := lipgloss.NewStyle().Foreground(selectedColor).Bold(true).Faint(false)
		selSep = selStyle.Render("│")
	}

	var out strings.Builder
	for row := range numRows {
		if row == 0 {
			out.WriteString(faint.Render("All day") + " ")
		} else {
			out.WriteString("        ")
		}
		for i := range len(days) {
			highlighted := selSep != "" && (i == selectedCol || i == selectedCol+1)
			if highlighted {
				out.WriteString(selSep)
			} else {
				out.WriteString(faintSep)
			}
			if row < len(eventsByCol[i]) {
				out.WriteString(renderEventPill(eventsByCol[i][row], colWs[i], false))
			} else {
				out.WriteString(strings.Repeat(" ", colWs[i]))
			}
		}
		out.WriteString("\n")
	}

	return out.String()
}

func weekColForDay(days []time.Time, d time.Time) int {
	// d is already in the correct display timezone (local for timed events,
	// UTC for all-day events via eventDay), so don't call .Local() again.
	target := d.Format("2006-01-02")
	for col := range len(days) {
		if days[col].Format("2006-01-02") == target {
			return col
		}
	}
	return -1
}

func findWeekCol(anchor, d time.Time) int {
	return weekColForDay(weekDays(anchor, false), d)
}
