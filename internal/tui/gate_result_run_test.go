package tui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/caldav"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// runFor runs cmd and returns its message of type T. A batch can hold
// timers, so the search stops at the first match.
func runFor[T tea.Msg](t *testing.T, cmd tea.Cmd) T {
	t.Helper()
	require.NotNil(t, cmd)
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		batch = tea.BatchMsg{func() tea.Msg { return msg }}
	}
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		if found, ok := sub().(T); ok {
			return found
		}
	}
	var none T
	t.Fatalf("the command sent no %T", none)
	return none
}

// discoveredAccountModel returns a DB-backed model with one account on a
// CalDAV stub, and a discovery with the collection /calendars/work/.
func discoveredAccountModel(t *testing.T) (Model, account.Discovery) {
	t.Helper()
	t.Setenv("CHRONCAL_SECURITY_DISABLE_KEYRING", "1")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	stub := testutil.NewGenericCalDAV()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "REPORT" {
			stub.ServeHTTP(w, r)
			return
		}
		// The stub answers no pull, so an empty collection answers here.
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(`<?xml version="1.0"?><multistatus xmlns="DAV:"></multistatus>`))
	}))
	t.Cleanup(srv.Close)
	m, a := newDBBackedModel(t)
	row, err := a.Queries.CreateAccount(context.Background(), storage.CreateAccountParams{
		Name: "Work", ServerUrl: srv.URL, AuthType: "bearer", Username: "alice",
	})
	require.NoError(t, err)
	m.app.AllowPlaintext = true
	store, err := m.openCredentialStore()
	require.NoError(t, err)
	require.NoError(t, store.Set(auth.Credential{
		AccountID:          row.ID,
		AccountFingerprint: auth.AccountFingerprint(srv.URL, "bearer", "alice"),
		AccessToken:        "test-token",
	}))
	return m, account.Discovery{
		Account: account.Account{ID: row.ID, Name: "Work", DisplayName: "Work", ServerURL: srv.URL, AuthType: "bearer", Username: "alice"},
		Calendars: []account.DiscoveredCalendar{{
			RemoteCalendar: caldav.RemoteCalendar{
				Path: "/calendars/work/", Name: "Meetings", Access: caldav.CalendarAccessWrite,
				SupportedComponentSet: []string{"VEVENT"},
			},
			Importable: true,
		}},
	}
}

// The import of a new account must add the calendars on each screen that the
// user can be on when the discovery ends.
func TestNewAccountImportAddsTheCalendars(t *testing.T) {
	screens := map[string]func(*Model){
		"Add Account form": openAddAccountForTest,
		"another form of the manager": func(m *Model) {
			openCalendarManagerForTest(m, CalendarDialogParams{ID: 1, Name: "Local"})
		},
		"manager list": func(m *Model) {
			openAddAccountForTest(m)
			m.calendarManager = m.calendarManager.CloseDetail()
		},
		"event form": func(m *Model) {
			openAddAccountForTest(m)
			m.calendarManagerOpen = false
			overlaySetups()[overlayForm](m)
		},
	}
	for name, open := range screens {
		t.Run(name, func(t *testing.T) {
			m, discovery := discoveredAccountModel(t)
			open(&m)
			m.syncing = true
			next, cmd := m.Update(accountDiscoveryReadyMsg{discovery: discovery, createdAccount: true})
			m = next.(Model)
			done := runFor[accountImportFinishedMsg](t, cmd)
			require.NoError(t, done.err)
			require.NoError(t, done.syncErr)
			require.Equal(t, 1, done.synced)

			rows, err := m.app.Queries.ListCalendarsByAccount(context.Background(), &discovery.Account.ID)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, "Meetings", rows[0].Name)

			next, _ = m.Update(done)
			m = next.(Model)
			require.Equal(t, "Imported and synced 1 calendar(s)", m.syncStatus)
			require.False(t, m.syncing)
		})
	}
}

// A move removes the local calendar. A Save in its form then tells the user
// where the calendar is, and the typed values stay.
func TestSaveOfAMovedCalendarKeepsTypedValues(t *testing.T) {
	m, discovery := discoveredAccountModel(t)
	cal, err := m.app.Calendars.Create(context.Background(), "Local", "#7C3AED", "")
	require.NoError(t, err)
	openCalendarManagerForTest(&m, CalendarDialogParams{ID: cal.ID, Name: "Local", Color: cal.Color})
	m.calendarManager.calendarForm.form.FormTextField(cdIdxName).SetValue("Typed name")
	m.pending = pendingAction{kind: pendingActionCalendarMoveCollection, target: pendingTarget{move: &calendarMoveState{
		sourceID: cal.ID, sourceName: "Local", account: discovery.Account,
		discovery: discovery, collections: discovery.Calendars,
	}}}
	m.choiceOpen = true
	next, cmd := m.Update(ChoiceDialogResultMsg{Choice: 0})
	done := runFor[calendarMoveFinishedMsg](t, cmd)
	require.NoError(t, done.err)
	next, _ = next.(Model).Update(done)
	next, _ = next.(Model).Update(syncFinishedMsg{})

	for range 2 { // a second Save gives the same text
		m = next.(Model)
		form, save := m.calendarManager.calendarForm.form.Submit()
		m.calendarManager.calendarForm.form = form
		next, cmd = m.Update(runFor[CalendarSavedMsg](t, save))
		next, _ = next.(Model).Update(runFor[calendarMutationDoneMsg](t, cmd))
		m = next.(Model)
		shown, ok := m.calendarManager.CalendarForm()
		require.True(t, m.calendarManagerOpen && ok)
		require.Equal(t, "This calendar moved to Work. Edit it there.", shown.form.error)
		require.Equal(t, "Typed name", shown.form.FormTextField(cdIdxName).Value())
	}
}
