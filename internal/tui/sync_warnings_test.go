package tui

import (
	"github.com/douglasdemoura/chroncal/internal/config"
	syncpkg "github.com/douglasdemoura/chroncal/internal/sync"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// The TUI's sync completion line is the only sync surface the user sees. A
// pull that fabricated values (import warnings on the SyncResult) must be
// counted there. Silence would leave the fabrication invisible until it is
// pushed back over the server's correct value.
func TestSyncSummaryCountsImportWarnings(t *testing.T) {
	t.Parallel()

	if got := syncSummary("Work", syncTotals{pulled: 3, warnings: 2}); !strings.Contains(got, "2 import warnings") {
		t.Errorf("syncSummary with 2 warnings = %q, want it to count them", got)
	}
	if got := syncSummary("Work", syncTotals{pulled: 3, warnings: 1}); !strings.Contains(got, "1 import warning") || strings.Contains(got, "warnings") {
		t.Errorf("syncSummary with 1 warning = %q, want singular count", got)
	}
	if got := syncSummary("Work", syncTotals{pulled: 3}); strings.Contains(got, "import warning") {
		t.Errorf("syncSummary with no warnings = %q, want no warning segment", got)
	}
}

func TestSyncSummaryCountsAutoResolved(t *testing.T) {
	t.Parallel()

	if got := syncSummary("Work", syncTotals{autoResolved: 2}); !strings.Contains(got, "2 auto-resolved") {
		t.Errorf("syncSummary with 2 auto-resolved = %q", got)
	}
	if got := syncSummary("Work", syncTotals{pulled: 3}); strings.Contains(got, "auto-resolved") {
		t.Errorf("syncSummary with none auto-resolved = %q", got)
	}
}

// The account-link pulls (first import after discovery, and the manage-
// calendars reconcile) run the same first sync as every other TUI path.
// Import warnings collected on their SyncResults must reach the status line
// count like syncSummary does. They must not be dropped in silence.
func TestAccountImportFinishedStatusCountsImportWarnings(t *testing.T) {
	// NOT t.Parallel(): NewModel writes the package-global theme via
	// SetActiveTheme, so tests that construct a Model must not run
	// concurrently — same convention as every other NewModel test here.
	m := NewModel(nil, "")
	updated, _ := m.Update(accountImportFinishedMsg{created: 2, synced: 2, warnings: 3})
	m = updated.(Model)
	if !strings.Contains(m.syncStatus, "3 import warnings") {
		t.Errorf("account import status = %q, want the 3 import warnings counted", m.syncStatus)
	}

	// A partial first sync still surfaces the warnings the successful pulls
	// collected.
	m = NewModel(nil, "")
	updated, _ = m.Update(accountImportFinishedMsg{created: 2, synced: 1, syncErr: os.ErrDeadlineExceeded, warnings: 1})
	m = updated.(Model)
	if !strings.Contains(m.syncStatus, "1 import warning") || strings.Contains(m.syncStatus, "warnings") {
		t.Errorf("partial account import status = %q, want the single warning counted", m.syncStatus)
	}
}

func TestAccountSelectionFinishedStatusCountsImportWarnings(t *testing.T) {
	// NOT t.Parallel(): NewModel writes the package-global theme via
	// SetActiveTheme, so tests that construct a Model must not run
	// concurrently — same convention as every other NewModel test here.
	m := NewModel(nil, "")
	updated, _ := m.Update(accountSelectionFinishedMsg{created: 1, synced: 1, warnings: 2})
	m = updated.(Model)
	if !strings.Contains(m.syncStatus, "2 import warnings") {
		t.Errorf("account selection status = %q, want the 2 import warnings counted", m.syncStatus)
	}
}

// The TUI sync engine's logger must never write to stderr (Bubble Tea owns
// the terminal). A discard of it loses logImportWarnings' detail. Per the
// repo's log contract the durable copy goes to the state-dir log file,
// same as the purge loop. The engine uses the memoized
// config.SharedStateDirLogger. The unmemoized constructor is asserted here
// so the fresh XDG_STATE_HOME takes effect.
func TestStateDirSyncLoggerWritesToLogFile(t *testing.T) {
	stateHome := t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)

	logger := config.StateDirLogger()
	logger.Warn("import warning", "path", "/cal/warned.ics", "warning", "malformed DTEND")

	data, err := os.ReadFile(filepath.Join(stateHome, "chroncal", "chroncal.log"))
	if err != nil {
		t.Fatalf("read state-dir log: %v", err)
	}
	if !strings.Contains(string(data), "malformed DTEND") {
		t.Errorf("state-dir log missing the import warning; log:\n%s", data)
	}
}

