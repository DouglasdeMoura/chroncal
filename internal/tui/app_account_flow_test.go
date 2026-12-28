package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/account"
)

func openCalendarManagerForTest(m *Model, params CalendarDialogParams) {
	m.calendarManager = NewCalendarManagerModel(m.calendars, m.hiddenCalendars, newThemedHelp(m.theme))
	m.calendarManager.theme = m.theme
	m.calendarManager = m.calendarManager.SetSize(m.width, m.height).OpenCalendar(params)
	m.calendarManagerOpen = true
}

// openAddAccountForTest opens the manager on the Add Account form.
func openAddAccountForTest(m *Model) {
	m.calendarManager = NewCalendarManagerModel(nil, nil, newThemedHelp(m.theme)).
		SetSize(m.width, m.height).OpenAccountConnection()
	m.calendarManagerOpen = true
}

func accountManagerOpen(m Model) bool {
	_, ok := m.calendarManager.AccountSettings()
	return m.calendarManagerOpen && ok
}

func TestAppCalendarDiscoveryOpensPickerInsideCalendarDialog(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	openAddAccountForTest(&m)
	m.syncing = true

	updated, _ := m.Update(accountDiscoveryReadyMsg{discovery: pickerDiscovery()})
	m = updated.(Model)
	if m.syncing || !m.calendarManagerOpen || m.calendarManager.calendarForm.discoveryPicker == nil {
		t.Fatalf("discovery transition: syncing=%v calendarDialog=%v picker=%v",
			m.syncing, m.calendarManagerOpen, m.calendarManager.calendarForm.discoveryPicker != nil)
	}
}

func TestAppNewAccountDiscoveryImportsAllUsableCalendarsImmediately(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	openAddAccountForTest(&m)
	m.syncing = true

	updated, cmd := m.Update(accountDiscoveryReadyMsg{
		discovery:      pickerDiscovery(),
		createdAccount: true,
	})
	m = updated.(Model)
	if cmd == nil || !m.syncing || m.calendarManagerOpen {
		t.Fatalf("automatic import transition: cmd=%v syncing=%v calendarDialog=%v",
			cmd, m.syncing, m.calendarManagerOpen)
	}
	if !strings.Contains(m.syncStatus, "all calendars") {
		t.Fatalf("automatic import status = %q", m.syncStatus)
	}
}

func TestAppNewAccountImportCompletionClearsDiscoveryPicker(t *testing.T) {
	m := NewModel(nil, "")
	openCalendarManagerForTest(&m, CalendarDialogParams{})
	m.calendarManager = m.calendarManager.ShowDiscovery(pickerDiscovery())
	m.pendingDiscoveryAccountID = 7
	m.pendingDiscoveryCreated = true
	m.syncing = true

	updated, _ := m.Update(accountImportFinishedMsg{created: 2, synced: 2})
	m = updated.(Model)
	if m.syncing || m.pendingDiscoveryCreated || m.pendingDiscoveryAccountID != 0 {
		t.Fatalf("import completion state: syncing=%v pending=%v/%d",
			m.syncing, m.pendingDiscoveryCreated, m.pendingDiscoveryAccountID)
	}
	if m.calendarManager.calendarForm.discoveryPicker != nil {
		t.Fatal("successful automatic import retained the discovery picker")
	}
}

func TestAppNewAccountWithoutUsableCalendarsSchedulesRollback(t *testing.T) {
	m := NewModel(nil, "")
	openCalendarManagerForTest(&m, CalendarDialogParams{})
	m.calendarManager = m.calendarManager.ShowDiscovery(pickerDiscovery())
	m.pendingDiscoveryAccountID = 7
	m.pendingDiscoveryCreated = true
	m.syncing = true

	updated, cmd := m.Update(accountImportFinishedMsg{})
	m = updated.(Model)
	if cmd == nil || !m.syncing || m.pendingDiscoveryCreated || m.pendingDiscoveryAccountID != 0 {
		t.Fatalf("rollback state: cmd=%v syncing=%v pending=%v/%d",
			cmd, m.syncing, m.pendingDiscoveryCreated, m.pendingDiscoveryAccountID)
	}
	if m.syncStatus != "Cancelling calendar discovery…" {
		t.Fatalf("rollback status = %q", m.syncStatus)
	}

	updated, _ = m.Update(calendarDiscoveryDiscardedMsg{})
	m = updated.(Model)
	if m.syncing || m.syncStatus != "Calendar discovery cancelled" {
		t.Fatalf("rollback completion: syncing=%v status=%q", m.syncing, m.syncStatus)
	}
	if m.calendarManager.calendarForm.discoveryPicker != nil {
		t.Fatal("rolled-back automatic import retained the discovery picker")
	}
}

func TestAppOAuthCalendarDiscoveryRecordsIntegratedPurpose(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	openCalendarManagerForTest(&m, CalendarDialogParams{})
	m.calendarManagerOpen = true
	req := CalendarDiscoveryRequestedMsg{
		ServerURL: "https://example.com/caldav", Username: "me@example.com",
		AuthType: "oauth2", OAuthClientID: "client.apps", OAuthClientSecret: "secret",
	}
	updated, cmd := m.Update(req)
	m = updated.(Model)
	if cmd == nil || !m.oauthFlowOpen || !m.oauthPurpose.calendarDiscovery {
		t.Fatalf("OAuth discovery state: flow=%v purpose=%v cmd=%v",
			m.oauthFlowOpen, m.oauthPurpose.calendarDiscovery, cmd)
	}
	if m.oauthPurpose.calendarDiscoveryMsg.Username != "me@example.com" {
		t.Fatalf("OAuth purpose lost discovery request: %+v", m.oauthPurpose.calendarDiscoveryMsg)
	}
	m.oauthFlow.Abort()
}

