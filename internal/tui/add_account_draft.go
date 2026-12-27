package tui

import (
	lipgloss "charm.land/lipgloss/v2"
)

// addAccountDraft keeps the values of an Add Account request that holds no
// password, token, or client secret. The user can leave the form while the
// request runs. When the request fails, the next Add Account form then has
// these values.
type addAccountDraft struct {
	req     CalendarDiscoveryRequestedMsg
	errText string
	refused bool // the credential store refused the secret
}

func newAddAccountDraft(req CalendarDiscoveryRequestedMsg) *addAccountDraft {
	req.Secret, req.OAuthClientSecret = "", ""
	return &addAccountDraft{req: req}
}

// addAccountMayReturn reports whether the result of an Add Account request
// can show the form that sent it.
func (m Model) addAccountMayReturn() bool {
	return m.calendarManager.AddAccountFormOpen() && (m.calendarManagerOpen || m.resultMayRestore())
}

// returnToAddAccount ends a failed or cancelled Add Account request. The form
// comes back with the error. When another form is open, the values stay as a
// draft for openAddAccount. The hidden form then goes away, because it holds
// the secret.
func (m Model) returnToAddAccount(errText string, refused bool) Model {
	sent := m.addAccountSent
	m.addAccountSent = nil
	if m.addAccountMayReturn() {
		m.calendarManagerOpen = true
		return m.showAddAccountError(errText, refused)
	}
	if sent != nil {
		draft := *sent
		draft.errText, draft.refused = errText, refused
		m.addAccountDraft = &draft
	}
	if !m.calendarManagerOpen && m.calendarManager.AddAccountFormOpen() {
		m.calendarManager = m.calendarManager.CloseDetail()
	}
	return m
}

func (m Model) showAddAccountError(errText string, refused bool) Model {
	switch {
	case refused:
		var offer bool
		m, offer = m.plaintextOffer()
		m.calendarManager = m.calendarManager.
			WithPlaintextRefusal(plaintextRefusalText(m.calendarManager.addAccountAuthType()), offer)
	case errText != "":
		m.calendarManager = m.calendarManager.
			WithTestStatus(lipgloss.NewStyle().Foreground(m.theme.Error), "✗ "+errText)
	}
	return m
}

// openAddAccount opens the Add Account form. The form has the values of a
// failed request that could not return, or of the request that runs now.
func (m Model) openAddAccount() Model {
	m.calendarManager = m.calendarManager.OpenAccountConnection().SetSize(m.width, m.height)
	draft := m.addAccountDraft
	m.addAccountDraft = nil
	if draft == nil {
		draft = m.addAccountSent
	}
	if draft == nil {
		return m
	}
	m.calendarManager = m.calendarManager.FillAccountConnection(draft.req)
	// The status line showed the result when it arrived.
	status := m.syncStatus
	m = m.showAddAccountError(draft.errText, draft.refused)
	m.syncStatus = status
	return m
}
