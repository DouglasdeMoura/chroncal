package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/caldav"
	"github.com/douglasdemoura/chroncal/internal/event"
)

// openingResult is one result message that opens a dialog or a prompt when
// the user is still where the operation started.
type openingResult struct {
	msgType string
	setup   func(*Model)
	msg     tea.Msg
	opens   overlayKind
	// own lists the overlays that the operation starts from. The result can
	// open its dialog over them.
	own []overlayKind
	// quiet is true when the user loses nothing and has nothing to do.
	quiet bool
}

// openingResults has at least one entry for each result message whose
// handler can open a dialog. TestOpeningResultsAreInTheTable refuses a type
// with no entry.
func openingResults() map[string]openingResult {
	failed := errors.New("server down")
	refused := fmt.Errorf("store: %w", auth.ErrPlaintextRequired)
	manager := []overlayKind{overlayCalendarManager}
	work := account.Account{ID: 8, DisplayName: "Work"}
	hiddenAddAccount := func(m *Model) {
		openAddAccountForTest(m)
		m.calendarManagerOpen = false
	}
	hiddenPicker := func(m *Model) {
		hiddenAddAccount(m)
		m.calendarManager = m.calendarManager.ShowDiscovery(account.Discovery{Account: work})
	}
	day := time.Date(2026, 4, 22, 9, 0, 0, 0, time.UTC)
	meeting := event.Event{ID: 5, CalendarID: 1, Title: "Planning", StartTime: day, EndTime: day.Add(time.Hour)}
	return map[string]openingResult{
		"refused credential update": {
			msgType: "accountCredentialStoredMsg",
			setup: func(m *Model) {
				m.accountCredentials = NewAccountCredentialsDialogModel(8, "Work", "basic", "dana", m.theme)
			},
			msg: accountCredentialStoredMsg{accountID: 8, err: refused,
				plaintextRetry: &AccountCredentialsUpdateSubmittedMsg{AccountID: 8, Secret: "hunter2"}},
			opens: overlayConfirm,
		},
		"failed credential update": {
			msgType: "accountCredentialStoredMsg",
			msg:     accountCredentialStoredMsg{accountID: 8, err: failed}, opens: overlayCalendarManager,
		},
		"failed rename": {
			msgType: "accountRenameFinishedMsg",
			setup: func(m *Model) {
				m.accountRename = newAccountRenameDialogModel(work, m.theme)
				m.accountRenameFromSettings = true
			},
			msg: accountRenameFinishedMsg{err: failed}, opens: overlayRename, own: manager,
		},
		"sign-in without a client": {
			msgType: "accountReauthReadyMsg",
			msg:     accountReauthReadyMsg{accountID: 7, name: "Personal"}, opens: overlayOAuthConfig,
		},
		"sign-in": {
			msgType: "accountReauthReadyMsg",
			msg: accountReauthReadyMsg{accountID: 7, name: "Personal",
				cred: auth.Credential{OAuthClientID: "cid", OAuthClientSecret: "secret"}},
			opens: overlayOAuth,
		},
		"stored tokens": {
			msgType: "oauthCredentialStoredMsg",
			msg:     oauthCredentialStoredMsg{accountID: 7, err: failed}, opens: overlayCalendarManager,
		},
		"cancelled sign-in": {
			msgType: "oauthFlowDoneMsg",
			setup: func(m *Model) {
				hiddenAddAccount(m)
				m.oauthFlow.state = OAuthFlowCancelled
				m.oauthPurpose = oauthFlowPurpose{calendarDiscovery: true}
			},
			msg: oauthFlowDoneMsg{err: failed}, opens: overlayCalendarManager, own: []overlayKind{overlayOAuth},
		},
		"refused new account": {
			msgType: "accountDiscoveryReadyMsg", setup: hiddenAddAccount,
			msg:   accountDiscoveryReadyMsg{err: refused, plaintextRetry: &CalendarDiscoveryRequestedMsg{Secret: "hunter2"}},
			opens: overlayConfirm, own: manager,
		},
		"discovered calendars": {
			msgType: "accountDiscoveryReadyMsg", setup: hiddenAddAccount,
			msg:   accountDiscoveryReadyMsg{discovery: account.Discovery{Account: work}},
			opens: overlayCalendarManager,
		},
		"failed import": {
			msgType: "accountImportFinishedMsg", setup: hiddenPicker,
			msg: accountImportFinishedMsg{err: failed}, opens: overlayCalendarManager,
		},
		"failed selection": {
			msgType: "accountSelectionFinishedMsg", setup: hiddenPicker,
			msg: accountSelectionFinishedMsg{err: failed}, opens: overlayCalendarManager,
		},
		"failed removal": {
			msgType: "accountRemovalFinishedMsg",
			msg:     accountRemovalFinishedMsg{accountID: 8, err: failed}, opens: overlayCalendarManager,
		},
		"move collections": {
			msgType: "calendarMoveDiscoveryReadyMsg",
			setup: func(m *Model) {
				m.pending = pendingAction{kind: pendingActionCalendarMoveAccount, target: pendingTarget{move: &calendarMoveState{
					sourceID: 1, sourceName: "Local", account: work, running: true,
				}}}
			},
			msg: calendarMoveDiscoveryReadyMsg{
				state: calendarMoveState{sourceID: 1, sourceName: "Local", account: work},
				discovery: account.Discovery{Account: work, Calendars: []account.DiscoveredCalendar{{
					RemoteCalendar: caldav.RemoteCalendar{Path: "/w/", Name: "Team", Access: caldav.CalendarAccessWrite}, Importable: true,
				}}},
			},
			opens: overlayChoice, own: manager,
		},
		"calendar delete": {
			msgType: "calendarDeleteCountMsg",
			setup:   func(m *Model) { *m = m.armCalendarDeleteCount(1, 0, "Local") },
			msg:     calendarDeleteCountMsg{id: 1, name: "Local"}, opens: overlayConfirm, own: manager,
		},
		"loaded edit": {
			msgType: "eventEditLoadedMsg", msg: eventEditLoadedMsg{event: meeting},
			opens: overlayForm, own: []overlayKind{overlayDialog, overlayViewDialog},
		},
		"loaded view": {
			msgType: "eventViewLoadedMsg", msg: eventViewLoadedMsg{event: meeting},
			opens: overlayViewDialog, own: []overlayKind{overlayDialog}, quiet: true,
		},
		"refused edit": {
			msgType: "eventUpdatedMsg",
			setup: func(m *Model) {
				m.form, _ = NewEventFormModel(day, testEventFormCalendars(), m.theme)
			},
			msg: eventUpdatedMsg{calendarID: 1, err: event.ErrMoveTargetHasUID}, opens: overlayForm,
		},
		"failed share export": {
			msgType: "ShareExportDoneMsg",
			setup: func(m *Model) {
				m.shareDialog = NewShareDialogModel(m.theme)
				m.shareDialog.form.FormTextField(sharePathIdx).SetValue("/x/a.ics")
			},
			msg:   ShareExportDoneMsg{Path: "/x/a.ics", Err: &fs.PathError{Path: "/x/a.ics", Err: fs.ErrPermission}},
			opens: overlayShare,
		},
	}
}