func TestAppCalendarDiscoveryCancelSchedulesTemporaryAccountCleanup(t *testing.T) {
	m := NewModel(nil, "")
	m.calendarManagerOpen = true
	m.pendingDiscoveryAccountID = 7
	m.pendingDiscoveryCreated = true

	updated, cmd := m.Update(AccountCalendarPickerClosedMsg{})
	m = updated.(Model)
	if cmd == nil || m.calendarManagerOpen || !m.syncing {
		t.Fatalf("cancel state: cmd=%v calendarDialog=%v syncing=%v", cmd, m.calendarManagerOpen, m.syncing)
	}
	if m.pendingDiscoveryAccountID != 0 || m.pendingDiscoveryCreated {
		t.Fatalf("temporary account state not cleared: id=%d created=%v",
			m.pendingDiscoveryAccountID, m.pendingDiscoveryCreated)
	}
}

func TestAppOAuthCalendarDiscoveryCancelReturnsToConnectionStep(t *testing.T) {
	m := NewModel(nil, "")
	openAddAccountForTest(&m)
	m.calendarManagerOpen = false // the sign-in window hides the form
	m.oauthFlowOpen = true
	m.oauthFlow.state = OAuthFlowWaiting
	m.oauthPurpose.calendarDiscovery = true

	updated, _ := m.Update(oauthFlowDoneMsg{err: context.Canceled})
	m = updated.(Model)
	if m.oauthFlowOpen || !m.calendarManagerOpen {
		t.Fatalf("OAuth cancel state: flow=%v calendarDialog=%v", m.oauthFlowOpen, m.calendarManagerOpen)
	}
}

func TestCalendarDiscoveryAccountNameUsesFriendlyUniqueSuggestion(t *testing.T) {
	accounts := []account.Account{
		{ID: 3, Name: "maildodouglas@gmail.com", DisplayName: "Google", Username: "maildodouglas@gmail.com"},
	}
	if got := calendarDiscoveryAccountName(accounts, "other@gmail.com"); got != "Google (2)" {
		t.Fatalf("second Google account name = %q, want %q", got, "Google (2)")
	}
	if got := calendarDiscoveryAccountName(accounts, "douglas.moura@jaya.tech"); got != "Jaya" {
		t.Fatalf("workspace account name = %q, want %q", got, "Jaya")
	}
}

func TestExistingCalendarDiscoveryAccountMatchesConnectionIdentity(t *testing.T) {
	accounts := []account.Account{
		{ID: 3, DisplayName: "First", ServerURL: "https://example.com/dav", AuthType: "basic", Username: "other"},
		{ID: 7, DisplayName: "Existing", ServerURL: "https://example.com/dav", AuthType: "basic", Username: "me@example.com"},
	}
	got, ok := existingCalendarDiscoveryAccount(
		accounts,
		CalendarDiscoveryRequestedMsg{
			ServerURL: " https://example.com/dav ",
			AuthType:  "BASIC",
			Username:  "me@example.com",
		},
	)
	if !ok || got.ID != 7 {
		t.Fatalf("matched account = %+v, %v; want ID 7", got, ok)
	}
}

func TestAppAccountSettingsRequestOpensCanonicalPanel(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {
			ID: 7, DisplayName: "Personal Google",
			ServerURL: "https://apidata.googleusercontent.com/caldav/v2/",
			AuthType:  "oauth2", Username: "douglas@example.com",
		},
	}
	m.calendars = map[int64]CalendarInfo{
		2: {Name: "Personal", AccountID: 7},
		3: {Name: "Família", AccountID: 7, LastSyncError: "token expired"},
		9: {Name: "Local"},
	}

	updated, cmd := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd != nil {
		t.Fatalf("opening Account settings returned command %T", cmd())
	}
	if !accountManagerOpen(m) {
		t.Fatal("Account settings did not open")
	}
	if !m.calendarManagerOpen || m.syncing || m.oauthPending || m.oauthFlowOpen {
		t.Fatalf("opening settings state: manager=%v syncing=%v oauthPending=%v oauth=%v",
			m.calendarManagerOpen, m.syncing, m.oauthPending, m.oauthFlowOpen)
	}
	if got := m.calendarManager.accountSettings.params; got.AccountID != 7 || got.DisplayName != "Personal Google" ||
		got.Username != "douglas@example.com" || got.Provider != "Google Account" ||
		got.ServerURL != "https://apidata.googleusercontent.com/caldav/v2/" ||
		got.CalendarCount != 2 || got.AttentionCount != 1 || got.AuthType != "oauth2" {
		t.Fatalf("Account settings params = %+v", got)
	}
}

