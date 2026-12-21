package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/recurrence"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// The share export cuts a range of more than 31 days. The done message
// carries that fact, so the TUI can tell the user that the file is short.
func TestShareExportReportsCappedRange(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	m := Model{
		app:       &app.App{Recurrences: recurrence.NewService(db, q)},
		calendars: map[int64]CalendarInfo{1: {Name: "Personal"}},
	}
	from := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		to   time.Time
		want bool
	}{
		{"one day", from.AddDate(0, 0, 1), false},
		{"forty days", from.AddDate(0, 0, 40), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "share.ics")
			_, cmd := m.handleShareExport(ShareExportRequestedMsg{From: from, To: tc.to, Path: path, Calendars: "All"})
			if cmd == nil {
				t.Fatal("handleShareExport returned no command")
			}
			done, ok := cmd().(ShareExportDoneMsg)
			if !ok {
				t.Fatal("the export command did not return ShareExportDoneMsg")
			}
			if done.Err != nil {
				t.Fatalf("export error: %v", done.Err)
			}
			if done.Capped != tc.want {
				t.Fatalf("Capped = %v, want %v", done.Capped, tc.want)
			}
		})
	}
}

// A capped export shows a toast note, and the note expires. An export
// that is not capped, or that fails, shows no note.
func TestShareExportDoneShowsCappedNote(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		updated, cmd := Model{shareOpen: true}.Update(ShareExportDoneMsg{Path: "/tmp/share.ics", Capped: true})
		m := updated.(Model)
		if m.shareOpen {
			t.Error("the share dialog stayed open")
		}
		if m.toast.State() != ToastNotice || m.toast.View() == "" {
			t.Fatalf("toast state = %v, want ToastNotice", m.toast.State())
		}
		if !strings.Contains(m.toast.View(), shareCappedNote) {
			t.Fatalf("toast = %q, want %q", m.toast.View(), shareCappedNote)
		}
		if cmd == nil {
			t.Fatal("no toast dismiss command")
		}
		tick, ok := cmd().(toastTickMsg)
		if !ok {
			t.Fatal("the command did not return toastTickMsg")
		}
		updated, _ = m.Update(tick)
		if updated.(Model).toast.IsVisible() {
			t.Fatal("the note did not expire")
		}
	})

	updated, cmd := Model{shareOpen: true}.Update(ShareExportDoneMsg{Path: "/tmp/share.ics"})
	if updated.(Model).toast.IsVisible() || cmd != nil {
		t.Fatalf("not capped: toast = %v, cmd = %v", updated.(Model).toast.State(), cmd != nil)
	}

	updated, _ = Model{shareOpen: true}.Update(ShareExportDoneMsg{Err: errors.New("disk full"), Capped: true})
	m := updated.(Model)
	if m.toast.IsVisible() {
		t.Fatalf("failed export: toast = %v, want empty", m.toast.State())
	}
	if m.err == nil {
		t.Fatal("failed export: the error is not shown")
	}
}

// A capped export that ends during a sync keeps the sync line, and the
// note still shows. m.syncing also covers an import and a rename.
func TestShareExportCappedDuringSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const line = "Syncing Work…"
		m := Model{shareOpen: true, syncing: true, syncStatus: line}
		updated, _ := m.Update(ShareExportDoneMsg{Path: "/tmp/share.ics", Capped: true})
		m = updated.(Model)
		if m.syncStatus != line {
			t.Fatalf("syncStatus = %q, want %q", m.syncStatus, line)
		}
		if m.toast.State() != ToastNotice {
			t.Fatalf("toast state = %v, want ToastNotice", m.toast.State())
		}
	})
}

// The export runs in the background, so the user can open the palette
// before it ends. The palette must not take the done message.
func TestShareExportDonePassesOverlay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		updated, _ := Model{paletteOpen: true}.Update(ShareExportDoneMsg{Path: "/tmp/share.ics", Capped: true})
		if got := updated.(Model).toast.State(); got != ToastNotice {
			t.Fatalf("toast state = %v, want ToastNotice", got)
		}
	})
}
