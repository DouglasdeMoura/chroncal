package tui

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/recurrence"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// openShareModel returns a model with the share dialog open and path in the
// path field.
func openShareModel(t *testing.T, path string) Model {
	t.Helper()
	db, q := testutil.NewTestDB(t)
	m := NewModel(nil, "")
	m.app = &app.App{Recurrences: recurrence.NewService(db, q)}
	m.calendars = map[int64]CalendarInfo{1: {Name: "Personal"}}
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 28})
	m = updateModel(t, m, ShareAvailabilityMsg{})
	m.shareDialog.form.FormTextField(shareFromIdx).SetValue("2026-04-01T09:00:00Z")
	m.shareDialog.form.FormTextField(shareToIdx).SetValue("2026-04-01T17:00:00Z")
	m.shareDialog.form.FormTextField(sharePathIdx).SetValue(path)
	return m
}

// pressExport presses the Export button and returns the command that waits
// after the host handled the request.
func pressExport(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	m.shareDialog.form, _ = m.shareDialog.form.focusIndex(m.shareDialog.form.submitIndex())
	next, cmd := m.Update(keyPressMsg("enter"))
	m = next.(Model)
	if cmd == nil {
		return m, nil
	}
	req, ok := cmd().(ShareExportRequestedMsg)
	if !ok {
		return m, nil
	}
	next, cmd = m.Update(req)
	return next.(Model), cmd
}

func screenRow(t *testing.T, m Model, text string) int {
	t.Helper()
	for i, line := range strings.Split(stripANSI(m.View().Content), "\n") {
		if strings.Contains(line, text) {
			return i
		}
	}
	t.Fatalf("the screen does not show %q:\n%s", text, stripANSI(m.View().Content))
	return -1
}

func TestShareDialogHasOneCancel(t *testing.T) {
	m := openShareModel(t, "")
	if got := strings.Count(stripANSI(m.View().Content), "Cancel"); got != 1 {
		t.Fatalf("Cancel buttons = %d, want 1", got)
	}
	m.shareDialog.form = m.shareDialog.form.FocusCancel()
	for _, k := range []string{"enter", "esc"} {
		_, cmd := m.Update(keyPressMsg(k))
		if cmd == nil {
			t.Fatalf("%s did nothing", k)
		}
		if closed := updateModel(t, m, cmd()); closed.shareOpen {
			t.Fatalf("%s did not close the dialog", k)
		}
	}
}

// Each error shows in the dialog, on the row below the field that causes it.
// The focus moves to that field, and the buttons stay visible.
func TestShareErrorsShowUnderTheField(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "folder.ics"), 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, value string
		field       int
		want        string
	}{
		{"From", "tomorrow", shareFromIdx, shareTimeError},
		{"To", "tomorrow", shareToIdx, shareTimeError},
		{"To before From", "2026-03-01T09:00:00Z", shareToIdx, "To must be after From"},
		{"calendar", "Missing", shareCalIdx, "No matching calendar"},
		{"no path", "", sharePathIdx, "Enter a file path"},
		{"suffix", "share.txt", sharePathIdx, "File path must end with .ics"},
		{"no folder", filepath.Join(dir, "none", "share.ics"), sharePathIdx, "The folder of this path does not exist"},
		{"path is a folder", filepath.Join(dir, "folder.ics"), sharePathIdx, "folder.ics is a folder"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := openShareModel(t, filepath.Join(dir, "share.ics"))
			m.shareDialog.form.FormTextField(tc.field).SetValue(tc.value)
			m, cmd := pressExport(t, m)
			_ = cmd // the cursor blink of the focused field
			if !m.shareOpen || m.err != nil {
				t.Fatalf("open=%v err=%v, want the open dialog and no main error", m.shareOpen, m.err)
			}
			form := m.shareDialog.form
			if form.error != tc.want || form.errorField != tc.field || form.focused != tc.field {
				t.Fatalf("error %q on field %d, focus %d; want %q on field %d",
					form.error, form.errorField, form.focused, tc.want, tc.field)
			}
			if screenRow(t, m, tc.want) >= screenRow(t, m, "Export") {
				t.Fatal("the error is not above the buttons")
			}
		})
	}
}

