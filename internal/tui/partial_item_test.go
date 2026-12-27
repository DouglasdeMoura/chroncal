package tui

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/require"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// partialEventModel gives a model with one event of a partial item in the
// linked calendar 1 (issue #1022). lock makes the item partial.
func partialEventModel(t *testing.T) (m Model, evt event.Event, lock func()) {
	t.Helper()
	m, a := newDBBackedModel(t)
	testutil.LinkCalendarToAccount(t, a.DB)
	ctx := context.Background()
	start := time.Date(2026, 4, 3, 10, 0, 0, 0, time.UTC)
	evt, err := a.Events.Create(ctx, event.CreateParams{CalendarID: 1, Title: "Standup", StartTime: start, EndTime: start.Add(time.Hour)})
	require.NoError(t, err)
	return m, evt, func() {
		require.NoError(t, a.Queries.SetSyncResourceImportState(ctx, storage.SetSyncResourceImportStateParams{
			ImportState: storage.ImportPartial, ImportProblem: "VEVENT: no start", CalendarID: 1, Uid: evt.UID,
		}))
	}
}

// TestPartialItemRefusedBeforeTheFormOpens presses Edit on a locked item.
func TestPartialItemRefusedBeforeTheFormOpens(t *testing.T) {
	m, evt, lock := partialEventModel(t)
	lock()
	m, loaded := step(t, m, EventEditMsg{Event: evt})
	updated, _ := m.Update(loaded)
	m = updated.(Model)
	require.False(t, m.formOpen)
	require.NoError(t, m.err)
	require.Equal(t, ToastFailed, m.toast.state)
	require.Contains(t, m.toast.View(), "another app")
}

// TestPartialItemKeepsTheFormValues locks the item while the form is open.
// The refused save opens the form again with the typed title.
func TestPartialItemKeepsTheFormValues(t *testing.T) {
	m, evt, lock := partialEventModel(t)
	m, loaded := step(t, m, EventEditMsg{Event: evt})
	updated, _ := m.Update(loaded)
	m = updated.(Model)
	require.True(t, m.formOpen)
	m.form.form.Field(slices.Index(m.form.fieldKeys, efKeyTitle)).(*TextField).SetValue("Typed title")
	lock()
	m, save := submitOpenForm(t, m)
	m, result := step(t, m, save)
	updated, _ = m.Update(result)
	m = updated.(Model)
	require.True(t, m.formOpen)
	require.NoError(t, m.err)
	view := strings.Join(strings.Fields(ansi.Strip(m.form.View())), " ")
	require.Contains(t, view, "Typed title")
	require.Contains(t, view, "This item has a part")
}

// TestPartialItemDeleteAndRSVPToast shows a refused occurrence delete and a
// refused RSVP in the toast. The calendar stays on the screen.
func TestPartialItemDeleteAndRSVPToast(t *testing.T) {
	for name, msg := range map[string]tea.Msg{
		"delete": eventDeletedMsg{err: &storage.PartialItemError{}},
		"rsvp":   eventRSVPUpdatedMsg{err: &storage.PartialItemError{}},
	} {
		m, _, _ := partialEventModel(t)
		updated, _ := m.Update(msg)
		m = updated.(Model)
		require.NoError(t, m.err, name)
		require.Equal(t, ToastFailed, m.toast.state, name)
	}
}
