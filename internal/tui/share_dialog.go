package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/sharefreebusy"
)

// ShareExportRequestedMsg asks for a local share export.
// From and To hold the parsed range. Path is the .ics file path.
// WorkHours clamps free times to 09:00 to 17:00 local.
// Calendars is All or a comma name list.
type ShareExportRequestedMsg struct {
	From      time.Time
	To        time.Time
	Path      string
	WorkHours bool
	Calendars string
}

// ShareExportDoneMsg reports a share export result.
// Err is nil on success.
type ShareExportDoneMsg struct {
	Err  error
	Path string
}

// ShareDialogClosedMsg closes the share dialog.
type ShareDialogClosedMsg struct{}

// ShareAvailabilityMsg opens the share dialog.
type ShareAvailabilityMsg struct{}

// Form item indexes of the share dialog.
const (
	shareFromIdx = iota
	shareToIdx
	shareNoteIdx
	shareWorkIdx
	shareCalIdx
	sharePathIdx
)

// ShareDialogModel shows local share fields.
type ShareDialogModel struct {
	form Form
	// note shows the range limit under the range fields. It is empty
	// while the range fits the limit.
	note *StaticField
}

// NewShareDialogModel builds a local share dialog.
// Defaults hold today 09:00 to today 17:00 local.
func NewShareDialogModel(theme Theme) ShareDialogModel {
	now := time.Now()
	from := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, time.Local)
	to := time.Date(now.Year(), now.Month(), now.Day(), 17, 0, 0, 0, time.Local)

	fromField := NewTextField("From (RFC3339)")
	fromField.SetValue(from.Format(time.RFC3339))
	toField := NewTextField("To (RFC3339)")
	toField.SetValue(to.Format(time.RFC3339))
	calField := NewTextField("Calendars (All or name, name)")
	calField.SetValue("All")
	calField.SetCharLimit(0)
	pathField := NewTextField("File path (.ics)")
	pathField.SetCharLimit(0)
	workField := NewCheckboxField("Work hours", true)
	styles := DefaultFormStyles()
	note := NewStaticField("", func(s string) string { return styles.Note.Render(s) })

	form := NewForm("Export", styles, FormItem{Field: fromField}, FormItem{Field: toField}, FormItem{Field: note}, FormItem{Field: workField}, FormItem{Field: calField}, FormItem{Field: pathField})
	form.SetActionButton("Cancel", Button, func() tea.Msg { return ShareDialogClosedMsg{} })
	form.OnSubmit(func(f *Form) tea.Cmd {
		return func() tea.Msg {
			return ShareExportRequestedMsg{From: parseShareTime(stringFieldAt(f, shareFromIdx)), To: parseShareTime(stringFieldAt(f, shareToIdx)), WorkHours: boolFieldAt(f, shareWorkIdx), Calendars: strings.TrimSpace(stringFieldAt(f, shareCalIdx)), Path: strings.TrimSpace(stringFieldAt(f, sharePathIdx))}
		}
	})
	m := ShareDialogModel{form: form, note: note}
	m.refreshNote()
	return m
}

// refreshNote sets the range note from the From and To fields. The export
// keeps the first sharefreebusy.MaxRangeDays days of a longer range, so the
// note tells the user before the export. It is information, not an error.
func (m ShareDialogModel) refreshNote() {
	from := parseShareTime(stringFieldAt(&m.form, shareFromIdx))
	to := parseShareTime(stringFieldAt(&m.form, shareToIdx))
	m.note.SetValue(shareRangeNote(from, to))
}

// shareRangeNote returns the note for a range longer than the export
// limit. It returns empty for a range that fits, and for a range that
// does not parse. The note names the exact window that the export keeps.
func shareRangeNote(from, to time.Time) string {
	if from.IsZero() || to.IsZero() {
		return ""
	}
	start, end, capped := sharefreebusy.CapRange(from, to)
	if !capped {
		return ""
	}
	layout := "Jan 2 15:04"
	if start.Year() != end.Year() {
		layout = "Jan 2, 2006 15:04"
	}
	return fmt.Sprintf("Shares the first %d days (%s – %s)",
		sharefreebusy.MaxRangeDays, start.Format(layout), end.Format(layout))
}

func (m ShareDialogModel) SetSize(w, h int) ShareDialogModel {
	return m
}

// BoxSize returns the overlay box. The height holds the range note row,
// so the button row stays inside the box.
func (m ShareDialogModel) BoxSize() (int, int) {
	return 72, 15
}

func (m ShareDialogModel) Update(msg tea.Msg) (ShareDialogModel, tea.Cmd) {
	var cmd tea.Cmd
	m.form, cmd = m.form.Update(msg)
	m.refreshNote()
	return m, cmd
}

func (m ShareDialogModel) View() string {
	return "Share Availability\n\n" + m.form.View()
}

// stringFieldAt returns the text of a text field by index.
// It returns empty for a missing or non-text field.
func stringFieldAt(f *Form, idx int) string {
	if idx < 0 || idx >= len(f.items) {
		return ""
	}
	if tf, ok := f.items[idx].Field.(*TextField); ok {
		return tf.Value()
	}
	return ""
}

// boolFieldAt returns the checked state of a checkbox field.
func boolFieldAt(f *Form, idx int) bool {
	if idx < 0 || idx >= len(f.items) {
		return false
	}
	if cf, ok := f.items[idx].Field.(*CheckboxField); ok {
		return cf.Checked()
	}
	return false
}

// parseShareTime parses RFC3339 text. It returns zero on error.
func parseShareTime(field string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(field))
	if err != nil {
		return time.Time{}
	}
	return t
}

// ValidateShareExport checks From To and Path.
// It returns the first error text. Empty means valid.
func ValidateShareExport(from, to time.Time, path string) string {
	if from.IsZero() || to.IsZero() {
		return "Enter From and To as RFC3339 times"
	}
	if !to.After(from) {
		return "To must be after From"
	}
	if strings.TrimSpace(path) == "" {
		return "Enter a file path"
	}
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(path)), ".ics") {
		return "File path must end with .ics"
	}
	return ""
}

// FormatShareError holds an export error name.
func FormatShareError(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf("%v", err)
}
