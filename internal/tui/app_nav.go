package tui

import (
	"context"
	"slices"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

func nextClockTickDelay(now time.Time) time.Duration {
	nextMinute := now.Truncate(time.Minute).Add(time.Minute)
	d := nextMinute.Sub(now)
	if d <= 0 {
		return time.Minute
	}
	return d
}

func nextClockTick(token int) tea.Cmd {
	return tea.Tick(nextClockTickDelay(time.Now()), func(time.Time) tea.Msg {
		return clockTickMsg{token: token}
	})
}

// scheduleClockTick arms the once-a-minute tick if one is not already armed.
// Every view runs it. Day and week need it to advance the now-line. All views
// need it so the "today" cell highlight follows the midnight day rollover.
func (m Model) scheduleClockTick() (Model, tea.Cmd) {
	if m.clockTickScheduled {
		return m, nil
	}
	m.clockTickToken++
	m.clockTickScheduled = true
	return m, nextClockTick(m.clockTickToken)
}

// refreshToday recomputes the local "today" date and propagates it into every
// view model. The views render their "today" highlight from these stored
// fields. Without this they freeze on the date captured at startup once the
// app is left open across midnight. Day view's grid and the sidebar mini-month
// recompute today at render time and are already immune. A refresh of the
// stored fields keeps week, month, agenda, and year current. A later view switch
// then carries the right date.
func (m Model) refreshToday(now time.Time) Model {
	today := timeutil.StartOfDay(now, now.Location())
	m.day.today = today
	m.week.today = today
	m.agenda.today = today
	m.calendar.today = today
	m.year.today = today
	return m
}

// navigateMainTo sets the active main view's cursor (and the month-view's
// displayed month) to the given date. Callers typically follow this with
// m.loadEvents() to refresh the query range.
func (m Model) navigateMainTo(t time.Time) Model {
	switch m.viewMode {
	case viewDay:
		m.day.cursor = t
	case viewWeek:
		m.week.cursor = t
	case viewAgenda:
		m.agenda.cursor = t
		m.agenda = m.agenda.ResetWindow(t)
	case viewYear:
		m.year.cursor = t
	default:
		m.calendar.cursor = t
		m.calendar.month = timeutil.StartOfMonth(t, t.Location())
	}
	return m
}

// slotStartFromCursor returns slot start for create prefill.
// Day and week use the cursor hour on a 30 min grid. Month, agenda, and
// year use day only. The start of a day returns zero for day only create.
func slotStartFromCursor(cursor time.Time, mode viewMode) time.Time {
	if mode == viewDay || mode == viewWeek {
		if cursor.Truncate(time.Minute).Equal(timeutil.StartOfDay(cursor, cursor.Location())) {
			return time.Time{}
		}
		minute := 0
		if cursor.Minute() >= 30 {
			minute = 30
		}
		return time.Date(cursor.Year(), cursor.Month(), cursor.Day(), cursor.Hour(), minute, 0, 0, cursor.Location())
	}
	return time.Time{}
}

// nextPrevEventStart returns the next or prev event start time.
// The events list is scored by local start. Nil means no event.
func (m Model) nextPrevEventStart(next bool) *time.Time {
	cursor, _ := m.viewCursorAndToday()
	// The week view hides Saturday and Sunday when the user turns them
	// off. Search from the real cursor time, and skip an event on a
	// hidden day, so the jump never lands on a day that the grid hides.
	hideWeekends := m.viewMode == viewWeek && !m.showWeekends
	if m.viewMode == viewWeek {
		cursor = m.week.cursor
		if shown := m.week.visibleCursor(); next && shown.Before(cursor) {
			// The grid shows a cursor on a hidden Saturday on Friday, so
			// the events of that Friday are next.
			cursor = shown
		}
	}
	best := (*time.Time)(nil)
	for _, ev := range m.events {
		start := ev.LocalStart()
		if start.IsZero() || hideWeekends && isWeekend(start) {
			continue
		}
		if next {
			if !start.After(cursor) {
				continue
			}
			if best == nil || start.Before(*best) {
				s := start
				best = &s
			}
		} else {
			if !start.Before(cursor) {
				continue
			}
			if best == nil || start.After(*best) {
				s := start
				best = &s
			}
		}
	}
	return best
}

// refreshCalendarViews recomputes the per-view CalendarEvent slices from the
// current m.events using the current m.hiddenCalendars set. Use this after the
// hidden set changes (no DB round-trip needed).
func (m Model) refreshCalendarViews() Model {
	calEvents := eventsToCalendar(m.events, m.calendars, m.hiddenCalendars)
	m.calendar = m.calendar.SetEvents(calEvents)
	m.week = m.week.SetEvents(calEvents)
	m.day = m.day.SetEvents(calEvents)
	m.year = m.year.SetEvents(calEvents)
	m.agenda = m.agenda.SetEvents(filterVisibleEvents(m.events, m.hiddenCalendars), m.calendars)
	return m
}

// filterVisibleEvents drops events whose calendar is currently hidden. The
// agenda row list then stays in sync with the toggle set. The original slice
// is not mutated.

// armConfirm stores p as the armed intent and opens d as the confirm
// dialog. Every confirm flow arms through this one site: no other code
// writes m.pending while a dialog is open.
func (m Model) armConfirm(p pendingAction, d ConfirmDialogModel) Model {
	m.pending = p
	m.confirmDialog = d.SetSize(m.width, m.height)
	m.confirmOpen = true
	return m
}

// armChoice stores p as the armed intent and opens d as the choice
// dialog. Every choice flow arms through this one site.
func (m Model) armChoice(p pendingAction, d ChoiceDialogModel) Model {
	m.pending = p
	m.choiceDialog = d.SetSize(m.width, m.height)
	m.choiceOpen = true
	return m
}

// clearPending drops the armed dialog intent. It is the single reset
// point: the ctrl+c supersede and both cancel branches call it. The
// superseded action can then never fire or reappear afterward.
func (m Model) clearPending() Model {
	m.pending = pendingAction{}
	m.choiceOpen = false
	return m
}

// resultMayOpen reports whether the result of a background operation can open
// a new dialog or a prompt. resultMayRestore is the rule for a form that the
// user already filled in. The user can type in another dialog when the result
// arrives. A prompt that opens then takes the next key, and one "y" confirms
// it. So a result opens nothing over another dialog, and the status line
// shows the result with the way back. own lists the overlays that the
// operation starts from.
func (m Model) resultMayOpen(own ...overlayKind) bool {
	layers := m.overlayStack()
	return len(layers) == 0 || slices.Contains(own, layers[0].kind)
}

// resultMayPromptForCalendar is resultMayOpen for a prompt that a calendar
// form of the manager asks for. Another form of the manager keeps its keys.
func (m Model) resultMayPromptForCalendar(id int64) bool {
	return m.resultMayOpen(overlayCalendarManager) &&
		(!m.calendarManagerOpen || !m.calendarManager.showsFormOtherThan(id))
}

// resultMayRestore reports whether the result of a background operation can
// bring back the form that the operation came from. The palette, the help,
// and a prompt stay on top of the form and keep the keys, so the form comes
// back below them. Only another form with input of the user blocks it.
func (m Model) resultMayRestore() bool {
	return !m.accountCredentialsOpen && !m.accountOAuthConfigOpen && !m.accountRenameOpen &&
		!m.formOpen && !m.shareOpen &&
		(!m.calendarManagerOpen || !m.calendarManager.showsInput())
}

// showCalendarManager brings back the manager with its form or its picker for
// the result of a background operation. Another form that the user opened in
// the meantime stays.
func (m Model) showCalendarManager() Model {
	if m.resultMayRestore() {
		m.calendarManagerOpen = true
	}
	return m
}

// abandonPending drops the armed intent when the user leaves its flow: the
// ctrl+c supersede and the close of the manager. The discovery of a calendar
// move holds the sync gate with no dialog on the screen. Its result then
// finds no intent and does nothing, so this function ends the operation. The
// write of a move goes on, so it keeps the gate, and finishCalendarMove
// reports its result. A sync that is not part of the move keeps the gate.
func (m Model) abandonPending() (Model, tea.Cmd) {
	discovery := m.pending.moveRunning() && m.moveWrite == calendarMoveKey{}
	m = m.clearPending()
	if !discovery {
		return m, nil
	}
	m, queued := m.endSync()
	m.syncStatus = ""
	return m, queued
}

// openQuitConfirm builds and opens the quit-confirm dialog. Shared by the
// q and ctrl+c entry points so the two keystrokes cannot drift in style.
func (m Model) openQuitConfirm() Model {
	return m.armConfirm(
		pendingAction{kind: pendingActionQuit},
		NewConfirmDialogModel("Quit chroncal?", "Quit", m.theme),
	)
}

// interceptGlobalKeys routes the quit guard (q / ctrl+c) and help (?) ahead
// of any open dialog so they work from anywhere. A second ctrl+c while the
// quit confirm is on screen forces the exit. When skipQuitConfirm is set
// (ui.confirm_quit=false), q and ctrl+c quit at once. ctrl+c is truly
// global. It is not a character anyone types into a field. The help key
// is suppressed while a text-entry surface owns input (textEntryActive), so
// users can type it normally. q is suppressed while any
// overlay is open so the overlay's own close binding runs instead. The quit
// confirm also blocks ?. The help dialog handles its own close keys.
func (m Model) interceptGlobalKeys(msg tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	inQuitConfirm := m.confirmOpen && m.pending.kind == pendingActionQuit
	if msg.String() == "ctrl+c" {
		if inQuitConfirm || m.skipQuitConfirm {
			m.oauthFlow.Abort() // release any in-flight OAuth listener
			return m, tea.Quit, true
		}
		// ctrl+c is truly global. Even when a destructive (non-quit)
		// confirm — event delete, trash purge, calendar delete — owns
		// input, replace it with the quit confirm. Do not let the
		// keystroke fall through to confirmDialog.Update (which ignores
		// it). Clear the abandoned confirm's pending state. That keeps the
		// destructive action from a later fire.
		m, queued := m.abandonPending()
		return m.openQuitConfirm(), queued, true
	}
	// esc stops a running sync or account discovery. The spinner gates the
	// calendar list and the account manager, so without this key the user
	// waits for the whole budget against a server that never answers. The
	// key comes before the overlays: a second esc then closes the overlay.
	// The quit confirm keeps its own esc. A quit prompt on the screen is the
	// question the user answers first.
	if msg.String() == "esc" && !inQuitConfirm {
		if next, cancelled := m.cancelRunningOp(); cancelled {
			return next, nil, true
		}
	}
	textEntryActive := m.textEntryActive()
	// q opens the quit confirm only from the bare grid. Any open overlay
	// owns q. That includes text-entry (palette, form) and read-only/choice
	// (event view, list, choice, calendar list, trash, help). Its own
	// `q`-to-close key binding then runs, not the global quit guard
	// (issue #406).
	if key.Matches(msg, m.keys.Quit) && !m.anyOverlayOpen() {
		if m.skipQuitConfirm {
			m.oauthFlow.Abort() // release any in-flight OAuth listener
			return m, tea.Quit, true
		}
		return m.openQuitConfirm(), nil, true
	}
	if key.Matches(msg, m.keys.Help) && !inQuitConfirm && !m.helpDialogOpen && !textEntryActive {
		return m, func() tea.Msg { return HelpDialogRequestedMsg{} }, true
	}
	// Trash: the trash key opens the Recently-deleted overlay from the main
	// grid only. Each open overlay (text entry, the quit confirm, the trash
	// itself) owns the key.
	if key.Matches(msg, m.keys.TrashView) && !m.anyOverlayOpen() {
		m.trashOpen = true
		m.trash = NewTrashModel(m.calendars, newThemedHelp(m.theme)).
			SetSelectedColor(m.theme.Selected).
			SetSize(m.width, m.height)
		return m, m.loadTrash(), true
	}
	// Undo: active on the main grid, and in the day dialog when it is the
	// one open overlay (see undoIsAllowed). A key that the day dialog binds
	// stays with the dialog.
	if key.Matches(msg, m.keys.Undo) && m.undoIsAllowed() && (!m.dialogOpen || !m.dialog.UsesKey(msg)) {
		entry, ok := m.undoStack.Peek()
		if ok {
			// The undo cancels the deferred delete push of the calendars
			// of this delete. The deferred push of another calendar
			// still runs when its window ends.
			m = m.bumpPushDeferral(entry.PushCalendars)
			m.undoRestoreInFlight = true
			m.toast.Restoring()
			meta := entry.Meta
			title := meta.Label
			cmd := func() tea.Msg {
				err := m.app.Events.RestoreUndo(context.Background(), meta)
				return eventRestoredMsg{meta: meta, title: title, err: err}
			}
			return m, cmd, true
		}
	}
	return m, nil, false
}

// undoIsAllowed reports whether the `u` key should trigger an undo. The guard
// is intentionally strict. Any overlay, editor, or palette takes priority,
// except the day dialog alone (onlyDayDialogOpen). Otherwise a stray `u` in
// a title field would trigger a restore in silence.
func (m Model) undoIsAllowed() bool {
	if m.focus != focusCalendar {
		return false
	}
	if m.anyOverlayOpen() && !m.onlyDayDialogOpen() {
		return false
	}
	if m.undoRestoreInFlight {
		return false
	}
	return m.undoStack != nil && m.undoStack.Len() > 0
}

// onlyDayDialogOpen reports whether the day dialog is the one open overlay.
// A delete in the day dialog shows the undo toast, so the undo key works
// there too (issue #889). The day dialog has no text field. A remapped undo
// key that the day dialog uses stays with the dialog (see
// interceptGlobalKeys).
func (m Model) onlyDayDialogOpen() bool {
	return m.dialogOpen && !m.textEntryActive() && !m.otherKeyOnlyOverlayOpen()
}

// textEntryActive reports whether an open overlay can take typed text. An
// app key that is a plain letter (a remapped help key, for example) must
// then reach the text field. Each overlay in this list counts as text
// entry. Add a new overlay here unless it has no text field at all; then
// add it to otherKeyOnlyOverlayOpen. anyOverlayOpen covers both lists.
func (m Model) textEntryActive() bool {
	return m.paletteOpen || m.formOpen || m.calendarManagerOpen || m.shareOpen ||
		m.accountRenameOpen || m.accountOAuthConfigOpen || m.accountCredentialsOpen ||
		m.oauthFlowOpen
}

// keyOnlyOverlayOpen reports whether an overlay with no text field is open:
// the event view, the day dialog, a confirm, a choice, the help dialog, or
// the trash.
func (m Model) keyOnlyOverlayOpen() bool {
	return m.dialogOpen || m.otherKeyOnlyOverlayOpen()
}

// otherKeyOnlyOverlayOpen is keyOnlyOverlayOpen without the day dialog.
// Add a new overlay with no text field here.
func (m Model) otherKeyOnlyOverlayOpen() bool {
	return m.viewDialogOpen || m.confirmOpen || m.choiceOpen ||
		m.helpDialogOpen || m.trashOpen
}

// anyOverlayOpen reports whether any dialog, form, or palette is currently
// on screen. While one is up it owns input and renders its own help row.
// The app footer should then degrade to status plus toast rather than a
// duplicate of the dialog's hints.
func (m Model) anyOverlayOpen() bool {
	return m.textEntryActive() || m.keyOnlyOverlayOpen()
}
