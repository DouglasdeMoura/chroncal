package tui

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
)

func syncGateModel() Model {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal", AuthType: "oauth2"},
		8: {ID: 8, DisplayName: "Work", AuthType: "basic"},
	}
	m.calendars = map[int64]CalendarInfo{1: {Name: "Local"}}
	return m
}

func asksForQueuedSync(cmd tea.Cmd) bool {
	return emits(cmd, func(msg tea.Msg) bool {
		_, ok := msg.(queuedAccountSyncMsg)
		return ok
	})
}

// A re-authentication can end while a sync runs. Its account sync waits for
// the end of the running sync, so two syncs never run at the same time.
func TestReauthSyncWaitsForRunningSync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := syncGateModel()
		m.oauthPending = true
		m.syncing = true
		m, _ = m.beginCancellableOp()

		next, _ := m.Update(oauthCredentialStoredMsg{accountID: 7, name: "Personal"})
		m = next.(Model)
		if m.pendingAccountSync.ID != 7 || m.opCancel == nil {
			t.Fatalf("queue = %+v, cancel set = %v; want account 7 and the running sync untouched",
				m.pendingAccountSync, m.opCancel != nil)
		}
		if !strings.Contains(m.syncStatus, "Personal syncs next") {
			t.Fatalf("syncStatus = %q, want the queued account", m.syncStatus)
		}

		next, cmd := m.Update(syncFinishedMsg{summary: "Synced Work"})
		m = next.(Model)
		if m.syncing || !asksForQueuedSync(cmd) {
			t.Fatal("the end of the sync did not ask for the queued account")
		}
		next, cmd = m.Update(queuedAccountSyncMsg{})
		m = next.(Model)
		if cmd == nil || !m.syncing || m.pendingAccountSync.ID != 0 {
			t.Fatalf("queued sync: cmd=%v syncing=%v queue=%+v", cmd != nil, m.syncing, m.pendingAccountSync)
		}
		if want := "Synced Work · Syncing Personal…"; m.syncStatus != want {
			t.Fatalf("syncStatus = %q, want %q", m.syncStatus, want)
		}
	})
}

// An operation that starts before the queue message arrives keeps the gate.
// The queue then waits for the end of that operation.
func TestQueuedSyncWaitsForAnOperationThatStartsFirst(t *testing.T) {
	m := syncGateModel()
	m.pendingAccountSync = syncTarget{ID: 7, Name: "Personal"}
	m.syncing = true
	next, cmd := m.Update(queuedAccountSyncMsg{})
	m = next.(Model)
	if cmd != nil || m.pendingAccountSync.ID != 7 {
		t.Fatalf("cmd=%v queue=%+v, want the queue to stay", cmd != nil, m.pendingAccountSync)
	}
}

// Each operation that holds the sync gate asks for the queued sync at its
// end, on success and on failure.
func TestEachOperationEndDrainsTheQueue(t *testing.T) {
	failed := errors.New("server down")
	move := func(m *Model, kind pendingActionKind) {
		m.pending = pendingAction{kind: kind, target: pendingTarget{move: &calendarMoveState{
			sourceID: 1, account: account.Account{ID: 8}, running: true,
		}}}
		if kind == pendingActionCalendarMoveCollection {
			m.moveWrite = calendarMoveKey{sourceID: 1, accountID: 8}
		}
	}
	moveMsg := calendarMoveState{sourceID: 1, account: account.Account{ID: 8}, running: true}
	transfer := func(m *Model) {
		m.calendarManager = m.calendarManager.OpenImport(3)
		m.calendarManagerOpen = true
		m.calendarTransferGeneration = 3
		m.transferRun = transferRun{running: true, generation: 3}
	}
	manage := func(m *Model) {
		m.calendarManagerOpen = true
		m.accountManagementGeneration = 4
		m.pendingAccountManagementID = 8
	}
	cases := []struct {
		name  string
		setup func(*Model)
		msg   tea.Msg
	}{
		{"sync", nil, syncFinishedMsg{err: failed}},
		{"sync all with no calendar", nil, syncAllPlannedMsg{}},
		{"rename", nil, accountRenameFinishedMsg{account: account.Account{ID: 8, DisplayName: "Work"}}},
		{"rename failed", nil, accountRenameFinishedMsg{err: failed}},
		{"removal", nil, accountRemovalFinishedMsg{accountID: 8, name: "Work"}},
		{"removal failed", nil, accountRemovalFinishedMsg{accountID: 8, err: failed}},
		{"credential store failed", nil, accountCredentialStoredMsg{accountID: 8, err: failed}},
		{"discovery failed", nil, accountDiscoveryReadyMsg{err: failed}},
		{"discard", nil, calendarDiscoveryDiscardedMsg{}},
		{"import", nil, accountImportFinishedMsg{created: 1, synced: 1}},
		{"selection", nil, accountSelectionFinishedMsg{accountManagement: true}},
		{"selection failed", nil, accountSelectionFinishedMsg{err: failed}},
		{"management discovery failed", manage, accountManagementDiscoveryReadyMsg{accountID: 8, generation: 4, err: failed}},
		{"manager closed in discovery", manage, CalendarManagerClosedMsg{}},
		{"move discovery failed", func(m *Model) { move(m, pendingActionCalendarMoveAccount) },
			calendarMoveDiscoveryReadyMsg{state: moveMsg, err: failed}},
		{"move failed", func(m *Model) { move(m, pendingActionCalendarMoveCollection) },
			calendarMoveFinishedMsg{sourceID: 1, account: account.Account{ID: 8}, err: failed}},
		{"ctrl+c in a move", func(m *Model) { move(m, pendingActionCalendarMoveAccount) },
			tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}},
		{"transfer closed", transfer, CalendarTransferClosedMsg{}},
		{"preview failed", transfer, calendarImportPreviewReadyMsg{Generation: 3, Err: failed}},
		{"iCal import failed", transfer, calendarImportFinishedMsg{Generation: 3, Err: failed}},
		{"iCal export", transfer, calendarExportFinishedMsg{Generation: 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := syncGateModel()
				m.syncing = true
				m.pendingAccountSync = syncTarget{ID: 7, Name: "Personal"}
				if tc.setup != nil {
					tc.setup(&m)
				}
				next, cmd := m.Update(tc.msg)
				m = next.(Model)
				if m.syncing {
					t.Fatal("the operation kept the sync gate")
				}
				if m.pendingAccountSync.ID != 7 || !asksForQueuedSync(cmd) {
					t.Fatalf("queue = %+v, and the end did not ask for it", m.pendingAccountSync)
				}
			})
		})
	}
}

