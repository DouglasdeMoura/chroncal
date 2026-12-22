package tui

import (
	"fmt"
	"image/color"
	"sort"
	"strings"
	"sync"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/douglasdemoura/chroncal/internal/tui/oklch"
)

const (
	defaultLinesPerHour = 4
	totalHours          = 24
	timeLabelWidth      = 8
)

// CalendarEvent is the render-only view of an event inside the month grid.
// Callers resolve colors and other domain data before they pass these in.
type CalendarEvent struct {
	ID        int64
	Title     string
	Color     string // hex like "#a6e3a1"; empty → default muted background
	AllDay    bool
	Day       time.Time // local day the event should render on
	StartTime time.Time
	EndTime   time.Time
}

type placedEvent struct {
	event      CalendarEvent
	col        int
	startRow   int
	endRow     int
	subCol     int
	numSubCols int
	colSpan    int
}

func resolveOverlaps(placed []placedEvent) {
	for col := range 7 {
		var idxs []int
		for i, p := range placed {
			if p.col == col {
				idxs = append(idxs, i)
			}
		}
		if len(idxs) == 0 {
			continue
		}

		sort.Slice(idxs, func(a, b int) bool {
			pa, pb := placed[idxs[a]], placed[idxs[b]]
			if pa.startRow != pb.startRow {
				return pa.startRow < pb.startRow
			}
			return pa.endRow > pb.endRow
		})

		type cluster struct {
			end  int
			idxs []int
		}
		var clusters []cluster

		for _, idx := range idxs {
			p := placed[idx]
			merged := false
			for ci := range clusters {
				if p.startRow < clusters[ci].end {
					clusters[ci].idxs = append(clusters[ci].idxs, idx)
					if p.endRow > clusters[ci].end {
						clusters[ci].end = p.endRow
					}
					merged = true
					break
				}
			}
			if !merged {
				clusters = append(clusters, cluster{end: p.endRow, idxs: []int{idx}})
			}
		}

		for _, cl := range clusters {
			var columnEnds []int
			var columns [][]int
			for _, idx := range cl.idxs {
				p := placed[idx]
				sub := 0
				for sub < len(columnEnds) && columnEnds[sub] > p.startRow {
					sub++
				}
				if sub == len(columnEnds) {
					columnEnds = append(columnEnds, p.endRow)
					columns = append(columns, nil)
				} else {
					columnEnds[sub] = p.endRow
				}
				placed[idx].subCol = sub
				columns[sub] = append(columns[sub], idx)
			}
			for _, idx := range cl.idxs {
				p := &placed[idx]
				p.numSubCols = len(columns)
				p.colSpan = 1
				// Use a wider rectangle only when the next column is free
				// for the full duration of this appointment.
			columnLoop:
				for sub := p.subCol + 1; sub < len(columns); sub++ {
					for _, otherIdx := range columns[sub] {
						other := placed[otherIdx]
						if p.startRow < other.endRow && other.startRow < p.endRow {
							break columnLoop
						}
					}
					p.colSpan++
				}
			}
		}
	}
}

// timeRow gives the grid row of t. Each row holds 60/lph minutes. The time
// rounds to the nearest row edge, so 15:40 starts on the 15:45 row at four
// rows an hour. The result can be totalHours*lph for a time near midnight.
func timeRow(t time.Time, lph int) int {
	return t.Hour()*lph + (t.Minute()*lph+30)/60
}

// nowRowFor gives the row of the now line. It uses the rounding of timeRow,
// so the now line and an event that starts now share one row.
func nowRowFor(now time.Time, lph int) int {
	return min(timeRow(now, lph), totalHours*lph-1)
}

func placeEvents(events []CalendarEvent, colFn func(CalendarEvent) int, lph int) []placedEvent {
	var placed []placedEvent
	totalRows := totalHours * lph
	for _, ev := range events {
		if ev.AllDay {
			continue
		}
		col := colFn(ev)
		if col < 0 {
			continue
		}
		startRow := min(timeRow(ev.StartTime, lph), totalRows-1)
		endRow := startRow + 1
		if !ev.EndTime.IsZero() {
			endRow = timeRow(ev.EndTime, lph)
		}
		if endRow <= startRow {
			endRow = startRow + 1
		}
		if endRow > totalRows {
			endRow = totalRows
		}
		placed = append(placed, placedEvent{
			event:    ev,
			col:      col,
			startRow: startRow,
			endRow:   endRow,
		})
	}
	return placed
}

