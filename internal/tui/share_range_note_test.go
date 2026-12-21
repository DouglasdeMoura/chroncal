package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/recurrence"
	"github.com/douglasdemoura/chroncal/internal/sharefreebusy"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// shareNoteText returns the plain text of the range note of the dialog.
func shareNoteText(d ShareDialogModel) string {
	return d.form.FormStaticField(shareNoteIdx).Value()
}

// The note names the exact window that the export keeps. It shows only for
// a range longer than the limit, and the limit itself fits.
func TestShareRangeNote(t *testing.T) {
	from := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	limit := from.AddDate(0, 0, sharefreebusy.MaxRangeDays)
	cases := []struct {
		name     string
		from, to time.Time
		want     string
	}{
		{"one day", from, from.AddDate(0, 0, 1), ""},
		{"at the limit", from, limit, ""},
		{"one second past the limit", from, limit.Add(time.Second), "Shares the first 31 days (Dec 1, 2026 09:00 – Jan 1, 2027 09:00)"},
		{"same year", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), "Shares the first 31 days (Mar 1 00:00 – Apr 1 00:00)"},
		{"zone of the input", time.Date(2026, 3, 1, 9, 0, 0, 0, time.FixedZone("", -3*3600)), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), "Shares the first 31 days (Mar 1 09:00 – Apr 1 09:00)"},
		{"no From", time.Time{}, limit.AddDate(0, 1, 0), ""},
		{"To before From", limit, from, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shareRangeNote(tc.from, tc.to); got != tc.want {
				t.Fatalf("shareRangeNote = %q, want %q", got, tc.want)
			}
		})
	}
}

// The note follows the range fields while the user types. It shows when
// the range goes past the limit and goes away when the range fits again.
func TestShareDialogNoteFollowsRange(t *testing.T) {
	d := NewShareDialogModel(activeTheme)
	if got := shareNoteText(d); got != "" {
		t.Fatalf("default range: note = %q, want empty", got)
	}
	// From is focused. Its value lacks the zone, so it does not parse yet.
	d.form.FormTextField(shareFromIdx).SetValue("2026-12-01T09:00:00")
	d.form.FormTextField(shareToIdx).SetValue("2027-01-01T09:00:01Z")
	d, _ = d.Update(keyPressMsg("Z"))
	want := "Shares the first 31 days (Dec 1, 2026 09:00 – Jan 1, 2027 09:00)"
	if got := shareNoteText(d); got != want {
		t.Fatalf("long range: note = %q, want %q", got, want)
	}
	if !strings.Contains(d.View(), want) {
		t.Fatalf("the dialog does not show the note:\n%s", d.View())
	}
	// The overlay box clips the view. The note row must not push the
	// Export button out of the box.
	_, boxH := d.BoxSize()
	exportRow := -1
	for i, line := range strings.Split(d.View(), "\n") {
		if strings.Contains(line, "Export") {
			exportRow = i
			break
		}
	}
	if exportRow < 0 || exportRow >= boxH {
		t.Fatalf("Export row = %d, want a row inside the box height %d", exportRow, boxH)
	}
	d, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if got := shareNoteText(d); got != "" {
		t.Fatalf("after backspace: note = %q, want empty", got)
	}
}

// A successful export says so in the status line. It never touches the
// toast, so an undo toast stays. A running sync keeps its status line.
func TestShareExportDoneKeepsUndoToast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := Model{}
		m.toast.Deleted("Standup", false)
		updated, cmd := m.Update(ShareExportDoneMsg{Path: "/tmp/share.ics"})
		m = updated.(Model)
		if m.toast.State() != ToastDeletedUnsynced {
			t.Fatalf("toast state = %v, want the undo toast", m.toast.State())
		}
		if !strings.Contains(m.syncStatus, "share.ics") {
			t.Fatalf("syncStatus = %q, want the file name", m.syncStatus)
		}
		if cmd == nil {
			t.Fatal("no status expiry command")
		}
		updated, _ = m.Update(cmd())
		if got := updated.(Model).syncStatus; got != "" {
			t.Fatalf("syncStatus = %q after expiry, want empty", got)
		}
	})

	const line = "Syncing Work…"
	m := Model{syncing: true, syncStatus: line}
	updated, _ := m.Update(ShareExportDoneMsg{Path: "/tmp/share.ics"})
	if got := updated.(Model).syncStatus; got != line {
		t.Fatalf("syncStatus = %q, want %q", got, line)
	}
}

// The export runs in the background, so the user can open an overlay
// before it ends. The overlay must not take the done message, or the
// export error is lost.
func TestShareExportErrorPassesOverlay(t *testing.T) {
	updated, _ := Model{paletteOpen: true}.Update(ShareExportDoneMsg{Err: errors.New("disk full"), Path: "/tmp/share.ics"})
	m := updated.(Model)
	if m.err == nil || m.err.Error() != "disk full" {
		t.Fatalf("err = %v, want disk full", m.err)
	}
	if m.syncStatus != "" {
		t.Fatalf("syncStatus = %q, want empty on error", m.syncStatus)
	}
}

// The overwrite prompt is an error of the share dialog. A confirmed export
// that ends well must not leave it beside the success line.
func TestShareExportSuccessClearsOverwritePrompt(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	path := filepath.Join(t.TempDir(), "share.ics")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := Model{
		app:       &app.App{Recurrences: recurrence.NewService(db, q)},
		calendars: map[int64]CalendarInfo{1: {Name: "Personal"}},
		shareOpen: true,
	}
	from := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	req := ShareExportRequestedMsg{From: from, To: from.AddDate(0, 0, 1), Path: path, Calendars: "All"}
	updated, _ := m.Update(req)
	m = updated.(Model)
	if m.err == nil {
		t.Fatal("no overwrite prompt for an existing file")
	}
	updated, cmd := m.Update(req)
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("the confirmed export returned no command")
	}
	updated, _ = m.Update(cmd())
	m = updated.(Model)
	if m.err != nil {
		t.Fatalf("err = %v after a good export, want nil", m.err)
	}
}

// The success line names the file, not the full path. A long path in the
// status line pushes the undo toast out of the footer.
func TestShareExportSuccessNamesFile(t *testing.T) {
	path := "/home/user/Documents/shared/availability/2026-december-team.ics"
	updated, _ := Model{}.Update(ShareExportDoneMsg{Path: path})
	got := updated.(Model).syncStatus
	if got != "Exported availability to 2026-december-team.ics" {
		t.Fatalf("syncStatus = %q", got)
	}
}

// A failed export is an error of the share dialog too. A later export
// that ends well clears it.
func TestShareExportSuccessClearsEarlierExportError(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	m := Model{
		app:       &app.App{Recurrences: recurrence.NewService(db, q)},
		calendars: map[int64]CalendarInfo{1: {Name: "Personal"}},
	}
	path := filepath.Join(t.TempDir(), "share.ics")
	updated, _ := m.Update(ShareExportDoneMsg{Err: errors.New("disk full"), Path: path})
	m = updated.(Model)
	from := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	updated, cmd := m.Update(ShareExportRequestedMsg{From: from, To: from.AddDate(0, 0, 1), Path: path, Calendars: "All"})
	m = updated.(Model)
	if cmd == nil {
		t.Fatalf("the retry returned no command, err = %v", m.err)
	}
	updated, _ = m.Update(cmd())
	if err := updated.(Model).err; err != nil {
		t.Fatalf("err = %v after a good export, want nil", err)
	}
}
