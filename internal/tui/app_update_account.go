package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

func (m Model) handleAccountReauthReady(msg accountReauthReadyMsg) (tea.Model, tea.Cmd) {
	m.oauthPending = false
	configured, ok := m.accounts[msg.accountID]
	if msg.err == nil && (!ok || configured.ID == 0 || !calendarAuthIsOAuth(configured.AuthType)) {
		msg.err = fmt.Errorf("account is no longer available for OAuth")
	}
	if msg.err != nil {
		m = m.reopenAccountSettings(msg.accountID)
		m.statusToken++
		m.syncStatus = "Re-authentication failed: " + msg.err.Error()
		if errors.Is(msg.err, auth.ErrPlaintextRequired) {
			m.syncStatus = "Re-authentication failed: " + signInNeedsStore
		}
		return m, m.expireStatusAfter(8*time.Second, m.statusToken)
	}
	if !m.resultMayOpen() {
		m.statusToken++
		m.syncStatus = "Sign-in did not start · open the account and sign in again"
		return m, m.expireStatusAfter(8*time.Second, m.statusToken)
	}
	if msg.cred.OAuthClientID == "" || msg.cred.OAuthClientSecret == "" {
		m.accountOAuthConfig = NewAccountOAuthConfigDialogModel(
			msg.accountID, msg.name, msg.cred.OAuthClientID, m.theme,
		).SetSize(m.width, m.height)
		m.accountOAuthConfigOpen = true
		m.syncStatus = ""
		return m, nil
	}
	m.oauthPurpose = oauthFlowPurpose{
		accountID: msg.accountID, accountName: msg.name, cred: msg.cred,
	}
	return m.startOAuthFlow(msg.cred.OAuthClientID, msg.cred.OAuthClientSecret)
}

func (m Model) handleAccountReordered(msg AccountReorderedMsg) (tea.Model, tea.Cmd) {
	ids := slices.Clone(msg.IDs)
	m.pendingAccountOrder = make(map[int64]int64, len(ids))
	m.pendingAccountOrderIDs = ids
	for i, accountID := range ids {
		position := int64(i)
		m.pendingAccountOrder[accountID] = position
		for calendarID, info := range m.calendars {
			if info.AccountID == accountID {
				info.AccountOrder = position
				m.calendars[calendarID] = info
			}
		}
	}
	m.sidebar = m.sidebar.SetList(
		m.sidebar.List().SetItemsPreservingCursor(sortedCalendarListItems(m.calendars)),
	)
	if m.accountOrderSaveInFlight {
		return m, nil
	}
	return m, m.beginAccountOrderSave(ids)
}

func (m Model) handleAccountOrderSaved(msg accountOrderSavedMsg) (tea.Model, tea.Cmd) {
	m.accountOrderSaveInFlight = false
	latest := m.pendingAccountOrderIDs
	if len(latest) > 0 && !slices.Equal(msg.ids, latest) {
		saveLatest := m.beginAccountOrderSave(latest)
		if msg.err != nil {
			return m, tea.Batch(m.toast.Failed("Reorder", msg.err.Error()), saveLatest)
		}
		return m, saveLatest
	}
	for i, id := range msg.ids {
		if m.pendingAccountOrder[id] == int64(i) {
			delete(m.pendingAccountOrder, id)
		}
	}
	m.pendingAccountOrderIDs = nil
	if msg.err != nil {
		return m, tea.Batch(m.toast.Failed("Reorder", msg.err.Error()), m.loadCalendars())
	}
	return m, nil
}

func (m Model) handleAccountRenameRequested(msg AccountRenameRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || !m.accountRenameOpen {
		return m, nil
	}
	m.accountRenameOpen = false
	m.syncing = true
	m.syncStatus = "Renaming account…"
	request := msg
	return m, func() tea.Msg {
		renamed, err := m.app.Accounts.Rename(context.Background(), request.AccountID, request.Name)
		return accountRenameFinishedMsg{account: renamed, err: err}
	}
}

func (m Model) handleAccountSettingsRequested(msg AccountSettingsRequestedMsg) (tea.Model, tea.Cmd) {
	params, ok := m.accountSettingsParams(msg.AccountID)
	if !ok {
		return m, nil
	}
	m.calendarManager = m.calendarManager.OpenAccount(params).SetSize(m.width, m.height)
	m.calendarManagerOpen = true
	return m, nil
}