func findPlacedEvents(placed []placedEvent, row, col int) []placedEvent {
	var result []placedEvent
	for _, p := range placed {
		if p.col == col && row >= p.startRow && row < p.endRow {
			result = append(result, p)
		}
	}
	return result
}

// cellBounds gives the same column boundaries to the renderer and mouse handler.
func (p placedEvent) cellBounds(totalWidth int) (int, int) {
	n := max(p.numSubCols, 1)
	base, rem := totalWidth/n, totalWidth%n
	endCol := min(p.subCol+max(p.colSpan, 1), n)
	return p.subCol*base + min(p.subCol, rem), endCol*base + min(endCol, rem)
}

func hitSubCol(matches []placedEvent, xInCol, totalWidth int) int64 {
	for _, p := range matches {
		start, end := p.cellBounds(totalWidth)
		if xInCol >= start && xInCol < end {
			return p.event.ID
		}
	}
	return 0
}

func renderTimeCellContent(p placedEvent, row, width int) string {
	relRow := row - p.startRow
	bg := ActiveTheme().Muted
	fg := oklch.ContrastingFg(bg)
	if p.event.Color != "" {
		bg = lipgloss.Color(p.event.Color)
		fg = oklch.ContrastingFg(bg)
	}

	var text string
	switch relRow {
	case 0:
		text = " " + p.event.Title
	case 1:
		if !p.event.EndTime.IsZero() {
			text = " " + p.event.StartTime.Format("15:04") + "-" + p.event.EndTime.Format("15:04")
		}
	}

	text = truncateTo(text, width)

	return lipgloss.NewStyle().Background(bg).Foreground(fg).Width(width).Render(text)
}

// hourLineContrast is the WCAG contrast of an hour line on the surface.
// At 1.8:1 the line shows on each built-in theme and stays much weaker
// than the day borders.
const hourLineContrast = 1.8

// hourLineColor gives the color of the hour lines of the time grids. It
// mixes the muted color into the surface until the mix has the contrast
// hourLineContrast. The line then looks the same on light and dark themes
// and on each terminal palette. A muted color with less contrast stays
// as it is.
func hourLineColor(th Theme) color.Color {
	key := [2]colorKey{keyOf(th.Muted), keyOf(th.Surface)}
	hourLineMemo.Lock()
	defer hourLineMemo.Unlock()
	if hourLineMemo.ok && hourLineMemo.key == key {
		return hourLineMemo.color
	}
	c := mixHourLineColor(th)
	hourLineMemo.key, hourLineMemo.color, hourLineMemo.ok = key, c, true
	return c
}

// colorKey holds the RGBA value of a color. A nil color gives the zero key.
type colorKey [4]uint32

func keyOf(c color.Color) colorKey {
	if c == nil {
		return colorKey{}
	}
	r, g, b, a := c.RGBA()
	return colorKey{r, g, b, a}
}

// hourLineMemo keeps the last hour line color. The search of
// mixHourLineColor costs more than the rest of a day grid frame, and the
// theme changes rarely.
var hourLineMemo struct {
	sync.Mutex
	key   [2]colorKey
	color color.Color
	ok    bool
}

func mixHourLineColor(th Theme) color.Color {
	if oklch.ContrastRatio(th.Muted, th.Surface) <= hourLineContrast {
		return th.Muted
	}
	// The contrast falls as t moves the mix to the surface.
	lo, hi := 0.0, 1.0
	for range 20 {
		mid := (lo + hi) / 2
		if oklch.ContrastRatio(oklch.Mix(th.Muted, th.Surface, mid), th.Surface) > hourLineContrast {
			lo = mid
		} else {
			hi = mid
		}
	}
	return oklch.Mix(th.Muted, th.Surface, lo)
}

// hourLineStyle gives the style of the hour lines. With 256 colors or
// more, the line uses the mixed color of hourLineColor. With fewer colors
// the mix can map to the background (16 colors) or lose its color and
// draw at full strength (NO_COLOR). The line then uses the faint
// attribute, as the day borders do.
func hourLineStyle() lipgloss.Style {
	if p := ActiveColorProfile(); p != colorprofile.Unknown && p < colorprofile.ANSI256 {
		return lipgloss.NewStyle().Faint(true)
	}
	return lipgloss.NewStyle().Foreground(hourLineColor(ActiveTheme()))
}

