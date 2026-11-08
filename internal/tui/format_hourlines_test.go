package tui

import (
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/douglasdemoura/chroncal/internal/tui/oklch"
)

// hourLinesWeek is a Sunday. The tests render the week that starts on it.
var hourLinesWeek = time.Date(2026, 12, 6, 0, 0, 0, 0, time.Local)

// gridLine returns the raw line of a time grid whose time label starts
// with label, for example "  09:00".
func gridLine(t *testing.T, out, label string) string {
	t.Helper()
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(ansi.Strip(line), label) {
			return line
		}
	}
	t.Fatalf("no grid line has the label %q in:\n%s", label, ansi.Strip(out))
	return ""
}

// weekCell returns the raw cell of a day column in a line of the week grid.
func weekCell(line string, colWs []int, col int) string {
	start := timeLabelWidth + 1
	for i := range col {
		start += colWs[i] + 1
	}
	return ansi.Cut(line, start, start+colWs[col])
}

func weekOpts(now time.Time, events []CalendarEvent) WeekOptions {
	return WeekOptions{
		WeekStart:    hourLinesWeek,
		Events:       events,
		Today:        now,
		Width:        120,
		Height:       200,
		LinesPerHour: 2,
		Now:          now,
	}
}

func TestWeekGridDrawsHourLinesInEmptyCells(t *testing.T) {
	// The current time is in another week, so no now line shows.
	opts := weekOpts(hourLinesWeek.AddDate(0, 1, 0), nil)
	out := WeekGrid(opts)
	colWs := calcWeekColWidths(opts.Width, 7)

	hour := gridLine(t, out, "  09:00")
	for col := range 7 {
		got := ansi.Strip(weekCell(hour, colWs, col))
		if want := strings.Repeat("─", colWs[col]); got != want {
			t.Errorf("09:00 column %d = %q, want %q", col, got, want)
		}
	}

	// The row after an hour row is a half-hour row. It has no line.
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		if line != hour {
			continue
		}
		half := lines[i+1]
		for col := range 7 {
			got := ansi.Strip(weekCell(half, colWs, col))
			if want := strings.Repeat(" ", colWs[col]); got != want {
				t.Errorf("09:30 column %d = %q, want %q", col, got, want)
			}
		}
	}
}

func TestWeekGridKeepsHourLineBesideOverlappingEvents(t *testing.T) {
	wed := hourLinesWeek.AddDate(0, 0, 3)
	at := func(h, m int) time.Time { return wed.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	events := []CalendarEvent{
		{ID: 1, Title: "Long", Day: wed, StartTime: at(9, 0), EndTime: at(11, 0)},
		{ID: 2, Title: "Short", Day: wed, StartTime: at(9, 0), EndTime: at(9, 30)},
	}
	opts := weekOpts(hourLinesWeek.AddDate(0, 1, 0), events)
	out := WeekGrid(opts)
	colWs := calcWeekColWidths(opts.Width, 7)

	// At 10:00 the long event fills the left sub-column. The right
	// sub-column is empty, so it shows the hour line.
	w := colWs[3]
	longEnd := w/2 + min(1, w%2)
	got := ansi.Strip(weekCell(gridLine(t, out, "  10:00"), colWs, 3))
	want := strings.Repeat(" ", longEnd) + strings.Repeat("─", w-longEnd)
	if got != want {
		t.Errorf("10:00 Wednesday = %q, want %q", got, want)
	}
}

func TestWeekGridNowLineWinsOnTodayColumn(t *testing.T) {
	// 10:05 rounds to the 10:00 row, so the now row is also an hour row.
	now := hourLinesWeek.AddDate(0, 0, 3).Add(10*time.Hour + 5*time.Minute)
	opts := weekOpts(now, nil)
	out := WeekGrid(opts)
	colWs := calcWeekColWidths(opts.Width, 7)
	nowStyle := lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true)

	line := gridLine(t, out, "  10:05")
	for col := range 7 {
		cell := weekCell(line, colWs, col)
		nowLine := nowStyle.Render(strings.Repeat("─", colWs[col]))
		if got := ansi.Strip(cell); got != strings.Repeat("─", colWs[col]) {
			t.Errorf("column %d = %q, want a full line", col, got)
		}
		if isToday := col == 3; strings.Contains(cell, nowLine) != isToday {
			t.Errorf("column %d: now line = %v, want %v (cell %q)", col, !isToday, isToday, cell)
		}
	}
}