func TestAppAccountSettingsRemoveConfirmsAccountIdentityAndKeepsCalendarsLocal(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2"},
	}
	m.calendars = map[int64]CalendarInfo{
		2: {Name: "Personal", AccountID: 7},
		3: {Name: "Família", AccountID: 7},
	}
	openCalendarManagerForTest(&m, CalendarDialogParams{
		ID: 2, AccountID: 7, AccountName: "Personal Google",
		Name: "Personal", Color: "#a6e3a1", RemoteLinked: true,
	})
	m.calendarManagerOpen = true // Edit Calendar remains underneath Account settings.
	m.calendarManager.calendarForm.form.Field(cdIdxName).(*TextField).SetValue("Unsaved personal rename")
	updated, _ := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)

	updated, cmd := m.Update(AccountSettingsRemoveRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd != nil || !m.confirmOpen || !accountManagerOpen(m) ||
		m.pending.target.accountID != 7 || m.pending.label != "Personal Google" {
		t.Fatalf("remove request: cmd=%v confirm=%v settings=%v pending=%d/%q",
			cmd, m.confirmOpen, accountManagerOpen(m),
			m.pending.target.accountID, m.pending.label)
	}
	plain := m.confirmDialog.form.Field(0).(*StaticField).Value()
	for _, want := range []string{
		"Remove account “Personal Google” from Chroncal?",
		"2 downloaded calendars will be kept as local calendars.",
		"Remote links and stored sign-in will be removed.",
		"Any unsaved calendar edits will be discarded.",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("remove confirmation missing %q:\n%s", want, plain)
		}
	}

	updated, cmd = m.Update(ConfirmDialogResultMsg{Confirmed: false})
	m = updated.(Model)
	if cmd != nil || m.confirmOpen || !accountManagerOpen(m) ||
		m.pending.target.accountID != 0 || m.pending.label != "" {
		t.Fatalf("cancel removal: cmd=%v confirm=%v settings=%v pending=%d/%q",
			cmd, m.confirmOpen, accountManagerOpen(m),
			m.pending.target.accountID, m.pending.label)
	}

	updated, _ = m.Update(AccountSettingsRemoveRequestedMsg{AccountID: 7})
	m = updated.(Model)
	updated, cmd = m.Update(ConfirmDialogResultMsg{Confirmed: true})
	m = updated.(Model)
	if cmd == nil || !m.syncing || accountManagerOpen(m) ||
		m.pending.target.accountID != 0 || m.pending.label != "" {
		t.Fatalf("confirm removal: cmd=%v syncing=%v settings=%v pending=%d/%q",
			cmd == nil, m.syncing, accountManagerOpen(m),
			m.pending.target.accountID, m.pending.label)
	}

	updated, reload := m.Update(accountRemovalFinishedMsg{accountID: 7, name: "Personal Google"})
	m = updated.(Model)
	if reload == nil || m.syncing || m.calendarManagerOpen ||
		!strings.Contains(m.syncStatus, "downloaded calendars are now local") {
		t.Fatalf("remove completion: reload=%v syncing=%v calendar=%v status=%q",
			reload == nil, m.syncing, m.calendarManagerOpen, m.syncStatus)
	}
}

func TestAppAccountRemovalCompletionPreservesUnrelatedCalendarEdit(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.syncing = true
	openCalendarManagerForTest(&m, CalendarDialogParams{
		ID: 9, AccountID: 8, AccountName: "Work",
		Name: "Work", Color: "#89b4fa", RemoteLinked: true,
	})
	m.calendarManager.calendarForm.form.Field(cdIdxName).(*TextField).SetValue("Unsaved work rename")
	m.calendarManagerOpen = true
	m.calendarManager = m.calendarManager.OpenAccount(AccountSettingsParams{
		AccountID: 8, DisplayName: "Work", Username: "work@example.com",
	})
	m.calendarManagerOpen = true

	updated, cmd := m.Update(accountRemovalFinishedMsg{
		accountID: 7, name: "Personal Google",
	})
	m = updated.(Model)
	if cmd == nil || m.syncing || !m.calendarManagerOpen || !accountManagerOpen(m) {
		t.Fatalf("unrelated completion: cmd=%v syncing=%v calendar=%v settings=%v",
			cmd == nil, m.syncing, m.calendarManagerOpen, accountManagerOpen(m))
	}
	if got := m.calendarManager.calendarForm.form.Field(cdIdxName).(*TextField).Value(); got != "Unsaved work rename" {
		t.Fatalf("unrelated edit changed to %q", got)
	}

	m.syncing = true
	updated, _ = m.Update(accountRemovalFinishedMsg{
		accountID: 7, name: "Personal Google", err: errors.New("keyring locked"),
	})
	m = updated.(Model)
	if !accountManagerOpen(m) || m.calendarManager.accountSettings.params.AccountID != 8 {
		t.Fatalf("failed stale removal replaced newer account settings: open=%v account=%d",
			accountManagerOpen(m), m.calendarManager.accountSettings.params.AccountID)
	}
}

