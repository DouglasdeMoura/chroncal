package tui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/event"
)

var errRefusedSecret = fmt.Errorf("store: %w", auth.ErrPlaintextRequired)

// typedAccount is an Add Account request with a value in each field.
var typedAccount = CalendarDiscoveryRequestedMsg{
	ServerURL: "https://dav.example.com/", Username: "dana@example.com",
	AuthType: "bearer", Secret: "hunter2", AllowInsecure: true,
}

// runningAddAccount returns a model whose Add Account request runs.
func runningAddAccount(t *testing.T, req CalendarDiscoveryRequestedMsg) Model {
	t.Helper()
	m := syncGateModel()
	m = updateModel(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	m = updateModel(t, m, CalendarManagerRequestedMsg{Target: CalendarManagerTargetAccountConnect})
	m.calendarManager = m.calendarManager.FillAccountConnection(req)
	if !calendarAuthIsOAuth(req.AuthType) {
		m.calendarManager.calendarForm.form.FormTextField(calDAVIdxSecret).SetValue(req.Secret)
	}
	return updateModel(t, m, req)
}

func openEventFormForTest(t *testing.T, m Model) Model {
	t.Helper()
	form, cmd := NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), m.theme)
	form.titleField.SetValue("New event")
	m, _ = m.openEventForm(form, cmd)
	return m
}

// Keys that the user typed for the form never open or confirm the plaintext
// prompt. Only the button opens it, and Cancel has the focus.
func TestRefusalOpensNoPlaintextPrompt(t *testing.T) {
	for _, authType := range []string{"basic", "bearer", "oauth2"} {
		t.Run(authType, func(t *testing.T) {
			m := syncGateModel()
			m.app = &app.App{}
			openAddAccountForTest(&m)
			req := typedAccount
			req.AuthType, req.OAuthClientID = authType, "cid"
			m.calendarManager = m.calendarManager.FillAccountConnection(req)
			secret := calDAVIdxSecret
			if authType == "oauth2" {
				secret = calDAVIdxOAuthClientSecret
			}
			m.calendarManager.calendarForm.form.FormTextField(secret).SetValue("hunter2")
			focused := m.calendarManager.calendarForm.form.Focused()
			m = updateModel(t, m, accountDiscoveryReadyMsg{err: errRefusedSecret})
			form := m.calendarManager.calendarForm
			if form.form.Focused() != focused || !strings.Contains(strings.Join(strings.Fields(stripANSI(form.testStatus)), " "), "No keyring is available. The "+secretNoun(authType)+" was not saved.") {
				t.Fatalf("focus = %d, want %d; error = %q", form.form.Focused(), focused, form.testStatus)
			}
			for _, k := range []tea.KeyPressMsg{keyPressMsg("y"), {Code: tea.KeyTab}, {Code: tea.KeyEnter}, keyPressMsg("y")} {
				m = updateModel(t, m, k)
				if m.confirmOpen {
					t.Fatalf("%q opened the prompt", k.String())
				}
			}
			m = pressPlaintextButton(t, m)
			_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			if findMsg[ConfirmDialogResultMsg](t, cmd).Confirmed {
				t.Fatal("Enter confirmed the prompt")
			}
			_, cmd = m.Update(keyPressMsg("y"))
			if !findMsg[ConfirmDialogResultMsg](t, cmd).Confirmed {
				t.Fatal("the usual confirm key does not work")
			}
		})
	}
}

