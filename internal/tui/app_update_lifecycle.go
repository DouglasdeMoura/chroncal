package tui

import tea "charm.land/bubbletea/v2"

// dispatchLifecycleMsg handles async finish messages that must run even
// when an overlay is open. The overlay stack must not swallow them.
//
// Each result message of an operation that holds the sync gate belongs here:
// one lost message keeps the gate closed for the session. Do not add such a
// message to dispatchAppMsg or to a host filter.
// TestGateMessagesUseTheLifecyclePath checks this rule.
//
// Each result message that can open a dialog belongs here too, and its
// handler asks resultMayOpen or resultMayRestore first. TestOpeningResultsAreInTheTable checks it.
func (m Model) dispatchLifecycleMsg(msg tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		// Each overlay must see the profile too, so the app records it
		// before the overlays get the message.
		SetActiveColorProfile(msg.Profile)
		return m, nil, true
	case syncFinishedMsg:
		next, cmd := m.finishSync(msg)
		return next, cmd, true
	case tokenSaveMsg:
		next, cmd := m.handleTokenSave(msg)
		return next, cmd, true
	case tokenSaveNoticeExpiredMsg:
		next, cmd := m.handleTokenSaveNoticeExpired(msg)
		return next, cmd, true
	case queuedAccountSyncMsg:
		next, cmd := m.startQueuedAccountSync()
		return next, cmd, true
	case oauthFlowStartedMsg:
		var cmd tea.Cmd
		m.oauthFlow, cmd = m.oauthFlow.Update(msg)
		return m, cmd, true
	case syncAllPlannedMsg:
		next, cmd := m.handleSyncAllPlanned(msg)
		return next, cmd, true
	case syncCalendarFinishedMsg:
		next, cmd := m.handleSyncCalendarFinished(msg)
		return next, cmd, true
	case oauthFlowDoneMsg:
		next, cmd := m.handleOauthFlowDone(msg)
		return next, cmd, true
	case accountDiscoveryReadyMsg:
		next, cmd := m.handleAccountDiscoveryReady(msg)
		return next, cmd, true
	case calendarDiscoveryDiscardedMsg:
		next, cmd := m.handleCalendarDiscoveryDiscarded(msg)
		return next, cmd, true
	case accountImportFinishedMsg:
		next, cmd := m.handleAccountImportFinished(msg)
		return next, cmd, true
	case accountSelectionFinishedMsg:
		next, cmd := m.handleAccountSelectionFinished(msg)
		return next, cmd, true
	case calendarImportPreviewReadyMsg:
		next, cmd := m.handleCalendarImportPreviewReady(msg)
		return next, cmd, true
	case calendarImportFinishedMsg:
		next, cmd := m.handleCalendarImportFinished(msg)
		return next, cmd, true
	case calendarExportFinishedMsg:
		next, cmd := m.handleCalendarExportFinished(msg)
		return next, cmd, true
	case eventEditLoadedMsg:
		next, cmd := m.handleEventEditLoaded(msg)
		return next, cmd, true
	case eventViewLoadedMsg:
		next, cmd := m.handleEventViewLoaded(msg)
		return next, cmd, true
	case eventCreatedMsg:
		next, cmd := m.handleEventCreated(msg)
		return next, cmd, true
	case eventUpdatedMsg:
		next, cmd := m.handleEventUpdated(msg)
		return next, cmd, true
	case calendarDeleteCountMsg:
		next, cmd := m.handleCalendarDeleteCount(msg)
		return next, cmd, true
	case oauthCredentialStoredMsg:
		next, cmd := m.finishOAuthCredentialStore(msg)
		return next, cmd, true
	case accountCredentialStoredMsg:
		next, cmd := m.finishAccountCredentialStore(msg)
		return next, cmd, true
	case plaintextOptInSavedMsg:
		next, cmd := m.handlePlaintextOptInSaved(msg)
		return next, cmd, true
	case accountReauthReadyMsg:
		next, cmd := m.handleAccountReauthReady(msg)
		return next, cmd, true
	case accountManagementDiscoveryReadyMsg:
		next, cmd := m.finishAccountManagementDiscovery(msg)
		return next, cmd, true
	case calendarMoveDiscoveryReadyMsg:
		next, cmd := m.finishCalendarMoveDiscovery(msg)
		return next, cmd, true
	case calendarMoveFinishedMsg:
		next, cmd := m.finishCalendarMove(msg)
		return next, cmd, true
	case accountRenameFinishedMsg:
		next, cmd := m.finishAccountRename(msg)
		return next, cmd, true
	case accountRemovalFinishedMsg:
		next, cmd := m.finishAccountRemoval(msg)
		return next, cmd, true
	case ShareExportDoneMsg:
		next, cmd := m.finishShareExport(msg)
		return next, cmd, true
	default:
		return m, nil, false
	}
}
