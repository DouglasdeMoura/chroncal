package main

import (
	"encoding/json"
	"testing"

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
		{[]string{"--mute-alarms=false"}, true},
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
