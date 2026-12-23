package tui

import (
	"image/color"
	"strings"
	"testing"
	"time"

	lipgloss "charm.land/lipgloss/v2"
)

func dimTestColor() color.Color { return lipgloss.Color("240") }

func TestTimeRangeFieldTimezoneLabel(t *testing.T) {
	f := NewTimeRangeField(dimTestColor())
	f.SetStartValue("09:00")
	f.SetEndValue("10:00")
	f.SetTimezoneLabel("America/Sao_Paulo")
	out := stripANSI(f.View())
	if !strings.Contains(out, "America/Sao_Paulo") {
		t.Fatalf("View missing timezone label:\n%s", out)
	}
	if !strings.Contains(out, "09:00") || !strings.Contains(out, "10:00") {
		t.Fatalf("View missing times:\n%s", out)
	}
	// Clearing the label hides the suffix again.
	f.SetTimezoneLabel("")
	if out := stripANSI(f.View()); strings.Contains(out, "America/Sao_Paulo") {
		t.Fatalf("View still shows label after clear:\n%s", out)
	}
}

func TestTimeRangeFieldNoLabel(t *testing.T) {
	f := NewTimeRangeField(dimTestColor())
	f.SetStartValue("09:00")
	f.SetEndValue("10:00")
	out := stripANSI(f.View())
	if strings.Contains(out, "(") {
		t.Fatalf("View should not show paren label when empty:\n%s", out)
	}
}

// TestEventFormTimezonePickRenamesTimeLabel checks that a pick in the
// timezone picker also changes the zone name after the times.
func TestEventFormTimezonePickRenamesTimeLabel(t *testing.T) {
	day := time.Date(2026, 4, 10, 0, 0, 0, 0, time.Local)
	m, _ := NewEventFormModel(day, map[int64]CalendarInfo{1: {Name: "Work"}}, ActiveTheme())
	m.timezonePicker = NewTimezonePickerModel("UTC", m.theme)
	m.timezonePicker.selected = "Europe/Berlin"
	m.timezonePicker.done = true
	m.timezonePickerOpen = true
	m, _ = m.updateTimezonePicker(nil)
	if out := stripANSI(m.timeField.View()); !strings.Contains(out, "(Europe/Berlin)") {
		t.Fatalf("time label after pick:\n%s", out)
	}
}

// TestTimeRangeFieldLabelDropsEscapes checks that a zone name from a
// server or a file writes no escape code to the terminal.
func TestTimeRangeFieldLabelDropsEscapes(t *testing.T) {
	f := NewTimeRangeField(dimTestColor())
	f.SetTimezoneLabel("Evil\x1b]0;title\x07Zone")
	if strings.Contains(f.View(), "\x1b]0;") {
		t.Fatalf("label writes an escape code")
	}
}
