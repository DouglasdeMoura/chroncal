package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/caldav"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

type calendarMoveState struct {
	sourceID    int64
	sourceName  string
	accounts    []account.Account
	account     account.Account
	discovery   account.Discovery
	collections []account.DiscoveredCalendar
	// running is true while the discovery or the migration of the move holds
	// the sync gate. It is false while a choice dialog waits for the user.
	running bool
}

type calendarMoveDiscoveryReadyMsg struct {
	// state is the move snapshot the choice dispatched. The move working
	// state lives in the message, not in Model: no dialog is armed while
	// discovery or migration runs.
	state     calendarMoveState
	discovery account.Discovery
	err       error
}

type calendarMoveFinishedMsg struct {
	sourceID int64
	account  account.Account
	result   account.MigrateResult
	err      error
}

func (m Model) beginCalendarMove(msg CalendarMoveToAccountRequestedMsg) (Model, tea.Cmd) {
	if m.syncing || m.pending.isCalendarMove() {
		return m, m.toast.Failed("Move", "finish the current account operation first")
	}
	info, ok := m.calendars[msg.ID]
	if !ok || info.Synced || info.AccountID != 0 {
		return m, m.toast.Failed("Move", "only a local calendar can move to an account")
	}
	accounts := make([]account.Account, 0, len(m.accounts))
	for _, configured := range m.accounts {
		accounts = append(accounts, configured)
	}
	slices.SortFunc(accounts, func(a, b account.Account) int {
		if a.DisplayOrder != b.DisplayOrder {
			return int(a.DisplayOrder - b.DisplayOrder)
		}
		return strings.Compare(strings.ToLower(a.DisplayName), strings.ToLower(b.DisplayName))
	})
	if len(accounts) == 0 {
		return m, m.toast.Failed("Move", "add an account first")
	}
	labels := make([]string, len(accounts))
	for i, configured := range accounts {
		labels[i] = textsafe.Display(configured.DisplayName)
		if labels[i] == "" {
			labels[i] = textsafe.Display(configured.Name)
		}
	}
	return m.armChoice(
		pendingAction{
			kind: pendingActionCalendarMoveAccount,
			target: pendingTarget{move: &calendarMoveState{
				sourceID: msg.ID, sourceName: msg.Name, accounts: accounts,
			}},
		},
		NewChoiceDialogModel(
			fmt.Sprintf("Move %q to which account?", msg.Name), m.theme, labels...,
		),
	), nil
}

func (m Model) discoverCalendarMove(state calendarMoveState) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), accountDiscoveryBudget())
		defer cancel()
		store, err := m.openCredentialStore()
		if err != nil {
			return calendarMoveDiscoveryReadyMsg{state: state, err: fmt.Errorf("open credential store: %w", err)}
		}
		discovery, err := m.app.Accounts.Discover(ctx, state.account.ID, store)
		return calendarMoveDiscoveryReadyMsg{state: state, discovery: discovery, err: err}
	}
}

func (m Model) finishCalendarMoveDiscovery(msg calendarMoveDiscoveryReadyMsg) (Model, tea.Cmd) {
	pending := m.pending.target.move
	if m.pending.kind != pendingActionCalendarMoveAccount || !m.pending.moveRunning() ||
		pending.sourceID != msg.state.sourceID ||
		pending.account.ID != msg.state.account.ID {
		return m, nil
	}
	m, queued := m.endSync()
	m.syncStatus = ""
	state := msg.state
	state.running = false
	if msg.err != nil {
		m = m.clearPending()
		m.statusToken++
		m.syncStatus = "Couldn't load destination calendars: " + msg.err.Error()
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}
	collections := make([]account.DiscoveredCalendar, 0, len(msg.discovery.Calendars))
	for _, remote := range msg.discovery.Calendars {
		// A collection that another local calendar links cannot take the
		// move (issue #874).
		if remote.Importable && remote.Access != caldav.CalendarAccessRead && remote.LinkedBy == "" {
			collections = append(collections, remote)
		}
	}
	if len(collections) == 0 {
		m = m.clearPending()
		return m, tea.Batch(queued, m.toast.Failed("Move", "this account has no writable calendar collections"))
	}
	slices.SortFunc(collections, func(a, b account.DiscoveredCalendar) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if !m.resultMayPromptForCalendar(state.sourceID) {
		m = m.clearPending()
		m.statusToken++
		m.syncStatus = "Calendar not moved · open it and start the move again"
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}
	labels := make([]string, len(collections))
	for i, remote := range collections {
		labels[i] = textsafe.Display(remote.Name)
		if labels[i] == "" {
			labels[i] = textsafe.Display(remote.Path)
		}
	}
	state.discovery = msg.discovery
	state.collections = collections
	return m.armChoice(
		pendingAction{
			kind:   pendingActionCalendarMoveCollection,
			target: pendingTarget{move: &state},
		},
		NewChoiceDialogModel(
			fmt.Sprintf("Move %q into which calendar?", state.sourceName), m.theme, labels...,
		),
	), queued
}

// movedCalendarText tells the user where a moved calendar is now.
func movedCalendarText(accountName string) string {
	return "This calendar moved to " + textsafe.Display(accountName) + ". Edit it there."
}

// calendarMoveKey names the write of one calendar move.
type calendarMoveKey struct{ sourceID, accountID int64 }

// moveRunning reports whether the discovery or the write of a calendar move
// runs now. The write can run after the user left the move flow.
func (m Model) moveRunning() bool {
	return m.pending.moveRunning() || m.moveWrite != calendarMoveKey{}
}

func (m Model) migrateCalendarMove(pending calendarMoveState, path string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		result, err := m.app.Accounts.MigrateCalendarToAccount(ctx, pending.sourceID, pending.discovery, path)
		return calendarMoveFinishedMsg{sourceID: pending.sourceID, account: pending.account, result: result, err: err}
	}
}