func (m Model) handleAccountSettingsManageRequested(msg AccountSettingsManageRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || m.oauthFlowOpen || m.oauthPending ||
		!m.calendarManagerOpen || m.calendarManager.ActiveAccountID() != msg.AccountID {
		return m, nil
	}
	if _, ok := m.accounts[msg.AccountID]; !ok {
		return m, nil
	}
	m.calendarManagerOpen = true
	m.accountManagementGeneration++
	m.pendingAccountManagementID = msg.AccountID
	m.syncing = true
	m.syncStatus = "Discovering calendars…"
	m, ctx := m.beginCancellableOp()
	return m, tea.Batch(
		m.syncSpinner.Tick,
		m.discoverAccountCalendars(ctx, msg.AccountID, m.accountManagementGeneration),
	)
}

func (m Model) handleAccountSettingsSyncRequested(msg AccountSettingsSyncRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || !m.calendarManagerOpen ||
		m.calendarManager.ActiveAccountID() != msg.AccountID {
		return m, nil
	}
	params, ok := m.accountSettingsParams(msg.AccountID)
	if !ok {
		return m, nil
	}
	return m.startAccountSync(msg.AccountID, textsafe.Display(params.DisplayName))
}

func (m Model) handleAccountSettingsRenameRequested(msg AccountSettingsRenameRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || !m.calendarManagerOpen ||
		m.calendarManager.ActiveAccountID() != msg.AccountID {
		return m, nil
	}
	configured, ok := m.accounts[msg.AccountID]
	if !ok {
		return m, nil
	}
	// The dialog of a failed rename still holds the typed name.
	if m.accountRenameDraft != msg.AccountID {
		m.accountRename = newAccountRenameDialogModel(configured, m.theme)
	}
	m.accountRenameDraft = 0
	m.accountRename = m.accountRename.SetSize(m.width, m.height)
	m.accountRenameFromSettings = true
	m.accountRenameOpen = true
	return m, nil
}

func (m Model) handleAccountOAuthConfigSubmitted(msg AccountOAuthConfigSubmittedMsg) (tea.Model, tea.Cmd) {
	if m.oauthFlowOpen || m.oauthPending || !m.accountOAuthConfigOpen ||
		m.accountOAuthConfig.accountID != msg.AccountID {
		return m, nil
	}
	configured, ok := m.accounts[msg.AccountID]
	if !ok || !calendarAuthIsOAuth(configured.AuthType) {
		return m, nil
	}
	m.accountOAuthConfigOpen = false
	m.oauthPending = true
	m.syncStatus = "Preparing sign-in…"
	return m, m.prepareAccountReauth(configured, msg.ClientID, msg.ClientSecret)
}

func (m Model) handleAccountOAuthConfigClosed(msg AccountOAuthConfigClosedMsg) (tea.Model, tea.Cmd) {
	if !m.accountOAuthConfigOpen || m.accountOAuthConfig.accountID != msg.AccountID {
		return m, nil
	}
	m.accountOAuthConfigOpen = false
	m.oauthPending = false
	m = m.reopenAccountSettings(msg.AccountID)
	m.statusToken++
	m.syncStatus = "Authorization cancelled"
	return m, m.expireStatusAfter(6*time.Second, m.statusToken)
}

func (m Model) handleAccountSettingsReauthRequested(msg AccountSettingsReauthRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || m.oauthFlowOpen || m.oauthPending ||
		!m.calendarManagerOpen || m.calendarManager.ActiveAccountID() != msg.AccountID {
		return m, nil
	}
	configured, ok := m.accounts[msg.AccountID]
	if !ok || !calendarAuthIsOAuth(configured.AuthType) {
		return m, nil
	}
	m.calendarManagerOpen = false
	m.oauthPending = true
	m.syncStatus = "Preparing sign-in…"
	return m, m.prepareAccountReauth(configured, "", "")
}

