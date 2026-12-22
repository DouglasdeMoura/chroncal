package alarm

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

// calendarMute holds the local alarm mute of each calendar (issue #970).
// The mute is local to this device. Sync, export, and iCal do not read it.
type calendarMute struct {
	// muted holds the calendars with the mute on.
	muted map[int64]bool
	// unmutedAt holds the time of the last unmute of each calendar.
	unmutedAt map[int64]time.Time
}

// silenced reports whether the mute of a calendar silences a trigger at t.
// The mute silences every trigger while it is on. After an unmute, it
// silences each trigger before the unmute, so an alarm that came due during
// the mute never notifies later. The check, the missed report, and the
// claim statements in SQL use the same rule.
func (m calendarMute) silenced(calendarID int64, t time.Time) bool {
	if m.muted[calendarID] {
		return true
	}
	at, ok := m.unmutedAt[calendarID]
	return ok && t.Before(at)
}

// loadCalendarAlarmSettings reads the alarm settings of every calendar. The
// overrides map holds an entry only for a calendar with an explicit
// default-alarm setting. The entry may be empty: an empty list means the
// calendar turned default alarms off. The mute does not change the map.
func loadCalendarAlarmSettings(ctx context.Context, q *storage.Queries) (map[int64][]model.DefaultAlarm, calendarMute, error) {
	cals, err := q.ListCalendars(ctx)
	if err != nil {
		return nil, calendarMute{}, fmt.Errorf("list calendars: %w", err)
	}
	overrides := make(map[int64][]model.DefaultAlarm, len(cals))
	mute := calendarMute{muted: map[int64]bool{}, unmutedAt: map[int64]time.Time{}}
	for _, c := range cals {
		if c.AlarmsMuted != 0 {
			mute.muted[c.ID] = true
		}
		if c.AlarmsUnmutedAt != nil {
			if at, err := time.Parse(time.RFC3339, *c.AlarmsUnmutedAt); err == nil {
				mute.unmutedAt[c.ID] = at
			}
		}
		if c.DefaultAlarms == nil {
			continue // no explicit setting: the calendar inherits the global default
		}
		specs, invalid := model.ParseDefaultAlarmList(*c.DefaultAlarms)
		for _, bad := range invalid {
			slog.Debug("skipping invalid per-calendar default alarm",
				"calendar_id", c.ID, "spec", bad)
		}
		overrides[c.ID] = specs
	}
	return overrides, mute, nil
}
