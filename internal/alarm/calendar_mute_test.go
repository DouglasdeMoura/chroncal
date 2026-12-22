package alarm

import (
	"context"
	"database/sql"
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
	// The test clock runs one hour after the real clock. Each unmute
	// then comes before the triggers, so the triggers can fire after it.
	now := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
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
	require.True(t, pendingDefaults[0].Eligible, "the mute is not an eligibility rule")
	require.True(t, pendingDefaults[0].CalendarMuted)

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
	// The last step is an unmute. Every trigger came due before it, so
	// the unmute silences them: none fires, and none is missed.
	for i, muted := range []bool{false, true, false} {
		require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, muted))
		if i == 2 {
			// The mute held from before the first trigger until now.
			setLastMuteWindow(t, db, now.Add(-2*time.Hour), now)
		}
		due, dueTodos, err := svc.Check(ctx, now)
		require.NoError(t, err)
		missed, missedTodos, missedDefaults, err := svc.CheckMissed(ctx, now.Add(48*time.Hour), 72*time.Hour)
		require.NoError(t, err)
		if muted || i > 0 {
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

// setLastMuteWindow moves the newest mute window to [from, to). A test then
// controls the times of a mute that the calendar service wrote.
func setLastMuteWindow(t *testing.T, db *sql.DB, from, to time.Time) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `UPDATE calendar_alarm_mutes SET muted_at = ?, unmuted_at = ?
		WHERE id = (SELECT MAX(id) FROM calendar_alarm_mutes)`,
		from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	require.NoError(t, err)
}

// TestCalendarUnmuteSilencesPastTriggers checks the unmute rule of issue
// #970. A trigger that came due during the mute never fires after it:
// stored alarms, repeats, default alarms, todo alarms, and expired snoozes.
// A trigger before the mute and a trigger after the unmute fire as usual.
func TestCalendarUnmuteSilencesPastTriggers(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	calendars := calendar.NewService(db, q)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "-PT20M"}}})
	now := time.Now().UTC().Truncate(time.Second)
	running := func(title string, start time.Time) event.Event {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1, Title: title, StartTime: start, EndTime: start.Add(3 * time.Hour),
		})
		require.NoError(t, err)
		return evt
	}

	// Due before the mute: a stored alarm that fires and gets a snooze.
	snoozed := running("Snoozed", now.Add(-30*time.Minute))
	require.NoError(t, events.ReplaceAlarms(ctx, snoozed.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	due, _, err := svc.Check(ctx, now.Add(-29*time.Minute))
	require.NoError(t, err)
	var snoozeState int64
	for _, da := range due {
		if da.Event.ID == snoozed.ID {
			snoozeState, err = svc.MarkFired(ctx, da)
			require.NoError(t, err)
		}
	}
	require.NotZero(t, snoozeState)
	require.NoError(t, svc.Snooze(ctx, snoozeState, now.Add(-time.Minute)))

	// Due while muted: a repeat alarm, a default alarm, and a todo alarm.
	repeat := running("Repeat", now.Add(-20*time.Minute))
	require.NoError(t, events.ReplaceAlarms(ctx, repeat.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S", Repeat: 1, Duration: "PT10M"}}))
	running("Default", now.Add(10*time.Minute))
	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Todo", DueDate: now.Add(-5 * time.Minute).Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))

	// Due after the unmute: a stored alarm and a snooze.
	later := running("Later", now.Add(5*time.Minute))
	require.NoError(t, events.ReplaceAlarms(ctx, later.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))

	// Due before the mute, and not fired: the laptop was asleep.
	before := running("Before", now.Add(-40*time.Minute))
	require.NoError(t, events.ReplaceAlarms(ctx, before.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))

	// The mute holds from 25 minutes before now until now.
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, true))
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, false))
	setLastMuteWindow(t, db, now.Add(-25*time.Minute), now)

	due, dueTodos, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 1, "only the trigger before the mute fires")
	require.Equal(t, before.ID, due[0].Event.ID)
	require.Empty(t, dueTodos, "a todo trigger during the mute must not fire")
	_, err = svc.MarkFired(ctx, due[0])
	require.NoError(t, err, "the mute does not silence a trigger before it")

	// The claims refuse too, so a check result from before the unmute
	// cannot fire.
	claimed, err := svc.MarkRefired(ctx, snoozeState)
	require.NoError(t, err)
	require.False(t, claimed)
	_, err = svc.MarkFired(ctx, DueAlarm{
		Event: repeat, Alarm: model.Alarm{ID: mustAlarmID(t, events, repeat.ID)}, TriggerAt: now.Add(-20 * time.Minute),
	})
	require.ErrorIs(t, err, ErrNotFireable)

	// A silenced trigger is not a missed alarm.
	missed, missedTodos, missedDefaults, err := svc.CheckMissed(ctx, now.Add(48*time.Hour), 72*time.Hour)
	require.NoError(t, err)
	for _, m := range missed {
		require.False(t, m.TriggerAt.Before(now), "silenced trigger %v reported missed", m.TriggerAt)
	}
	require.Empty(t, missedTodos)
	require.Empty(t, missedDefaults)

	// A snooze that ends after the unmute and a trigger after the unmute fire.
	require.NoError(t, svc.Snooze(ctx, snoozeState, now.Add(2*time.Minute)))
	due, _, err = svc.Check(ctx, now.Add(6*time.Minute))
	require.NoError(t, err)
	got := map[int64]bool{}
	for _, da := range due {
		got[da.Event.ID] = true
	}
	require.True(t, got[later.ID], "a trigger after the unmute fires")
	require.True(t, got[snoozed.ID], "a snooze that ends after the unmute fires")
	require.False(t, got[repeat.ID])
}

// TestCalendarMuteKeepsEveryWindow checks that a second mute does not open
// the window of the first mute again. A trigger of the first window stays
// silenced, and a trigger between the two windows fires.
func TestCalendarMuteKeepsEveryWindow(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	calendars := calendar.NewService(db, q)
	events := event.NewService(db, q)
	svc := NewService(db, q, events, todo.NewService(db, q))
	now := time.Now().UTC().Truncate(time.Second)
	ids := map[time.Duration]int64{}
	for _, at := range []time.Duration{-45 * time.Minute, -30 * time.Minute, -15 * time.Minute} {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1, Title: "Event", StartTime: now.Add(at), EndTime: now.Add(3 * time.Hour),
		})
		require.NoError(t, err)
		require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
		ids[at] = evt.ID
	}
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, true))
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, false))
	setLastMuteWindow(t, db, now.Add(-50*time.Minute), now.Add(-40*time.Minute))
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, true))
	require.NoError(t, calendars.SetAlarmsMuted(ctx, 1, false))
	setLastMuteWindow(t, db, now.Add(-20*time.Minute), now.Add(-10*time.Minute))

	due, _, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, ids[-30*time.Minute], due[0].Event.ID)
}

func mustAlarmID(t *testing.T, events *event.Service, eventID int64) int64 {
	t.Helper()
	alarms, err := events.ListAlarms(context.Background(), eventID)
	require.NoError(t, err)
	require.Len(t, alarms, 1)
	return alarms[0].ID
}

// The calendar package drops a closed mute window after
// MuteWindowRetention. A shorter time would drop a window that can still
// silence a trigger the check fires.
func TestMuteWindowRetentionCoversStaleThreshold(t *testing.T) {
	require.GreaterOrEqual(t, calendar.MuteWindowRetention, StaleThreshold)
}
