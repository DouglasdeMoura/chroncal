package alarm

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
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
	// then comes before the triggers, so the unmute delivers none of them
	// quietly, and they fire after it.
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
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	mutedDue, mutedTodos, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, mutedDue, 1)
	require.Equal(t, other, mutedDue[0].Event.CalendarID)
	require.Empty(t, mutedTodos)
	status, err := svc.DescribeDefaultAlarms(ctx, virtual)
	require.NoError(t, err)
	require.False(t, status.Applied)
	require.Equal(t, DefaultSuppressedCalendarMuted, status.Suppressed)
	// A reason that stays after the unmute comes before the mute.
	status, err = svc.DescribeDefaultAlarms(ctx, evt)
	require.NoError(t, err)
	require.Equal(t, DefaultSuppressedEventHasAlarms, status.Suppressed)

	// A mute after Check must also prevent the notification claim.
	for _, da := range due {
		if da.Event.CalendarID == 1 {
			_, err := svc.MarkFired(ctx, da)
			require.ErrorIs(t, err, ErrNotFireable)
		}
	}
	_, err = svc.MarkTodoFired(ctx, dueTodos[0])
	require.ErrorIs(t, err, ErrNotFireable)
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))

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
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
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

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))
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
	// Every trigger came due before the mute, so after the unmute the
	// triggers fire as on a calendar that was never muted. The test calls
	// CheckMissed at a later clock, so the mute starts after the triggers.
	for _, muted := range []bool{false, true, false} {
		require.NoError(t, svc.SetCalendarMuted(ctx, 1, muted))
		due, dueTodos, err := svc.Check(ctx, now)
		require.NoError(t, err)
		missed, missedTodos, missedDefaults, err := svc.CheckMissed(ctx, now.Add(48*time.Hour), 72*time.Hour)
		require.NoError(t, err)
		// The triggers came due before the mute, so they stay missed
		// alarms while the mute holds.
		require.Len(t, missed, 3)
		require.Len(t, missedTodos, 3)
		require.Len(t, missedDefaults, 1)
		if muted {
			require.Empty(t, due)
			require.Empty(t, dueTodos)
		} else {
			require.Len(t, due, 4)
			require.Len(t, dueTodos, 3)
		}
	}
}

// setMuteStart moves the start of the mute of a calendar to from. A test
// then controls the span that the unmute delivers quietly.
func setMuteStart(t *testing.T, db *sql.DB, calendarID int64, from time.Time) {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `UPDATE calendars SET alarms_muted_at = ? WHERE id = ? AND alarms_muted = 1`,
		from.UTC().Format(time.RFC3339), calendarID)
	require.NoError(t, err)
}

// pendingIDs returns the state IDs of the pending stored event alarms.
func pendingEventIDs(t *testing.T, svc *Service) map[int64]bool {
	t.Helper()
	pending, err := svc.ListPending(context.Background())
	require.NoError(t, err)
	ids := map[int64]bool{}
	for _, st := range pending {
		require.Nil(t, st.SnoozedTo, "a quiet delivery leaves no snooze")
		ids[st.EventID] = true
	}
	return ids
}