// weekBorder returns the border character left of a day column in a
// line of the week grid. Column 7 names the right border of the grid.
func weekBorder(line string, colWs []int, col int) string {
	pos := timeLabelWidth
	for i := range col {
		pos += colWs[i] + 1
	}
	return ansi.Strip(ansi.Cut(line, pos, pos+1))
}

func TestWeekGridNowJunctionsOnlyBesideEmptyEdges(t *testing.T) {
	wed := hourLinesWeek.AddDate(0, 0, 3)
	at := func(h, m int) time.Time { return wed.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	now := at(10, 5)
	tests := []struct {
		name        string
		events      []CalendarEvent
		left, right string
	}{
		{name: "empty cell", left: "├", right: "┤"},
		{
			name:   "event fills the cell",
			events: []CalendarEvent{{ID: 1, Title: "Full", Day: wed, StartTime: at(10, 0), EndTime: at(11, 0)}},
			left:   "│", right: "│",
		},
		{
			name: "event fills the left sub-column",
			events: []CalendarEvent{
				{ID: 1, Title: "Long", Day: wed, StartTime: at(9, 0), EndTime: at(11, 0)},
				{ID: 2, Title: "Short", Day: wed, StartTime: at(9, 0), EndTime: at(9, 30)},
			},
			left: "│", right: "┤",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := weekOpts(now, tt.events)
			colWs := calcWeekColWidths(opts.Width, 7)
			line := gridLine(t, WeekGrid(opts), "  10:05")
			if got := weekBorder(line, colWs, 3); got != tt.left {
				t.Errorf("left border = %q, want %q", got, tt.left)
			}
			if got := weekBorder(line, colWs, 4); got != tt.right {
				t.Errorf("right border = %q, want %q", got, tt.right)
			}
		})
	}
}

func TestWeekGridNowRowKeepsSelectionBorders(t *testing.T) {
	wed := hourLinesWeek.AddDate(0, 0, 3)
	now := wed.Add(10*time.Hour + 5*time.Minute)
	selColor := color.RGBA{R: 30, G: 200, B: 90, A: 255}
	selSep := lipgloss.NewStyle().Foreground(selColor).Bold(true).Faint(false).Render("│")
	tests := []struct {
		name     string
		selected time.Time
		// borders maps a border index to the want character. A selection
		// border must also carry the selection color.
		borders map[int]string
		selCols []int
	}{
		{name: "today selected", selected: wed, borders: map[int]string{3: "│", 4: "│"}, selCols: []int{3, 4}},
		{name: "day after today selected", selected: wed.AddDate(0, 0, 1), borders: map[int]string{3: "├", 4: "│", 5: "│"}, selCols: []int{4, 5}},
		{name: "day before today selected", selected: wed.AddDate(0, 0, -1), borders: map[int]string{2: "│", 3: "│", 4: "┤"}, selCols: []int{2, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := weekOpts(now, nil)
			opts.Selected = tt.selected
			opts.SelectedColor = selColor
			colWs := calcWeekColWidths(opts.Width, 7)
			line := gridLine(t, WeekGrid(opts), "  10:05")
			for col, want := range tt.borders {
				if got := weekBorder(line, colWs, col); got != want {
					t.Errorf("border %d = %q, want %q", col, got, want)
				}
			}
			for _, col := range tt.selCols {
				pos := timeLabelWidth
				for i := range col {
					pos += colWs[i] + 1
				}
				if raw := ansi.Cut(line, pos, pos+1); !strings.Contains(raw, selSep) {
					t.Errorf("border %d = %q, want the selection border %q", col, raw, selSep)
				}
			}
		})
	}
}