// TestSyncSummaryNamesEditsThatWaitForAPendingDelete checks the status of a
// push that held back an edit, because a pending delete of its UID waits.
// The status must name it, and the opportunistic push must not drop the
// result as quiet.
func TestSyncSummaryNamesEditsThatWaitForAPendingDelete(t *testing.T) {
	t.Parallel()

	if got := syncSummary("Work", syncTotals{skippedPendingDeletes: 1}); !strings.Contains(got, "1 edit waits for a pending delete") {
		t.Errorf("syncSummary with 1 held edit = %q", got)
	}
	if got := syncSummary("Work", syncTotals{skippedPendingDeletes: 2}); !strings.Contains(got, "2 edits wait for a pending delete") {
		t.Errorf("syncSummary with 2 held edits = %q", got)
	}
	if quietPushResult(&syncpkg.SyncResult{SkippedPendingDeletes: 1}) {
		t.Error("a push that held back an edit counts as quiet")
	}
	if !quietPushResult(&syncpkg.SyncResult{}) {
		t.Error("an empty push does not count as quiet")
	}
}

// An edit of an invitation never goes to the server. The status must say so
// (issue #958).
func TestSyncSummaryNamesEditsThatAreNotSent(t *testing.T) {
	t.Parallel()

	if got := syncSummary("Work", syncTotals{notSent: 1}); !strings.Contains(got, "1 change not sent") || strings.Contains(got, "up to date") {
		t.Errorf("syncSummary with 1 edit not sent = %q", got)
	}
	if quietPushResult(&syncpkg.SyncResult{NotSent: []syncpkg.ImportWarning{{UID: "u"}}}) {
		t.Error("a push that sent nothing for a rule counts as quiet")
	}
}

// TestNotSentWaitsForTheRunningSync ends an opportunistic push during a sync.
// The status line names the edit after the sync, beside the sync result.
func TestNotSentWaitsForTheRunningSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewModel(nil, "")
		m.syncing = true
		m.syncStatus = "Syncing Work…"
		updated, cmd := m.Update(opportunisticPushFinishedMsg{summary: "Synced Work · 1 change not sent", notSent: 1})
		m = updated.(Model)
		if cmd == nil || m.syncStatus != "Syncing Work…" {
			t.Fatalf("status = %q, cmd = %v; want the message held", m.syncStatus, cmd)
		}
		held := cmd()
		m.syncing = false
		m.syncStatus = "Synced Work · pulled 2"
		updated, _ = m.Update(held)
		m = updated.(Model)
		if !strings.Contains(m.syncStatus, "pulled 2") || !strings.Contains(m.syncStatus, "1 change not sent") {
			t.Errorf("status = %q, want both results", m.syncStatus)
		}
	})
}

// TestAccountImportStatusNamesNotSentEdits checks the first sync of an
// account link.
func TestAccountImportStatusNamesNotSentEdits(t *testing.T) {
	m := NewModel(nil, "")
	m.calendars = map[int64]CalendarInfo{}
	updated, _ := m.Update(accountImportFinishedMsg{synced: 1, notSent: 2})
	if got := updated.(Model).syncStatus; !strings.Contains(got, "2 changes not sent") {
		t.Errorf("status = %q, want the edits that are not sent", got)
	}
}
