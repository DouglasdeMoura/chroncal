package tui

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/icaltransfer"
)

// A close of the transfer dialog does not stop the write of an import or an
// export. The gate stays closed until the write ends, and the status line
// then shows the result.
func TestTransferWriteKeepsTheGateAfterAClose(t *testing.T) {
	imported := calendarImportFinishedMsg{Generation: 3, CalendarID: 1}
	cases := []struct {
		name, want string
		request    tea.Msg
		done       tea.Msg
	}{
		{"import", "Imported 0 item(s)", CalendarImportRequestedMsg{Generation: 3}, imported},
		{"import failed", "iCal import failed: disk full", CalendarImportRequestedMsg{Generation: 3},
			calendarImportFinishedMsg{Generation: 3, Err: errors.New("disk full")}},
		{"export", "Exported 2 events", CalendarExportWriteRequestedMsg{Generation: 3},
			calendarExportFinishedMsg{Generation: 3, Summary: icaltransfer.ExportSummary{Events: 2}, Path: "a.ics"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := syncGateModel()
				m.calendarManager = m.calendarManager.OpenImport(3)
				m.calendarManagerOpen = true
				m.calendarTransferGeneration = 3
				next, _ := m.Update(tc.request)
				next, _ = next.(Model).Update(CalendarTransferClosedMsg{})
				m = next.(Model)
				if _, open := m.calendarManager.Transfer(); open || !m.syncing || m.syncStatus == "" {
					t.Fatalf("dialog open=%v syncing=%v status=%q, want a closed dialog and a closed gate", open, m.syncing, m.syncStatus)
				}

				// A new dialog must not get the result of the old one.
				next, _ = m.Update(CalendarManagerRequestedMsg{Target: CalendarManagerTargetImport})
				next, _ = next.(Model).Update(tc.done)
				m = next.(Model)
				transfer, open := m.calendarManager.Transfer()
				if !open || transfer.errText != "" || !m.calendarManagerOpen {
					t.Fatalf("the result changed the new dialog: open=%v", open)
				}
				if m.syncing || !strings.Contains(m.syncStatus, tc.want) {
					t.Fatalf("syncing=%v status=%q, want the result %q", m.syncing, m.syncStatus, tc.want)
				}
			})
		})
	}
}

// movingModel returns a model whose calendar move writes now.
func movingModel(t *testing.T) Model {
	t.Helper()
	m := syncGateModel()
	openCalendarManagerForTest(&m, CalendarDialogParams{ID: 1, Name: "Local"})
	m.pending = pendingAction{kind: pendingActionCalendarMoveCollection, target: pendingTarget{move: &calendarMoveState{
		sourceID: 1, sourceName: "Local", account: m.accounts[8],
		collections: []account.DiscoveredCalendar{{Path: "/work/"}},
	}}}
	m.choiceOpen = true
	next, _ := m.Update(ChoiceDialogResultMsg{Choice: 0})
	m = next.(Model)
	if !m.syncing || !m.moveRunning() {
		t.Fatal("the move did not start")
	}
	return m
}

// Neither ctrl+c nor a close of the manager stops the write of a move. The
// gate stays closed until the write ends, and the upload then starts.
func TestMoveWriteKeepsTheGate(t *testing.T) {
	for name, leave := range map[string]tea.Msg{
		"ctrl+c":        tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl},
		"manager close": CalendarManagerClosedMsg{},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				next, _ := movingModel(t).Update(leave)
				m := next.(Model)
				if !m.syncing || !strings.HasPrefix(m.syncStatus, "Moving Local") {
					t.Fatalf("syncing=%v status=%q, want the running move", m.syncing, m.syncStatus)
				}
				asked := m.confirmOpen
				next, _ = m.Update(calendarMoveFinishedMsg{sourceID: 1, account: m.accounts[8]})
				m = next.(Model)
				if m.confirmOpen != asked || (asked && m.pending.kind != pendingActionQuit) {
					t.Fatal("the end of the move replaced the quit prompt")
				}
				if m.moveRunning() || !m.syncing || !strings.HasPrefix(m.syncStatus, "Uploading moved calendar to Work") {
					t.Fatalf("syncing=%v status=%q, want the upload", m.syncing, m.syncStatus)
				}
			})
		})
	}
}

// The end of a move closes the form of the moved calendar only when the form
// has no typed values. Each other screen of the manager stays.
func TestMoveEndKeepsTypedValues(t *testing.T) {
	typed := func(m *Model, field int) {
		m.calendarManager.calendarForm.form.FormTextField(field).SetValue("Typed")
	}
	cases := []struct {
		name  string
		setup func(*Model)
		open  bool
	}{
		{"untouched form of the calendar", func(*Model) {}, false},
		{"typed form of the calendar", func(m *Model) { typed(m, cdIdxName) }, true},
		{"form of another calendar", func(m *Model) {
			openCalendarManagerForTest(m, CalendarDialogParams{ID: 2, Name: "Home"})
			typed(m, cdIdxName)
		}, true},
		{"Add Account form", func(m *Model) {
			openAddAccountForTest(m)
			typed(m, calDAVIdxUsername)
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := movingModel(t)
				tc.setup(&m)
				next, _ := m.Update(calendarMoveFinishedMsg{sourceID: 1, account: m.accounts[8]})
				if got := next.(Model).calendarManagerOpen; got != tc.open {
					t.Fatalf("manager open = %v, want %v", got, tc.open)
				}
			})
		})
	}
}