// A removed account has no sync to run.
func TestRemovalDropsTheQueuedSyncOfTheAccount(t *testing.T) {
	m := syncGateModel()
	m.syncing = true
	m.pendingAccountSync = syncTarget{ID: 7, Name: "Personal"}
	next, _ := m.Update(accountRemovalFinishedMsg{accountID: 7, name: "Personal"})
	if got := next.(Model).pendingAccountSync; got.ID != 0 {
		t.Fatalf("queue = %+v, want empty", got)
	}
}

// A message that ends one operation must not end a sync that another path
// started. The gate would then open, and a second sync could start.
func TestUnrelatedEndKeepsTheRunningSync(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*Model)
		msg   tea.Msg
	}{
		{"close of an idle transfer dialog", func(m *Model) {
			m.calendarManager = m.calendarManager.OpenImport(3)
			m.calendarManagerOpen = true
			m.calendarTransferGeneration = 3
		}, CalendarTransferClosedMsg{}},
		{"account discovery of a closed manager", func(m *Model) {
			m.accountManagementGeneration = 5
		}, accountManagementDiscoveryReadyMsg{accountID: 7, generation: 4}},
		{"ctrl+c over an open move choice", func(m *Model) {
			m.pending = pendingAction{kind: pendingActionCalendarMoveAccount, target: pendingTarget{move: &calendarMoveState{sourceID: 1}}}
			m.choiceOpen = true
		}, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := syncGateModel()
			m.syncing = true
			m, _ = m.beginCancellableOp()
			tc.setup(&m)
			next, _ := m.Update(tc.msg)
			if m = next.(Model); !m.syncing || m.opCancel == nil {
				t.Fatalf("syncing=%v cancel set=%v, want the sync untouched", m.syncing, m.opCancel != nil)
			}
		})
	}
}

// A dialog can stay open while a sync starts behind it. Its operation must
// not start then, because its end would open the gate of the sync.
func TestDialogOperationRefusesWhileSyncRuns(t *testing.T) {
	confirmed := func(p pendingAction) func(*Model) {
		return func(m *Model) { m.pending, m.confirmOpen = p, true }
	}
	transfer := func(m *Model) {
		m.calendarManager = m.calendarManager.OpenImport(3)
		m.calendarManagerOpen = true
	}
	cases := []struct {
		name  string
		setup func(*Model)
		msg   tea.Msg
	}{
		{"account removal", confirmed(pendingAction{kind: pendingActionAccountRemove, target: pendingTarget{accountID: 8}}), ConfirmDialogResultMsg{Confirmed: true}},
		{"account selection", confirmed(pendingAction{kind: pendingActionAccountSelection, target: pendingTarget{selection: &accountCalendarSelection{}}}), ConfirmDialogResultMsg{Confirmed: true}},
		{"move", func(m *Model) {
			m.pending = pendingAction{kind: pendingActionCalendarMoveAccount, target: pendingTarget{move: &calendarMoveState{accounts: []account.Account{{ID: 8}}}}}
			m.choiceOpen = true
		}, ChoiceDialogResultMsg{Choice: 0}},
		{"preview", transfer, CalendarImportPreviewRequestedMsg{Generation: 3}},
		{"iCal import", transfer, CalendarImportRequestedMsg{Generation: 3}},
		{"iCal export", transfer, CalendarExportWriteRequestedMsg{Generation: 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := syncGateModel()
			m.syncing = true
			m.syncStatus = "Syncing Personal…"
			tc.setup(&m)
			next, _ := m.Update(tc.msg)
			m = next.(Model)
			if m.syncStatus != "Syncing Personal…" || m.transferRun.running || m.moveRunning() {
				t.Fatalf("the operation started: status=%q", m.syncStatus)
			}
			shown := m.toast.reason
			if tr, ok := m.calendarManager.Transfer(); ok {
				shown = tr.errText
			}
			if shown != syncBusyText {
				t.Fatalf("message = %q, want %q", shown, syncBusyText)
			}
		})
	}
}
