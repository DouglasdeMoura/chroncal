package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// muteWindows returns the mute windows of a calendar as "muted_at|unmuted_at".
func muteWindows(t *testing.T, s *Service, calendarID int64) []string {
	t.Helper()
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT muted_at, COALESCE(unmuted_at, '') FROM calendar_alarm_mutes WHERE calendar_id = ? ORDER BY id`, calendarID)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var from, to string
		require.NoError(t, rows.Scan(&from, &to))
		out = append(out, from+"|"+to)
	}
	require.NoError(t, rows.Err())
	return out
}

// A mute opens a window and the unmute closes it. A write that keeps the
// flag adds no window.
func TestSetAlarmsMutedRecordsWindows(t *testing.T) {
	s, _, _ := newTestServiceWithDB(t)
	ctx := context.Background()
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, false))
	require.Empty(t, muteWindows(t, s, 1), "an unmute of an unmuted calendar changes nothing")
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, true))
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, true))
	windows := muteWindows(t, s, 1)
	require.Len(t, windows, 1)
	require.Regexp(t, `\|$`, windows[0], "the window stays open while the mute holds")
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, false))
	windows = muteWindows(t, s, 1)
	require.Len(t, windows, 1)
	require.NotRegexp(t, `\|$`, windows[0], "the unmute closes the window")
}

// The unmute settles its window: it dismisses each snooze of the calendar
// that ended during the mute, for events, default alarms, and todos. A
// snooze that ends after the unmute, and a snooze of another calendar,
// stay.
func TestUnmuteDismissesSnoozesOfTheMute(t *testing.T) {
	s, _, db := newTestServiceWithDB(t)
	ctx := context.Background()
	other, err := s.Create(ctx, "Other", "#123456", "")
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	during := now.Add(-10 * time.Minute).Format(time.RFC3339)
	after := now.Add(time.Hour).Format(time.RFC3339)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
	for _, cal := range []int64{1, other.ID} {
		exec(`INSERT INTO events (uid, calendar_id, title, start_time, end_time) VALUES (?, ?, 'E', ?, ?)`,
			"e"+time.Now().String(), cal, during, after)
		exec(`INSERT INTO todos (uid, calendar_id, summary, recurrence_id) VALUES (?, ?, 'T', '')`, "t"+time.Now().String(), cal)
	}
	exec(`INSERT INTO event_alarms (event_id, action, trigger_value) SELECT id, 'DISPLAY', 'PT0S' FROM events`)
	exec(`INSERT INTO todo_alarms (todo_id, action, trigger_value) SELECT id, 'DISPLAY', 'PT0S' FROM todos`)
	for _, snoozed := range []string{during, after} {
		exec(`INSERT INTO alarm_state (alarm_id, event_id, trigger_at, fired_at, snoozed_to)
			SELECT a.id, a.event_id, ?, ?, ? FROM event_alarms a`, snoozed, during, snoozed)
		exec(`INSERT INTO default_alarm_state (event_id, action, trigger_value, trigger_at, fired_at, snoozed_to)
			SELECT id, 'DISPLAY', '-PT5M', ?, ?, ? FROM events`, snoozed, during, snoozed)
		exec(`INSERT INTO todo_alarm_state (alarm_id, todo_id, trigger_at, fired_at, snoozed_to)
			SELECT a.id, a.todo_id, ?, ?, ? FROM todo_alarms a`, snoozed, during, snoozed)
	}

	require.NoError(t, s.SetAlarmsMuted(ctx, 1, true))
	exec(`UPDATE calendar_alarm_mutes SET muted_at = ? WHERE unmuted_at IS NULL`, now.Add(-time.Hour).Format(time.RFC3339))
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, false))

	for _, q := range []string{
		`SELECT COUNT(*) FROM alarm_state s JOIN events e ON e.id = s.event_id WHERE e.calendar_id = ? AND s.acked_at IS NOT NULL AND s.snoozed_to = ?`,
		`SELECT COUNT(*) FROM default_alarm_state s JOIN events e ON e.id = s.event_id WHERE e.calendar_id = ? AND s.acked_at IS NOT NULL AND s.snoozed_to = ?`,
		`SELECT COUNT(*) FROM todo_alarm_state s JOIN todos d ON d.id = s.todo_id WHERE d.calendar_id = ? AND s.acked_at IS NOT NULL AND s.snoozed_to = ?`,
	} {
		for _, c := range []struct {
			cal     int64
			snoozed string
			want    int
		}{{1, during, 1}, {1, after, 0}, {other.ID, during, 0}, {other.ID, after, 0}} {
			var n int
			require.NoError(t, db.QueryRowContext(ctx, q, c.cal, c.snoozed).Scan(&n))
			require.Equal(t, c.want, n, "%s: calendar %d snoozed to %s", q, c.cal, c.snoozed)
		}
	}
}

// A calendar delete removes the mute windows of the calendar.
func TestCalendarDeleteRemovesMuteWindows(t *testing.T) {
	s, _, _ := newTestServiceWithDB(t)
	ctx := context.Background()
	cal, err := s.Create(ctx, "Muted", "#123456", "")
	require.NoError(t, err)
	require.NoError(t, s.SetAlarmsMuted(ctx, cal.ID, true))
	require.NoError(t, s.SetAlarmsMuted(ctx, cal.ID, false))
	require.NoError(t, s.SetAlarmsMuted(ctx, cal.ID, true))
	require.Len(t, muteWindows(t, s, cal.ID), 2)
	require.NoError(t, s.Delete(ctx, cal.ID))
	require.Empty(t, muteWindows(t, s, cal.ID))
}
