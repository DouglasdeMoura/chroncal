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
	// since holds the start of each mute that has a start.
	since map[int64]time.Time
}

// hidesMissed reports whether alarm missed leaves out a trigger. The unmute
// delivers each trigger of the mute quietly, so the trigger is not missed.
// A trigger before the mute stays a missed alarm.
func (m calendarMute) hidesMissed(calendarID int64, t time.Time) bool {
	if !m.muted[calendarID] {
		return false
	}
	start, ok := m.since[calendarID]
	return !ok || !t.Before(start)
}

// blocksCheck reports whether the mute keeps the check from a trigger that
// came due before the mute. The check skips a muted calendar, so such a
// trigger is a missed alarm while the mute holds, also when it is not
// stale. After the unmute, the check fires it as a catch-up.
func (m calendarMute) blocksCheck(calendarID int64, t time.Time) bool {
	return m.muted[calendarID] && !m.hidesMissed(calendarID, t)
}

// checkScope narrows a due computation. The check loop covers every
// calendar from StaleThreshold before now. The quiet delivery of an unmute
// covers one calendar from the start of its mute, and it ignores the mute
// of that calendar.
type checkScope struct {
	// since is the earliest trigger that counts. An older trigger is stale.
	since time.Time
	// calendarID limits the computation to one calendar. Zero means every
	// calendar.
	calendarID int64
	// log takes the debug lines of the computation. The quiet delivery can
	// run while the TUI owns the terminal, so it discards them.
	log *slog.Logger
	// quiet marks the quiet delivery. It has no ended-occurrence rule
	// either: an alarm of an occurrence that ended during the mute is an
	// alert of the mute too.
	quiet bool
}

// checkScopeAt returns the scope of the check loop at now.
func checkScopeAt(now time.Time) checkScope {
	return checkScope{since: now.Add(-StaleThreshold), log: slog.Default()}
}

// covers reports whether the scope includes a calendar.
func (c checkScope) covers(calendarID int64) bool {
	return c.calendarID == 0 || c.calendarID == calendarID
}

// loadCalendarAlarmSettings reads the alarm settings of every calendar. The
// overrides map holds an entry only for a calendar with an explicit
// default-alarm setting. The entry may be empty: an empty list means the
// calendar turned default alarms off. The mute does not change the map.
func loadCalendarAlarmSettings(ctx context.Context, q *storage.Queries, log *slog.Logger) (map[int64][]model.DefaultAlarm, calendarMute, error) {
	cals, err := q.ListCalendars(ctx)
	if err != nil {
		return nil, calendarMute{}, fmt.Errorf("list calendars: %w", err)
	}
	overrides := make(map[int64][]model.DefaultAlarm, len(cals))
	mute := calendarMute{muted: map[int64]bool{}, since: map[int64]time.Time{}}
	for _, c := range cals {
		if c.AlarmsMuted != 0 {
			mute.muted[c.ID] = true
			if c.AlarmsMutedAt != nil {
				if at, err := time.Parse(time.RFC3339, *c.AlarmsMutedAt); err == nil {
					mute.since[c.ID] = at
				}
			}
		}
		if c.DefaultAlarms == nil {
			continue // no explicit setting: the calendar inherits the global default
		}
		specs, invalid := model.ParseDefaultAlarmList(*c.DefaultAlarms)
		for _, bad := range invalid {
			log.Debug("skipping invalid per-calendar default alarm",
				"calendar_id", c.ID, "spec", bad)
		}
		overrides[c.ID] = specs
	}
	return overrides, mute, nil
}

// forScope returns the mute for a due computation. The quiet delivery of
// an unmute ignores the mute of its own calendar.
func (m calendarMute) forScope(scope checkScope) calendarMute {
	if scope.calendarID == 0 || !m.muted[scope.calendarID] {
		return m
	}
	muted := make(map[int64]bool, len(m.muted))
	for id, on := range m.muted {
		muted[id] = on
	}
	delete(muted, scope.calendarID)
	return calendarMute{muted: muted, since: m.since}
}

