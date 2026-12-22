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

// An unmute drops the windows that closed more than MuteWindowRetention
// ago, so the table stays small.
func TestSetAlarmsMutedPrunesOldWindows(t *testing.T) {
	s, _, db := newTestServiceWithDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.Add(-MuteWindowRetention - time.Hour).Format(time.RFC3339)
	older := now.Add(-MuteWindowRetention - 2*time.Hour).Format(time.RFC3339)
	recent := now.Add(-time.Hour).Format(time.RFC3339)
	recentFrom := now.Add(-2 * time.Hour).Format(time.RFC3339)
	other, err := s.Create(ctx, "Other", "#123456", "")
	require.NoError(t, err)
	for _, w := range []struct {
		cal      int64
		from, to string
	}{{1, older, old}, {1, recentFrom, recent}, {other.ID, older, old}} {
		_, err := db.ExecContext(ctx, `INSERT INTO calendar_alarm_mutes (calendar_id, muted_at, unmuted_at) VALUES (?, ?, ?)`, w.cal, w.from, w.to)
		require.NoError(t, err)
	}
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, true))
	require.Len(t, muteWindows(t, s, 1), 3, "a mute prunes nothing")
	require.NoError(t, s.SetAlarmsMuted(ctx, 1, false))
	windows := muteWindows(t, s, 1)
	require.Len(t, windows, 2)
	require.Equal(t, recentFrom+"|"+recent, windows[0])
	require.Empty(t, muteWindows(t, s, other.ID), "the prune covers every calendar")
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
