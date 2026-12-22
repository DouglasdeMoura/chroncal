package alarm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/douglasdemoura/chroncal/internal/duration"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/recurrence"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// StaleThreshold is the maximum age of an unfired alarm before it is skipped.
const StaleThreshold = 24 * time.Hour

// ErrNotFireable reports that an alarm cannot notify. Its action can be
// sync-only, its calendar can be muted, or a default can lose eligibility.
var ErrNotFireable = errors.New("alarm cannot notify")

// baseForwardWindow is the minimum distance past `now` that the expansion
// window reaches, before configured alarm lead times are added. It covers
// the common short reminders (-PT15M, -P1D, …) without a DB scan. It also
// provides a safety margin for DST/day-arithmetic drift in the lead-time
// estimate.
const baseForwardWindow = StaleThreshold + 24*time.Hour

// maxLeadTime returns how far in the future an event/todo instance may sit and
// still have an alarm due now. It is derived from the configured trigger
// durations. triggerAt = instanceTime + offset. An alarm is due now
// (triggerAt ~= now) when instanceTime = now - offset. Only negative offsets
// ("N before") push the instance into the future. The largest such magnitude
// bounds the window. Absolute (RFC 3339) and zero/positive triggers contribute
// nothing. RELATED=END is ignored. It only ever needs a *smaller* forward
// window than START (the event end is later than its start). Treat every
// trigger as START. That is a safe over-estimate.
func maxLeadTime(triggers []string) time.Duration {
	ref := time.Now()
	var longest time.Duration
	for _, trig := range triggers {
		if duration.Validate(trig) != nil {
			continue // absolute or malformed trigger: not a relative lead time
		}
		if lead := ref.Sub(duration.Add(ref, trig)); lead > longest {
			longest = lead
		}
	}
	return longest
}

// DueAlarm represents an alarm that should fire now.
type DueAlarm struct {
	Event     event.Event
	Alarm     model.Alarm
	TriggerAt time.Time
	StateID   int64 // non-zero for re-fired snoozed alarms
	// IsDefault marks a synthesized default alarm (issue #815). It has no
	// event_alarms row: Alarm.ID is 0, and the firing state lives in
	// default_alarm_state.
	IsDefault bool
}

type Service struct {
	db     *sql.DB
	q      *storage.Queries
	events *event.Service
	todos  TodoAlarmLister
	// defaults holds the default-alarm preferences. The CLI installs them
	// through SetDefaultConfig after construction; app.New has no config
	// access at construction time.
	defaults DefaultAlarmConfig
	// afterQuietCompute runs between the computation and the transaction
	// of a quiet delivery. Only a test sets it, to write in between.
	afterQuietCompute func()
}

func NewService(db *sql.DB, q *storage.Queries, events *event.Service, todos TodoAlarmLister) *Service {
	return &Service{db: db, q: q, events: events, todos: todos}
}

// Check finds all alarms that are due at the given time.
// Returns both event alarms and todo alarms separately.
func (s *Service) Check(ctx context.Context, now time.Time) ([]DueAlarm, []TodoDueAlarm, error) {
	eventAlarms, err := s.checkEventAlarms(ctx, now)
	if err != nil {
		return nil, nil, fmt.Errorf("check event alarms: %w", err)
	}

	todoAlarms, err := s.checkTodoAlarms(ctx, now)
	if err != nil {
		return nil, nil, fmt.Errorf("check todo alarms: %w", err)
	}

	return eventAlarms, todoAlarms, nil
}

// MissedAlarm represents an alarm that was never fired because it became stale.
type MissedAlarm struct {
	EventTitle string
	AlarmID    int64
	TriggerAt  time.Time
	Age        time.Duration
}

// MissedTodoAlarm represents a todo alarm that was never fired because it became stale.
type MissedTodoAlarm struct {
	TodoSummary string
	AlarmID     int64
	TriggerAt   time.Time
	Age         time.Duration
}

