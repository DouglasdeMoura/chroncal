package tui

import (
	"errors"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/caldav"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

const tokenSaveNoticeStart = "Couldn’t save the sign-in for me@example.com."

func tokenSaveFailed() tokenSaveMsg {
	return tokenSaveMsg(caldav.TokenSaveEvent{AccountID: 7, Username: "me@example.com", Err: errors.New("keyring locked")})
}

func screenText(m Model) string { return ansi.Strip(m.View().Content) }

func updateWithCmd(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

// A failed save of a refreshed sign-in shows a footer notice that names the
// next step. A later save removes it (issue #1030).
func TestTokenSaveNoticeShowsAndClears(t *testing.T) {
	m, _ := newDBBackedModel(t)
	m, _ = updateWithCmd(m, tokenSaveFailed())
	require.Contains(t, screenText(m), tokenSaveNoticeStart)
	require.Contains(t, screenText(m), "press "+keyLabel(m.keys.Sync)+" to try again")

	m, _ = updateWithCmd(m, tokenSaveMsg(caldav.TokenSaveEvent{AccountID: 8}))
	require.Contains(t, screenText(m), tokenSaveNoticeStart, "the save of another account must keep the notice")
	m, _ = updateWithCmd(m, tokenSaveMsg(caldav.TokenSaveEvent{AccountID: 7}))
	require.NotContains(t, screenText(m), tokenSaveNoticeStart)
}

// The notice waits for the undo toast. It must not hide the undo key, and
// its time must not run out while the toast covers it.
func TestTokenSaveNoticeWaitsForTheUndoToast(t *testing.T) {
	m, _ := newDBBackedModel(t)
	synctest.Test(t, func(t *testing.T) {
		_ = m.toast.Deleted("Standup", false)
		m, _ := updateWithCmd(m, tokenSaveFailed())
		expire := m.expireTokenSaveNotice()
		require.Contains(t, screenText(m), "Standup")
		require.NotContains(t, screenText(m), tokenSaveNoticeStart)

		m, expire = updateWithCmd(m, expire())
		require.NotNil(t, expire, "a covered notice must stay for one more period")
		m.toast.Clear()
		require.Contains(t, screenText(m), tokenSaveNoticeStart)

		m, _ = updateWithCmd(m, expire())
		require.NotContains(t, screenText(m), tokenSaveNoticeStart)
	})
}

// The sync that the notice offers tells the user when the save failed again.
func TestTokenSaveNoticeReturnsAfterASyncWithNoSave(t *testing.T) {
	m, _ := newDBBackedModel(t)
	m, _ = updateWithCmd(m, tokenSaveFailed())
	m, _ = updateWithCmd(m, tokenSaveNoticeExpiredMsg{token: m.tokenSave.token})
	require.NotContains(t, screenText(m), tokenSaveNoticeStart)

	m, _ = updateWithCmd(m, syncFinishedMsg{summary: "Synced"})
	require.NotContains(t, screenText(m), tokenSaveNoticeStart, "the sync result comes first")
	m, _ = updateWithCmd(m, syncStatusExpiredMsg{token: m.statusToken})
	require.Contains(t, screenText(m), tokenSaveNoticeStart)
}

// Each account keeps its own failure. The save of one account must not hide
// the other one, because no second event reports it.
func TestTokenSaveNoticeKeepsEachAccount(t *testing.T) {
	m, _ := newDBBackedModel(t)
	m, _ = updateWithCmd(m, tokenSaveFailed())
	m, _ = updateWithCmd(m, tokenSaveMsg(caldav.TokenSaveEvent{AccountID: 8, Username: "work@example.com", Err: errors.New("keyring locked")}))
	require.Contains(t, screenText(m), "Couldn’t save the sign-in for 2 accounts.")

	m, _ = updateWithCmd(m, tokenSaveMsg(caldav.TokenSaveEvent{AccountID: 8}))
	require.Contains(t, screenText(m), tokenSaveNoticeStart)
}

// An account with no linked calendar still exists, so its failure stays. The
// failure goes when a load of the accounts does not find the account.
func TestTokenSaveNoticeEndsWithItsAccount(t *testing.T) {
	m, _ := newDBBackedModel(t)
	m, _ = updateWithCmd(m, tokenSaveFailed())
	reload := func(accounts map[int64]account.Account, err error) {
		m, _ = updateWithCmd(m, calendarsLoadedMsg{calendars: m.calendars, accounts: accounts, accountsErr: err})
		m, _ = updateWithCmd(m, syncFinishedMsg{summary: "Synced"})
		m, _ = updateWithCmd(m, syncStatusExpiredMsg{token: m.statusToken})
	}
	reload(map[int64]account.Account{7: {ID: 7}}, nil)
	require.Contains(t, screenText(m), tokenSaveNoticeStart, "the account has no calendar, but it exists")
	reload(nil, errors.New("database is locked"))
	require.Contains(t, screenText(m), tokenSaveNoticeStart, "a failed load tells nothing about the account")
	reload(map[int64]account.Account{}, nil)
	require.NotContains(t, screenText(m), tokenSaveNoticeStart)
}

// The calendar detail names the unsaved sign-in. It does not say that the
// sync failed.
func TestSyncHealthLinesNameAnUnsavedSignIn(t *testing.T) {
	lines := syncHealthDialogLines(CalendarDialogParams{
		RemoteLinked: true, LastSyncAt: "2026-12-26T10:00:00Z",
		LastSyncError: storage.TokenSaveWarning(errors.New("keyring locked")),
	}, Theme{})
	require.Len(t, lines, 3)
	require.Equal(t, "⚠ Sign-in not saved: keyring locked", lines[0].text)
	require.Equal(t, "Check your keyring, then sync again.", lines[2].text)
}

// A push of an edit reloads no calendars by itself. The event of a failed or
// a good save must do it, so the ⚠ of the sidebar follows the sync health.
func TestTokenSaveEventReloadsTheCalendars(t *testing.T) {
	m, _ := newDBBackedModel(t)
	for _, event := range []tokenSaveMsg{tokenSaveFailed(), tokenSaveMsg(caldav.TokenSaveEvent{AccountID: 7})} {
		var cmd tea.Cmd
		m, cmd = updateWithCmd(m, event)
		require.NotNil(t, cmd)
		cmds := []tea.Cmd{cmd}
		if batch, ok := cmd().(tea.BatchMsg); ok {
			cmds = batch[1:] // the first command is the notice timer
		}
		loaded := false
		for _, c := range cmds {
			_, ok := c().(calendarsLoadedMsg)
			loaded = loaded || ok
		}
		require.True(t, loaded, "the event must reload the calendars")
	}
}