func (m Model) finishCalendarMove(msg calendarMoveFinishedMsg) (Model, tea.Cmd) {
	if m.moveWrite != (calendarMoveKey{sourceID: msg.sourceID, accountID: msg.account.ID}) {
		return m, nil
	}
	m.moveWrite = calendarMoveKey{}
	m, queued := m.endSync()
	if m.pending.isCalendarMove() {
		// After ctrl+c, the quit prompt owns the armed action.
		m = m.clearPending()
	}
	if msg.err != nil {
		m.statusToken++
		m.syncStatus = "Couldn't move calendar: " + msg.err.Error()
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}
	moved := maps.Clone(m.movedCalendars)
	if moved == nil {
		moved = map[int64]string{}
	}
	moved[msg.sourceID] = msg.account.DisplayName
	m.movedCalendars = moved
	// The move removed the local calendar, so its form has nothing to save.
	// The form closes, unless it holds typed values. Each other screen of the
	// manager stays.
	if form, ok := m.calendarManager.CalendarForm(); ok && form.localDraft != nil && form.localDraft.ID == msg.sourceID {
		if form.dirtyMetadata() {
			m.calendarManager = m.calendarManager.FormSetError(cdIdxName, movedCalendarText(msg.account.DisplayName))
		} else {
			m.calendarManagerOpen = false
		}
	}
	m, upload := m.startAccountSync(msg.account.ID, msg.account.DisplayName)
	m.syncStatus = "Uploading moved calendar to " + textsafe.Display(msg.account.DisplayName) + "…"
	return m, tea.Batch(queued, upload, m.loadCalendars(), m.loadEvents())
}

// calendarMoveChoice resolves one step of the calendar move flow. act is
// the armed action captured by handleChoiceDialogResult before it reset
// the pending state; the working state rides in the dispatched message.
func (m Model) calendarMoveChoice(act pendingAction, choice int) (tea.Model, tea.Cmd) {
	move := act.target.move
	if m.syncing {
		// A sync started while the choice dialog was open.
		return m, m.toast.Failed("Move", syncBusyText)
	}
	switch act.kind {
	case pendingActionCalendarMoveAccount:
		if move == nil || choice < 0 || choice >= len(move.accounts) {
			return m, nil
		}
		move.account = move.accounts[choice]
		move.running = true
		m.syncing = true
		m.syncStatus = "Loading calendars for " + textsafe.Display(move.account.DisplayName) + "…"
		// Keep the move armed while discovery runs so a cancelled or
		// superseded flow ignores the stale result (ctrl+c clearPending).
		m.pending = pendingAction{
			kind:   pendingActionCalendarMoveAccount,
			target: pendingTarget{move: move},
		}
		return m, tea.Batch(
			m.syncSpinner.Tick,
			m.discoverCalendarMove(*move),
		)
	case pendingActionCalendarMoveCollection:
		if move == nil || choice < 0 || choice >= len(move.collections) {
			return m, nil
		}
		move.running = true
		state := *move
		m.syncing = true
		m.moveWrite = calendarMoveKey{sourceID: state.sourceID, accountID: state.account.ID}
		m.syncStatus = "Moving " + textsafe.Display(move.sourceName) + "…"
		m.pending = pendingAction{
			kind:   pendingActionCalendarMoveCollection,
			target: pendingTarget{move: move},
		}
		return m, tea.Batch(m.syncSpinner.Tick, m.migrateCalendarMove(state, move.collections[choice].Path))
	default:
		return m, nil
	}
}