func (m Model) handleAccountSettingsUpdateCredentialsRequested(msg AccountSettingsUpdateCredentialsRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || m.oauthFlowOpen || m.oauthPending ||
		!m.calendarManagerOpen || m.calendarManager.ActiveAccountID() != msg.AccountID {
		return m, nil
	}
	configured, ok := m.accounts[msg.AccountID]
	if !ok || !accountAuthIsBasicOrBearer(configured.AuthType) {
		return m, nil
	}
	m.calendarManagerOpen = false
	m.accountCredentials = NewAccountCredentialsDialogModel(
		configured.ID, configured.DisplayName, configured.AuthType, configured.Username, m.theme,
	).SetSize(m.width, m.height)
	m.accountCredentialsOpen = true
	return m, nil
}

// credentialsUpdateBlocked reports whether the model drops a credential
// rotation. handlePlaintextOptInSaved asks the same question before it
// sends the refused rotation again.
func (m Model) credentialsUpdateBlocked(msg AccountCredentialsUpdateSubmittedMsg) bool {
	if m.syncing || m.plaintextSaving || m.oauthFlowOpen || m.oauthPending || !m.accountCredentialsOpen ||
		m.accountCredentials.accountID != msg.AccountID {
		return true
	}
	configured, ok := m.accounts[msg.AccountID]
	return !ok || !accountAuthIsBasicOrBearer(configured.AuthType)
}

func (m Model) handleAccountCredentialsUpdateSubmitted(msg AccountCredentialsUpdateSubmittedMsg) (tea.Model, tea.Cmd) {
	if m.credentialsUpdateBlocked(msg) {
		return m, nil
	}
	configured := m.accounts[msg.AccountID]
	m.accountCredentialsOpen = false
	m.syncing = true
	m.syncStatus = "Updating credentials…"
	return m, tea.Batch(
		m.syncSpinner.Tick,
		m.updateAccountCredentials(configured, msg.Secret, msg.SecretCommand),
	)
}

func (m Model) handleAccountCredentialsUpdateClosed(msg AccountCredentialsUpdateClosedMsg) (tea.Model, tea.Cmd) {
	if !m.accountCredentialsOpen || m.accountCredentials.accountID != msg.AccountID {
		return m, nil
	}
	m.accountCredentialsOpen = false
	m.statusToken++
	m.syncStatus = "Credential update cancelled"
	m = m.reopenAccountSettings(msg.AccountID)
	return m, m.expireStatusAfter(6*time.Second, m.statusToken)
}

func (m Model) handleAccountSettingsRemoveRequested(msg AccountSettingsRemoveRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || !m.calendarManagerOpen ||
		m.calendarManager.ActiveAccountID() != msg.AccountID {
		return m, nil
	}
	params, ok := m.accountSettingsParams(msg.AccountID)
	if !ok {
		return m, nil
	}
	name := textsafe.Display(params.DisplayName)
	message := fmt.Sprintf(
		"Remove account “%s” from Chroncal?\n\n%d downloaded %s will be kept as local calendars.\nRemote links and stored sign-in will be removed.",
		name,
		params.CalendarCount,
		pluralize(params.CalendarCount, "calendar", "calendars"),
	)
	if draft := m.calendarManager.LocalDraft(); m.calendarManagerOpen &&
		draft != nil && draft.AccountID == msg.AccountID {
		message += "\nAny unsaved calendar edits will be discarded."
	}
	return m.armConfirm(
		pendingAction{
			kind:   pendingActionAccountRemove,
			target: pendingTarget{accountID: msg.AccountID},
			label:  name,
		},
		NewConfirmDialogModel(message, "Remove Account", m.theme).
			Destructive(),
	), nil
}

func (m Model) handleAccountSettingsClosed(msg AccountSettingsClosedMsg) (tea.Model, tea.Cmd) {
	if m.syncing || m.oauthPending {
		return m, nil
	}
	if m.calendarManagerOpen {
		m.calendarManager = m.calendarManager.CloseAccount()
	}
	return m, nil
}

// calendarDiscoveryBlocked reports whether the model drops an Add Account
// request. handlePlaintextOptInSaved asks the same question before it
// sends the refused request again. oauthPending blocks the request too.
// A Re-authenticate request then loads or stores a credential, and the
// OAuth modal is not open.
func (m Model) calendarDiscoveryBlocked() bool {
	return m.syncing || m.plaintextSaving || m.oauthFlowOpen || m.oauthPending
}

// discoveryBlockedText tells the user that a pending re-authentication
// holds the Add Account request back.
const discoveryBlockedText = "A sign-in is in progress. Try again in a moment."

