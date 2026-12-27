package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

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

// shareDialogWidth is the largest width of the share dialog.
const shareDialogWidth = 72

// ShareDialogModel shows local share fields.
type ShareDialogModel struct {
	dialog Dialog
	help   help.Model
	form   Form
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

	fromField := NewTextField("2026-04-01T09:00:00Z")
	fromField.SetValue(from.Format(time.RFC3339))
	toField := NewTextField("2026-04-01T17:00:00Z")
	toField.SetValue(to.Format(time.RFC3339))
	calField := NewTextField("All, or names with commas between them")
	calField.SetValue("All")
	calField.SetCharLimit(0)
	pathField := NewTextField("availability.ics")
	pathField.SetCharLimit(0)
	workField := NewCheckboxField("", true)
	workField.SetContent("Only work hours, 09:00 to 17:00")
	fromField.SetValidate(func(v string) string {
		if parseShareTime(v).IsZero() {
			return shareTimeError
		}
		return ""
	})
	toField.SetValidate(func(v string) string {
		to := parseShareTime(v)
		if to.IsZero() {
			return shareTimeError
		}
		if !to.After(parseShareTime(fromField.Value())) {
			return "To must be after From"
		}
		return ""
	})
	pathField.SetValidate(sharePathError)
	styles := DefaultFormStyles()
	styles.LabelLayout = LabelInline
	styles.ShowFocusMarker = true
	note := NewStaticField("", func(s string) string { return styles.Note.Render(s) })

	form := NewForm("Export", styles,
		FormItem{Label: "From", Field: fromField},
		FormItem{Label: "To", Field: toField},
		FormItem{Field: note},
		FormItem{Field: workField, AlignToFieldColumn: true},
		FormItem{Label: "Calendars", Field: calField},
		FormItem{Label: "Save to", Field: pathField})
	form.OnCancel(func(*Form) tea.Cmd {
		return func() tea.Msg { return ShareDialogClosedMsg{} }
	})
	form.OnSubmit(func(f *Form) tea.Cmd {
		return func() tea.Msg {
			return ShareExportRequestedMsg{From: parseShareTime(stringFieldAt(f, shareFromIdx)), To: parseShareTime(stringFieldAt(f, shareToIdx)), WorkHours: boolFieldAt(f, shareWorkIdx), Calendars: strings.TrimSpace(stringFieldAt(f, shareCalIdx)), Path: strings.TrimSpace(stringFieldAt(f, sharePathIdx))}
		}
	})
	m := ShareDialogModel{
		dialog: NewDialog("Share Availability", DefaultDialogStyles()),
		form:   form,
		note:   note,
		help:   newThemedHelp(theme),
	}
	m.refreshNote()
	return m.SetSize(shareDialogWidth, 0)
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

// SetSize fits the dialog to a terminal of w columns.
func (m ShareDialogModel) SetSize(w, h int) ShareDialogModel {
	w = min(w, shareDialogWidth)
	m.dialog = m.dialog.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.dialog.SetWidth(w)
	m.form.SetWidth(m.dialog.ContentWidth())
	return m
}

// BoxSize returns the overlay box. The height follows the content, so the
// range note or an error row never pushes the button row out of the box.
func (m ShareDialogModel) BoxSize() (int, int) {
	return lipgloss.Size(m.View())
}

// WithFieldError shows text under one field and moves the focus to it. The
// host uses it for the checks that need more than the form values.
func (m ShareDialogModel) WithFieldError(field int, text string) (ShareDialogModel, tea.Cmd) {
	var cmd tea.Cmd
	m.form.SetError(field, text)
	m.form, cmd = m.form.focusIndex(field)
	return m, cmd
}

func (m ShareDialogModel) Update(msg tea.Msg) (ShareDialogModel, tea.Cmd) {
	if press, ok := msg.(tea.KeyPressMsg); ok &&
		key.Matches(press, key.NewBinding(key.WithKeys("esc"))) {
		return m, func() tea.Msg { return ShareDialogClosedMsg{} }
	}
	var cmd tea.Cmd
	m.form, cmd = m.form.Update(msg)
	m.refreshNote()
	return m, cmd
}

func (m ShareDialogModel) View() string {
	m.dialog.SetHelpFooter(m.help, []key.Binding{
		key.NewBinding(key.WithKeys("tab", "up", "down"), key.WithHelp("tab/↑↓", "navigate fields")),
		key.NewBinding(key.WithKeys("space"), key.WithHelp("space", "toggle")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "confirm")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	})
	return m.dialog.Box(m.form.View())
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

// shareTimeError is the error of a From or a To that does not parse.
const shareTimeError = "Enter a time such as 2026-04-22T09:00:00Z"

// sharePathError checks the form of the file path. It returns the error
// text, or empty for a valid path. The host checks the file system.
func sharePathError(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "Enter a file path"
	}
	if !strings.HasSuffix(strings.ToLower(path), ".ics") {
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
