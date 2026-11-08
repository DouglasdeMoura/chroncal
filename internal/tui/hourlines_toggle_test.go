package tui

import (
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/douglasdemoura/chroncal/internal/config"
)

func TestWeekGridHideHourLinesKeepsNowLine(t *testing.T) {
	now := hourLinesWeek.AddDate(0, 0, 3).Add(14*time.Hour + 5*time.Minute)
	opts := weekOpts(now, nil)
	opts.HideHourLines = true
	out := WeekGrid(opts)
	colWs := calcWeekColWidths(opts.Width, 7)

	hour := gridLine(t, out, "  09:00")
	for col := range 7 {
		if got, want := ansi.Strip(weekCell(hour, colWs, col)), strings.Repeat(" ", colWs[col]); got != want {
			t.Errorf("09:00 column %d = %q, want %q", col, got, want)
		}
	}
	nowLine := lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true).Render(strings.Repeat("─", colWs[3]))
	if cell := weekCell(gridLine(t, out, "  14:05"), colWs, 3); !strings.Contains(cell, nowLine) {
		t.Errorf("14:05 today = %q, want the now line", cell)
	}
}

func TestDayGridHideHourLinesKeepsNowLine(t *testing.T) {
	wed := hourLinesWeek.AddDate(0, 0, 3)
	opts := dayOpts(wed, wed.Add(14*time.Hour+5*time.Minute), nil)
	opts.HideHourLines = true
	w := opts.Width - timeLabelWidth - 2
	out := DayGrid(opts)

	if cell, _, _ := dayCell(gridLine(t, out, "  09:00"), w); ansi.Strip(cell) != strings.Repeat(" ", w) {
		t.Errorf("09:00 = %q, want a blank cell", ansi.Strip(cell))
	}
	nowLine := lipgloss.NewStyle().Foreground(ActiveTheme().Today).Bold(true).Render(strings.Repeat("─", w))
	if cell, _, _ := dayCell(gridLine(t, out, "  14:05"), w); !strings.Contains(cell, nowLine) {
		t.Errorf("14:05 = %q, want the now line", cell)
	}
}

func TestToggleHourLines_PersistsAndAppliesToWeekAndDay(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	m := NewModel(nil, "")
	if m.hideHourLines || m.week.hideHourLines || m.day.hideHourLines {
		t.Fatal("hour lines must show by default")
	}

	m = pressKey(t, m, "H")
	if !m.hideHourLines || !m.week.hideHourLines || !m.day.hideHourLines {
		t.Fatalf("H did not hide the hour lines: app=%v week=%v day=%v", m.hideHourLines, m.week.hideHourLines, m.day.hideHourLines)
	}
	if !config.LoadUIState().HideHourLines {
		t.Fatal("hide_hour_lines was not saved")
	}
	if reloaded := NewModel(nil, ""); !reloaded.hideHourLines || !reloaded.week.hideHourLines || !reloaded.day.hideHourLines {
		t.Fatal("a new model did not load the hidden hour lines")
	}

	m = pressKey(t, m, "H")
	if m.hideHourLines || m.week.hideHourLines || m.day.hideHourLines {
		t.Fatal("a second H did not show the hour lines again")
	}
	if config.LoadUIState().HideHourLines {
		t.Fatal("hide_hour_lines stayed saved")
	}
}

func TestPaletteHourLinesTitleFollowsState(t *testing.T) {
	for _, hide := range []bool{false, true} {
		want := "Hide Hour Lines"
		if hide {
			want = "Show Hour Lines"
		}
		cmd := paletteCommandByID(t, buildPaletteCommands(Model{keys: defaultAppKeys(), hideHourLines: hide}), "ui.hour_lines")
		if cmd.Title != want || cmd.Shortcut != "H" {
			t.Fatalf("hide=%v: palette command = %+v, want title %q and shortcut H", hide, cmd, want)
		}
		if _, ok := cmd.Action().(ToggleHourLinesMsg); !ok {
			t.Fatalf("action = %T, want ToggleHourLinesMsg", cmd.Action())
		}
	}
}

func TestHelpDialog_WindowsSectionDocumentsHourLines(t *testing.T) {
	if got := findHelpEntry(t, "Windows", "toggle hour lines"); got != "H" {
		t.Fatalf("hour-lines key = %q, want H", got)
	}
}

// With H on another action, the hour_lines action has no key. The help
// key then opens the help, the palette command still toggles the lines,
// and no shortcut shows for it.
func TestHourLinesWithoutKeyWhenOverrideTakesH(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	m := remappedKeysModel()
	if keys := m.keys.HourLines.Keys(); len(keys) != 0 {
		t.Fatalf("hour_lines keys = %v, want none", keys)
	}
	m = pressKey(t, m, "H")
	if m.hideHourLines {
		t.Fatal("H toggled the hour lines, want the help key")
	}
	cmd := paletteCommandByID(t, buildPaletteCommands(m), "ui.hour_lines")
	if cmd.Shortcut != "" {
		t.Errorf("palette shortcut = %q, want none", cmd.Shortcut)
	}
}

// With H on another action, the help dialog names no key for the hour
// lines. It shows "none" in the key column, so the row does not look
// broken.
func TestHelpDialogShowsNoneForHourLinesWithoutKey(t *testing.T) {
	m := NewHelpDialogModel(NewTheme(true)).SetKeys(newAppKeys(map[string][]string{"help": {"H"}}))
	for _, section := range m.sections() {
		for _, entry := range section.entries {
			if entry.desc == "toggle hour lines" {
				if entry.keys != "none" {
					t.Fatalf("hour lines key = %q, want none", entry.keys)
				}
				return
			}
		}
	}
	t.Fatal("no help entry for the hour lines")
}