func (m Model) handleCalendarDiscoveryRequested(msg CalendarDiscoveryRequestedMsg) (tea.Model, tea.Cmd) {
	if m.calendarDiscoveryBlocked() {
		// A pending re-authentication shows no spinner, so tell the user
		// why the request stops. The form keeps its values. A sync or an
		// own discovery already shows its progress, so a second Enter
		// there gets no message.
		if m.oauthPending && !m.syncing && m.calendarManagerOpen {
			m.calendarManager = m.calendarManager.WithTestStatus(
				lipgloss.NewStyle().Foreground(m.theme.Error),
				"✗ "+discoveryBlockedText,
			)
		}
		return m, nil
	}
	if m.calendarManagerOpen {
		// Remove the message of an earlier blocked request.
		m.calendarManager = m.calendarManager.ClearSubmitStatus()
	}
	m.addAccountSent = newAddAccountDraft(msg)
	m.addAccountDraft = nil
	if calendarAuthIsOAuth(msg.AuthType) {
		m.oauthPurpose = oauthFlowPurpose{
			calendarDiscovery:    true,
			calendarDiscoveryMsg: msg,
		}
		return m.startOAuthFlow(msg.OAuthClientID, msg.OAuthClientSecret)
	}
	cred := auth.Credential{Username: msg.Username}
	if accountAuthIsBearer(msg.AuthType) {
		cred.AccessToken = msg.Secret
	} else {
		cred.Password = msg.Secret
		cred.PasswordCommand = msg.SecretCommand
	}
	m.syncing = true
	m.syncStatus = "Adding account…"
	m, ctx := m.beginCancellableOp()
	return m, tea.Batch(m.syncSpinner.Tick, m.connectAndDiscoverCalendar(ctx, msg, cred))
}

// cancelledDiscoveryStatus is the status line of a cancelled Add Account
// discovery. The removal of a leftover account reports the same line, so a
// cancel reads the same whether or not it had to take an account away.
const cancelledDiscoveryStatus = "Discovery cancelled"

// cancelledDiscoveryLeftover names the account that a cancelled Add Account
// discovery left on disk. A discovery that finished before the cancel
// created the account and reported it. A discovery that failed and could not
// remove the account again reports the ID through orphanAccountID. It
// returns 0 when the operation left nothing.
func cancelledDiscoveryLeftover(msg accountDiscoveryReadyMsg) int64 {
	if msg.orphanAccountID != 0 {
		return msg.orphanAccountID
	}
	if msg.err == nil && msg.createdAccount {
		return msg.discovery.Account.ID
	}
	return 0
}