// The hour lines must stay visible but read weaker than the day borders,
// on each built-in theme in light and dark mode.
func TestHourLineContrastOnBuiltinThemes(t *testing.T) {
	for _, name := range BuiltinThemeNames() {
		for _, dark := range []bool{false, true} {
			th, err := LoadBuiltinTheme(name, dark)
			if err != nil {
				t.Fatal(err)
			}
			got := oklch.ContrastRatio(hourLineColor(th), th.Surface)
			if got < 1.6 || got > 2.0 {
				t.Errorf("%s dark=%v: hour line contrast %.2f:1, want 1.6-2.0:1", name, dark, got)
			}
			if dim := oklch.ContrastRatio(th.TextDim, th.Surface); got >= dim {
				t.Errorf("%s dark=%v: hour line contrast %.2f:1 is not below the dim text %.2f:1", name, dark, got, dim)
			}
		}
	}
}

// A faint attribute on the hour line dims it a second time, by an amount
// that each terminal picks. The color alone sets its contrast.
func TestWeekGridHourLineIsNotFaint(t *testing.T) {
	opts := weekOpts(hourLinesWeek.AddDate(0, 1, 0), nil)
	colWs := calcWeekColWidths(opts.Width, 7)
	cell := weekCell(gridLine(t, WeekGrid(opts), "  09:00"), colWs, 0)
	want := lipgloss.NewStyle().Foreground(hourLineColor(ActiveTheme())).Render(strings.Repeat("─", colWs[0]))
	if !strings.Contains(cell, want) {
		t.Errorf("09:00 cell = %q, want %q", cell, want)
	}
}

func dayOpts(day, now time.Time, events []CalendarEvent) DayOptions {
	return DayOptions{Day: day, Events: events, Today: now, Width: 60, Height: 200, LinesPerHour: 2, Now: now}
}

// dayCell returns the raw cell of a line of the day grid and the two
// border characters beside it.
func dayCell(line string, width int) (cell, left, right string) {
	start := timeLabelWidth + 1
	return ansi.Cut(line, start, start+width),
		ansi.Strip(ansi.Cut(line, start-1, start)),
		ansi.Strip(ansi.Cut(line, start+width, start+width+1))
}

func TestDayGridHourLines(t *testing.T) {
	wed := hourLinesWeek.AddDate(0, 0, 3)
	at := func(h, m int) time.Time { return wed.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	events := []CalendarEvent{
		{ID: 1, Title: "Long", Day: wed, StartTime: at(9, 0), EndTime: at(11, 0)},
		{ID: 2, Title: "Short", Day: wed, StartTime: at(9, 0), EndTime: at(9, 30)},
	}
	opts := dayOpts(wed, at(14, 5), events)
	w := opts.Width - timeLabelWidth - 2
	out := DayGrid(opts)

	cell, _, _ := dayCell(gridLine(t, out, "  08:00"), w)
	if got, want := ansi.Strip(cell), strings.Repeat("─", w); got != want {
		t.Errorf("08:00 = %q, want %q", got, want)
	}

	longEnd := w/2 + min(1, w%2)
	cell, _, _ = dayCell(gridLine(t, out, "  10:00"), w)
	if got, want := ansi.Strip(cell), strings.Repeat(" ", longEnd)+strings.Repeat("─", w-longEnd); got != want {
		t.Errorf("10:00 = %q, want %q", got, want)
	}

	nowLine := lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true).Render(strings.Repeat("─", w))
	cell, left, right := dayCell(gridLine(t, out, "  14:05"), w)
	if !strings.Contains(cell, nowLine) {
		t.Errorf("14:05 = %q, want the now line %q", cell, nowLine)
	}
	if left != "├" || right != "┤" {
		t.Errorf("14:05 borders = %q %q, want ├ ┤", left, right)
	}
}

