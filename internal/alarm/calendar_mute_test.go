package alarm

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/testutil"
	"github.com/douglasdemoura/chroncal/internal/todo"
	"github.com/stretchr/testify/require"
)

func TestCalendarMuteNotificationPaths(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	calendars := calendar.NewService(db, q)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}})
	now := time.Now().UTC().Truncate(time.Second)
	evt := createEventAt(t, events, 1, "Stored alarm", now, false)
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	virtual := createEventAt(t, events, 1, "Default alarm", now, false)
	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Todo alarm", DueDate: now.Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, []model.Alarm{{Action: "AUDIO", TriggerValue: "PT0S"}}))
	other := createTestCalendar(t, q, "Other")
	createEventAt(t, events, other, "Still enabled", now, false)
	defaults := "DISPLAY:PT0S"
	require.NoError(t, calendars.SetDefaultAlarms(ctx, 1, &defaults))

	due, dueTodos, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 3)
	require.Len(t, dueTodos, 1)
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, true))
	mutedDue, mutedTodos, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, mutedDue, 1)
	require.Equal(t, other, mutedDue[0].Event.CalendarID)
	require.Empty(t, mutedTodos)
	status, err := svc.DescribeDefaultAlarms(ctx, virtual)
	require.NoError(t, err)
	require.False(t, status.Applied)
	require.Equal(t, DefaultSuppressedCalendarMuted, status.Suppressed)

	// A mute after Check must also prevent the notification claim.
	for _, da := range due {
		if da.Event.CalendarID == 1 {
			_, err := svc.MarkFired(ctx, da)
			require.ErrorIs(t, err, ErrNotFireable)
		}
	}
	_, err = svc.MarkTodoFired(ctx, dueTodos[0])
	require.ErrorIs(t, err, ErrNotFireable)
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, false))

	var storedState, defaultState int64
	for _, da := range due {
		if da.Event.CalendarID != 1 {
			continue
		}
		id, err := svc.MarkFired(ctx, da)
		require.NoError(t, err)
		if da.IsDefault {
			defaultState = id
			require.NoError(t, svc.SnoozeDefault(ctx, id, now.Add(time.Minute)))
		} else {
			storedState = id
			require.NoError(t, svc.Snooze(ctx, id, now.Add(time.Minute)))
		}
	}
	todoState, err := svc.MarkTodoFired(ctx, dueTodos[0])
	require.NoError(t, err)
	require.NoError(t, svc.SnoozeTodoAlarm(ctx, todoState, now.Add(time.Minute)))
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, true))
	mutedDue, mutedTodos, err = svc.Check(ctx, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Len(t, mutedDue, 1)
	require.Equal(t, other, mutedDue[0].Event.CalendarID)
	require.Empty(t, mutedTodos)
	for _, claim := range []func() (bool, error){
		func() (bool, error) { return svc.MarkRefired(ctx, storedState) },
		func() (bool, error) { return svc.MarkDefaultRefired(ctx, defaultState) },
		func() (bool, error) { return svc.MarkTodoRefired(ctx, todoState) },
	} {
		claimed, err := claim()
		require.NoError(t, err)
		require.False(t, claimed)
	}
	pending, err := svc.ListPending(ctx)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	pendingTodos, err := svc.ListPendingTodoAlarms(ctx)
	require.NoError(t, err)
	require.Len(t, pendingTodos, 1)
	pendingDefaults, err := svc.ListPendingDefaultAlarms(ctx)
	require.NoError(t, err)
	require.Len(t, pendingDefaults, 1)
	require.False(t, pendingDefaults[0].Eligible)

	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, false))
	due, dueTodos, err = svc.Check(ctx, now.Add(2*time.Minute))
	require.NoError(t, err)
	require.Len(t, due, 3)
	require.Len(t, dueTodos, 1)
	require.Equal(t, todoState, dueTodos[0].StateID)
	for _, da := range due {
		if da.Event.CalendarID == 1 {
			require.NotZero(t, da.StateID)
		}
	}
	cal, err := calendars.Get(ctx, 1)
	require.NoError(t, err)
	require.False(t, cal.AlarmsMuted)
	require.Equal(t, &defaults, cal.DefaultAlarms)
	stored, err := events.ListAlarms(ctx, evt.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	storedTodos, err := todos.ListAlarms(ctx, td.ID)
	require.NoError(t, err)
	require.Len(t, storedTodos, 1)
}

func TestCalendarMuteRepeatsAndMissedAlarms(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	calendars := calendar.NewService(db, q)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}})
	now := time.Now().UTC().Truncate(time.Second)
	// The events run until two hours after now. An event that ended at now
	// loses its late triggers to the ended-occurrence rule (issue #957).
	running := func(title string) event.Event {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1,
			Title:      title,
			StartTime:  now.Add(-time.Hour),
			EndTime:    now.Add(2 * time.Hour),
		})
		require.NoError(t, err)
		return evt
	}
	evt := running("Repeat")
	running("Default")
	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Repeat", DueDate: now.Add(-time.Hour).Format(time.RFC3339)})
	require.NoError(t, err)
	alarms := []model.Alarm{{Action: "EMAIL", TriggerValue: "PT0S", Repeat: 2, Duration: "PT5M"}}
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, alarms))
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, alarms))
	for _, muted := range []bool{false, true, false} {
		require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, muted))
		due, dueTodos, err := svc.Check(ctx, now)
		require.NoError(t, err)
		missed, missedTodos, missedDefaults, err := svc.CheckMissed(ctx, now.Add(48*time.Hour), 72*time.Hour)
		require.NoError(t, err)
		if muted {
			require.Empty(t, due)
			require.Empty(t, dueTodos)
			require.Empty(t, missed)
			require.Empty(t, missedTodos)
			require.Empty(t, missedDefaults)
		} else {
			require.Len(t, due, 4)
			require.Len(t, dueTodos, 3)
			require.Len(t, missed, 3)
			require.Len(t, missedTodos, 3)
			require.Len(t, missedDefaults, 1)
		}
	}
}