func (m Model) handleAccountDiscoveryReady(msg accountDiscoveryReadyMsg) (tea.Model, tea.Cmd) {
	cancelled := m.opCancelled
	m, queued := m.endSync()
	if cancelled {
		// esc stopped the discovery. The Add Account form comes back, so the
		// user can try again or leave.
		m = m.returnToAddAccount("", false)
		// The discovery can finish before the cancel arrives, and the
		// removal of the account that it created can fail. The row and the
		// credential are on disk in both cases, and the user reads a
		// cancelled discovery, so esc must take them away again. A cancel
		// drops the error text of the operation, so a silent leftover is
		// the one outcome this branch must not produce.
		//
		// handleCalendarDiscoveryDiscarded answers the removal, because it
		// alone knows whether the removal worked. It reports this status,
		// and it adds a failed removal to it. The status stays
		// "Cancelling…" until the removal answers.
		//
		// The removal holds the sync gate. A new sync or a new discovery
		// must not read the account that the removal takes away, and
		// handleCalendarDiscoveryDiscarded opens the gate again.
		if leftover := cancelledDiscoveryLeftover(msg); leftover != 0 {
			m.syncing = true
			return m, tea.Batch(m.syncSpinner.Tick, m.discardDiscoveryAccount(leftover, cancelledDiscoveryStatus))
		}
		m.statusToken++
		m.syncStatus = cancelledDiscoveryStatus
		return m, m.expireStatusAfter(6*time.Second, m.statusToken)
	}
	// The user can leave the Add Account form while the discovery runs. The
	// result must not replace the screen that the user is on now.
	left := !m.addAccountMayReturn()
	if msg.err != nil {
		m.statusToken++
		m.syncStatus = "Couldn’t add account: " + msg.err.Error()
		refused := errors.Is(msg.err, auth.ErrPlaintextRequired)
		if left {
			if refused {
				// The full error is long and hides the way back.
				m.syncStatus = "Couldn’t add account: no keyring is available"
			}
			m.syncStatus += " · open Add Account to try again"
		}
		m = m.returnToAddAccount(msg.err.Error(), refused)
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}
	m.addAccountSent = nil
	m.pendingDiscoveryAccountID = msg.discovery.Account.ID
	m.pendingDiscoveryCreated = msg.createdAccount
	if !left {
		m.calendarManager = m.calendarManager.ShowDiscovery(msg.discovery).SetSize(m.width, m.height)
	}
	paths := make([]string, 0, len(msg.discovery.Calendars))
	linkedElsewhere := false
	for _, remote := range msg.discovery.Calendars {
		if !remote.Importable || remote.Missing {
			continue
		}
		if remote.LinkedBy != "" {
			linkedElsewhere = true
			continue
		}
		paths = append(paths, remote.Path)
	}
	// When other local calendars link every usable collection, the picker
	// stays open, so its detail tells the user why nothing was added
	// (issue #874).
	if msg.createdAccount && (len(paths) > 0 || !linkedElsewhere) {
		if !left {
			m.calendarManagerOpen = false
		}
		m.syncing = true
		m.syncStatus = "Importing and syncing all calendars…"
		return m, tea.Batch(
			m.syncSpinner.Tick,
			m.importAndSyncAccountCalendars(msg.discovery, paths),
		)
	}
	if left {
		// No picker is open, so no close of it can remove the account.
		m.pendingDiscoveryAccountID = 0
		m.pendingDiscoveryCreated = false
		m.statusToken++
		m.syncStatus = "Calendars found · open the account to manage them"
		return m, tea.Batch(m.loadCalendars(), queued, m.expireStatusAfter(6*time.Second, m.statusToken))
	}
	m.calendarManagerOpen = true
	m.syncStatus = ""
	return m, tea.Batch(m.loadCalendars(), queued)
}

func (m Model) handleAccountCalendarPickerClosed(msg AccountCalendarPickerClosedMsg) (tea.Model, tea.Cmd) {
	m.statusToken++
	if m.calendarManager.ManagingAccountCalendars() {
		m.calendarManager = m.calendarManager.HideDiscovery()
		m.calendarManagerOpen = true
		m.syncStatus = "Calendar discovery cancelled"
		return m, m.expireStatusAfter(6*time.Second, m.statusToken)
	}
	m.calendarManagerOpen = false
	if m.pendingDiscoveryCreated && m.pendingDiscoveryAccountID != 0 {
		accountID := m.pendingDiscoveryAccountID
		m.pendingDiscoveryAccountID = 0
		m.pendingDiscoveryCreated = false
		m.syncing = true
		m.syncStatus = "Cancelling calendar discovery…"
		return m, tea.Batch(m.syncSpinner.Tick, m.discardDiscoveryAccount(accountID, "Calendar discovery cancelled"))
	}
	m.pendingDiscoveryAccountID = 0
	m.pendingDiscoveryCreated = false
	m.syncStatus = "Calendar discovery cancelled"
	return m, m.expireStatusAfter(6*time.Second, m.statusToken)
}

func (m Model) handleAccountCalendarsImportRequested(msg AccountCalendarsImportRequestedMsg) (tea.Model, tea.Cmd) {
	picker := m.calendarManager.DiscoveryPicker()
	if picker == nil || msg.AccountID != picker.discovery.Account.ID {
		return m, m.toast.Failed("Import", "calendar selection no longer matches the open account")
	}
	if m.syncing {
		return m, m.toast.Failed("Import", syncBusyText)
	}
	m.calendarManagerOpen = false
	m.syncing = true
	m.syncStatus = "Importing and syncing selected calendars…"
	return m, tea.Batch(m.syncSpinner.Tick, m.importAndSyncAccountCalendars(picker.discovery, msg.Paths))
}