func TestDayGridNowJunctionsOnlyBesideEmptyEdges(t *testing.T) {
	wed := hourLinesWeek.AddDate(0, 0, 3)
	at := func(h, m int) time.Time { return wed.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	events := []CalendarEvent{{ID: 1, Title: "Full", Day: wed, StartTime: at(10, 0), EndTime: at(11, 0)}}
	opts := dayOpts(wed, at(10, 5), events)
	w := opts.Width - timeLabelWidth - 2
	_, left, right := dayCell(gridLine(t, DayGrid(opts), "  10:05"), w)
	if left != "│" || right != "│" {
		t.Errorf("10:05 borders = %q %q, want │ │", left, right)
	}
}

func TestRenderHLineMatchesRender(t *testing.T) {
	styles := []lipgloss.Style{
		lipgloss.NewStyle(),
		lipgloss.NewStyle().Faint(true),
		lipgloss.NewStyle().Foreground(color.RGBA{R: 90, G: 90, B: 90, A: 255}),
		lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true),
	}
	for i, st := range styles {
		for _, n := range []int{1, 7, 190} {
			if got, want := renderHLine(st, n), st.Render(strings.Repeat("─", n)); got != want {
				t.Errorf("style %d, n=%d: renderHLine = %q, want %q", i, n, got, want)
			}
		}
	}
	if got := renderHLine(lipgloss.NewStyle(), 0); got != "" {
		t.Errorf("n=0: renderHLine = %q, want empty", got)
	}
}

// The memo of hourLineColor must follow a change of theme.
func TestHourLineColorFollowsTheme(t *testing.T) {
	light, err := LoadBuiltinTheme(DefaultThemeName, false)
	if err != nil {
		t.Fatal(err)
	}
	dark, err := LoadBuiltinTheme(DefaultThemeName, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range []Theme{light, dark, light} {
		if got, want := keyOf(hourLineColor(th)), keyOf(mixHourLineColor(th)); got != want {
			t.Errorf("hourLineColor = %v, want %v", got, want)
		}
	}
}

// benchGridNow is a fixed time for the grid benchmarks. The benchmarks
// render a week and a day with no events at 200x60, the size of a large
// terminal.
var benchGridNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)

func BenchmarkWeekGridHourLines(b *testing.B) {
	opts := WeekOptions{
		WeekStart:     hourLinesWeek,
		Today:         benchGridNow,
		Selected:      benchGridNow,
		Width:         200,
		Height:        60,
		SelectedColor: color.RGBA{200, 50, 50, 255},
		LinesPerHour:  2,
		Now:           benchGridNow,
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = WeekGrid(opts)
	}
}

func BenchmarkDayGridHourLines(b *testing.B) {
	opts := DayOptions{Day: benchGridNow, Today: benchGridNow, Width: 200, Height: 60, LinesPerHour: 2, Now: benchGridNow}
	b.ReportAllocs()
	for b.Loop() {
		_ = DayGrid(opts)
	}
}

// The rule under the all-day rows already marks midnight. An hour line
// at 00:00 would draw a second rule right under it.
func TestGridsDrawNoHourLineAtMidnight(t *testing.T) {
	opts := weekOpts(hourLinesWeek.AddDate(0, 1, 0), nil)
	colWs := calcWeekColWidths(opts.Width, 7)
	line := gridLine(t, WeekGrid(opts), "  00:00")
	for col := range 7 {
		if got, want := ansi.Strip(weekCell(line, colWs, col)), strings.Repeat(" ", colWs[col]); got != want {
			t.Errorf("week 00:00 column %d = %q, want %q", col, got, want)
		}
	}

	day := dayOpts(hourLinesWeek, hourLinesWeek.AddDate(0, 1, 0), nil)
	w := day.Width - timeLabelWidth - 2
	if cell, _, _ := dayCell(gridLine(t, DayGrid(day), "  00:00"), w); ansi.Strip(cell) != strings.Repeat(" ", w) {
		t.Errorf("day 00:00 = %q, want a blank cell", ansi.Strip(cell))
	}
}