// A result arrives while the user types in another dialog. A prompt that
// opens then takes the next key, and one "y" confirms it. So a result opens
// nothing while another dialog is open, and the user reads the result in the
// status line.
func TestResultOpensNoDialogOverAnother(t *testing.T) {
	overlays := overlaySetups()
	for name, tc := range openingResults() {
		run := func(t *testing.T, open func(*Model)) (before, after []overlayKind, m Model) {
			m = syncGateModel()
			m.calendars[1] = CalendarInfo{Name: "Local"}
			m.syncing = true
			if tc.setup != nil {
				tc.setup(&m)
			}
			if open != nil {
				open(&m)
			}
			before = kinds(m.overlayStack())
			next, _ := m.Update(tc.msg)
			m = next.(Model)
			return before, kinds(m.overlayStack()), m
		}
		t.Run(name+"/no dialog", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				if _, after, _ := run(t, nil); !slices.Contains(after, tc.opens) {
					t.Fatalf("overlays = %v, want %s: the entry does not test an open dialog", after, kindName(tc.opens))
				}
			})
		})
		for kind, open := range overlays {
			if slices.Contains(tc.own, kind) {
				continue
			}
			t.Run(name+"/"+kindName(kind), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					before, after, m := run(t, open)
					if !slices.Equal(before, after) {
						t.Fatalf("overlays = %v, want %v", after, before)
					}
					if kind == overlayForm && !tc.quiet && m.syncStatus == "" && m.err == nil {
						t.Fatal("the user cannot read the result")
					}
				})
			})
		}
	}
}