// The overwrite prompt is a confirm over the dialog. It focuses Cancel, and
// a cancel keeps the files and returns to the dialog with its values.
func TestShareOverwriteConfirm(t *testing.T) {
	for _, existing := range []string{"share.ics", "share.ics.txt"} {
		t.Run(existing, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "share.ics")
			old := filepath.Join(dir, existing)
			if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			content := func() string {
				b, err := os.ReadFile(old)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}

			m, _ := pressExport(t, openShareModel(t, path))
			if !m.confirmOpen || !m.shareOpen || m.pending.kind != pendingActionShareOverwrite {
				t.Fatalf("confirm=%v share=%v kind=%v", m.confirmOpen, m.shareOpen, m.pending.kind)
			}
			form := m.confirmDialog.form
			if form.focused != form.cancelIndex() || form.submitVariant != ButtonDanger {
				t.Fatal("the confirm must focus Cancel and use the danger variant")
			}
			screenRow(t, m, existing+"” already exists.")

			next, cmd := m.Update(keyPressMsg("enter"))
			m = updateModel(t, next.(Model), cmd())
			if m.confirmOpen || !m.shareOpen {
				t.Fatalf("after cancel: confirm=%v share=%v", m.confirmOpen, m.shareOpen)
			}
			if got := m.shareDialog.form.FormTextField(sharePathIdx).Value(); got != path {
				t.Fatalf("path = %q after cancel, want %q", got, path)
			}
			if content() != "old" {
				t.Fatal("the cancel replaced the file")
			}

			// A cancel arms nothing: the next Export asks again.
			m, _ = pressExport(t, m)
			if !m.confirmOpen {
				t.Fatal("the second Export did not ask")
			}
			next, cmd = m.Update(keyPressMsg("y"))
			next, cmd = next.(Model).Update(cmd())
			m = next.(Model)
			if m.shareOpen || cmd == nil {
				t.Fatal("the confirmed export did not start")
			}
			m = updateModel(t, m, cmd())
			if m.err != nil || content() == "old" {
				t.Fatalf("err=%v, content=%q; want a new file", m.err, content())
			}
		})
	}
}

// A failed write returns the user to the dialog, with the cause under the
// path. A dialog that the user opened in the meantime stays.
func TestShareWriteFailureReturnsToTheDialog(t *testing.T) {
	done := ShareExportDoneMsg{Path: "/x/share.ics", Err: &fs.PathError{Op: "open", Path: "/x/share.ics", Err: fs.ErrPermission}}
	m := openShareModel(t, "/x/share.ics")
	m.shareOpen = false
	failed := updateModel(t, m, done)
	if !failed.shareOpen || failed.err != nil {
		t.Fatalf("open=%v err=%v", failed.shareOpen, failed.err)
	}
	screenRow(t, failed, "Cannot write this file: permission denied")
	// The export writes a text file beside the .ics file. Its path is not in
	// the field, so the error names it.
	second := ShareExportDoneMsg{Path: "/x/share.ics", Err: &fs.PathError{Op: "open", Path: "/x/share.ics.txt", Err: fs.ErrPermission}}
	screenRow(t, updateModel(t, m, second), "Cannot write “share.ics.txt”: permission denied")
	if got := failed.shareDialog.form.FormTextField(sharePathIdx).Value(); got != "/x/share.ics" {
		t.Fatalf("path = %q", got)
	}

	// The user opened and closed another share dialog while the export ran.
	// Its path is not the path that failed, so the error does not go there.
	other := updateModel(t, m, ShareAvailabilityMsg{})
	other.shareDialog.form.FormTextField(sharePathIdx).SetValue("next.ics")
	other = updateModel(t, updateModel(t, other, ShareDialogClosedMsg{}), done)
	if other.shareOpen || other.err == nil {
		t.Fatalf("open=%v err=%v, want the error in the main view", other.shareOpen, other.err)
	}

	m.formOpen = true
	m.form, _ = NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), m.theme)
	if busy := updateModel(t, m, done); busy.shareOpen || busy.err == nil {
		t.Fatalf("open=%v err=%v, want the event form alone", busy.shareOpen, busy.err)
	}
}

// The end of an export must not close a share dialog that the user opened
// while the export ran.
func TestShareExportEndKeepsANewDialog(t *testing.T) {
	m := updateModel(t, openShareModel(t, "next.ics"), ShareExportDoneMsg{Path: "/x/share.ics"})
	if !m.shareOpen {
		t.Fatal("the end of the export closed the new dialog")
	}
}

// Each field has a label, the checkbox has a text, and the dialog has a
// border and a help line. The dialog fits a small terminal with the range
// note and an error on the screen.
func TestShareDialogLabelsAndFrame(t *testing.T) {
	m := openShareModel(t, "share.txt")
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	for _, want := range []string{"From", "To", "Only work hours, 09:00 to 17:00", "Calendars", "Save to", "esc cancel", "╭", "╰"} {
		screenRow(t, m, want)
	}

	m.shareDialog.form.FormTextField(shareToIdx).SetValue("2026-07-01T17:00:00Z")
	m, _ = pressExport(t, m)
	screenRow(t, m, "Shares the first 31 days")
	screenRow(t, m, "File path must end with .ics")
	if _, h := m.shareDialog.BoxSize(); h > 24 {
		t.Fatalf("height = %d, want at most 24", h)
	}

	m = updateModel(t, m, tea.WindowSizeMsg{Width: 60, Height: 24})
	if w, _ := m.shareDialog.BoxSize(); w > 60 {
		t.Fatalf("width = %d in a terminal of 60 columns", w)
	}
}