func TestAppAccountSettingsManageUsesAccountOnlyDiscovery(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2", Username: "douglas@example.com"},
	}
	m.calendars = map[int64]CalendarInfo{
		2: {Name: "Personal", AccountID: 7},
		3: {Name: "Família", AccountID: 7},
	}
	updated, _ := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)

	updated, cmd := m.Update(AccountSettingsManageRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("Manage did not start account discovery")
	}
	if !m.syncing || !accountManagerOpen(m) || !m.calendarManagerOpen {
		t.Fatalf("Manage start: syncing=%v settings=%v manager=%v",
			m.syncing, accountManagerOpen(m), m.calendarManagerOpen)
	}
	generation := m.accountManagementGeneration
	if generation == 0 || m.pendingAccountManagementID != 7 {
		t.Fatalf("management identity: generation=%d account=%d", generation, m.pendingAccountManagementID)
	}

	// Lifecycle completions must bypass whichever overlay happens to be open.
	updated, _ = m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if !accountManagerOpen(m) {
		t.Fatal("precondition: Account settings did not reopen during discovery")
	}

	discovery := pickerDiscovery()
	discovery.Account.ID = 7
	updated, _ = m.Update(accountManagementDiscoveryReadyMsg{
		discovery: discovery, accountID: 7, generation: generation,
	})
	m = updated.(Model)
	if m.syncing || !m.calendarManagerOpen ||
		m.calendarManager.Screen() != CalendarManagerScreenAccountCalendars {
		t.Fatalf("Manage completion: syncing=%v manager=%v screen=%v",
			m.syncing, m.calendarManagerOpen, m.calendarManager.Screen())
	}
	picker := m.calendarManager.DiscoveryPicker()
	if picker == nil || !picker.manage || picker.discovery.Account.ID != 7 {
		t.Fatalf("embedded management picker = %+v", picker)
	}

	updated, _ = m.Update(calendarsLoadedMsg{
		calendars: m.calendars,
		accounts: map[int64]account.Account{
			7: {ID: 7, DisplayName: "Reloaded Google", AuthType: "oauth2"},
		},
	})
	m = updated.(Model)
	if got := m.accounts[7].DisplayName; got != "Reloaded Google" {
		t.Fatalf("manager swallowed calendar reload: account name = %q", got)
	}

	updated, cmd = m.Update(AccountCalendarsReconcileRequestedMsg{
		AccountID: 7, SelectedPaths: []string{"/personal/"},
	})
	m = updated.(Model)
	if cmd == nil || !m.syncing || !m.calendarManagerOpen {
		t.Fatalf("Manage save: cmdNil=%v syncing=%v manager=%v",
			cmd == nil, m.syncing, m.calendarManagerOpen)
	}
	updated, _ = m.Update(accountSelectionFinishedMsg{accountManagement: true})
	m = updated.(Model)
	if !m.calendarManagerOpen ||
		m.calendarManager.Screen() != CalendarManagerScreenAccount {
		t.Fatalf("Manage completion did not restore account inspector: manager=%v screen=%v",
			m.calendarManagerOpen, m.calendarManager.Screen())
	}
}

func TestAppClosingManagerInvalidatesPendingAccountDiscovery(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2"},
	}

	updated, _ := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)
	updated, cmd := m.Update(AccountSettingsManageRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd == nil || !m.syncing {
		t.Fatal("precondition: account discovery did not start")
	}
	generation := m.accountManagementGeneration

	updated, _ = m.Update(CalendarManagerClosedMsg{})
	m = updated.(Model)
	if m.calendarManagerOpen || m.syncing || m.pendingAccountManagementID != 0 ||
		m.accountManagementGeneration == generation {
		t.Fatalf("close left discovery active: open=%v syncing=%v pending=%d generation=%d",
			m.calendarManagerOpen, m.syncing, m.pendingAccountManagementID,
			m.accountManagementGeneration)
	}

	discovery := pickerDiscovery()
	discovery.Account.ID = 7
	updated, _ = m.Update(accountManagementDiscoveryReadyMsg{
		discovery: discovery, accountID: 7, generation: generation,
	})
	m = updated.(Model)
	if m.calendarManagerOpen {
		t.Fatal("stale account discovery reopened the closed Calendars manager")
	}
}

func TestCalendarReloadRefreshesOpenAccountInspectorCounts(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2"},
	}
	m.calendars = map[int64]CalendarInfo{
		42: {Name: "Personal", AccountID: 7},
	}
	updated, _ := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)

	reloaded := map[int64]CalendarInfo{
		42: {Name: "Personal", AccountID: 7},
		43: {Name: "Work", AccountID: 7, LastSyncError: "permission denied"},
	}
	updated, _ = m.Update(calendarsLoadedMsg{calendars: reloaded, accounts: m.accounts})
	m = updated.(Model)
	settings, ok := m.calendarManager.AccountSettings()
	if !ok || settings.params.CalendarCount != 2 || settings.params.AttentionCount != 1 {
		t.Fatalf("refreshed account params = %+v ok=%v", settings, ok)
	}
}

func TestAppAccountSettingsSyncRunsInUnifiedInspector(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2"},
	}
	m.calendars = map[int64]CalendarInfo{
		42: {Name: "Personal", AccountID: 7, AccountName: "Personal Google"},
	}

	updated, _ := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)
	updated, cmd := m.Update(AccountSettingsSyncRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd == nil || !m.syncing || !m.calendarManagerOpen ||
		m.calendarManager.Screen() != CalendarManagerScreenAccount {
		t.Fatalf("Sync start: cmdNil=%v syncing=%v manager=%v screen=%v",
			cmd == nil, m.syncing, m.calendarManagerOpen, m.calendarManager.Screen())
	}
	if got := m.syncStatus; got != "Syncing Personal Google…" {
		t.Fatalf("sync status = %q", got)
	}

	updated, reload := m.Update(syncFinishedMsg{summary: "Personal Google: pulled 2", reload: true})
	m = updated.(Model)
	if reload == nil || m.syncing || !m.calendarManagerOpen ||
		m.calendarManager.Screen() != CalendarManagerScreenAccount {
		t.Fatalf("Sync finish: reloadNil=%v syncing=%v manager=%v screen=%v",
			reload == nil, m.syncing, m.calendarManagerOpen, m.calendarManager.Screen())
	}
	if got := m.syncStatus; got != "Personal Google: pulled 2" {
		t.Fatalf("completion status = %q", got)
	}
}