// TestCalendarUnmuteDeliversQuietly checks the Focus model of issue #970.
// An alarm that comes due during the mute does not notify. The unmute
// gives it a fired state that is not acknowledged, so alarm list shows it
// and alarm missed does not. An alarm due before the mute, and an alarm
// of an event that the user adds after the unmute, fire as usual.
func TestCalendarUnmuteDeliversQuietly(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "-PT20M"}}})
	now := time.Now().UTC().Truncate(time.Second)
	running := func(title string, start time.Time, alarms ...model.Alarm) event.Event {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1, Title: title, StartTime: start, EndTime: start.Add(3 * time.Hour),
		})
		require.NoError(t, err)
		if len(alarms) > 0 {
			require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, alarms))
		}
		return evt
	}
	atStart := model.Alarm{Action: "DISPLAY", TriggerValue: "PT0S"}

	// A snooze that the user set before the mute and that ends during it.
	snoozed := running("Snoozed", now.Add(-30*time.Minute), atStart)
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

	// Due before the mute, and not fired: the computer was asleep.
	before := running("Before", now.Add(-40*time.Minute), atStart)
	// Due during the mute: a repeat alarm, a default alarm, a todo alarm.
	repeat := running("Repeat", now.Add(-20*time.Minute),
		model.Alarm{Action: "DISPLAY", TriggerValue: "PT0S", Repeat: 1, Duration: "PT10M"})
	def := running("Default", now.Add(10*time.Minute))
	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Todo", DueDate: now.Add(-5 * time.Minute).Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, []model.Alarm{atStart}))

	// The mute holds from 25 minutes before now until now.
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-25*time.Minute))
	due, dueTodos, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Empty(t, due, "no alarm of a muted calendar is due")
	require.Empty(t, dueTodos)
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))

	// Only the alarm from before the mute is still due.
	due, dueTodos, err = svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, before.ID, due[0].Event.ID)
	require.Empty(t, dueTodos)
	_, err = svc.MarkFired(ctx, due[0])
	require.NoError(t, err)

	// The alarms of the mute are pending: fired, not dismissed, no snooze.
	pending := pendingEventIDs(t, svc)
	require.True(t, pending[repeat.ID])
	require.True(t, pending[snoozed.ID], "the snooze of the mute stays listed")
	repeatStates, err := q.ListAlarmStatesByEventID(ctx, repeat.ID)
	require.NoError(t, err)
	require.Len(t, repeatStates, 2, "each repeat gets its own state")
	pendingTodos, err := svc.ListPendingTodoAlarms(ctx)
	require.NoError(t, err)
	require.Len(t, pendingTodos, 1)
	require.Equal(t, td.ID, pendingTodos[0].TodoID)
	pendingDefaults, err := svc.ListPendingDefaultAlarms(ctx)
	require.NoError(t, err)
	require.Len(t, pendingDefaults, 1)
	require.Equal(t, def.ID, pendingDefaults[0].State.EventID)
	require.False(t, pendingDefaults[0].CalendarMuted)

	// A quiet delivery is not a missed alarm.
	missed, missedTodos, missedDefaults, err := svc.CheckMissed(ctx, now.Add(48*time.Hour), 72*time.Hour)
	require.NoError(t, err)
	for _, m := range missed {
		require.False(t, m.TriggerAt.Before(now), "quiet trigger %v reported missed", m.TriggerAt)
	}
	require.Empty(t, missedTodos)
	require.Empty(t, missedDefaults)

	// An event added after the unmute, with a trigger inside the old mute
	// span, fires as on a calendar that was never muted.
	added := running("Added", now.Add(-15*time.Minute), atStart)
	due, _, err = svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, added.ID, due[0].Event.ID)

	cal, err := q.GetCalendar(ctx, 1)
	require.NoError(t, err)
	require.Nil(t, cal.AlarmsMutedAt, "the unmute clears the start of the mute")
}

// TestCalendarMuteCycles checks repeated mutes. Each unmute delivers the
// alarms of its own mute, once. An alarm between two mutes fires.
func TestCalendarMuteCycles(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	svc := NewService(db, q, events, todo.NewService(db, q))
	now := time.Now().UTC().Truncate(time.Second)
	create := func(at time.Duration) int64 {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1, Title: "Event", StartTime: now.Add(at), EndTime: now.Add(3 * time.Hour),
		})
		require.NoError(t, err)
		require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
		return evt.ID
	}
	first := create(-45 * time.Minute)

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-50*time.Minute))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true), "a second mute keeps the first start")
	cal, err := q.GetCalendar(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, now.Add(-50*time.Minute).Format(time.RFC3339), *cal.AlarmsMutedAt)
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))
	require.True(t, pendingEventIDs(t, svc)[first])

	between := create(-30 * time.Minute)
	due, _, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.Equal(t, between, due[0].Event.ID)
	_, err = svc.MarkFired(ctx, due[0])
	require.NoError(t, err)

	second := create(-15 * time.Minute)
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-60*time.Minute))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false), "an unmute of an unmuted calendar changes nothing")
	for _, id := range []int64{first, between, second} {
		states, err := q.ListAlarmStatesByEventID(ctx, id)
		require.NoError(t, err)
		require.Len(t, states, 1, "event %d has one state, with no duplicate", id)
	}
	due, _, err = svc.Check(ctx, now)
	require.NoError(t, err)
	require.Empty(t, due)
}