// SetCalendarMuted turns the local alarm mute of a calendar on or off
// (issue #970). No alarm of a muted calendar notifies: the claim statements
// refuse. The model is a Focus mode: the unmute delivers each alert of the
// mute quietly. It gives each such alarm a fired state with no
// notification, in the same transaction that clears the mute:
//
//   - each stored event alarm, todo alarm, default alarm, and repeat whose
//     trigger is in the mute and that has no state row yet,
//   - each snooze that ended in the mute.
//
// The unmute does not acknowledge the newest occurrence of each alarm, so
// alarm list shows it until the user dismisses it. It acknowledges each
// older occurrence, so the list stays short. alarm missed shows none. The rules
// of the check loop apply, except the stale rule and the ended-occurrence
// rule. The inserts read the alarm and its live event or todo again, in
// this calendar: an alarm that a write removed or moved in between gets no
// row, and the unmute still commits. After the unmute the
// calendar acts as one that was never muted. A write that keeps the flag
// changes nothing.
func (s *Service) SetCalendarMuted(ctx context.Context, calendarID int64, muted bool) error {
	now := time.Now().UTC().Truncate(time.Second)
	nowStr := now.Format(time.RFC3339)
	if muted {
		if _, err := s.q.MuteCalendarAlarms(ctx, storage.MuteCalendarAlarmsParams{ID: calendarID, MutedAt: &nowStr}); err != nil {
			return fmt.Errorf("mute calendar alarms: %w", err)
		}
		return nil
	}

	c, err := s.q.GetCalendar(ctx, calendarID)
	if err != nil {
		return fmt.Errorf("get calendar %d: %w", calendarID, err)
	}
	if c.AlarmsMuted == 0 {
		return nil
	}
	// A mute with no start delivers nothing quietly.
	from := now
	if c.AlarmsMutedAt != nil {
		if at, err := time.Parse(time.RFC3339, *c.AlarmsMutedAt); err == nil && at.Before(now) {
			from = at
		}
	}
	// The computation reads outside the transaction. The mute holds until
	// the commit, so no alarm of the calendar notifies in between.
	scope := checkScope{since: from, calendarID: calendarID, quiet: true, log: slog.New(slog.DiscardHandler)}
	due, err := s.dueEventAlarms(ctx, now, scope)
	if err != nil {
		return fmt.Errorf("quiet delivery: %w", err)
	}
	var dueTodos []TodoDueAlarm
	if s.todos != nil {
		dueTodos, err = NewTodoService(s.db, s.q, s.todos).dueTodoAlarms(ctx, now, scope)
		if err != nil {
			return fmt.Errorf("quiet delivery of todos: %w", err)
		}
	}

	if s.afterQuietCompute != nil {
		s.afterQuietCompute()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)
	cleared, err := qtx.UnmuteCalendarAlarms(ctx, storage.UnmuteCalendarAlarmsParams{ID: calendarID, MutedAt: c.AlarmsMutedAt})
	if err != nil {
		return fmt.Errorf("unmute calendar alarms: %w", err)
	}
	if cleared == 0 {
		return nil // another writer changed the mute in between
	}
	// The list shows only the newest occurrence of each alarm, as Apple
	// groups the repeats of one alert. Each older occurrence gets a fired
	// and acknowledged state, so it is neither pending nor missed.
	newest := map[quietAlarmKey]time.Time{}
	for _, da := range due {
		k := eventQuietKey(da)
		if da.TriggerAt.After(newest[k]) {
			newest[k] = da.TriggerAt
		}
	}
	for _, td := range dueTodos {
		k := quietAlarmKey{todo: true, alarmID: td.Alarm.ID}
		if td.TriggerAt.After(newest[k]) {
			newest[k] = td.TriggerAt
		}
	}
	ackOlder := func(k quietAlarmKey, t time.Time) *string {
		if t.Before(newest[k]) {
			return &nowStr
		}
		return nil
	}
	for _, da := range due {
		key := da.TriggerAt.UTC().Format(time.RFC3339)
		acked := ackOlder(eventQuietKey(da), da.TriggerAt)
		if da.IsDefault {
			err = qtx.InsertQuietDefaultAlarmState(ctx, storage.InsertQuietDefaultAlarmStateParams{
				EventID: da.Event.ID, Action: da.Alarm.Action, TriggerValue: da.Alarm.TriggerValue,
				TriggerAt: key, FiredAt: &nowStr, AckedAt: acked, CalendarID: calendarID,
			})
		} else {
			err = qtx.InsertQuietAlarmState(ctx, storage.InsertQuietAlarmStateParams{
				AlarmID: da.Alarm.ID, EventID: da.Event.ID, TriggerAt: key, FiredAt: &nowStr,
				AckedAt: acked, CalendarID: calendarID,
			})
		}
		if err != nil {
			return fmt.Errorf("deliver alarm quietly: %w", err)
		}
	}
	for _, td := range dueTodos {
		if err := qtx.InsertQuietTodoAlarmState(ctx, storage.InsertQuietTodoAlarmStateParams{
			AlarmID: td.Alarm.ID, TodoID: td.Todo.ID, TriggerAt: td.TriggerAt.UTC().Format(time.RFC3339), FiredAt: &nowStr,
			AckedAt: ackOlder(quietAlarmKey{todo: true, alarmID: td.Alarm.ID}, td.TriggerAt), CalendarID: calendarID,
		}); err != nil {
			return fmt.Errorf("deliver todo alarm quietly: %w", err)
		}
	}
	fromStr := from.Format(time.RFC3339)
	if err := qtx.DeliverEventSnoozesQuietly(ctx, storage.DeliverEventSnoozesQuietlyParams{
		FiredAt: &nowStr, MutedAt: &fromStr, UnmutedAt: &nowStr, CalendarID: calendarID,
	}); err != nil {
		return fmt.Errorf("deliver snoozes quietly: %w", err)
	}
	if err := qtx.DeliverDefaultSnoozesQuietly(ctx, storage.DeliverDefaultSnoozesQuietlyParams{
		FiredAt: &nowStr, MutedAt: &fromStr, UnmutedAt: &nowStr, CalendarID: calendarID,
	}); err != nil {
		return fmt.Errorf("deliver default snoozes quietly: %w", err)
	}
	if err := qtx.DeliverTodoSnoozesQuietly(ctx, storage.DeliverTodoSnoozesQuietlyParams{
		FiredAt: &nowStr, MutedAt: &fromStr, UnmutedAt: &nowStr, CalendarID: calendarID,
	}); err != nil {
		return fmt.Errorf("deliver todo snoozes quietly: %w", err)
	}
	return tx.Commit()
}

// quietAlarmKey names one alarm for the quiet delivery. A stored event or
// todo alarm is its row. A default alarm is its spec on one event: the
// occurrences of a series share the event ID.
type quietAlarmKey struct {
	todo         bool
	alarmID      int64
	eventID      int64
	action       string
	triggerValue string
}

func eventQuietKey(da DueAlarm) quietAlarmKey {
	if da.IsDefault {
		return quietAlarmKey{eventID: da.Event.ID, action: da.Alarm.Action, triggerValue: da.Alarm.TriggerValue}
	}
	return quietAlarmKey{alarmID: da.Alarm.ID}
}