// CheckMissed returns alarms from the last `lookback` that were never fired
// (no alarm_state / todo_alarm_state / default_alarm_state entry) and that
// the check does not fire anymore. That is a trigger past the stale
// threshold, or a late trigger of an event occurrence that ended
// (skipEndedCatchUp, issue #957).
func (s *Service) CheckMissed(ctx context.Context, now time.Time, lookback time.Duration) ([]MissedAlarm, []MissedTodoAlarm, []MissedDefaultAlarm, error) {
	windowStart := now.Add(-lookback)

	// Extend windowEnd by the longest alarm lead time so a still-future event
	// whose (now-stale) trigger already passed is expanded and reported missed.
	// Future triggers are filtered out downstream by collectMissedTriggers.
	eventTriggers, err := s.q.ListDistinctAlarmTriggers(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	todoTriggers, err := s.q.ListDistinctTodoAlarmTriggers(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	// The configured default triggers take part in the sizing (issue #815).
	// Without them a -P3D default on an event three days out never enters the
	// window, and "alarm missed" reports nothing.
	defaultOverrides, mute, err := loadCalendarAlarmSettings(ctx, s.q, slog.Default())
	if err != nil {
		return nil, nil, nil, err
	}
	allTriggers := append(eventTriggers, todoTriggers...)
	allTriggers = append(allTriggers, s.defaults.triggerStrings()...)
	for _, specs := range defaultOverrides {
		for _, spec := range specs {
			allTriggers = append(allTriggers, spec.TriggerValue)
		}
	}
	windowEnd := now.Add(maxLeadTime(allTriggers))

	// --- Event alarms ---
	recurSvc := recurrence.NewService(s.db, s.q)
	expanded, err := recurSvc.ListExpandedEvents(ctx, windowStart, windowEnd, recurrence.SkipCategories())
	if err != nil {
		return nil, nil, nil, err
	}

	// Batch fetch alarms for all unique parent event IDs to avoid N+1 queries.
	uniqueIDs := make([]int64, 0, len(expanded))
	seen := make(map[int64]struct{}, len(expanded))
	for _, expEvt := range expanded {
		if _, ok := seen[expEvt.ID]; !ok {
			seen[expEvt.ID] = struct{}{}
			uniqueIDs = append(uniqueIDs, expEvt.ID)
		}
	}
	alarmMap, err := s.events.ListFireableAlarmsByEventIDs(ctx, uniqueIDs)
	if err != nil {
		return nil, nil, nil, err
	}

	// The state key of an alarm is (alarm ID, trigger time), so a repeat of
	// one occurrence can share a key with a trigger of the next one. A key
	// that the check can still fire for one occurrence is not missed.
	fireable := fireableTriggerKeys(expanded, alarmMap, now)
	// Two occurrences that miss the same key give one missed alarm.
	reported := make(map[alarmTriggerKey]bool)

	var missed []MissedAlarm
	for _, expEvt := range expanded {
		for _, a := range alarmMap[expEvt.ID] {
			triggerAt, err := computeTriggerTimeForInstance(expEvt, a)
			if err != nil {
				continue
			}
			inst := occurrenceEvent(expEvt)
			ended := func(t time.Time) bool {
				if mute.blocksCheck(expEvt.CalendarID, t) {
					return true
				}
				return skipEndedCatchUp(inst, triggerAt, t, now) && !fireable[alarmTriggerKey{a.ID, t.UTC().Format(time.RFC3339)}]
			}
			s.collectMissedTriggers(ctx, triggerAt, a, now, ended, s.eventAlarmStateExists, func(t time.Time) {
				key := alarmTriggerKey{a.ID, t.UTC().Format(time.RFC3339)}
				if reported[key] || mute.hidesMissed(expEvt.CalendarID, t) {
					return // the unmute delivers a trigger of the mute quietly
				}
				reported[key] = true
				missed = append(missed, MissedAlarm{
					EventTitle: expEvt.Title,
					AlarmID:    a.ID,
					TriggerAt:  t,
					Age:        now.Sub(t),
				})
			})
		}
	}

	// --- Todo alarms ---
	var missedTodos []MissedTodoAlarm
	if s.todos != nil {
		rows, err := s.q.ListAllTodos(ctx)
		if err != nil {
			return missed, nil, nil, err
		}

		// Same override-suppression as CheckTodos: skip master instances for
		// slots that have an override row so we don't report the master's
		// trigger as missed when the override fired at a rescheduled time.
		overrideKeys := buildOverrideSuppressionKeys(rows)

		// Read the alarms of every open todo in one query, like CheckTodos
		// does (issue #586).
		openIDs := make([]int64, 0, len(rows))
		for _, row := range rows {
			if !todoIsOpen(row) {
				continue
			}
			openIDs = append(openIDs, row.ID)
		}
		todoAlarmMap, err := s.todos.ListFireableAlarmsByTodoIDs(ctx, openIDs)
		if err != nil {
			return missed, nil, nil, err
		}

		for _, row := range rows {
			if !todoIsOpen(row) {
				continue
			}
			td := todoFromRow(row)

			alarms := todoAlarmMap[td.ID]
			if len(alarms) == 0 {
				continue
			}

			from, to := timeutil.WindowFor(td.AnchorIsDateOnly(), windowStart, windowEnd)
			instances := recurrence.ExpandTodo(td, from, to)
			if isRecurringTodoMaster(td) {
				if suppressed := overrideKeys[td.UID]; len(suppressed) > 0 {
					kept := instances[:0]
					for _, inst := range instances {
						if _, ok := suppressed[inst.InstanceTime.UTC().Format(time.RFC3339)]; !ok {
							kept = append(kept, inst)
						}
					}
					instances = kept
				}
			}
			for _, inst := range instances {
				for _, a := range alarms {
					triggerAt, err := computeTodoTriggerTimeForInstance(inst, a)
					if err != nil {
						continue
					}
					blocked := func(t time.Time) bool { return mute.blocksCheck(td.CalendarID, t) }
					s.collectMissedTriggers(ctx, triggerAt, a, now, blocked, s.todoAlarmStateExists, func(t time.Time) {
						if mute.hidesMissed(td.CalendarID, t) {
							return // the unmute delivers a trigger of the mute quietly
						}
						missedTodos = append(missedTodos, MissedTodoAlarm{
							TodoSummary: td.Summary,
							AlarmID:     a.ID,
							TriggerAt:   t,
							Age:         now.Sub(t),
						})
					})
				}
			}
		}
	}

	// --- Default alarms ---
	missedDefaults, err := s.checkMissedDefaultAlarms(ctx, expanded, alarmMap, now, defaultOverrides, mute)
	if err != nil {
		return nil, nil, nil, err
	}

	return missed, missedTodos, missedDefaults, nil
}

// alarmTriggerKey is the state key of a stored alarm trigger.
type alarmTriggerKey struct {
	alarmID   int64
	triggerAt string
}

// fireableTriggerKeys returns the state keys of the stored alarm triggers
// that the check can still fire at now: due, not stale, and not skipped by
// skipEndedCatchUp on their occurrence.
func fireableTriggerKeys(expanded []recurrence.ExpandedEvent, alarmMap map[int64][]model.Alarm, now time.Time) map[alarmTriggerKey]bool {
	keys := make(map[alarmTriggerKey]bool)
	for _, expEvt := range expanded {
		inst := occurrenceEvent(expEvt)
		for _, a := range alarmMap[expEvt.ID] {
			triggerAt, err := computeTriggerTimeForInstance(expEvt, a)
			if err != nil {
				continue
			}
			for _, t := range buildRepeatTriggers(triggerAt, a.Repeat, a.Duration) {
				if t.After(now) || now.Sub(t) > StaleThreshold || skipEndedCatchUp(inst, triggerAt, t, now) {
					continue
				}
				keys[alarmTriggerKey{a.ID, t.UTC().Format(time.RFC3339)}] = true
			}
		}
	}
	return keys
}

// collectMissedTriggers walks every repeat trigger of an alarm whose initial
// firing is triggerAt. It calls record(t) for each past trigger that has no
// state row per stateExists, when one of these conditions is true:
//
//   - The trigger is stale (past StaleThreshold).
//   - ended(t) is true. The check cannot fire such a trigger now: its
//     occurrence ended (skipEndedCatchUp), or the calendar mute blocks it
//     (calendarMute.blocksCheck). A nil ended applies the stale rule only.
//
// stateExists reports whether a state row exists for the (alarm, triggerKey)
// pair. A real DB error there counts as "skip", not as a false miss.
func (s *Service) collectMissedTriggers(
	ctx context.Context,
	triggerAt time.Time,
	a model.Alarm,
	now time.Time,
	ended func(t time.Time) bool,
	stateExists func(ctx context.Context, alarmID int64, triggerKey string) (bool, error),
	record func(t time.Time),
) {
	for _, t := range buildRepeatTriggers(triggerAt, a.Repeat, a.Duration) {
		if t.After(now) {
			continue // not due yet
		}
		if now.Sub(t) <= StaleThreshold && (ended == nil || !ended(t)) {
			continue // the check can still fire it
		}
		triggerKey := t.UTC().Format(time.RFC3339)
		exists, err := stateExists(ctx, a.ID, triggerKey)
		if err != nil || exists {
			continue // already fired/acknowledged, or DB error: skip
		}
		record(t)
	}
}

// eventAlarmStateExists reports whether an alarm_state row exists for the
// given event alarm and trigger key.
func (s *Service) eventAlarmStateExists(ctx context.Context, alarmID int64, triggerKey string) (bool, error) {
	_, err := s.q.GetAlarmState(ctx, storage.GetAlarmStateParams{
		AlarmID:   alarmID,
		TriggerAt: triggerKey,
	})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

// todoAlarmStateExists reports whether a todo_alarm_state row exists for the
// given todo alarm and trigger key.
func (s *Service) todoAlarmStateExists(ctx context.Context, alarmID int64, triggerKey string) (bool, error) {
	_, err := s.q.GetTodoAlarmState(ctx, storage.GetTodoAlarmStateParams{
		AlarmID:   alarmID,
		TriggerAt: triggerKey,
	})
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

// checkEventAlarms finds due event alarms
func (s *Service) checkEventAlarms(ctx context.Context, now time.Time) ([]DueAlarm, error) {
	return s.dueEventAlarms(ctx, now, checkScopeAt(now))
}

// dueEventAlarms finds the event alarms in scope that are due at now and
// have no state row. The check loop and the quiet delivery of an unmute
// share it. Only the check loop reads the expired snoozes: the unmute
// handles the snoozes of its calendar in SQL.
func (s *Service) dueEventAlarms(ctx context.Context, now time.Time, scope checkScope) ([]DueAlarm, error) {
	// Size the forward window so events whose alarm lead time exceeds the base
	// window (e.g. -P1W on an event 7 days out) are still expanded and fire.
	// The default-alarm triggers participate in the sizing: a stored trigger
	// may be short while a config default or a per-calendar override is long.
	triggers, err := s.q.ListDistinctAlarmTriggers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list alarm triggers: %w", err)
	}
	calendarDefaults, mute, err := loadCalendarAlarmSettings(ctx, s.q, scope.log)
	if err != nil {
		return nil, err
	}
	mute = mute.forScope(scope)
	allTriggers := triggers
	allTriggers = append(allTriggers, s.defaults.triggerStrings()...)
	for _, specs := range calendarDefaults {
		for _, spec := range specs {
			allTriggers = append(allTriggers, spec.TriggerValue)
		}
	}
	forward := baseForwardWindow + maxLeadTime(allTriggers)
	windowStart := scope.since.Add(-24 * time.Hour)
	windowEnd := now.Add(forward)

	recurSvc := recurrence.NewService(s.db, s.q)
	expandedEvents, err := recurSvc.ListExpandedEvents(ctx, windowStart, windowEnd, recurrence.SkipCategories())
	if err != nil {
		return nil, fmt.Errorf("list expanded events: %w", err)
	}

	// Batch fetch alarms for all unique parent event IDs to avoid N+1 queries.
	// For recurring events, multiple expanded instances share the same parent event ID.
	uniqueParentIDs := make([]int64, 0, len(expandedEvents))
	seenIDs := make(map[int64]struct{}, len(expandedEvents))
	for _, expEvt := range expandedEvents {
		if _, seen := seenIDs[expEvt.ID]; !seen {
			seenIDs[expEvt.ID] = struct{}{}
			uniqueParentIDs = append(uniqueParentIDs, expEvt.ID)
		}
	}
	alarmMap, err := s.events.ListFireableAlarmsByEventIDs(ctx, uniqueParentIDs)
	if err != nil {
		return nil, fmt.Errorf("fetch alarms: %w", err)
	}

	var due []DueAlarm

	for _, expEvt := range expandedEvents {
		if !scope.covers(expEvt.CalendarID) || mute.muted[expEvt.CalendarID] {
			continue // the claim refuses a muted calendar anyway
		}
		alarms := alarmMap[expEvt.ID] // nil if no alarms for this event

		for _, a := range alarms {
			triggerAt, err := computeTriggerTimeForInstance(expEvt, a)
			if err != nil {
				continue
			}

			triggers := buildRepeatTriggers(triggerAt, a.Repeat, a.Duration)

			instanceEvent := occurrenceEvent(expEvt)

			for _, t := range triggers {
				if t.After(now) {
					continue
				}
				ended := skipEndedCatchUp(instanceEvent, triggerAt, t, now)
				if ended && !scope.quiet {
					continue // CheckMissed reports it
				}
				if t.Before(scope.since) {
					scope.log.Debug("skipping stale alarm",
						"alarm_id", a.ID,
						"event", instanceEvent.Title,
						"trigger_at", t.UTC().Format(time.RFC3339),
						"age", now.Sub(t).Round(time.Minute).String(),
					)
					continue
				}

				triggerKey := t.UTC().Format(time.RFC3339)
				_, err = s.q.GetAlarmState(ctx, storage.GetAlarmStateParams{
					AlarmID:   a.ID,
					TriggerAt: triggerKey,
				})
				if err == nil {
					continue // already fired/acknowledged
				}
				if !errors.Is(err, sql.ErrNoRows) {
					// Transient DB error (e.g. SQLITE_BUSY): we can't tell
					// whether this alarm already fired, so abort rather than
					// risk re-firing it. Propagate to the caller.
					return nil, fmt.Errorf("get alarm state: %w", err)
				}

				due = append(due, DueAlarm{
					Event:     instanceEvent,
					Alarm:     a,
					TriggerAt: t,
				})
			}
		}
	}

	// 2. Snoozed alarms whose snooze-until time has expired. The quiet
	// delivery of an unmute handles the snoozes of its calendar in SQL.
	if scope.calendarID == 0 {
		snoozed, err := s.ListExpiredSnoozed(ctx, now)
		if err != nil {
			return nil, fmt.Errorf("list expired snoozed alarms: %w", err)
		}
		due = append(due, snoozed...)
	}

	// 3. Default alarms synthesized at check time for events without
	// alarms (issue #815), plus their expired snoozes.
	defaultDue, err := s.checkDefaultEventAlarms(ctx, expandedEvents, alarmMap, now, calendarDefaults, mute, scope)
	if err != nil {
		return nil, err
	}
	due = append(due, defaultDue...)

	if scope.calendarID == 0 {
		snoozedDefaults, err := s.listExpiredSnoozedDefaults(ctx, now, calendarDefaults)
		if err != nil {
			return nil, fmt.Errorf("list expired snoozed default alarms: %w", err)
		}
		due = append(due, snoozedDefaults...)
	}

	return due, nil
}

// checkTodoAlarms finds due todo alarms using TodoService
func (s *Service) checkTodoAlarms(ctx context.Context, now time.Time) ([]TodoDueAlarm, error) {
	if s.todos == nil {
		return nil, nil
	}

	todoSvc := NewTodoService(s.db, s.q, s.todos)
	return todoSvc.CheckTodos(ctx, now)
}

// EndedCatchUpGrace is the lateness at which a due trigger becomes a
// catch-up trigger. A check that runs within this time of a trigger fires the
// trigger, also when the occurrence ended a moment before. A cron job or a
// daemon that runs every few minutes then loses no alarm of a short event.
const EndedCatchUpGrace = 15 * time.Minute

// skipEndedCatchUp holds the ended-occurrence rule of issue #957. The check
// does not fire a late trigger t of an occurrence that ended, and the missed
// report lists it. The rule needs all of these facts:
//
//   - inst has a positive span. An occurrence with no span has no end to pass.
//   - The local end of inst (inst.LocalEnd) is at or before now.
//   - first, the first trigger of the alarm, is before the end. An alarm that
//     starts at or after the end tells about the end, so it keeps its trigger.
//   - t is more than EndedCatchUpGrace before now.
//
// The rule uses first for every repeat of the alarm, so a repeat after the
// end of a START alarm does not fire on a catch-up. The stored alarms, the
// default alarms, and the expired snoozes of both use this one helper. inst
// is the event of the occurrence, with StartTime and EndTime of the
// occurrence (occurrenceEvent).
func skipEndedCatchUp(inst event.Event, first, t, now time.Time) bool {
	if inst.Span() <= 0 {
		return false
	}
	end := inst.LocalEnd()
	return !end.After(now) && first.Before(end) && now.Sub(t) > EndedCatchUpGrace
}

// occurrenceEvent returns the event of an expanded occurrence, with its start
// and end set to the occurrence. A notification, a state row, and the
// ended-occurrence rule use it.
func occurrenceEvent(expEvt recurrence.ExpandedEvent) event.Event {
	inst := expEvt.Event
	inst.StartTime = expEvt.InstanceTime
	inst.EndTime = expEvt.InstanceTime.Add(expEvt.Span())
	return inst
}

// computeTriggerTimeForInstance calculates trigger time for a specific event instance
func computeTriggerTimeForInstance(expEvt recurrence.ExpandedEvent, alarm model.Alarm) (time.Time, error) {
	trigger := alarm.TriggerValue
	if trigger == "" {
		return time.Time{}, fmt.Errorf("empty trigger value")
	}

	// Duration triggers: anchor-relative (RELATED=START or END).
	if duration.Validate(trigger) == nil {
		anchor := expEvt.InstanceTime
		if alarm.Related == "END" {
			anchor = expEvt.InstanceTime.Add(expEvt.Span())
		}
		return relativeTrigger(anchor, trigger, expEvt.AllDay, expEvt.Timezone), nil
	}

	return model.ParseAbsoluteTime(trigger, expEvt.Timezone)
}

// relativeTrigger adds a relative trigger to its anchor. The event and the
// todo alarm paths share it.
//
// A date-only anchor is a floating date (RFC 5545 section 3.3.4). Its day
// starts at local midnight, so the trigger counts from there in every time
// zone, as other clients do (issue #875). Any other anchor moves to its
// named timezone tz first, so that day-level arithmetic (P1D, P1W) handles
// DST transitions correctly.
func relativeTrigger(anchor time.Time, trigger string, dateOnly bool, tz string) time.Time {
	if dateOnly {
		return duration.Add(timeutil.FloatingLocal(anchor), trigger)
	}
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			anchor = anchor.In(loc)
		}
	}
	return duration.Add(anchor, trigger)
}

// resolveStateEvent returns the event whose start/end times correspond to the
// specific occurrence an alarm_state fired for.
//
// alarm_state stores the master row's event_id (whose StartTime/EndTime are the
// first occurrence) plus the instance's trigger_at. For a recurring series the
// master times are wrong for any occurrence past the first. We re-expand the
// series and pick the instance whose computed trigger (repeats included) equals
// the stored trigger_at. Non-recurring events, and any case where no instance
// matches, fall back to the stored master event.
func (s *Service) resolveStateEvent(ctx context.Context, st storage.AlarmState) (event.Event, error) {
	master, err := s.events.Get(ctx, st.EventID)
	if err != nil {
		return event.Event{}, err
	}
	if master.RecurrenceRule == "" {
		return master, nil
	}

	// Find the alarm definition that fired so we can replay its trigger
	// math. Every lookup failure falls back to the master event: a missing
	// definition or an unreadable trigger must not break the pending list.
	matched, triggerAt, found := s.alarmDefinitionForState(ctx, master, st.AlarmID, st.TriggerAt)
	if !found {
		return master, nil
	}
	return s.resolveInstanceForTrigger(ctx, master, matched, triggerAt), nil
}

// alarmDefinitionForState finds the stored alarm definition an alarm_state
// row fired for, and parses its stored trigger time. ok=false covers a
// failed alarm read, a removed definition, and an unreadable trigger_at.
func (s *Service) alarmDefinitionForState(ctx context.Context, master event.Event, alarmID int64, triggerAtStr string) (model.Alarm, time.Time, bool) {
	alarms, err := s.events.ListAlarms(ctx, master.ID)
	if err != nil {
		return model.Alarm{}, time.Time{}, false
	}
	for _, a := range alarms {
		if a.ID != alarmID {
			continue
		}
		triggerAt, parseErr := time.Parse(time.RFC3339, triggerAtStr)
		if parseErr != nil {
			return model.Alarm{}, time.Time{}, false
		}
		return a, triggerAt, true
	}
	return model.Alarm{}, time.Time{}, false
}

// resolveInstanceForTrigger re-expands the series of master and returns the
// occurrence whose computed trigger (repeats included) equals triggerAt. It
// returns master when no instance matches. a carries the trigger definition
// to replay.
func (s *Service) resolveInstanceForTrigger(ctx context.Context, master event.Event, a model.Alarm, triggerAt time.Time) event.Event {
	if inst, _, matches := s.findOccurrenceForTrigger(ctx, master, a, triggerAt); matches > 0 {
		return inst
	}
	return master
}

// findOccurrenceForTrigger re-expands the series of master and finds the
// occurrences whose computed trigger (repeats included) equals triggerAt. It
// returns the first such occurrence, the first trigger of the alarm on it,
// and the number of occurrences that give triggerAt. A repeat of one
// occurrence can give the first trigger of the next one, so a count above
// one means that the occurrence is ambiguous.
func (s *Service) findOccurrenceForTrigger(ctx context.Context, master event.Event, a model.Alarm, triggerAt time.Time) (event.Event, time.Time, int) {
	// Bound the expansion window to comfortably contain the instance: the
	// trigger sits at most |offset| (+ the event span, for RELATED=END alarms)
	// away from the occurrence it belongs to.
	radius := triggerSearchRadius(a, master.Span(), triggerAt)
	recurSvc := recurrence.NewService(s.db, s.q)
	expanded, expandErr := recurSvc.ListExpandedEvents(ctx, triggerAt.Add(-radius), triggerAt.Add(radius), recurrence.SkipCategories())
	if expandErr != nil {
		return event.Event{}, time.Time{}, 0
	}
	var (
		found   event.Event
		first   time.Time
		matches int
	)
	for _, expEvt := range expanded {
		if expEvt.ID != master.ID {
			continue
		}
		base, err := computeTriggerTimeForInstance(expEvt, a)
		if err != nil {
			continue
		}
		for _, t := range buildRepeatTriggers(base, a.Repeat, a.Duration) {
			if t.Equal(triggerAt) {
				if matches == 0 {
					found, first = occurrenceEvent(expEvt), base
				}
				matches++
				break
			}
		}
	}
	return found, first, matches
}

// snoozedOccurrence returns the occurrence that a state row fired for, and
// the first trigger of alarm a on it. storedTrigger is the trigger_at of the
// row, which can be the time of a repeat. known is false when the occurrence
// is not known: an unreadable trigger_at, an unreadable trigger, or no
// occurrence or two occurrences of a series that give the stored trigger.
// inst is then master.
func (s *Service) snoozedOccurrence(ctx context.Context, master event.Event, a model.Alarm, storedTrigger string) (inst event.Event, first time.Time, known bool) {
	if master.RecurrenceRule == "" {
		first, err := computeTriggerTime(master, a)
		return master, first, err == nil
	}
	triggerAt, err := time.Parse(time.RFC3339, storedTrigger)
	if err != nil {
		return master, time.Time{}, false
	}
	if inst, first, matches := s.findOccurrenceForTrigger(ctx, master, a, triggerAt); matches == 1 {
		return inst, first, true
	}
	return master, time.Time{}, false
}

// snoozeEndedCatchUp applies skipEndedCatchUp to an expired snooze of the
// occurrence inst. The late trigger is the snooze-until time. A snooze of an
// occurrence that is not known (snoozedOccurrence) stays: the end of the
// master is not the end of the occurrence.
func snoozeEndedCatchUp(inst event.Event, first time.Time, known bool, snoozedTo, now time.Time) bool {
	return known && skipEndedCatchUp(inst, first, snoozedTo, now)
}

// triggerSearchRadius returns a window half-width around a stored trigger_at
// guaranteed to contain the occurrence the alarm fired for. It accounts for the
// alarm's lead time, the event span (RELATED=END alarms anchor on the end), the
// reach of its repeats, and always leaves StaleThreshold+24h of slack. The
// reach of the repeats lets findOccurrenceForTrigger see every occurrence
// whose repeat gives the stored trigger.
func triggerSearchRadius(a model.Alarm, span time.Duration, ref time.Time) time.Duration {
	radius := StaleThreshold + 24*time.Hour
	if span > 0 {
		radius += span
	}
	if duration.Validate(a.TriggerValue) == nil {
		offset := duration.Add(ref, a.TriggerValue).Sub(ref)
		if offset < 0 {
			offset = -offset
		}
		radius += offset
	}
	if reps := buildRepeatTriggers(ref, a.Repeat, a.Duration); len(reps) > 1 {
		radius += reps[len(reps)-1].Sub(ref)
	}
	return radius
}

// ListExpiredSnoozed returns snoozed alarms whose snooze-until time is at or
// before now. The caller should re-fire and mark them via MarkRefired. It
// does not return a late snooze of an occurrence that ended
// (skipEndedCatchUp).
func (s *Service) ListExpiredSnoozed(ctx context.Context, now time.Time) ([]DueAlarm, error) {
	nowStr := now.UTC().Format(time.RFC3339)
	states, err := s.q.ListExpiredSnoozedAlarmStates(ctx, &nowStr)
	if err != nil {
		return nil, err
	}

	var due []DueAlarm
	for _, st := range states {
		master, err := s.events.Get(ctx, st.EventID)
		if err != nil {
			continue // event may have been deleted
		}
		alarms, err := s.events.ListAlarms(ctx, master.ID)
		if err != nil {
			continue
		}
		var matched model.Alarm
		for _, a := range alarms {
			if a.ID == st.AlarmID {
				matched = a
				break
			}
		}
		if matched.ID == 0 {
			continue // alarm definition was removed
		}
		// ListExpiredSnoozedAlarmStates joins event_alarms and filters
		// on the current action, so a snoozed alarm a pull rewrote to a
		// sync-only action never reaches here. Keep that filter: this
		// loop does not test the action itself.

		evt, first, known := s.snoozedOccurrence(ctx, master, matched, st.TriggerAt)
		triggerAt, _ := time.Parse(time.RFC3339, storage.NullableToString(st.SnoozedTo))
		if snoozeEndedCatchUp(evt, first, known, triggerAt, now) {
			continue // the row stays pending, and the user can dismiss it
		}

		due = append(due, DueAlarm{
			Event:     evt,
			Alarm:     matched,
			TriggerAt: triggerAt,
			StateID:   st.ID,
		})
	}
	return due, nil
}

// MarkFired records that an alarm has been fired and returns the new state ID.
// It returns ErrNotFireable when the action is sync-only or the calendar is
// muted (SetCalendarMuted).
// The insert checks both conditions in the same statement.
// A default alarm (DueAlarm.IsDefault) has no event_alarms row; its claim is
// the INSERT into default_alarm_state, guarded by the
// (event_id, trigger_value, trigger_at) UNIQUE index.
func (s *Service) MarkFired(ctx context.Context, da DueAlarm) (int64, error) {
	if da.IsDefault {
		now := time.Now().UTC().Format(time.RFC3339)
		st, err := s.q.CreateDefaultAlarmState(ctx, storage.CreateDefaultAlarmStateParams{
			AlarmEventID:      da.Event.ID,
			AlarmAction:       da.Alarm.Action,
			AlarmTriggerValue: da.Alarm.TriggerValue,
			AlarmTriggerAt:    da.TriggerAt.UTC().Format(time.RFC3339),
			AlarmFiredAt:      &now,
		})
		if errors.Is(err, sql.ErrNoRows) {
			// The event gained an alarm, or the calendar mute silences it.
			return 0, ErrNotFireable
		}
		if err != nil {
			return 0, err
		}
		return st.ID, nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	st, err := s.q.CreateAlarmState(ctx, storage.CreateAlarmStateParams{
		AlarmID:   da.Alarm.ID,
		EventID:   da.Event.ID,
		TriggerAt: da.TriggerAt.UTC().Format(time.RFC3339),
		FiredAt:   &now,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFireable
	}
	if err != nil {
		return 0, err
	}
	return st.ID, nil
}

// MarkTodoFired records that a todo alarm has been fired and returns the new state ID.
func (s *Service) MarkTodoFired(ctx context.Context, tda TodoDueAlarm) (int64, error) {
	todoSvc := NewTodoService(s.db, s.q, s.todos)
	return todoSvc.MarkTodoAlarmFired(ctx, tda.Alarm.ID, tda.Todo.ID, tda.TriggerAt)
}

// MarkTodoRefired re-fires a snoozed todo alarm. It clears the snooze. The
// UPDATE is gated on snoozed_to IS NOT NULL so it acts as an atomic claim.
// When two checkers overlap, both observe the expired-snoozed row. Only
// the UPDATE that clears snoozed_to first affects a row. claimed reports
// whether this caller won the claim. A false claimed means another checker
// already re-fired the alarm. This caller must not dispatch a duplicate.
func (s *Service) MarkTodoRefired(ctx context.Context, stateID int64) (claimed bool, err error) {
	now := time.Now().UTC().Format(time.RFC3339)
	rows, err := s.q.RefireTodoAlarmState(ctx, storage.RefireTodoAlarmStateParams{
		FiredAt: &now,
		ID:      stateID,
	})
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

// Dismiss acknowledges a fired alarm so it will not show as pending.
// Returns an error if the state ID does not exist or is already dismissed.
func (s *Service) Dismiss(ctx context.Context, stateID int64) error {
	st, err := s.q.GetAlarmStateByID(ctx, stateID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("alarm state %d not found", stateID)
	}
	if err != nil {
		return fmt.Errorf("get alarm state %d: %w", stateID, err)
	}
	if st.AckedAt != nil {
		return fmt.Errorf("alarm state %d already dismissed", stateID)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return s.q.AcknowledgeAlarmState(ctx, storage.AcknowledgeAlarmStateParams{
		AckedAt: &now,
		ID:      stateID,
	})
}

// MarkRefired updates a snoozed alarm's fired_at and clears snoozed_to. The
// UPDATE is gated on snoozed_to IS NOT NULL so it acts as an atomic claim.
// When two checkers overlap, both observe the expired-snoozed row. Only
// the UPDATE that clears snoozed_to first affects a row. claimed reports
// whether this caller won the claim. A false claimed means another checker
// already re-fired the alarm. This caller must not dispatch a duplicate.
func (s *Service) MarkRefired(ctx context.Context, stateID int64) (claimed bool, err error) {
	now := time.Now().UTC().Format(time.RFC3339)
	rows, err := s.q.RefireAlarmState(ctx, storage.RefireAlarmStateParams{
		FiredAt: &now,
		ID:      stateID,
	})
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

// SnoozeResult describes what happened when a snooze time was computed.
type SnoozeResult struct {
	Until      time.Time
	Capped     bool // true if the snooze was capped at event end
	PastStart  bool // true if the snooze fires after event start
	EventStart time.Time
	EventEnd   time.Time
}

// ComputeSnooze calculates the snooze-until time, capped at event end.
// It returns metadata about the computation so the CLI can display warnings.
func (s *Service) ComputeSnooze(ctx context.Context, stateID int64, dur time.Duration, now time.Time) (SnoozeResult, error) {
	if dur <= 0 {
		return SnoozeResult{}, fmt.Errorf("snooze duration must be positive")
	}

	st, err := s.q.GetAlarmStateByID(ctx, stateID)
	if errors.Is(err, sql.ErrNoRows) {
		return SnoozeResult{}, fmt.Errorf("alarm state %d not found (use 'chroncal alarm list' to see pending alarms)", stateID)
	}
	if err != nil {
		return SnoozeResult{}, fmt.Errorf("get alarm state %d: %w", stateID, err)
	}
	if st.AckedAt != nil {
		return SnoozeResult{}, fmt.Errorf("alarm state %d is already dismissed", stateID)
	}

	evt, err := s.resolveStateEvent(ctx, st)
	if err != nil {
		return SnoozeResult{}, fmt.Errorf("get event %d: %w", st.EventID, err)
	}

	return computeSnoozeResult(evt, dur, now)
}

// computeSnoozeResult bounds a snooze of dur from now by the event
// timeline: the snooze never fires past the event end, and the result
// reports when it fires after the event start. ComputeSnooze and
// ComputeDefaultSnooze share it.
func computeSnoozeResult(evt event.Event, dur time.Duration, now time.Time) (SnoozeResult, error) {
	if dur <= 0 {
		return SnoozeResult{}, fmt.Errorf("snooze duration must be positive")
	}

	// An all-day event starts and ends at local midnight of its dates.
	start, end := evt.LocalStart(), evt.LocalEnd()

	// Reject if the event has already ended.
	if !end.IsZero() && end.Before(now) {
		return SnoozeResult{}, fmt.Errorf("event %q has already ended", evt.Title)
	}

	until := now.Add(dur)

	res := SnoozeResult{
		Until:      until,
		EventStart: start,
		EventEnd:   end,
	}

	// Cap at event end — no point snoozing past when the event is over.
	// Skip capping for all-day events with zero EndTime.
	if !end.IsZero() && until.After(end) {
		res.Until = end
		res.Capped = true
	}

	// Note if the snooze fires after the event has started.
	if res.Until.After(start) {
		res.PastStart = true
	}

	return res, nil
}

// SnoozeUntilStart snoozes an alarm to fire at the event's start time.
func (s *Service) SnoozeUntilStart(ctx context.Context, stateID int64, now time.Time) (SnoozeResult, error) {
	st, err := s.q.GetAlarmStateByID(ctx, stateID)
	if errors.Is(err, sql.ErrNoRows) {
		return SnoozeResult{}, fmt.Errorf("alarm state %d not found (use 'chroncal alarm list' to see pending alarms)", stateID)
	}
	if err != nil {
		return SnoozeResult{}, fmt.Errorf("get alarm state %d: %w", stateID, err)
	}
	if st.AckedAt != nil {
		return SnoozeResult{}, fmt.Errorf("alarm state %d is already dismissed", stateID)
	}

	evt, err := s.resolveStateEvent(ctx, st)
	if err != nil {
		return SnoozeResult{}, fmt.Errorf("get event %d: %w", st.EventID, err)
	}

	// An all-day event starts at local midnight of its date.
	start, end := evt.LocalStart(), evt.LocalEnd()
	if now.After(start) {
		return SnoozeResult{}, fmt.Errorf("event %q has already started", evt.Title)
	}

	res := SnoozeResult{
		Until:      start,
		EventStart: start,
		EventEnd:   end,
	}
	return res, nil
}

// Snooze reschedules a fired alarm to fire again at the given time.
func (s *Service) Snooze(ctx context.Context, stateID int64, until time.Time) error {
	snoozeStr := until.UTC().Format(time.RFC3339)
	return s.q.SnoozeAlarmState(ctx, storage.SnoozeAlarmStateParams{
		SnoozedTo: &snoozeStr,
		ID:        stateID,
	})
}

// ListPending returns all fired alarms that are not acknowledged.
// ListPendingAlarmStates joins event_alarms and filters on the current
// action, so an alarm a pull rewrote to a sync-only action drops out.
// The state row itself stays, so the entry returns when a later pull
// restores a fireable action. Keep the filter in the query.
func (s *Service) ListPending(ctx context.Context) ([]storage.AlarmState, error) {
	return s.q.ListPendingAlarmStates(ctx)
}

// ListPendingTodoAlarms returns all fired todo alarms that are not
// acknowledged. ListPendingTodoAlarmStates carries the same action
// filter as ListPending.
func (s *Service) ListPendingTodoAlarms(ctx context.Context) ([]storage.TodoAlarmState, error) {
	return s.q.ListPendingTodoAlarmStates(ctx)
}

// DismissTodoAlarm acknowledges a fired todo alarm so it will not show as pending.
func (s *Service) DismissTodoAlarm(ctx context.Context, stateID int64) error {
	st, err := s.q.GetTodoAlarmStateByID(ctx, stateID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("todo alarm state %d not found", stateID)
	}
	if err != nil {
		return fmt.Errorf("get todo alarm state %d: %w", stateID, err)
	}
	if st.AckedAt != nil {
		return fmt.Errorf("todo alarm state %d already dismissed", stateID)
	}
	todoSvc := NewTodoService(s.db, s.q, s.todos)
	return todoSvc.DismissTodoAlarm(ctx, stateID)
}

// SnoozeTodoAlarm reschedules a fired todo alarm to fire again at the given time.
func (s *Service) SnoozeTodoAlarm(ctx context.Context, stateID int64, until time.Time) error {
	st, err := s.q.GetTodoAlarmStateByID(ctx, stateID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("todo alarm state %d not found", stateID)
	}
	if err != nil {
		return fmt.Errorf("get todo alarm state %d: %w", stateID, err)
	}
	if st.AckedAt != nil {
		return fmt.Errorf("todo alarm state %d is already dismissed", stateID)
	}
	todoSvc := NewTodoService(s.db, s.q, s.todos)
	return todoSvc.SnoozeTodoAlarm(ctx, stateID, until)
}

// computeTriggerTime calculates the absolute trigger time for an alarm on an event.
// It's a convenience wrapper used in tests; production code uses computeTriggerTimeForInstance.
func computeTriggerTime(evt event.Event, a model.Alarm) (time.Time, error) {
	return computeTriggerTimeForInstance(recurrence.ExpandedEvent{
		Event:        evt,
		InstanceTime: evt.StartTime,
	}, a)
}

// buildRepeatTriggers returns a list of trigger times for a repeat alarm.
// The result includes the initial trigger time plus additional firings
// at the specified duration interval, up to the repeat count. The count is
// clamped to model.MaxAlarmRepeat as defense in depth. Rows written before
// the cap existed (or by other tools) must not blow up the check loop.
// The ValidAlarmDuration guard covers legacy rows with a negative or zero
// interval: those must not walk the repeat firings backwards or stall.
func buildRepeatTriggers(triggerAt time.Time, repeat int, durStr string) []time.Time {
	triggers := []time.Time{triggerAt}
	if repeat <= 0 || !model.ValidAlarmDuration(durStr) {
		return triggers
	}
	repeat = min(repeat, model.MaxAlarmRepeat)
	for i := 1; i <= repeat; i++ {
		triggerAt = duration.Add(triggerAt, durStr)
		if triggerAt.IsZero() || triggerAt.Equal(triggers[len(triggers)-1]) {
			break
		}
		triggers = append(triggers, triggerAt)
	}
	return triggers
}