// A mute that lands between the expired-snooze list and the refire claim
// leaves no stuck row. The claim refuses during the mute. The snooze ended
// before the mute, so after the unmute the next check fires it.
func TestMuteBetweenSnoozeListAndRefire(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	svc := NewService(db, q, events, todo.NewService(db, q))
	now := time.Now().UTC().Truncate(time.Second)
	evt, err := events.Create(ctx, event.CreateParams{
		CalendarID: 1, Title: "Snoozed", StartTime: now.Add(-10 * time.Minute), EndTime: now.Add(time.Hour),
	})
	require.NoError(t, err)
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	due, _, err := svc.Check(ctx, now.Add(-9*time.Minute))
	require.NoError(t, err)
	require.Len(t, due, 1)
	state, err := svc.MarkFired(ctx, due[0])
	require.NoError(t, err)
	require.NoError(t, svc.Snooze(ctx, state, now.Add(-time.Minute)))

	expired, err := svc.ListExpiredSnoozed(ctx, now)
	require.NoError(t, err)
	require.Len(t, expired, 1)
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	claimed, err := svc.MarkRefired(ctx, state)
	require.NoError(t, err)
	require.False(t, claimed, "the claim refuses during the mute")
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))

	expired, err = svc.ListExpiredSnoozed(ctx, now.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, expired, 1, "the snooze from before the mute is not stuck")
	claimed, err = svc.MarkRefired(ctx, state)
	require.NoError(t, err)
	require.True(t, claimed)
}

// A muted calendar can be deleted, and its alarm state goes with it.
func TestDeleteMutedCalendar(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	calendars := calendar.NewService(db, q)
	events := event.NewService(db, q)
	svc := NewService(db, q, events, todo.NewService(db, q))
	other := createTestCalendar(t, q, "Muted")
	now := time.Now().UTC().Truncate(time.Second)
	evt, err := events.Create(ctx, event.CreateParams{
		CalendarID: other, Title: "Event", StartTime: now.Add(-10 * time.Minute), EndTime: now.Add(time.Hour),
	})
	require.NoError(t, err)
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	require.NoError(t, svc.SetCalendarMuted(ctx, other, true))
	setMuteStart(t, db, other, now.Add(-time.Hour))
	require.NoError(t, calendars.Delete(ctx, other))
	_, err = q.GetCalendar(ctx, other)
	require.Error(t, err)
	n, err := q.CountCalendars(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// An occurrence that ended during the mute is an alert of the mute too.
// The mute starts at 09:00, a meeting runs 10:00-11:00 with a -PT15M
// alarm, and the unmute comes at 12:00. The unmute delivers the alarm
// quietly: alarm list shows it, and alarm missed does not.
func TestUnmuteDeliversEndedOccurrences(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	svc := NewService(db, q, events, todo.NewService(db, q))
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "-PT15M"}}})
	noon := time.Now().UTC().Truncate(time.Second)
	meeting := func(title string) event.Event {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1, Title: title, StartTime: noon.Add(-2 * time.Hour), EndTime: noon.Add(-time.Hour),
		})
		require.NoError(t, err)
		return evt
	}
	stored := meeting("Stored meeting")
	require.NoError(t, events.ReplaceAlarms(ctx, stored.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "-PT15M"}}))
	def := meeting("Default meeting")

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, noon.Add(-3*time.Hour))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))

	pending := pendingEventIDs(t, svc)
	require.True(t, pending[stored.ID], "the stored alarm is listed undismissed")
	pendingDefaults, err := svc.ListPendingDefaultAlarms(ctx)
	require.NoError(t, err)
	require.Len(t, pendingDefaults, 1)
	require.Equal(t, def.ID, pendingDefaults[0].State.EventID)
	missed, _, missedDefaults, err := svc.CheckMissed(ctx, noon, 24*time.Hour)
	require.NoError(t, err)
	require.Empty(t, missed, "an alarm of the mute is not missed")
	require.Empty(t, missedDefaults)
	due, _, err := svc.Check(ctx, noon)
	require.NoError(t, err)
	require.Empty(t, due, "a quiet alarm does not notify")
}