// A button that appears moves no focus, also when a button has the focus.
func TestShowUtilityActionKeepsFocus(t *testing.T) {
	press := func() tea.Msg { return nil }
	form := NewForm("Save", DefaultFormStyles(), FormItem{Label: "Name", Field: NewTextField("")})
	form.SetActionButton("Test", Button, press)
	for name, index := range map[string]func(Form) int{
		"field":  func(Form) int { return 0 },
		"submit": Form.submitIndex,
		"test":   func(f Form) int { return f.actionIndex(f.actionButton("Test")) },
		"cancel": Form.cancelIndex,
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := form.focusIndex(index(form))
			f.ShowUtilityAction("More…", Button, press)
			f.ShowUtilityAction("More…", Button, press)
			if f.Focused() != index(f) || len(f.actionButtons) != 2 {
				t.Fatalf("focus = %d, want %d; buttons = %d", f.Focused(), index(f), len(f.actionButtons))
			}
			f.HideAction("More…")
			if f.Focused() != index(f) || len(f.actionButtons) != 1 || len(form.actionButtons) != 1 {
				t.Fatalf("after hide: focus = %d, want %d", f.Focused(), index(f))
			}
		})
	}
}

// The user can replace the refused password by a password command. Nothing
// then needs plaintext storage, so the request goes on with no prompt.
func TestPlaintextButtonSkipsThePromptForACommand(t *testing.T) {
	m := syncGateModel()
	openAddAccountForTest(&m)
	req := CalendarDiscoveryRequestedMsg{ServerURL: "https://dav.example.com/", Username: "dana", AuthType: "basic", SecretCommand: "pass show dav"}
	m = updateModel(t, m, PlaintextOptInRequestedMsg{Retry: req})
	if m.confirmOpen || !m.syncing {
		t.Fatalf("prompt = %v, syncing = %v; want the usual request", m.confirmOpen, m.syncing)
	}
}

// The sign-in window shows the refusal of a Google account. The form behind it
// then offers the button.
func TestRefusedSignInReturnsToTheFormWithTheButton(t *testing.T) {
	req := typedAccount
	req.AuthType, req.OAuthClientID, req.OAuthClientSecret = "oauth2", "cid", "client-secret"
	m := runningAddAccount(t, req)
	m = updateModel(t, m, oauthFlowStartedMsg{err: errRefusedSecret})
	if !m.oauthFlowOpen || m.confirmOpen {
		t.Fatalf("modal = %v, prompt = %v", m.oauthFlowOpen, m.confirmOpen)
	}
	m = updateModel(t, m, oauthFlowClosedMsg{})
	if !m.calendarManagerOpen || m.calendarManager.calendarForm.form.actionButton(plaintextButtonLabel) < 0 {
		t.Fatal("the form has no plaintext button")
	}
}

// A sign-in of an existing account has no form, so the status line names the
// way back.
func TestRefusedReauthNamesTheWayBack(t *testing.T) {
	for _, msg := range []tea.Msg{
		accountReauthReadyMsg{accountID: 7, err: errRefusedSecret},
		oauthCredentialStoredMsg{accountID: 7, err: errRefusedSecret},
	} {
		m := updateModel(t, syncGateModel(), msg)
		if m.confirmOpen || !strings.Contains(m.syncStatus, "security.allow_plaintext") || !strings.Contains(m.syncStatus, "sign in again") {
			t.Fatalf("%T: prompt = %v, status = %q", msg, m.confirmOpen, m.syncStatus)
		}
	}
}

