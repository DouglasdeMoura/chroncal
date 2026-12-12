package tui

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCalendarMuteDialog(t *testing.T) {
	for _, muted := range []bool{false, true} {
		params := calendarDialogParamsFor(7, CalendarInfo{Name: "Work", Color: "#123456", AlarmsMuted: muted}, false)
		m := NewCalendarDialogModel(params, NewTheme(true))
		require.Equal(t, muted, m.muteAlarmsCb.Checked())
		require.False(t, m.dirtyMetadata())
		m.muteAlarmsCb.SetChecked(!muted)
		require.True(t, m.dirtyMetadata())
		_, cmd := m.form.Submit()
		require.NotNil(t, cmd)
		msg, ok := cmd().(CalendarSavedMsg)
		require.True(t, ok)
		require.Equal(t, !muted, msg.AlarmsMuted)
	}
}

func TestCalendarMuteSave(t *testing.T) {
	m, a := newDBBackedModel(t)
	ctx := context.Background()
	cal, err := a.Calendars.Get(ctx, 1)
	require.NoError(t, err)
	for _, muted := range []bool{true, false} {
		_, cmd := m.handleCalendarSaved(CalendarSavedMsg{
			ID: cal.ID, Name: cal.Name, Color: cal.Color, AlarmsMuted: muted,
		})
		require.NotNil(t, cmd)
		result := cmd().(calendarMutationDoneMsg)
		require.NoError(t, result.err)
		cal, err = a.Calendars.Get(ctx, cal.ID)
		require.NoError(t, err)
		require.Equal(t, muted, cal.AlarmsMuted)
		m, _ = step(t, m, m.loadCalendars()())
		require.Equal(t, muted, m.calendars[cal.ID].AlarmsMuted)
	}
}