func TestAppAccountSettingsRenameOpensAccountScopedDialog(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2", Username: "douglas@example.com"},
	}
	openCalendarManagerForTest(&m, CalendarDialogParams{
		ID: 2, AccountID: 7, AccountName: "Personal Google",
		Name: "Personal", Color: "#a6e3a1", RemoteLinked: true,
	})
	m.calendarManager.calendarForm.form.Field(cdIdxName).(*TextField).SetValue("Unsaved calendar title")
	m.calendarManagerOpen = true
	updated, _ := m.Update(AccountSettingsRequestedMsg{AccountID: 7})
	m = updated.(Model)

	updated, cmd := m.Update(AccountSettingsRenameRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd != nil {
		t.Fatalf("Rename open returned command %T", cmd())
	}
	if !accountManagerOpen(m) || !m.accountRenameOpen {
		t.Fatalf("Rename open: settings=%v rename=%v", accountManagerOpen(m), m.accountRenameOpen)
	}

	updated, _ = m.Update(accountRenameCancelledMsg{})
	m = updated.(Model)
	if m.accountRenameOpen || !accountManagerOpen(m) {
		t.Fatalf("Rename cancel: settings=%v rename=%v", accountManagerOpen(m), m.accountRenameOpen)
	}

	updated, _ = m.Update(AccountSettingsRenameRequestedMsg{AccountID: 7})
	m = updated.(Model)
	m.accountRename.form.Field(0).(*TextField).SetValue("Attempted Google")
	updated, cmd = m.Update(AccountRenameRequestedMsg{AccountID: 7, Name: "Attempted Google"})
	m = updated.(Model)
	if cmd == nil || !m.syncing || m.accountRenameOpen {
		t.Fatalf("Rename submit: cmd=%v syncing=%v rename=%v", cmd == nil, m.syncing, m.accountRenameOpen)
	}
	updated, _ = m.Update(accountRenameFinishedMsg{err: errors.New("name conflict")})
	m = updated.(Model)
	if !m.accountRenameOpen || m.accountRename.form.Field(0).(*TextField).Value() != "Attempted Google" {
		t.Fatalf("Rename failure lost form: open=%v value=%q",
			m.accountRenameOpen, m.accountRename.form.Field(0).(*TextField).Value())
	}
	if got := m.accountRename.form.Error(); got != "name conflict" {
		t.Fatalf("Rename field error = %q, want name conflict", got)
	}
	m.syncStatus = "Account rename failed"
	m.statusToken = 9
	updated, _ = m.Update(syncStatusExpiredMsg{token: 9})
	m = updated.(Model)
	if m.syncStatus != "" {
		t.Fatalf("Rename dialog swallowed status expiry: %q", m.syncStatus)
	}
	updated, _ = m.Update(accountRenameCancelledMsg{})
	m = updated.(Model)

	updated, _ = m.Update(AccountSettingsRenameRequestedMsg{AccountID: 7})
	m = updated.(Model)
	updated, cmd = m.Update(AccountRenameRequestedMsg{AccountID: 7, Name: "Renamed Google"})
	m = updated.(Model)
	if cmd == nil || !m.syncing || m.accountRenameOpen {
		t.Fatalf("Rename retry: cmd=%v syncing=%v rename=%v", cmd == nil, m.syncing, m.accountRenameOpen)
	}
	updated, _ = m.Update(AccountSettingsClosedMsg{})
	m = updated.(Model)
	m.paletteOpen = true
	renamed := account.Account{
		ID: 7, DisplayName: "Renamed Google", AuthType: "oauth2", Username: "douglas@example.com",
	}
	updated, _ = m.Update(accountRenameFinishedMsg{account: renamed})
	m = updated.(Model)
	if got := m.accounts[7].DisplayName; m.syncing || got != "Renamed Google" {
		t.Fatalf("Rename completion behind palette: syncing=%v name=%q",
			m.syncing, m.accounts[7].DisplayName)
	}
	if got := m.calendarManager.calendarForm.form.Field(cdIdxName).(*TextField).Value(); got != "Unsaved calendar title" {
		t.Fatalf("Rename completion changed calendar draft to %q", got)
	}
	if view := stripANSI(m.calendarManager.calendarForm.View()); !strings.Contains(view, "Renamed Google ›") {
		t.Fatalf("Rename completion left stale calendar account context:\n%s", view)
	}
}