// The user left Add Account for another form. The next Add Account form has
// the values of the failed request, but no secret.
func TestFailedAddAccountKeepsAFilledForm(t *testing.T) {
	leave := map[string]func(*testing.T, Model) Model{
		"event form": func(t *testing.T, m Model) Model {
			m = updateModel(t, m, CalendarManagerClosedMsg{})
			return openEventFormForTest(t, m)
		},
		"other calendar": func(t *testing.T, m Model) Model {
			return updateModel(t, m, CalendarManagerRequestedMsg{Target: CalendarManagerTargetLocalCreate})
		},
	}
	for name, open := range leave {
		for _, err := range []error{errors.New("server down"), errRefusedSecret} {
			t.Run(name+"/"+err.Error(), func(t *testing.T) {
				m := open(t, runningAddAccount(t, typedAccount))
				m = updateModel(t, m, accountDiscoveryReadyMsg{err: err})
				if m.confirmOpen || !strings.Contains(m.syncStatus, "open Add Account") {
					t.Fatalf("prompt = %v, status = %q", m.confirmOpen, m.syncStatus)
				}
				if form := m.calendarManager.calendarForm; form != nil && form.accountConnection {
					t.Fatal("the hidden form still holds the password")
				}
				if m.addAccountDraft == nil || m.addAccountDraft.req.Secret != "" {
					t.Fatalf("draft = %+v, want the values with no secret", m.addAccountDraft)
				}
				m.formOpen = false
				m = updateModel(t, m, CalendarManagerRequestedMsg{Target: CalendarManagerTargetAccountConnect})
				f := m.calendarManager.calendarForm.form
				if f.FormTextField(calDAVIdxServer).Value() != typedAccount.ServerURL ||
					f.FormTextField(calDAVIdxUsername).Value() != typedAccount.Username ||
					f.FormSelectField(calDAVIdxAuth).Value() != "bearer" ||
					f.FormTextField(calDAVIdxSecret).Value() != "" ||
					!f.FormCheckboxField(calDAVIdxBearerAllowInsecure).Checked() {
					t.Fatalf("the form lost the typed values:\n%s", f.View())
				}
				if m.calendarManager.calendarForm.testStatus == "" {
					t.Fatal("the form does not show the error")
				}
				if offered := f.actionButton(plaintextButtonLabel) >= 0; offered != errors.Is(err, auth.ErrPlaintextRequired) {
					t.Fatalf("plaintext button = %v", offered)
				}
				m = updateModel(t, m, CalendarManagerRequestedMsg{Target: CalendarManagerTargetAccountConnect})
				if got := m.calendarManager.calendarForm.form.FormTextField(calDAVIdxUsername).Value(); got != "" {
					t.Fatalf("a later form starts with %q", got)
				}
			})
		}
	}
}

// A refused credential update keeps no password while another form is open.
func TestRefusedCredentialUpdateDropsTheHiddenPassword(t *testing.T) {
	m := openEventFormForTest(t, syncGateModel())
	m.accountCredentials = NewAccountCredentialsDialogModel(8, "Work", "basic", "dana", m.theme)
	m.accountCredentials.form.FormTextField(credentialsIdxSecret).SetValue("hunter2")
	m.syncing = true
	m = updateModel(t, m, accountCredentialStoredMsg{accountID: 8, err: errRefusedSecret})
	if m.accountCredentialsOpen || m.accountCredentials.accountID != 0 || !strings.Contains(m.syncStatus, "choose Update Credentials") {
		t.Fatalf("open = %v, account = %d, status = %q", m.accountCredentialsOpen, m.accountCredentials.accountID, m.syncStatus)
	}
}

func TestFailedRenameKeepsTheTypedName(t *testing.T) {
	m := syncGateModel()
	m.accounts[8] = account.Account{ID: 8, DisplayName: "Work"}
	m.accountRename = newAccountRenameDialogModel(m.accounts[8], m.theme)
	m.accountRename.form.FormTextField(0).SetValue("Office")
	m.accountRenameFromSettings = true
	m.syncing = true
	m = openEventFormForTest(t, m)
	m = updateModel(t, m, accountRenameFinishedMsg{err: errors.New("name taken")})
	if m.accountRenameOpen || !strings.Contains(m.syncStatus, "rename it again") {
		t.Fatalf("open = %v, status = %q", m.accountRenameOpen, m.syncStatus)
	}
	m.formOpen = false
	for _, want := range []string{"Office", "Work"} {
		m = updateModel(t, m, AccountSettingsRequestedMsg{AccountID: 8})
		m = updateModel(t, m, AccountSettingsRenameRequestedMsg{AccountID: 8})
		if got := m.accountRename.form.FormTextField(0).Value(); !m.accountRenameOpen || got != want {
			t.Fatalf("open = %v, name = %q, want %q", m.accountRenameOpen, got, want)
		}
		m = updateModel(t, m, accountRenameCancelledMsg{})
	}
}

