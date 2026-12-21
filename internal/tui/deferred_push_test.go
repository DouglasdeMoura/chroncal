package tui

import (
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"

	"github.com/douglasdemoura/chroncal/internal/event"
)

// deferredPushModel is a model with the synced calendars ids, so that
// runOpportunisticPush gives a command for each of them.
func deferredPushModel(ids ...int64) Model {
	cals := make(map[int64]CalendarInfo, len(ids))
	for _, id := range ids {
		cals[id] = CalendarInfo{Name: "cal", Synced: true}
	}
	return Model{
		keys:      defaultAppKeys(),
		focus:     focusCalendar,
		undoStack: NewUndoStack(),
		calendars: cals,
	}
}

// deleteIn runs the delete message of one event in calendarID (and the
// extra calendars) through the model. It returns the deferred push message
// that the tick of the undo window gives.
func deleteIn(t *testing.T, m Model, uid string, calendarID int64, extra ...int64) (Model, deferredPushMsg) {
	t.Helper()
	next, cmd := m.handleEventDeleted(eventDeletedMsg{
		calendarID:       calendarID,
		extraCalendarIDs: extra,
		meta:             event.UndoMeta{Kind: event.UndoKindSingle, UID: uid, CalendarID: calendarID},
		title:            uid,
	})
	var tick deferredPushMsg
	found := emits(cmd, func(msg tea.Msg) bool {
		d, ok := msg.(deferredPushMsg)
		if ok {
			tick = d
		}
		return ok
	})
	require.True(t, found, "the delete schedules no deferred push")
	return next.(Model), tick
}

// undo presses the undo key. The restore command does not run.
func undo(t *testing.T, m Model) Model {
	t.Helper()
	next, cmd, handled := m.interceptGlobalKeys(tea.KeyPressMsg{Code: 'u', Text: "u"})
	require.True(t, handled)
	require.NotNil(t, cmd)
	// The restore in flight blocks the next undo. The restore message
	// clears the flag; this test does not run the restore.
	next.undoRestoreInFlight = false
	return next
}

// pushes reports whether the tick of the undo window starts a push.
func pushes(m Model, tick deferredPushMsg) bool {
	_, cmd := m.handleDeferredPush(tick)
	return cmd != nil
}

// TestDeferredPushKeepsOtherCalendar deletes an event in calendar 1, then
// an event in calendar 2, and undoes the second delete in the undo window.
// The delete in calendar 1 must still go to the server when its window
// ends. Before the fix one token for all calendars dropped that push.
func TestDeferredPushKeepsOtherCalendar(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := deferredPushModel(1, 2)
		m, tickA := deleteIn(t, m, "a", 1)
		m, tickB := deleteIn(t, m, "b", 2)
		m = undo(t, m)
		require.True(t, pushes(m, tickA), "the undo in calendar 2 dropped the push of calendar 1")
		require.False(t, pushes(m, tickB), "the undone delete still pushes")
	})
}

// TestDeferredPushSecondCalendarDelete deletes in two calendars inside one
// undo window. Each delete must push its own calendar. Before the fix the
// second delete dropped the push of the first.
func TestDeferredPushSecondCalendarDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := deferredPushModel(1, 2)
		m, tickA := deleteIn(t, m, "a", 1)
		m, tickB := deleteIn(t, m, "b", 2)
		require.True(t, pushes(m, tickA), "the delete in calendar 2 dropped the push of calendar 1")
		require.True(t, pushes(m, tickB))
	})
}

// TestDeferredPushSameCalendar deletes twice in one calendar. The push of
// the second delete sends both deletes, so the first tick does nothing.
func TestDeferredPushSameCalendar(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := deferredPushModel(1)
		m, first := deleteIn(t, m, "a", 1)
		m, second := deleteIn(t, m, "b", 1)
		require.False(t, pushes(m, first))
		require.True(t, pushes(m, second))
	})
}

// TestDeferredPushUndoCoversExtraCalendars deletes a series that wrote
// two calendars. The undo must cancel the push of both calendars.
func TestDeferredPushUndoCoversExtraCalendars(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := deferredPushModel(1, 2)
		m, tick := deleteIn(t, m, "a", 1, 2)
		m = undo(t, m)
		_, cmd := m.handleDeferredPush(tick)
		require.Nil(t, cmd, "the undone delete still pushes a calendar")
	})
}