func accountManagementAppModel(t *testing.T) Model {
	t.Helper()
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	m.accounts = map[int64]account.Account{
		7: {ID: 7, DisplayName: "Personal Google", AuthType: "oauth2"},
	}
	m.calendars = map[int64]CalendarInfo{
		42: {Name: "Personal", IsDefault: false, AccountID: 7},
		99: {Name: "Local", IsDefault: true},
	}
	m.calendarManager = NewCalendarManagerModel(
		m.calendars, nil, newThemedHelp(m.theme),
	).OpenAccountCalendars(pickerDiscovery()).SetSize(m.width, m.height)
	m.calendarManagerOpen = true
	return m
}
func TestAppAccountReorderUpdatesSidebarAndSurvivesRacingReload(t *testing.T) {
	m := accountManagementAppModel(t)
	m.calendars[100] = CalendarInfo{Name: "Work", AccountID: 9, AccountName: "Work"}
	m.calendars[42] = CalendarInfo{Name: "Personal", AccountID: 7, AccountName: "Personal"}
	m.sidebar = m.sidebar.SetList(m.sidebar.List().SetItems(sortedCalendarListItems(m.calendars)))

	updated, cmd := m.Update(AccountReorderedMsg{IDs: []int64{9, 7}})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("account reorder did not schedule persistence")
	}
	if m.calendars[100].AccountOrder != 0 || m.calendars[42].AccountOrder != 1 {
		t.Fatalf("optimistic account order = work:%d personal:%d",
			m.calendars[100].AccountOrder, m.calendars[42].AccountOrder)
	}

	stale := map[int64]CalendarInfo{
		42:  {Name: "Personal", AccountID: 7, AccountName: "Personal", AccountOrder: 0},
		99:  {Name: "Local"},
		100: {Name: "Work", AccountID: 9, AccountName: "Work", AccountOrder: 1},
	}
	updated, _ = m.Update(calendarsLoadedMsg{calendars: stale})
	m = updated.(Model)
	if m.calendars[100].AccountOrder != 0 || m.calendars[42].AccountOrder != 1 {
		t.Fatalf("racing reload reverted account order = %+v", m.calendars)
	}

	updated, _ = m.Update(accountOrderSavedMsg{ids: []int64{9, 7}})
	m = updated.(Model)
	if len(m.pendingAccountOrder) != 0 {
		t.Fatalf("confirmed account order remains pending: %+v", m.pendingAccountOrder)
	}
}
func TestAppAccountReorderSerializesLatestOrder(t *testing.T) {
	m := accountManagementAppModel(t)
	m.calendars[100] = CalendarInfo{Name: "Work", AccountID: 9, AccountName: "Work"}

	updated, firstSave := m.Update(AccountReorderedMsg{IDs: []int64{9, 7}})
	m = updated.(Model)
	if firstSave == nil {
		t.Fatal("first account reorder did not start a save")
	}
	updated, secondSave := m.Update(AccountReorderedMsg{IDs: []int64{7, 9}})
	m = updated.(Model)
	if secondSave != nil {
		t.Fatal("second account reorder started concurrently instead of being coalesced")
	}

	updated, latestSave := m.Update(accountOrderSavedMsg{ids: []int64{9, 7}})
	m = updated.(Model)
	if latestSave == nil || !m.accountOrderSaveInFlight {
		t.Fatalf("older completion did not start latest save: command=%v inFlight=%v",
			latestSave, m.accountOrderSaveInFlight)
	}
	updated, finalCmd := m.Update(accountOrderSavedMsg{ids: []int64{7, 9}})
	m = updated.(Model)
	if finalCmd != nil || m.accountOrderSaveInFlight || len(m.pendingAccountOrder) != 0 {
		t.Fatalf("latest completion state: command=%v inFlight=%v pending=%+v",
			finalCmd, m.accountOrderSaveInFlight, m.pendingAccountOrder)
	}
}

func TestAppAccountReorderFailureRollsBackOptimisticOrder(t *testing.T) {
	m := accountManagementAppModel(t)
	m.calendars[100] = CalendarInfo{Name: "Work", AccountID: 9, AccountName: "Work"}

	updated, _ := m.Update(AccountReorderedMsg{IDs: []int64{9, 7}})
	m = updated.(Model)
	updated, rollback := m.Update(accountOrderSavedMsg{
		ids: []int64{9, 7},
		err: errors.New("database busy"),
	})
	m = updated.(Model)
	if rollback == nil {
		t.Fatal("failed account reorder did not schedule a database reload")
	}
	if m.accountOrderSaveInFlight || len(m.pendingAccountOrder) != 0 {
		t.Fatalf("failed account order remains optimistic: inFlight=%v pending=%+v",
			m.accountOrderSaveInFlight, m.pendingAccountOrder)
	}
}

func TestAppAccountCalendarAddOnlySelectionStartsWithoutConfirmation(t *testing.T) {
	m := accountManagementAppModel(t)
	updated, cmd := m.Update(AccountCalendarsReconcileRequestedMsg{
		AccountID:     7,
		SelectedPaths: []string{"/primary/", "/personal/"},
	})
	m = updated.(Model)

	if cmd == nil || !m.syncing || m.confirmOpen {
		t.Fatalf("add-only selection: cmd=%v syncing=%v confirm=%v",
			cmd, m.syncing, m.confirmOpen)
	}
}