func (m Model) handleAccountCalendarsReconcileRequested(msg AccountCalendarsReconcileRequestedMsg) (tea.Model, tea.Cmd) {
	if m.syncing {
		return m, m.toast.Failed("Update", syncBusyText)
	}
	selection, candidates, err := m.prepareAccountCalendarSelection(msg)
	if err != nil {
		return m, m.toast.Failed("Update", err.Error())
	}
	if len(selection.removed) == 0 {
		m.calendarManagerOpen = true
		m.syncing = true
		m.syncStatus = "Adding and syncing selected calendars…"
		return m, tea.Batch(
			m.syncSpinner.Tick,
			m.reconcileAndSyncAccountCalendars(selection),
		)
	}
	if len(candidates) > 0 {
		labels := make([]string, len(candidates))
		for i, candidate := range candidates {
			labels[i] = textsafe.Display(candidate.name)
		}
		return m.armChoice(
			pendingAction{
				kind: pendingActionAccountSelectionPromote,
				target: pendingTarget{
					selection:    selection,
					defaultCands: candidates,
				},
			},
			NewChoiceDialogModel(
				"The default calendar is being removed.\n\nChoose a new default before saving these changes:",
				m.theme,
				labels...,
			),
		), nil
	}
	m = m.showAccountCalendarRemovalConfirmation(selection)
	return m, nil
}

func (m Model) handleCalendarDiscoveryDiscarded(msg calendarDiscoveryDiscardedMsg) (tea.Model, tea.Cmd) {
	m, queued := m.endSync()
	m.calendarManager = m.calendarManager.HideDiscovery()
	m.statusToken++
	// Each flow names its own cancel. A message with no wording keeps the
	// name that the picker flows used before the Add Account cancel joined.
	cancelled := msg.cancelled
	if cancelled == "" {
		cancelled = "Calendar discovery cancelled"
	}
	if msg.err != nil {
		m.syncStatus = cancelled + "; cleanup failed: " + msg.err.Error()
	} else {
		m.syncStatus = cancelled
	}
	return m, tea.Batch(
		queued,
		m.loadCalendars(),
		m.expireStatusAfter(8*time.Second, m.statusToken),
	)
}

func (m Model) handleAccountImportFinished(msg accountImportFinishedMsg) (tea.Model, tea.Cmd) {
	m, queued := m.endSync()
	m.statusToken++
	switch {
	case msg.err != nil:
		if m.calendarManager.DiscoveryPicker() != nil {
			m = m.showCalendarManager()
		}
		if m.calendarManager.DiscoveryPicker() == nil || !m.calendarManagerOpen {
			// No picker is on the screen, so no close of it can remove the
			// account. The account stays in the list.
			m.pendingDiscoveryAccountID = 0
			m.pendingDiscoveryCreated = false
		}
		m.syncStatus = "Calendar import failed: " + msg.err.Error()
	case msg.created == 0 && msg.existing == 0:
		m.syncStatus = "No calendars selected"
		if m.pendingDiscoveryCreated && m.pendingDiscoveryAccountID != 0 {
			accountID := m.pendingDiscoveryAccountID
			m.pendingDiscoveryAccountID = 0
			m.pendingDiscoveryCreated = false
			m.syncing = true
			m.syncStatus = "Cancelling calendar discovery…"
			return m, tea.Batch(m.syncSpinner.Tick, m.discardDiscoveryAccount(accountID, "Calendar discovery cancelled"))
		}
		m.pendingDiscoveryAccountID = 0
		m.pendingDiscoveryCreated = false
	case msg.syncErr != nil:
		m.pendingDiscoveryAccountID = 0
		m.pendingDiscoveryCreated = false
		m.syncStatus = fmt.Sprintf("Imported %d calendar(s); first sync failed: %v", msg.created, msg.syncErr)
	case msg.created == 0:
		m.pendingDiscoveryAccountID = 0
		m.pendingDiscoveryCreated = false
		m.syncStatus = fmt.Sprintf("%d selected calendar(s) already imported", msg.existing)
	default:
		m.pendingDiscoveryAccountID = 0
		m.pendingDiscoveryCreated = false
		m.syncStatus = fmt.Sprintf("Imported and synced %d calendar(s)", msg.synced)
	}
	if msg.err == nil {
		m.calendarManager = m.calendarManager.HideDiscovery()
		m.syncStatus = appendImportWarnings(m.syncStatus, msg.warnings)
	}
	return m, tea.Batch(
		queued,
		m.loadCalendars(),
		m.loadEvents(),
		m.expireStatusAfter(10*time.Second, m.statusToken),
	)
}

