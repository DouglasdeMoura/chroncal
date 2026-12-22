package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/todo"
	"github.com/stretchr/testify/require"
)

func TestCalendarMuteCLI(t *testing.T) {
	setupDefaultAlarmCLIEnv(t)
	for _, step := range []struct {
		args  []string
		muted bool
	}{
		{[]string{"--mute-alarms"}, true},
		{[]string{"--description", "Keep mute"}, true},
		// An explicit false clears the mute: the command does what the
		// user typed.
		{[]string{"--mute-alarms=false"}, false},
		{[]string{"--mute-alarms=true"}, true},
		// --clear-mute-alarms=false asks for no clear, so the mute stays.
		{[]string{"--clear-mute-alarms=false"}, true},
		{[]string{"--clear-mute-alarms"}, false},
	} {
		args := append([]string{"calendar", "update", "1"}, step.args...)
		args = append(args, "-o", "json")
		out, _, err := runChroncalCommand(t, args...)
		require.NoError(t, err)
		var cal jsonCalendar
		require.NoError(t, json.Unmarshal([]byte(out), &cal))
		require.Equal(t, step.muted, cal.AlarmsMuted)
		out, _, err = runChroncalCommand(t, "calendar", "get", "1", "-o", "json")
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(out), &cal))
		require.Equal(t, step.muted, cal.AlarmsMuted)
	}
	_, _, err := runChroncalCommand(t, "calendar", "update", "1", "--mute-alarms", "--clear-mute-alarms")
	require.ErrorContains(t, err, "mute-alarms")
}

// A pending default alarm of a muted calendar names the mute as the reason
// it does not notify. The row stays listed, so the user can dismiss it.
func TestAlarmListNamesCalendarMute(t *testing.T) {
	dbPath := setupDefaultAlarmCLIEnv(t)
	a, err := app.New(dbPath)
	require.NoError(t, err)
	start := time.Now().Add(-10 * time.Minute)
	_, err = a.Events.Create(context.Background(), event.CreateParams{
		CalendarID: 1, Title: "Muted meeting", StartTime: start, EndTime: start.Add(30 * time.Minute),
	})
	require.NoError(t, err)
	a.Close()

	stdout, _, err := runChroncalCommand(t, "alarm", "check", "-o", "json")
	require.NoError(t, err)
	var fired []map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stdout)), &fired))
	require.Len(t, fired, 1)
	wantID := "d" + strconv.FormatInt(int64(fired[0]["state_id"].(float64)), 10)

	_, _, err = runChroncalCommand(t, "calendar", "update", "1", "--mute-alarms")
	require.NoError(t, err)

	stdout, _, err = runChroncalCommand(t, "alarm", "list")
	require.NoError(t, err)
	require.Contains(t, stdout, wantID)
	require.Contains(t, stdout, "(calendar muted)")
	require.NotContains(t, stdout, "will not fire again")

	stdout, _, err = runChroncalCommand(t, "alarm", "list", "-o", "json")
	require.NoError(t, err)
	var pending []map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stdout)), &pending))
	require.Len(t, pending, 1)
	require.Equal(t, wantID, pending[0]["id"])
	require.Equal(t, true, pending[0]["calendar_muted"])
	require.Equal(t, true, pending[0]["eligible"])
}

// The unmute delivers each alarm of the mute quietly. After the
// unmute, alarm check does not notify it, alarm list shows it, and alarm
// missed does not list it.
func TestUnmuteDeliversQuietlyCLI(t *testing.T) {
	dbPath := setupDefaultAlarmCLIEnv(t)
	a, err := app.New(dbPath)
	require.NoError(t, err)
	start := time.Now().Add(-10 * time.Minute)
	_, err = a.Events.Create(context.Background(), event.CreateParams{
		CalendarID: 1, Title: "Quiet meeting", StartTime: start, EndTime: start.Add(time.Hour),
	})
	require.NoError(t, err)
	a.Close()

	_, _, err = runChroncalCommand(t, "calendar", "update", "1", "--mute-alarms")
	require.NoError(t, err)
	// The mute started before the -PT15M default trigger of the event.
	a, err = app.New(dbPath)
	require.NoError(t, err)
	_, err = a.DB.ExecContext(context.Background(), `UPDATE calendars SET alarms_muted_at = ? WHERE id = 1`,
		time.Now().UTC().Add(-time.Hour).Format(time.RFC3339))
	require.NoError(t, err)
	a.Close()
	_, _, err = runChroncalCommand(t, "calendar", "update", "1", "--mute-alarms=false")
	require.NoError(t, err)

	stdout, _, err := runChroncalCommand(t, "alarm", "check", "-o", "json")
	require.NoError(t, err)
	require.JSONEq(t, "[]", strings.TrimSpace(stdout), "a quiet alarm does not notify")

	stdout, _, err = runChroncalCommand(t, "alarm", "list", "-o", "json")
	require.NoError(t, err)
	var pending []map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stdout)), &pending))
	require.Len(t, pending, 1)
	require.Equal(t, true, pending[0]["default"])
	require.Equal(t, false, pending[0]["calendar_muted"])

	stdout, _, err = runChroncalCommand(t, "alarm", "missed", "-o", "json")
	require.NoError(t, err)
	require.NotContains(t, stdout, "Quiet meeting")
}

// alarm list names the mute on a stored event alarm and on a todo alarm
// too. Their snooze does not fire while the mute holds.
func TestAlarmListNamesMuteOnStoredAlarms(t *testing.T) {
	dbPath := setupDefaultAlarmCLIEnv(t)
	a, err := app.New(dbPath)
	require.NoError(t, err)
	ctx := context.Background()
	start := time.Now().Add(-10 * time.Minute)
	evt, err := a.Events.Create(ctx, event.CreateParams{
		CalendarID: 1, Title: "Stored meeting", StartTime: start, EndTime: start.Add(time.Hour),
	})
	require.NoError(t, err)
	require.NoError(t, a.Events.ReplaceAlarms(ctx, evt.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	td, err := a.Todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "Muted todo", DueDate: start.UTC().Format(time.RFC3339)})
	require.NoError(t, err)
	require.NoError(t, a.Todos.ReplaceAlarms(ctx, td.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "PT0S"}}))
	a.Close()

	_, _, err = runChroncalCommand(t, "alarm", "check", "-o", "json")
	require.NoError(t, err)
	_, _, err = runChroncalCommand(t, "calendar", "update", "1", "--mute-alarms")
	require.NoError(t, err)

	stdout, _, err := runChroncalCommand(t, "alarm", "list")
	require.NoError(t, err)
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		require.Contains(t, line, "(calendar muted)", "line %q", line)
	}
	stdout, _, err = runChroncalCommand(t, "alarm", "list", "-o", "json")
	require.NoError(t, err)
	var pending []map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stdout)), &pending))
	require.Len(t, pending, 2)
	for _, p := range pending {
		require.Equal(t, true, p["calendar_muted"], "%v", p["id"])
	}
}