func TestAppAccountCalendarRemovalRequiresDestructiveConfirmation(t *testing.T) {
	m := accountManagementAppModel(t)
	openCalendarManagerForTest(&m, CalendarDialogParams{
		ID: 42, AccountID: 7, AccountName: "Personal Google",
		Name: "Personal", Color: "#a6e3a1", RemoteLinked: true,
	})
	m.calendarManager.calendarForm.form.Field(cdIdxName).(*TextField).SetValue("Unsaved rename")
	m.calendarManager = m.calendarManager.OpenAccountCalendars(pickerDiscovery()).SetSize(m.width, m.height)
	m.calendarManagerOpen = true
	updated, cmd := m.Update(AccountCalendarsReconcileRequestedMsg{
		AccountID:     7,
		SelectedPaths: []string{"/primary/"},
	})
	m = updated.(Model)

	if cmd != nil || !m.confirmOpen || !m.calendarManagerOpen || m.pending.target.selection == nil {
		t.Fatalf("removal selection: cmd=%v confirm=%v manager=%v pending=%v",
			cmd, m.confirmOpen, m.calendarManagerOpen, m.pending.target.selection)
	}
	plain := stripANSI(m.confirmDialog.View())
	for _, want := range []string{
		"Remove “Personal” from Chroncal?",
		"Nothing will be deleted from the server.",
		"changes not yet uploaded",
		"unsaved calendar edits",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("removal confirmation missing %q:\n%s", want, plain)
		}
	}

	updated, cmd = m.Update(ConfirmDialogResultMsg{Confirmed: false})
	m = updated.(Model)
	if cmd != nil || m.confirmOpen || m.pending.target.selection != nil || !m.calendarManagerOpen {
		t.Fatalf("cancel removal: cmd=%v confirm=%v pending=%v manager=%v",
			cmd, m.confirmOpen, m.pending.target.selection, m.calendarManagerOpen)
	}

	updated, _ = m.Update(AccountCalendarsReconcileRequestedMsg{
		AccountID: 7, SelectedPaths: []string{"/primary/"},
	})
	m = updated.(Model)
	updated, cmd = m.Update(ConfirmDialogResultMsg{Confirmed: true})
	m = updated.(Model)
	if cmd == nil || !m.syncing || !m.calendarManagerOpen {
		t.Fatalf("confirmed removal: cmdNil=%v syncing=%v manager=%v",
			cmd == nil, m.syncing, m.calendarManagerOpen)
	}
	updated, _ = m.Update(accountSelectionFinishedMsg{
		accountManagement: true,
		removed:           1,
		removedIDs:        []int64{42},
	})
	m = updated.(Model)
	if m.calendarManagerOpen {
		t.Fatal("removing the edited calendar left its stale editor open")
	}
}

func TestAppAccountCalendarDefaultRemovalOffersKeptAndNewReplacements(t *testing.T) {
	m := accountManagementAppModel(t)
	info := m.calendars[42]
	info.IsDefault = true
	m.calendars[42] = info
	info = m.calendars[99]
	info.IsDefault = false
	m.calendars[99] = info

	updated, cmd := m.Update(AccountCalendarsReconcileRequestedMsg{
		AccountID:     7,
		SelectedPaths: []string{"/primary/"},
	})
	m = updated.(Model)
	if cmd != nil || !m.choiceOpen || m.confirmOpen || len(m.pending.target.defaultCands) != 2 {
		t.Fatalf("default removal: cmd=%v choice=%v confirm=%v candidates=%+v",
			cmd, m.choiceOpen, m.confirmOpen, m.pending.target.defaultCands)
	}
	plain := stripANSI(m.choiceDialog.View())
	for _, want := range []string{"Choose a new default", "Local", "Primary"} {
		if !strings.Contains(plain, want) {
			t.Errorf("default replacement dialog missing %q:\n%s", want, plain)
		}
	}

	newPathChoice := -1
	for idx, candidate := range m.pending.target.defaultCands {
		if candidate.path == "/primary/" {
			newPathChoice = idx
			break
		}
	}
	if newPathChoice < 0 {
		t.Fatalf("newly selected calendar is not a default candidate: %+v", m.pending.target.defaultCands)
	}
	updated, _ = m.Update(ChoiceDialogResultMsg{Choice: newPathChoice})
	m = updated.(Model)
	if m.choiceOpen || !m.confirmOpen || m.pending.target.selection == nil ||
		m.pending.target.selection.params.NewDefaultPath != "/primary/" {
		t.Fatalf("replacement choice: choice=%v confirm=%v pending=%+v",
			m.choiceOpen, m.confirmOpen, m.pending.target.selection)
	}
}

func TestAppAccountCalendarDefaultCandidatesSanitizeRemoteNames(t *testing.T) {
	m := accountManagementAppModel(t)
	personal := m.calendars[42]
	personal.IsDefault = true
	m.calendars[42] = personal
	local := m.calendars[99]
	local.IsDefault = false
	m.calendars[99] = local
	m.calendarManager.accountPicker.discovery.Calendars[1].Name = "\x1b]8;;https://evil.example\aOwned\x1b]8;;\a"

	updated, cmd := m.Update(AccountCalendarsReconcileRequestedMsg{
		AccountID:     7,
		SelectedPaths: []string{"/primary/", "/holidays/"},
	})
	m = updated.(Model)
	if cmd != nil || !m.choiceOpen {
		t.Fatalf("unsafe default candidate: cmd=%v choice=%v", cmd, m.choiceOpen)
	}
	if view := m.choiceDialog.View(); strings.Contains(view, "\x1b]8;;") || strings.Contains(view, "\a") {
		t.Fatalf("default candidate emitted terminal controls: %q", view)
	}
}