// refusedEditForm is the form of a refused move of ev with a new title.
func refusedEditForm(m Model, ev event.Event) EventFormModel {
	form, _ := NewEventFormModelForEdit(ev, testEventFormCalendars(), m.theme)
	form.titleField.SetValue("Edited")
	return form
}

func TestRefusedEditKeepsItsForm(t *testing.T) {
	day := time.Date(2026, 4, 22, 9, 0, 0, 0, time.UTC)
	ev := event.Event{ID: 5, UID: "u5", CalendarID: 1, Title: "Planning", StartTime: day, EndTime: day.Add(time.Hour), UpdatedAt: day}

	t.Run("below the help", func(t *testing.T) {
		m := syncGateModel()
		m.helpDialogOpen = true
		saved := refusedEditForm(m, ev)
		m = updateModel(t, m, eventUpdatedMsg{calendarID: 2, form: &saved, err: event.ErrMoveTargetHasUID})
		if !m.formOpen || m.overlayStack()[0].kind != overlayHelp || m.form.titleField.Value() != "Edited" {
			t.Fatalf("overlays = %v, title = %q", kinds(m.overlayStack()), m.form.titleField.Value())
		}
	})

	for name, tc := range map[string]struct {
		change func(*event.Event)
		want   string
	}{
		"same version":  {func(*event.Event) {}, "Edited"},
		"newer version": {func(e *event.Event) { e.UpdatedAt = day.Add(time.Hour) }, "Planning"},
		"other event":   {func(e *event.Event) { e.ID = 6 }, "Planning"},
	} {
		t.Run("behind another form/"+name, func(t *testing.T) {
			m := syncGateModel()
			saved := refusedEditForm(m, ev)
			m = openEventFormForTest(t, m)
			m = updateModel(t, m, eventUpdatedMsg{calendarID: 2, form: &saved, err: event.ErrMoveTargetHasUID})
			if m.form.titleField.Value() != "New event" || m.err == nil {
				t.Fatalf("title = %q, err = %v", m.form.titleField.Value(), m.err)
			}
			m.formOpen = false
			loaded := ev
			tc.change(&loaded)
			m = updateModel(t, m, eventEditLoadedMsg{event: loaded})
			if got := m.form.titleField.Value(); !m.formOpen || got != tc.want {
				t.Fatalf("open = %v, title = %q, want %q", m.formOpen, got, tc.want)
			}
		})
	}
}

// A refused edit comes back below the scope prompt of a later edit. The answer
// must still write the event of the later edit.
func TestScopeAnswerKeepsItsEventUnderARefusedEdit(t *testing.T) {
	m, _ := newDBBackedModel(t)
	day := time.Date(2026, 4, 22, 9, 0, 0, 0, time.UTC)
	first := refusedEditForm(m, event.Event{ID: 5, CalendarID: 1, StartTime: day, EndTime: day.Add(time.Hour)})
	m.form = refusedEditForm(m, event.Event{ID: 6, CalendarID: 1, StartTime: day, EndTime: day.Add(time.Hour)})
	m = updateModel(t, m, EventFormSaveMsg{CalendarID: 1, Title: "Series", InstanceTime: day})
	if !m.choiceOpen {
		t.Fatal("no scope prompt")
	}
	m = updateModel(t, m, eventUpdatedMsg{form: &first, err: event.ErrMoveTargetHasUID})
	if m.form.editID != 5 || !m.choiceOpen {
		t.Fatalf("form of event %d, prompt = %v", m.form.editID, m.choiceOpen)
	}
	_, cmd := m.Update(ChoiceDialogResultMsg{Choice: 0})
	if got := findMsg[eventUpdatedMsg](t, cmd); got.form == nil || got.form.editID != 6 {
		t.Fatalf("the answer used the form %+v, want event 6", got.form)
	}
}