// Below 256 colors, the mixed gray of the hour line can map to the
// background (16 colors), or lose its color and draw at full strength
// (NO_COLOR). The line then uses the faint attribute of the day borders.
func TestHourLineFallsBackToFaintBelow256Colors(t *testing.T) {
	t.Cleanup(func() { SetActiveColorProfile(colorprofile.Unknown) })
	opts := weekOpts(hourLinesWeek.AddDate(0, 1, 0), nil)
	colWs := calcWeekColWidths(opts.Width, 7)
	line := strings.Repeat("─", colWs[0])
	faint := lipgloss.NewStyle().Faint(true).Render(line)
	mixed := lipgloss.NewStyle().Foreground(hourLineColor(ActiveTheme())).Render(line)

	for _, c := range []struct {
		profile colorprofile.Profile
		want    string
	}{
		{colorprofile.ASCII, faint},
		{colorprofile.ANSI, faint},
		{colorprofile.ANSI256, mixed},
		{colorprofile.TrueColor, mixed},
		{colorprofile.Unknown, mixed},
	} {
		SetActiveColorProfile(c.profile)
		cell := weekCell(gridLine(t, WeekGrid(opts), "  09:00"), colWs, 0)
		if !strings.Contains(cell, c.want) {
			t.Errorf("%v: week 09:00 cell = %q, want %q", c.profile, cell, c.want)
		}
		day := dayOpts(hourLinesWeek, hourLinesWeek.AddDate(0, 1, 0), nil)
		w := day.Width - timeLabelWidth - 2
		dcell, _, _ := dayCell(gridLine(t, DayGrid(day), "  09:00"), w)
		want := strings.Replace(c.want, line, strings.Repeat("─", w), 1)
		if !strings.Contains(dcell, want) {
			t.Errorf("%v: day 09:00 cell = %q, want %q", c.profile, dcell, want)
		}
	}
}

func TestModelRecordsTheColorProfile(t *testing.T) {
	t.Cleanup(func() { SetActiveColorProfile(colorprofile.Unknown) })
	m := NewModel(nil, "")
	if _, cmd := m.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI}); cmd != nil {
		t.Errorf("ColorProfileMsg gave a command")
	}
	if got := ActiveColorProfile(); got != colorprofile.ANSI {
		t.Errorf("ActiveColorProfile() = %v, want ANSI", got)
	}
}

// After a scroll, the first visible row sits right under the rule of the
// all-day rows. A full-hour row there draws no hour line either.
func TestGridsDrawNoHourLineOnFirstVisibleRow(t *testing.T) {
	opts := weekOpts(hourLinesWeek.AddDate(0, 1, 0), nil)
	opts.Height = 30
	opts.ScrollOffset = 4 * opts.LinesPerHour
	colWs := calcWeekColWidths(opts.Width, 7)
	out := WeekGrid(opts)
	first := gridLine(t, out, "  04:00")
	for col := range 7 {
		if got, want := ansi.Strip(weekCell(first, colWs, col)), strings.Repeat(" ", colWs[col]); got != want {
			t.Errorf("week 04:00 column %d = %q, want %q", col, got, want)
		}
	}
	if got := ansi.Strip(weekCell(gridLine(t, out, "  05:00"), colWs, 0)); got != strings.Repeat("─", colWs[0]) {
		t.Errorf("week 05:00 = %q, want the hour line", got)
	}

	day := dayOpts(hourLinesWeek, hourLinesWeek.AddDate(0, 1, 0), nil)
	day.Height = 30
	day.ScrollOffset = 4 * day.LinesPerHour
	w := day.Width - timeLabelWidth - 2
	dout := DayGrid(day)
	if cell, _, _ := dayCell(gridLine(t, dout, "  04:00"), w); ansi.Strip(cell) != strings.Repeat(" ", w) {
		t.Errorf("day 04:00 = %q, want a blank cell", ansi.Strip(cell))
	}
	if cell, _, _ := dayCell(gridLine(t, dout, "  05:00"), w); ansi.Strip(cell) != strings.Repeat("─", w) {
		t.Errorf("day 05:00 = %q, want the hour line", ansi.Strip(cell))
	}
}