// The manager is one overlay with many screens. A prompt for one calendar
// does not open while the user types in another form of the manager.
func TestResultOpensNoPromptOverAnotherManagerForm(t *testing.T) {
	for _, name := range []string{"move collections", "calendar delete", "refused new account", "failed rename"} {
		for form, open := range map[string]func(*Model){
			"other calendar": func(m *Model) { openCalendarManagerForTest(m, CalendarDialogParams{ID: 2, Name: "Home"}) },
			"import":         func(m *Model) { m.calendarManager, m.calendarManagerOpen = m.calendarManager.OpenImport(9), true },
		} {
			t.Run(name+"/"+form, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					tc := openingResults()[name]
					m := syncGateModel()
					m.syncing = true
					tc.setup(&m)
					open(&m)
					next, _ := m.Update(tc.msg)
					m = next.(Model)
					if got := kinds(m.overlayStack()); !slices.Equal(got, []overlayKind{overlayCalendarManager}) {
						t.Fatalf("overlays = %v, want the manager alone", got)
					}
					if m.syncStatus == "" || m.pending.kind != pendingActionNone {
						t.Fatalf("status = %q, pending = %v", m.syncStatus, m.pending.kind)
					}
				})
			})
		}
	}
}

// The plaintext prompt can open while the user types in its own Add Account
// form. A typed "y" is then text for the form, not an answer.
func TestTypedKeyDoesNotConfirmPlaintext(t *testing.T) {
	tc := openingResults()["refused new account"]
	m := syncGateModel()
	openAddAccountForTest(&m)
	m = updateModel(t, m, tc.msg)
	if !m.confirmOpen || m.pending.kind != pendingActionPlaintextOptIn {
		t.Fatal("the prompt did not open over its own form")
	}
	for _, k := range []string{"y", "Y"} {
		next, cmd := m.Update(keyPressMsg(k))
		m = next.(Model)
		if cmd != nil {
			if res, ok := cmd().(ConfirmDialogResultMsg); ok && res.Confirmed {
				t.Fatalf("%q confirmed plaintext storage", k)
			}
		}
	}
	if !m.confirmOpen {
		t.Fatal("the prompt closed")
	}
}

// openRequests are the unexported messages that the user sends from the
// overlay on the screen. Each other unexported type is a result.
var openRequests = []string{"oauthFlowClosedMsg"}

// The test reads the source, so a new result that opens a dialog cannot be
// forgotten.
func TestOpeningResultsAreInTheTable(t *testing.T) {
	funcs := packageFuncs(t)
	covered := map[string]bool{
		// These two open nothing. The first sends the refused request of the
		// user again, and the second replaces the account screen with the
		// picker inside the manager.
		"plaintextOptInSavedMsg":             true,
		"accountManagementDiscoveryReadyMsg": true,
	}
	for _, tc := range openingResults() {
		covered[tc.msgType] = true
	}
	found := dispatchCases(t, funcs, "dispatchLifecycleMsg", opensDialog)
	if len(found) < 8 {
		t.Fatalf("found %v, so the source scan is broken", found)
	}
	for _, name := range found {
		if !covered[name] {
			t.Errorf("%s can open a dialog. Add it to openingResults.", name)
		}
	}
	for _, name := range dispatchCases(t, funcs, "dispatchAppMsg", opensDialog) {
		if strings.ToLower(name[:1]) == name[:1] && !slices.Contains(openRequests, name) {
			t.Errorf("%s can open a dialog. Move it to dispatchLifecycleMsg and add it to openingResults.", name)
		}
	}
}
