package tui

import (
	"errors"
	"path/filepath"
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

// A capped export shows a status note, and the note expires. An export
// that is not capped, or that fails, shows no note.
func TestShareExportDoneShowsCappedStatus(t *testing.T) {
	const note = "Range capped to 31 days"

	synctest.Test(t, func(t *testing.T) {
		updated, cmd := Model{shareOpen: true}.Update(ShareExportDoneMsg{Path: "/tmp/share.ics", Capped: true})
		m := updated.(Model)
		if m.shareOpen {
			t.Error("the share dialog stayed open")
		}
		if m.syncStatus != note {
			t.Fatalf("syncStatus = %q, want %q", m.syncStatus, note)
		}
		if cmd == nil {
			t.Fatal("no status-expiry command")
		}
		expired, ok := cmd().(syncStatusExpiredMsg)
		if !ok {
			t.Fatal("the command did not return syncStatusExpiredMsg")
		}
		updated, _ = m.Update(expired)
		if got := updated.(Model).syncStatus; got != "" {
			t.Fatalf("syncStatus after expiry = %q, want empty", got)
		}
	})

	updated, cmd := Model{shareOpen: true}.Update(ShareExportDoneMsg{Path: "/tmp/share.ics"})
	if got := updated.(Model).syncStatus; got != "" || cmd != nil {
		t.Fatalf("not capped: syncStatus = %q, cmd = %v", got, cmd != nil)
	}

	updated, _ = Model{shareOpen: true}.Update(ShareExportDoneMsg{Err: errors.New("disk full"), Capped: true})
	m := updated.(Model)
	if m.syncStatus != "" {
		t.Fatalf("failed export: syncStatus = %q, want empty", m.syncStatus)
	}
	if m.err == nil {
		t.Fatal("failed export: the error is not shown")
	}
}

// A capped export that ends during a sync keeps the sync line. The note
// must not hide the calendar that the sync works on.
func TestShareExportCappedKeepsSyncLine(t *testing.T) {
	const line = "Syncing Work…"
	m := Model{shareOpen: true, syncing: true, syncStatus: line}
	updated, _ := m.Update(ShareExportDoneMsg{Path: "/tmp/share.ics", Capped: true})
	if got := updated.(Model).syncStatus; got != line {
		t.Fatalf("syncStatus = %q, want %q", got, line)
	}
}