func (m Model) handleAccountSelectionFinished(msg accountSelectionFinishedMsg) (tea.Model, tea.Cmd) {
	m, queued := m.endSync()
	m.statusToken++
	if msg.err != nil {
		if m.calendarManager.DiscoveryPicker() != nil {
			m = m.showCalendarManager()
		}
		m.syncStatus = "Calendar changes failed: " + msg.err.Error()
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}

	m.pendingDiscoveryAccountID = 0
	m.pendingDiscoveryCreated = false
	// Without the picker, the user is on another screen of the manager, and
	// that screen stays.
	if m.calendarManager.DiscoveryPicker() != nil {
		m.calendarManager = m.calendarManager.HideDiscovery()
		if msg.accountRemoved || (msg.removedCurrent && !msg.accountManagement) {
			m.calendarManagerOpen = false
		} else {
			m = m.showCalendarManager()
		}
	} else if _, settings := m.calendarManager.AccountSettings(); settings && msg.accountRemoved {
		m.calendarManagerOpen = false
	}
	if draft := m.calendarManager.LocalDraft(); draft != nil &&
		slices.Contains(msg.removedIDs, draft.ID) {
		m.calendarManagerOpen = false
	}
	switch {
	case msg.accountRemoved:
		m.syncStatus = fmt.Sprintf("Removed account and %d calendar(s) from Chroncal", msg.removed)
	case msg.syncErr != nil:
		m.syncStatus = fmt.Sprintf(
			"Updated calendars: added %d, removed %d; first sync failed: %v",
			msg.created, msg.removed, msg.syncErr,
		)
	default:
		m.syncStatus = fmt.Sprintf(
			"Updated calendars: added %d, removed %d",
			msg.created, msg.removed,
		)
	}
	m.syncStatus = appendImportWarnings(m.syncStatus, msg.warnings)
	return m, tea.Batch(
		queued,
		m.loadCalendars(),
		m.loadEvents(),
		m.expireStatusAfter(10*time.Second, m.statusToken),
	)
}

func (m Model) handleOauthFlowDone(msg oauthFlowDoneMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	m.oauthFlow, cmd = m.oauthFlow.Update(msg)
	switch m.oauthFlow.State() {
	case OAuthFlowDone:
		m.oauthFlowOpen = false
		if m.oauthPurpose.calendarDiscovery {
			m.syncing = true
			m.syncStatus = "Authorized; discovering calendars…"
			m, ctx := m.beginCancellableOp()
			return m, tea.Batch(m.syncSpinner.Tick, m.finishOAuthCalendarDiscovery(ctx, msg.result))
		}
		m.oauthPending = true
		return m, m.finishOAuthReauth(msg.result)
	case OAuthFlowCancelled:
		m.oauthFlowOpen = false
		m.statusToken++
		if m.oauthPurpose.calendarDiscovery {
			m = m.returnToAddAccount("", false)
			m.syncStatus = "Authorization cancelled"
			return m, m.expireStatusAfter(6*time.Second, m.statusToken)
		}
		m = m.reopenAccountSettings(m.oauthPurpose.accountID)
		m.syncStatus = "Authorization cancelled"
		return m, m.expireStatusAfter(6*time.Second, m.statusToken)
	default:
		// Failed: the modal stays up showing the error; esc closes it.
		// Abort so the chained Waiting-phase context cancel func is
		// invoked now rather than leaking until process exit (Wait's
		// deferred Close already released the listener).
		m.oauthFlow.Abort()
	}
	return m, cmd
}

func (m Model) handleOauthFlowClosed(msg oauthFlowClosedMsg) (tea.Model, tea.Cmd) {
	m.oauthFlowOpen = false
	if m.oauthPurpose.calendarDiscovery {
		// The modal showed the error, and the form shows a refusal again with
		// the plaintext button.
		m = m.returnToAddAccount("", m.oauthFlow.refused)
		if m.oauthFlow.refused {
			m.statusToken++
			return m, m.expireStatusAfter(10*time.Second, m.statusToken)
		}
	} else {
		m = m.reopenAccountSettings(m.oauthPurpose.accountID)
	}
	return m, nil
}
