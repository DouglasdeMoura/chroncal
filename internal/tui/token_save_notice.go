package tui

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/douglasdemoura/chroncal/internal/caldav"
	"github.com/douglasdemoura/chroncal/internal/config"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

// tokenSaveNoticeDelay is the time that the notice of an unsaved sign-in
// stays in the footer.
const tokenSaveNoticeDelay = 15 * time.Second

// tokenSaveMsg carries a caldav.TokenSaveEvent to the Update loop.
type tokenSaveMsg caldav.TokenSaveEvent

// tokenSaveNoticeExpiredMsg hides the notice. A stale token does nothing.
type tokenSaveNoticeExpiredMsg struct{ token int }

// tokenSaveFailure is one account whose sign-in is not saved.
type tokenSaveFailure struct {
	accountID int64
	username  string
}

// tokenSaveNotice is the footer notice for each sign-in that the credential
// store did not save. A failure lasts until a save of its account works. The
// notice shows for a short time, and a sync that did not repair each failure
// shows it again.
type tokenSaveNotice struct {
	// failures has one entry for each account, in the order of the events.
	failures []tokenSaveFailure
	visible  bool
	token    int
}

// without returns the failures of the other accounts in a new slice.
func (n tokenSaveNotice) without(accountID int64) []tokenSaveFailure {
	var kept []tokenSaveFailure
	for _, f := range n.failures {
		if f.accountID != accountID {
			kept = append(kept, f)
		}
	}
	return kept
}

// reportTokenSaves sends each event to the program, and writes the cause of
// a failure to the log file. The caller of the reporter is the goroutine of a
// command, never the Update loop, so the send can block.
func reportTokenSaves(send func(tea.Msg)) {
	caldav.SetTokenSaveReporter(func(e caldav.TokenSaveEvent) {
		if e.Err != nil {
			config.SharedStateDirLogger().Warn("save refreshed sign-in", "account_id", e.AccountID, "error", e.Err)
		}
		send(tokenSaveMsg(e))
	})
}

func (m Model) handleTokenSave(msg tokenSaveMsg) (Model, tea.Cmd) {
	m.tokenSave.failures = m.tokenSave.without(msg.AccountID)
	// The sync health changed before the event, and a push of an edit reloads
	// no calendars. The load updates the ⚠ of the sidebar.
	if msg.Err == nil {
		return m, m.loadCalendars()
	}
	m.tokenSave.failures = append(m.tokenSave.failures, tokenSaveFailure{msg.AccountID, msg.Username})
	m, notice := m.showTokenSaveNotice()
	return m, tea.Batch(notice, m.loadCalendars())
}

// dropRemovedTokenSaveFailures forgets the failure of each account that the
// last load of the accounts did not find. An account with no linked calendar
// still exists, so its failure stays.
func (m Model) dropRemovedTokenSaveFailures() Model {
	for _, f := range m.tokenSave.failures {
		if _, exists := m.accounts[f.accountID]; !exists {
			m.tokenSave.failures = m.tokenSave.without(f.accountID)
		}
	}
	return m
}

// showTokenSaveNotice shows the notice when a sign-in is still not saved.
func (m Model) showTokenSaveNotice() (Model, tea.Cmd) {
	if len(m.tokenSave.failures) == 0 {
		return m, nil
	}
	m.tokenSave.visible = true
	m.tokenSave.token++
	return m, m.expireTokenSaveNotice()
}

// expireTokenSaveNotice builds the tick when the command runs, as
// expireStatusAfter does.
func (m Model) expireTokenSaveNotice() tea.Cmd {
	token := m.tokenSave.token
	return func() tea.Msg {
		return tea.Tick(tokenSaveNoticeDelay, func(time.Time) tea.Msg {
			return tokenSaveNoticeExpiredMsg{token: token}
		})()
	}
}

func (m Model) handleTokenSaveNoticeExpired(msg tokenSaveNoticeExpiredMsg) (Model, tea.Cmd) {
	if msg.token != m.tokenSave.token || !m.tokenSave.visible || len(m.tokenSave.failures) == 0 {
		return m, nil
	}
	// The user did not see the notice under a status line or a toast. Keep
	// it for one more period.
	if m.tokenSaveNoticeText() == "" {
		return m, m.expireTokenSaveNotice()
	}
	m.tokenSave.visible = false
	return m, nil
}

// tokenSaveNoticeText returns the notice, or "" when it must not show. The
// status line and the toast come first: an undo toast needs its place in the
// footer.
func (m Model) tokenSaveNoticeText() string {
	if !m.tokenSave.visible || len(m.tokenSave.failures) == 0 || m.syncStatus != "" || m.toast.IsVisible() {
		return ""
	}
	who := "your account"
	if n := len(m.tokenSave.failures); n > 1 {
		who = fmt.Sprintf("%d accounts", n)
	} else if name := m.tokenSave.failures[0].username; name != "" {
		who = syncProgressLabel(textsafe.Display(name))
	}
	return fmt.Sprintf("Couldn’t save the sign-in for %s. Check your keyring, then press %s to try again",
		who, keyLabel(m.keys.Sync))
}

func (m Model) renderTokenSaveNotice() string {
	text := m.tokenSaveNoticeText()
	if text == "" {
		return ""
	}
	return lipgloss.NewStyle().Foreground(m.theme.Error).Render(text)
}