// gridCell holds the three backgrounds of one column of a time grid: an
// empty row, a full-hour row, and the row of the current time. The week
// and the day grids render them once for each frame. A lipgloss Render
// for each cell of each row makes a frame several times slower.
type gridCell struct {
	blank string
	hour  string
	now   string
}

// newGridCells renders the backgrounds of each column width. Columns of
// the same width share one gridCell.
func newGridCells(widths []int, hourStyle, nowStyle lipgloss.Style) []gridCell {
	byWidth := make(map[int]gridCell, 2)
	cells := make([]gridCell, len(widths))
	for i, w := range widths {
		c, ok := byWidth[w]
		if !ok {
			c = gridCell{
				blank: strings.Repeat(" ", w),
				hour:  renderHLine(hourStyle, w),
				now:   renderHLine(nowStyle, w),
			}
			byWidth[w] = c
		}
		cells[i] = c
	}
	return cells
}

// renderHLine renders a run of n "─" in a style that sets only colors
// and text attributes. The result is the same as style.Render on the
// whole run, but the style measures one "─", not n. Render measures each
// grapheme of its text, and a wide grid line has hundreds.
func renderHLine(style lipgloss.Style, n int) string {
	if n <= 0 {
		return ""
	}
	const line = "─"
	one := style.Render(line)
	i := strings.Index(one, line)
	if i < 0 {
		return style.Render(strings.Repeat(line, n))
	}
	return one[:i] + strings.Repeat(line, n) + one[i+len(line):]
}

// isHourLineRow reports whether a row of a time grid shows the hour line.
// The first visible row (firstRow) has none, because the rule under the
// all-day rows already draws a line right above it.
func isHourLineRow(row, firstRow, lph int, hide bool) bool {
	return !hide && row > firstRow && row%lph == 0
}

// background picks the background of a cell. The now line wins over the
// hour line.
func (c gridCell) background(isNow, isHour bool) string {
	switch {
	case isNow:
		return c.now
	case isHour:
		return c.hour
	default:
		return c.blank
	}
}

// edgesFree reports whether the first and the last column of a cell of
// totalWidth hold no event. matches are the events of the cell on one row.
func edgesFree(matches []placedEvent, totalWidth int) (left, right bool) {
	left, right = true, true
	for _, p := range matches {
		start, end := p.cellBounds(totalWidth)
		if start == end {
			continue
		}
		if start == 0 {
			left = false
		}
		if end == totalWidth {
			right = false
		}
	}
	return left, right
}

func renderOverlappingCells(matches []placedEvent, row, totalWidth int, background string) string {
	if len(matches) == 0 {
		return background
	}

	sort.Slice(matches, func(a, b int) bool {
		return matches[a].subCol < matches[b].subCol
	})

	var b strings.Builder
	offset := 0
	for _, p := range matches {
		start, end := p.cellBounds(totalWidth)
		if start == end {
			continue
		}
		b.WriteString(ansi.Cut(background, offset, start))
		b.WriteString(renderTimeCellContent(p, row, end-start))
		offset = end
	}
	b.WriteString(ansi.Cut(background, offset, totalWidth))
	return b.String()
}

func renderTimeLabel(row, lph int, isNowRow bool, nowTimeLabel string) string {
	if isNowRow {
		s := lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true)
		return s.Render(fmt.Sprintf("  %s", nowTimeLabel)) + " "
	}
	if row%lph == 0 {
		s := lipgloss.NewStyle().Faint(true)
		return s.Render(fmt.Sprintf("  %02d:00", row/lph)) + " "
	}
	return strings.Repeat(" ", timeLabelWidth)
}

func renderEventPill(ev CalendarEvent, cellW int, faint bool) string {
	text := truncateTo(" "+ev.Title, cellW)

	bg := ActiveTheme().Muted
	if ev.Color != "" {
		bg = lipgloss.Color(ev.Color)
	}
	if faint {
		bg = oklch.Dim(bg, 0.78)
	}
	fg := oklch.ContrastingFg(bg)
	return lipgloss.NewStyle().Background(bg).Foreground(fg).
		Width(cellW).Render(text)
}