// The quiet delivery computes before its transaction. A write in between
// can remove an alarm, set a sync-only action, delete an event or a todo,
// move an event to another calendar, or add an alarm to an event with a
// default alarm. Such an alarm gets no row, and the unmute commits.
func TestUnmuteSurvivesWritesBeforeCommit(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	other := createTestCalendar(t, q, "Other")
	now := time.Now().UTC().Truncate(time.Second)
	atStart := []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}
	create := func(title string) event.Event {
		evt, err := events.Create(ctx, event.CreateParams{
			CalendarID: 1, Title: title, StartTime: now.Add(-10 * time.Minute), EndTime: now.Add(time.Hour),
		})
		require.NoError(t, err)
		require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, atStart))
		return evt
	}
	removed, moved, deleted, kept := create("Removed"), create("Moved"), create("Deleted"), create("Kept")
	silenced := create("Silenced")
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "-PT5M"}}})
	gained, err := events.Create(ctx, event.CreateParams{
		CalendarID: 1, Title: "Gained", StartTime: now.Add(-time.Minute), EndTime: now.Add(time.Hour),
	})
	require.NoError(t, err)
	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Todo", DueDate: now.Add(-5 * time.Minute).Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, atStart))

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-time.Hour))
	svc.afterQuietCompute = func() {
		require.NoError(t, events.ReplaceAlarms(ctx, removed.ID, nil))
		_, err := db.ExecContext(ctx, `UPDATE events SET calendar_id = ? WHERE id = ?`, other, moved.ID)
		require.NoError(t, err)
		require.NoError(t, events.Delete(ctx, deleted.ID))
		require.NoError(t, todos.Delete(ctx, td.ID))
		_, err = db.ExecContext(ctx, `UPDATE event_alarms SET action = 'NONE' WHERE event_id = ?`, silenced.ID)
		require.NoError(t, err)
		require.NoError(t, events.ReplaceAlarms(ctx, gained.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT1H"}}))
	}
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))

	cal, err := q.GetCalendar(ctx, 1)
	require.NoError(t, err)
	require.Zero(t, cal.AlarmsMuted, "a skipped row does not fail the unmute")
	pending := pendingEventIDs(t, svc)
	require.True(t, pending[kept.ID])
	require.Len(t, pending, 1, "only the kept event gets a quiet row")
	todoStates, err := q.ListPendingTodoAlarmStates(ctx)
	require.NoError(t, err)
	require.Empty(t, todoStates)
	silencedStates, err := q.ListAlarmStatesByEventID(ctx, silenced.ID)
	require.NoError(t, err)
	require.Empty(t, silencedStates, "a sync-only alarm gets no row")
	defaultStates, err := q.ListPendingDefaultAlarmStates(ctx)
	require.NoError(t, err)
	require.Empty(t, defaultStates, "an event with an alarm gets no default row")
	// The moved event fires in its unmuted calendar, as usual. The event
	// with no alarm now gets a default alarm after the unmute.
	due, _, err := svc.Check(ctx, now)
	require.NoError(t, err)
	var stored []int64
	for _, da := range due {
		if !da.IsDefault {
			stored = append(stored, da.Event.ID)
		}
	}
	require.Equal(t, []int64{moved.ID}, stored)
}

// While the mute holds, alarm missed still lists an alarm that came due
// before the mute. The unmute does not deliver it.
func TestMissedBeforeMuteStaysListed(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	svc := NewService(db, q, events, todo.NewService(db, q))
	now := time.Now().UTC().Truncate(time.Second)
	evt, err := events.Create(ctx, event.CreateParams{
		CalendarID: 1, Title: "Before", StartTime: now.Add(-30 * time.Hour), EndTime: now.Add(-29 * time.Hour),
	})
	require.NoError(t, err)
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-time.Hour))

	missed, _, _, err := svc.CheckMissed(ctx, now, 48*time.Hour)
	require.NoError(t, err)
	require.Len(t, missed, 1)
	require.Equal(t, "Before", missed[0].EventTitle)
}

// A trigger shortly before the mute is not stale, but the check skips the
// muted calendar. alarm missed lists it while the mute holds, for a stored,
// a todo, and a default alarm. After the unmute, the check fires it.
func TestMissedListsRecentPreMuteTriggers(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	svc.SetDefaultConfig(DefaultAlarmConfig{Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}})
	now := time.Now().UTC().Truncate(time.Second)
	start := now.Add(-10 * time.Minute)
	stored, err := events.Create(ctx, event.CreateParams{CalendarID: 1, Title: "Stored", StartTime: start, EndTime: now.Add(time.Hour)})
	require.NoError(t, err)
	require.NoError(t, events.ReplaceAlarms(ctx, stored.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	_, err = events.Create(ctx, event.CreateParams{CalendarID: 1, Title: "Default", StartTime: start, EndTime: now.Add(time.Hour)})
	require.NoError(t, err)
	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Todo", DueDate: start.Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-5*time.Minute))
	missed, missedTodos, missedDefaults, err := svc.CheckMissed(ctx, now, 24*time.Hour)
	require.NoError(t, err)
	require.Len(t, missed, 1)
	require.Len(t, missedTodos, 1)
	require.Len(t, missedDefaults, 1)

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))
	due, dueTodos, err := svc.Check(ctx, now)
	require.NoError(t, err)
	require.Len(t, due, 2, "the stored and the default alarm fire as a catch-up")
	require.Len(t, dueTodos, 1)
}

