package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/auth"
)

// addAccountModel returns a model that stores the tokens of account 7 while
// the user fills in the Add Account form.
func addAccountModel(t *testing.T) Model {
	t.Helper()
	m := syncGateModel()
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	m.oauthPending = true
	m = updateModel(t, m, CalendarManagerRequestedMsg{Target: CalendarManagerTargetAccountConnect})
	if !m.calendarManager.AddAccountFormOpen() {
		t.Fatal("the Add Account form did not open")
	}
	m.calendarManager.calendarForm.form.FormTextField(calDAVIdxUsername).SetValue("dana@example.com")
	return m
}

func requireAddAccountForm(t *testing.T, m Model) {
	t.Helper()
	if !m.calendarManagerOpen || !m.calendarManager.AddAccountFormOpen() {
		t.Fatalf("the Add Account form is gone: open=%v screen=%v", m.calendarManagerOpen, m.calendarManager.Screen())
	}
	if got := m.calendarManager.calendarForm.form.FormTextField(calDAVIdxUsername).Value(); got != "dana@example.com" {
		t.Fatalf("username = %q, want the typed value", got)
	}
}

// The end of a token store shows its result and leaves the open form alone
// (issue #1025).
func TestTokenStoreKeepsAddAccountForm(t *testing.T) {
	cases := []struct {
		name   string
		msg    tea.Msg
		status string
	}{
		{"tokens stored", oauthCredentialStoredMsg{accountID: 7, name: "Personal"}, "Signed in · Syncing Personal…"},
		{"token store failed", oauthCredentialStoredMsg{accountID: 7, err: errors.New("keyring locked")}, "keyring locked"},
		{"credential stored", accountCredentialStoredMsg{accountID: 8, name: "Work"}, "Syncing Work…"},
		{"credential store failed", accountCredentialStoredMsg{accountID: 8, err: errors.New("keyring locked")}, "keyring locked"},
		{"sign-in did not start", accountReauthReadyMsg{accountID: 7, err: errors.New("keyring locked")}, "keyring locked"},
		{"removal failed", accountRemovalFinishedMsg{accountID: 7, err: errors.New("keyring locked")}, "keyring locked"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := updateModel(t, addAccountModel(t), tc.msg)
			requireAddAccountForm(t, m)
			if !strings.Contains(m.syncStatus, tc.status) {
				t.Fatalf("syncStatus = %q, want %q", m.syncStatus, tc.status)
			}
			if !strings.Contains(stripANSI(m.View().Content), strings.Fields(tc.status)[0]) {
				t.Fatal("the screen does not show the result")
			}
		})
	}
}

// The sign-in does not start over the form. It would open a browser and take
// the keys of the user.
func TestSignInDoesNotOpenOverAddAccountForm(t *testing.T) {
	m := updateModel(t, addAccountModel(t), accountReauthReadyMsg{
		accountID: 7, name: "Personal",
		cred: auth.Credential{OAuthClientID: "cid", OAuthClientSecret: "secret"},
	})
	if m.oauthFlowOpen || m.oauthPending || !strings.Contains(m.syncStatus, "sign in again") {
		t.Fatalf("modal=%v pending=%v status=%q", m.oauthFlowOpen, m.oauthPending, m.syncStatus)
	}
	requireAddAccountForm(t, m)
}

// Every other dialog stays too, and the calendar manager does not cover it.
func TestTokenStoreKeepsOtherDialogs(t *testing.T) {
	setups := map[string]func(*Model){
		"event form": func(m *Model) {
			m.form, _ = NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), m.theme)
			m.form.titleField.SetValue("Planning")
			m.formOpen = true
		},
		"share": func(m *Model) {
			m.shareDialog = NewShareDialogModel(m.theme)
			m.shareOpen = true
		},
		"palette": func(m *Model) { m.paletteOpen = true },
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			m := syncGateModel()
			m.oauthPending = true
			setup(&m)
			m = updateModel(t, m, oauthCredentialStoredMsg{accountID: 7, name: "Personal"})
			if m.calendarManagerOpen {
				t.Fatal("the account settings opened over the dialog")
			}
			if m.formOpen && m.form.titleField.Value() != "Planning" {
				t.Fatalf("title = %q", m.form.titleField.Value())
			}
		})
	}
}

// The account list behind the form is new when the user goes back to it.
func TestAccountListIsFreshBehindTheForm(t *testing.T) {
	m := addAccountModel(t)
	m = updateModel(t, m, calendarsLoadedMsg{
		calendars: map[int64]CalendarInfo{5: {Name: "Team", AccountID: 7}},
		accounts:  m.accounts,
	})
	requireAddAccountForm(t, m)
	if !m.calendarManager.hasCalendar(5) {
		t.Fatal("the list behind the form is old")
	}
}

// A load that ends under an overlay must reach the host. The host list
// stays old otherwise.
func TestLoadsReachHostUnderOverlays(t *testing.T) {
	overlays := map[string]func(*Model){
		"palette":     func(m *Model) { m.paletteOpen = true },
		"credentials": func(m *Model) { m.accountCredentialsOpen = true },
		"config":      func(m *Model) { m.accountOAuthConfigOpen = true },
		"rename":      func(m *Model) { m.accountRenameOpen = true },
	}
	for name, setup := range overlays {
		t.Run(name, func(t *testing.T) {
			m := syncGateModel()
			setup(&m)
			m = updateModel(t, m, calendarsLoadedMsg{calendars: map[int64]CalendarInfo{5: {Name: "Team"}}})
			if _, ok := m.calendars[5]; !ok {
				t.Fatal("the overlay took the loaded calendars")
			}
		})
	}
}

// The user can leave the account screen while its discovery runs. The
// picker then must not cover the form that the user opened.
func TestManagementDiscoveryKeepsAddAccountForm(t *testing.T) {
	for name, err := range map[string]error{"found": nil, "failed": errors.New("server down")} {
		t.Run(name, func(t *testing.T) {
			m := addAccountModel(t)
			m.oauthPending = false
			m.syncing = true
			m.accountManagementGeneration, m.pendingAccountManagementID = 4, 7
			m = updateModel(t, m, accountManagementDiscoveryReadyMsg{
				accountID: 7, generation: 4, err: err,
				discovery: account.Discovery{Account: account.Account{ID: 7}},
			})
			requireAddAccountForm(t, m)
			if m.syncStatus == "" {
				t.Fatal("no result in the status line")
			}
		})
	}
}