func TestAppRemovingEveryAccountCalendarAlsoRemovesAccount(t *testing.T) {
	m := accountManagementAppModel(t)
	updated, cmd := m.Update(AccountCalendarsReconcileRequestedMsg{AccountID: 7})
	m = updated.(Model)
	if cmd != nil || !m.confirmOpen || m.pending.target.selection == nil {
		t.Fatalf("empty selection: cmd=%v confirm=%v pending=%v",
			cmd, m.confirmOpen, m.pending.target.selection)
	}
	plain := strings.Join(strings.Fields(stripANSI(m.confirmDialog.View())), " ")
	for _, want := range []string{"stored", "sign-in", "Remove Account"} {
		if !strings.Contains(plain, want) {
			t.Errorf("empty-account confirmation missing %q:\n%s", want, plain)
		}
	}

	updated, cmd = m.Update(ConfirmDialogResultMsg{Confirmed: true})
	m = updated.(Model)
	if cmd == nil || !m.syncing || m.pending.target.selection != nil {
		t.Fatalf("confirmed empty selection: cmd=%v syncing=%v pending=%v",
			cmd, m.syncing, m.pending.target.selection)
	}
}

// TestAppNewAccountWithOnlyLinkedCalendarsOpensThePicker gives a new account
// a discovery where other local calendars link each usable collection. The
// automatic import has nothing to add, so the picker must stay open: its
// detail tells the user why (issue #874). A cancel then removes the account.
func TestAppNewAccountWithOnlyLinkedCalendarsOpensThePicker(t *testing.T) {
	m := NewModel(nil, "")
	m.width, m.height = 120, 40
	openAddAccountForTest(&m)
	m.syncing = true

	discovery := pickerDiscovery()
	discovery.Calendars[0].LinkedBy = "Loc"
	discovery.Calendars[1].LinkedBy = "Loc 2"
	discovery.Calendars[2].Imported, discovery.Calendars[2].CalendarID = false, 0
	discovery.Calendars[2].LinkedBy = "Loc 3"
	updated, _ := m.Update(accountDiscoveryReadyMsg{discovery: discovery, createdAccount: true})
	m = updated.(Model)
	if m.syncing || !m.calendarManagerOpen || m.calendarManager.calendarForm.discoveryPicker == nil || !m.pendingDiscoveryCreated {
		t.Fatalf("transition: syncing=%v calendarDialog=%v picker=%v pendingCreated=%v; want the open picker",
			m.syncing, m.calendarManagerOpen, m.calendarManager.calendarForm.discoveryPicker != nil, m.pendingDiscoveryCreated)
	}
}

// TestCalendarDiscoveryBlockedByOAuthPending checks that Add Account waits
// while a Re-authenticate request loads or stores the credential. In that
// window oauthPending is true and the OAuth modal is not open yet, or is
// closed again.
func TestCalendarDiscoveryBlockedByOAuthPending(t *testing.T) {
	for _, authType := range []string{"basic", "oauth2"} {
		t.Run(authType, func(t *testing.T) {
			m := NewModel(nil, "")
			m.oauthPending = true
			m.oauthPurpose = oauthFlowPurpose{accountID: 7, accountName: "Work"}
			m.calendarManager = m.calendarManager.OpenAccountConnection()
			m.calendarManagerOpen = true

			updated, cmd := m.Update(CalendarDiscoveryRequestedMsg{
				ServerURL:         "https://example.com/dav",
				Username:          "me@example.com",
				AuthType:          authType,
				Secret:            "secret",
				OAuthClientID:     "client",
				OAuthClientSecret: "client-secret",
			})
			m = updated.(Model)
			if cmd != nil || m.syncing || m.oauthFlowOpen {
				t.Fatalf("discovery started: cmd=%v syncing=%v flow=%v", cmd != nil, m.syncing, m.oauthFlowOpen)
			}
			if !m.oauthPending || m.oauthPurpose.calendarDiscovery || m.oauthPurpose.accountID != 7 {
				t.Fatalf("re-authentication state changed: pending=%v purpose=%+v", m.oauthPending, m.oauthPurpose)
			}
			form, ok := m.calendarManager.CalendarForm()
			if !ok || !strings.Contains(form.testStatus, discoveryBlockedText) {
				t.Fatal("blocked Add Account shows no message on the form")
			}

			// The re-authentication ends. The next submit starts and
			// removes the message.
			m.oauthPending = false
			updated, cmd = m.Update(CalendarDiscoveryRequestedMsg{
				ServerURL:         "https://example.com/dav",
				Username:          "me@example.com",
				AuthType:          authType,
				Secret:            "secret",
				OAuthClientID:     "client",
				OAuthClientSecret: "client-secret",
			})
			m = updated.(Model)
			if cmd == nil {
				t.Fatal("discovery did not start after the re-authentication ended")
			}
			if form, ok := m.calendarManager.CalendarForm(); ok && form.testStatus != "" {
				t.Fatalf("accepted Add Account keeps the old message %q", form.testStatus)
			}
		})
	}
}

// TestCalendarDiscoverySecondSubmitShowsNoMessage checks that a second
// Enter during the own Add Account discovery shows no blocked message.
func TestCalendarDiscoverySecondSubmitShowsNoMessage(t *testing.T) {
	m := NewModel(nil, "")
	m.calendarManager = m.calendarManager.OpenAccountConnection()
	m.calendarManagerOpen = true
	m.syncing = true

	updated, cmd := m.Update(CalendarDiscoveryRequestedMsg{
		ServerURL: "https://example.com/dav", Username: "me", AuthType: "basic", Secret: "secret",
	})
	m = updated.(Model)
	if cmd != nil {
		t.Fatal("second submit started a discovery")
	}
	if form, ok := m.calendarManager.CalendarForm(); !ok || form.testStatus != "" {
		t.Fatalf("second submit shows %q", form.testStatus)
	}
}