// A quiet insert reads the alarm and the event again. An alarm that a
// write removed, or an event that moved to another calendar, gets no row
// and no error, so the unmute still commits.
func TestQuietInsertSkipsGoneAlarms(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	now := time.Now().UTC().Truncate(time.Second)
	evt, err := events.Create(ctx, event.CreateParams{
		CalendarID: 1, Title: "Event", StartTime: now, EndTime: now.Add(time.Hour),
	})
	require.NoError(t, err)
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	alarms, err := events.ListAlarms(ctx, evt.ID)
	require.NoError(t, err)
	at := now.Format(time.RFC3339)
	// The wrong calendar: the event is not in calendar 99.
	require.NoError(t, q.InsertQuietAlarmState(ctx, storage.InsertQuietAlarmStateParams{
		AlarmID: alarms[0].ID, EventID: evt.ID, TriggerAt: at, FiredAt: &at, CalendarID: 99,
	}))
	require.NoError(t, q.InsertQuietDefaultAlarmState(ctx, storage.InsertQuietDefaultAlarmStateParams{
		EventID: evt.ID, Action: "DISPLAY", TriggerValue: "PT0S", TriggerAt: at, FiredAt: &at, CalendarID: 99,
	}))
	// A removed alarm.
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, nil))
	require.NoError(t, q.InsertQuietAlarmState(ctx, storage.InsertQuietAlarmStateParams{
		AlarmID: alarms[0].ID, EventID: evt.ID, TriggerAt: at, FiredAt: &at, CalendarID: 1,
	}))
	states, err := q.ListAlarmStatesByEventID(ctx, evt.ID)
	require.NoError(t, err)
	require.Empty(t, states)
	defaults, err := q.ListPendingDefaultAlarmStates(ctx)
	require.NoError(t, err)
	require.Empty(t, defaults)
}

// The quiet delivery can run while the TUI owns the terminal, so it must
// not write to slog.Default (AGENTS.md, Logs).
func TestUnmuteWritesNoLog(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q, event.NewService(db, q), todo.NewService(db, q))
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	// An invalid per-calendar spec makes the settings load write a debug line.
	_, err := db.ExecContext(ctx, `UPDATE calendars SET default_alarms = 'bogus' WHERE id = 1`)
	require.NoError(t, err)
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, time.Now().Add(-time.Hour))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))
	require.Empty(t, buf.String())
}

// A long mute lists only the newest occurrence of each alarm. A daily todo
// muted for 90 days gives one undismissed row. Each older occurrence gets
// a fired and acknowledged state, so alarm missed shows none of them.
func TestLongMuteListsNewestOccurrenceOnly(t *testing.T) {
	ctx := context.Background()
	db, q := testutil.NewTestDB(t)
	events := event.NewService(db, q)
	todos := todo.NewService(db, q)
	svc := NewService(db, q, events, todos)
	now := time.Now().UTC().Truncate(time.Second)
	td, err := todos.Create(ctx, todo.CreateParams{
		CalendarID: 1, Summary: "Daily chore", DueDate: now.Add(-100 * 24 * time.Hour).Add(time.Hour).Format(time.RFC3339),
		RecurrenceRule: "FREQ=DAILY",
	})
	require.NoError(t, err)
	require.NoError(t, todos.ReplaceAlarms(ctx, td.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	evt, err := events.Create(ctx, event.CreateParams{
		CalendarID: 1, Title: "Daily standup", StartTime: now.Add(-100 * 24 * time.Hour).Add(time.Hour),
		EndTime: now.Add(-100 * 24 * time.Hour).Add(90 * time.Minute), RecurrenceRule: "FREQ=DAILY",
	})
	require.NoError(t, err)
	require.NoError(t, events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))

	require.NoError(t, svc.SetCalendarMuted(ctx, 1, true))
	setMuteStart(t, db, 1, now.Add(-90*24*time.Hour))
	require.NoError(t, svc.SetCalendarMuted(ctx, 1, false))

	pendingTodos, err := svc.ListPendingTodoAlarms(ctx)
	require.NoError(t, err)
	require.Len(t, pendingTodos, 1, "one undismissed row for the daily todo")
	pending, err := svc.ListPending(ctx)
	require.NoError(t, err)
	require.Len(t, pending, 1, "one undismissed row for the daily event")
	var acked int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM todo_alarm_state WHERE todo_id = ? AND acked_at IS NOT NULL`, td.ID).Scan(&acked))
	require.Greater(t, acked, 80, "each older occurrence has an acknowledged state")

	missed, missedTodos, _, err := svc.CheckMissed(ctx, now, 89*24*time.Hour)
	require.NoError(t, err)
	require.Empty(t, missed)
	require.Empty(t, missedTodos)
}
