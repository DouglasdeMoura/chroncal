package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/alarm"
	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/notify"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// alarmStateKind tells which table a state ID refers to. The alarm list
// shows the prefix form ("3", "t3", "d3"); dismiss and snooze take it back.
type alarmStateKind int

const (
	stateEvent   alarmStateKind = iota // event_alarms-backed alarm_state row
	stateTodo                          // todo_alarm_state row, "t" prefix
	stateDefault                       // default_alarm_state row (issue #815), "d" prefix
)

// parseStateID parses a state ID string that may be prefixed with "t" for
// todo alarms or "d" for default (virtual) alarms. It returns the numeric
// ID and the state kind.
func parseStateID(s string) (int64, alarmStateKind, error) {
	if strings.HasPrefix(s, "t") || strings.HasPrefix(s, "T") {
		id, err := strconv.ParseInt(s[1:], 10, 64)
		if err != nil {
			return 0, stateTodo, fmt.Errorf("invalid todo state ID %q", s)
		}
		return id, stateTodo, nil
	}
	if strings.HasPrefix(s, "d") || strings.HasPrefix(s, "D") {
		id, err := strconv.ParseInt(s[1:], 10, 64)
		if err != nil {
			return 0, stateDefault, fmt.Errorf("invalid default alarm state ID %q", s)
		}
		return id, stateDefault, nil
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, stateEvent, fmt.Errorf("invalid state ID %q (use 't<N>' for todo alarms)", s)
	}
	return id, stateEvent, nil
}

// fireAlarmFn is the notification dispatcher used by the mark-and-fire
// helpers. It is a package var so tests can observe whether a notification
// was actually dispatched. The duplicate-claim regression hinges on no
// call when a competing checker already claimed the alarm.
var fireAlarmFn = fireAlarm

// fireAlarm dispatches the notification for a due alarm.
// EMAIL and AUDIO fall back to DISPLAY on failure.
//
// RFC 5545 REPEAT and DURATION on VALARM specify additional
// post-trigger notifications. The alarm check loop generates separate
// trigger times for each repeat, each tracked independently via alarm state.
func fireAlarm(da alarm.DueAlarm, policy alarmExecutionPolicy) error {
	switch da.Alarm.Action {
	case "AUDIO":
		if err := notify.Audio(da, policy.notifyPolicy()); err != nil {
			return notify.Display(da)
		}
		return nil
	case "EMAIL":
		if err := notify.Email(da, cfg.SMTP, policy.notifyPolicy()); err != nil {
			return notify.Display(da)
		}
		return nil
	}
	// DISPLAY, and the fallback: a fireable action with no dispatch arm
	// still shows a notification. A sync-only action cannot reach this
	// function — the mark helpers refuse it before the claim.
	return notify.Display(da)
}

// isAlarmAlreadyClaimed reports whether err is the SQLite UNIQUE-constraint
// violation on the (alarm_id, trigger_at) index. That index lets MarkFired
// act as an atomic claim. When two checkers overlap, both observe "no state"
// and both try to insert. Only one INSERT wins. The loser gets this
// error. It is a benign race, not a database fault. Callers skip the fire.
// They do not count it against the daemon's failure breaker.
func isAlarmAlreadyClaimed(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// fireResult reports the outcome of a mark-and-fire attempt. The three
// outcomes are mutually distinguishable. Callers then never record a false
// "fired" entry:
//
//   - Fired == true: the alarm was claimed and the notification dispatched
//     (FireErr may still report a delivery failure). StateID is the claimed row.
//   - Fired == false, MarkErr == nil: the claim was lost to a concurrent
//     checker (benign UNIQUE-constraint race). Nothing was dispatched.
//     Callers must emit no record for it.
//   - MarkErr != nil: a genuine mark failure. The daemon's failure breaker
//     counts it. The alarm re-fires next tick.
type fireResult struct {
	StateID int64
	Fired   bool
	MarkErr error
	FireErr error
}

// dueClaim carries the per-domain pieces of a mark-and-fire attempt. The
// event and todo paths differ only in their mark calls, display name, and
// unified view; the claim protocol is identical.
type dueClaim struct {
	// stateID is 0 for a fresh fire, or the snoozed state to re-fire.
	stateID int64
	// markRefire claims an expired-snoozed refire. claimed == false means
	// another checker won.
	markRefire func(ctx context.Context, stateID int64) (bool, error)
	// markFired claims a fresh fire. It returns the new state row id.
	markFired func(ctx context.Context) (int64, error)
	// summary is the display name for error lines. It arrives sanitized.
	summary string
	// action is the alarm action for error lines.
	action string
	// label is the domain tag for error lines: "event" or "todo".
	label string
	// due is the unified view handed to the notifier.
	due alarm.DueAlarm
}

// claimAndFireAlarm runs the shared mark-and-fire protocol. Only on a
// successful claim does it dispatch the notification. For a fresh fire
// (stateID == 0) the claim is the INSERT performed by MarkFired. The
// (alarm_id, trigger_at) UNIQUE index guards it. When two checkers overlap,
// both observe "no state" and both try to insert. Only one wins. The loser's
// UNIQUE-constraint error is reported as a non-fired, non-error result.
// Callers then suppress output for it.
//
// The refire path (stateID != 0, an expired-snoozed alarm) uses the refire
// mark. Its UPDATE is gated on snoozed_to IS NOT NULL. When two checkers
// overlap, both observe the expired-snoozed row. Only the UPDATE that clears
// snoozed_to first affects a row and wins the claim. The loser sees
// claimed == false. That is likewise a non-fired, non-error result.
func claimAndFireAlarm(ctx context.Context, c dueClaim, policy alarmExecutionPolicy) fireResult {
	stateID := c.stateID
	var markErr error
	op := "mark-fired"
	if stateID != 0 {
		op = "mark-refired"
		var claimed bool
		if claimed, markErr = c.markRefire(ctx, stateID); markErr == nil && !claimed {
			return fireResult{} // another checker already re-fired this alarm
		}
	} else {
		var newID int64
		if newID, markErr = c.markFired(ctx); markErr == nil {
			stateID = newID
		}
	}
	if markErr != nil {
		if isAlarmAlreadyClaimed(markErr) {
			return fireResult{} // another checker already fired this alarm
		}
		if errors.Is(markErr, alarm.ErrNotFireable) {
			return fireResult{} // a sync pull disabled this alarm (issue #579)
		}
		fmt.Fprintf(os.Stderr, "chroncal: %s error: %s=%q: %v\n", op, c.label, c.summary, markErr)
		return fireResult{StateID: stateID, MarkErr: markErr}
	}

	fireErr := fireAlarmFn(c.due, policy)
	if fireErr != nil {
		fmt.Fprintf(os.Stderr, "chroncal: alarm error: %s (%s=%q action=%s): %v\n",
			c.due.TriggerAt.Local().Format("2006-01-02 15:04"), c.label, c.summary, c.action, fireErr)
	}
	return fireResult{StateID: stateID, Fired: true, FireErr: fireErr}
}

// markAndFireEventAlarm claims and fires one event alarm through the shared
// protocol. A default alarm (DueAlarm.IsDefault) claims through
// default_alarm_state instead of alarm_state.
func markAndFireEventAlarm(ctx context.Context, a *app.App, da alarm.DueAlarm, policy alarmExecutionPolicy) fireResult {
	markRefire := a.Alarms.MarkRefired
	if da.IsDefault {
		markRefire = a.Alarms.MarkDefaultRefired
	}
	return claimAndFireAlarm(ctx, dueClaim{
		stateID:    da.StateID,
		markRefire: markRefire,
		markFired: func(ctx context.Context) (int64, error) {
			return a.Alarms.MarkFired(ctx, da)
		},
		summary: safeText(da.Event.Title),
		action:  da.Alarm.Action,
		label:   "event",
		due:     da,
	}, policy)
}

// markAndFireTodoAlarm claims and fires one todo alarm through the shared
// protocol.
func markAndFireTodoAlarm(ctx context.Context, a *app.App, tda alarm.TodoDueAlarm, policy alarmExecutionPolicy) fireResult {
	return claimAndFireAlarm(ctx, dueClaim{
		stateID:    tda.StateID,
		markRefire: a.Alarms.MarkTodoRefired,
		markFired: func(ctx context.Context) (int64, error) {
			return a.Alarms.MarkTodoFired(ctx, tda)
		},
		summary: safeText(tda.Todo.Summary),
		action:  tda.Alarm.Action,
		label:   "todo",
		due:     todoDueAlarmToDueAlarm(tda),
	}, policy)
}

func alarmCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "alarm",
		Short: "Manage alarm notifications",
		Long: `Manage alarm notifications for calendar events.

Events can have one or more alarms attached (set via --alarm on event add/update).
The alarm lifecycle is:

  1. chroncal alarm check   — scan events, fire notifications for due alarms
  2. chroncal alarm list    — show fired alarms not yet acknowledged
  3. chroncal alarm dismiss — acknowledge and clear a fired alarm
  4. chroncal alarm snooze  — re-schedule a fired alarm for later

For continuous monitoring, use "chroncal alarm daemon" or a systemd timer / cron job
that runs "chroncal alarm check" on an interval.`,
		Example: `  chroncal alarm check
  chroncal alarm list
  chroncal alarm snooze 12 --for 10m
  chroncal alarm daemon`,
		Args: rejectUnknownSubcommand,
		RunE: groupRunE,
	}
	cmd.AddCommand(alarmCheckCmd(), alarmListCmd(), alarmDismissCmd(), alarmSnoozeCmd(), alarmDaemonCmd(), alarmMissedCmd())
	return cmd
}

func alarmCheckCmd() *cobra.Command {
	var flagPolicy alarmExecutionPolicy
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Fire due alarms",
		Long: `Scan all events for alarms whose trigger time has passed and fire
notifications. Each alarm's trigger time is computed from the event's
start (or end) time plus the alarm's duration offset (e.g. -PT15M means
15 minutes before).

An alarm fires when its trigger time is in the past but within the last
24 hours (the stale threshold). The check skips an alarm older than 24
hours, so downtime does not give a flood of stale notifications.

The check also skips a catch-up alarm of an event occurrence that ended.
This rule applies when all of these conditions are true:
  - The occurrence has a duration, and its end is in the past.
  - The first trigger of the alarm is before the end of the occurrence.
  - The trigger is more than 15 minutes in the past.
The rule applies to each repeat of the alarm and to an expired snooze.
An alarm whose first trigger is at or after the end of the occurrence
keeps the usual due and stale rules. An alarm related to the end with a
negative offset triggers before the end, so the rule applies to it.

Use "chroncal alarm missed" to see the triggers that never fired. A
skipped snooze already fired, so it stays in "chroncal alarm list".

Notification types depend on the alarm action set on the event:
  DISPLAY  — desktop notification (default)
  AUDIO    — desktop notification + system alert sound
  EMAIL    — email via SMTP when configured (falls back to DISPLAY otherwise)

To enable EMAIL notifications, configure SMTP via environment variables:
  CHRONCAL_SMTP_HOST       SMTP server hostname (required)
  CHRONCAL_SMTP_PORT       SMTP server port (default: 587)
  CHRONCAL_SMTP_USERNAME   SMTP authentication username
  CHRONCAL_SMTP_PASSWORD   SMTP authentication password
  CHRONCAL_SMTP_FROM       sender address for alarm emails

Or in the config file ($XDG_CONFIG_HOME/chroncal/config.toml):
  [smtp]
  host = "smtp.example.com"
  port = 587
  username = "user@example.com"
  password = "app-password"
  from = "noreply@example.com"

Environment variables override config file values.

Each fired alarm is recorded in the database so it will not fire again on
subsequent checks. Snoozed alarms whose snooze-until time has expired
are also re-fired. If no alarms are due, the command produces no output
and exits 0.

Default alarms (issue #815) behave like stored alarms: events without any
alarm get the triggers from the [alarms] default config key or from the
calendar's own setting. The synthesis happens at check time, so a default
alarm never changes the event and never syncs back to the server.`,
		Example: `  # One-shot check (suitable for cron / systemd timer)
  chroncal alarm check

  # Check and output results as JSON
  chroncal alarm check -o json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			return runAlarmCheck(context.Background(), a, cmd.OutOrStdout(), time.Now(), effectiveAlarmExecutionPolicy(cmd, flagPolicy))
		},
	}
	bindAlarmExecutionPolicyFlags(cmd, &flagPolicy)
	return cmd
}

// afterCheckForTest, when non-nil, runs once after Check returns the due set
// but before any alarm is claimed. It is a test seam. Tests use it to
// interleave a second checker into the Check-then-claim window in a
// deterministic way. That exercises the lost-claim suppression path
// end-to-end. nil in production.
var afterCheckForTest func()

func runAlarmCheck(ctx context.Context, a *app.App, w io.Writer, now time.Time, policy alarmExecutionPolicy) error {
	due, todoDue, err := a.Alarms.Check(ctx, now)
	if afterCheckForTest != nil {
		afterCheckForTest()
	}
	if err != nil {
		return fmt.Errorf("check alarms: %w", err)
	}

	if len(due) == 0 && len(todoDue) == 0 {
		if outputFmt != "text" {
			return printOutput(w, []any{})
		}
		return nil
	}

	// Non-nil so the JSON branch emits [] (not null) when every due alarm is
	// suppressed (lost-claim race or mark failure), matching the zero-due-set
	// branch above and keeping the wire shape stable for consumers (issue #217).
	results := []map[string]any{}
	for _, da := range due {
		res := markAndFireEventAlarm(ctx, a, da, policy)
		if !res.Fired {
			// Lost claim race or genuine mark failure: no notification was
			// dispatched, so emit no record (a false "fired" entry would
			// break scripts consuming -o json).
			continue
		}

		if outputFmt != "text" {
			status := "fired"
			if res.FireErr != nil {
				status = fmt.Sprintf("error: %v", res.FireErr)
			}
			record := map[string]any{
				"event_id":   da.Event.ID,
				"event":      da.Event.Title,
				"alarm_id":   da.Alarm.ID,
				"state_id":   res.StateID,
				"action":     da.Alarm.Action,
				"trigger_at": da.TriggerAt.UTC().Format(time.RFC3339),
				"status":     status,
			}
			if da.IsDefault {
				// A default alarm has no event_alarms row, so it has no
				// alarm ID. The trigger spec identifies it instead.
				record["alarm_id"] = nil
				record["default"] = true
				record["trigger"] = da.Alarm.TriggerValue
			}
			results = append(results, record)
		} else if res.FireErr == nil {
			writeAlarmCheckLine(w, da.TriggerAt, da.Alarm.Action, da.Event.Title, false)
		}
	}

	for _, tda := range todoDue {
		res := markAndFireTodoAlarm(ctx, a, tda, policy)
		if !res.Fired {
			continue
		}

		if outputFmt != "text" {
			status := "fired"
			if res.FireErr != nil {
				status = fmt.Sprintf("error: %v", res.FireErr)
			}
			results = append(results, map[string]any{
				"todo_id":    tda.Todo.ID,
				"todo":       tda.Todo.Summary,
				"alarm_id":   tda.Alarm.ID,
				"state_id":   res.StateID,
				"action":     tda.Alarm.Action,
				"trigger_at": tda.TriggerAt.UTC().Format(time.RFC3339),
				"status":     status,
			})
		} else if res.FireErr == nil {
			writeAlarmCheckLine(w, tda.TriggerAt, tda.Alarm.Action, tda.Todo.Summary, true)
		}
	}

	if outputFmt != "text" {
		return printOutput(w, results)
	}
	return nil
}

func alarmListCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List fired but unacknowledged alarms",
		Long: `Show all alarms that have fired but have not been dismissed.

Alarms enter this list when "chroncal alarm check" (or "chroncal alarm daemon")
detects that an alarm's trigger time has passed and fires a notification.
Once fired, an alarm stays in the pending list until you dismiss it.

Both event and todo alarms are shown. Todo alarm IDs are prefixed with "t"
(e.g. [t3]) to distinguish them from event alarm IDs (e.g. [3]). Default
alarms (issue #815) are prefixed with "d" (e.g. [d3]): they are synthesized
at check time from the [alarms] default config or a per-calendar setting,
and their state lives in its own table. Use the prefixed form with
"alarm dismiss" and "alarm snooze".

A default alarm stays in this list until you dismiss it, even when it can no
longer fire. That happens when the event gains an alarm, when the calendar
turns default alarms off, or when the spec leaves the configuration. The
line then says "will not fire again", and the JSON field "eligible" is
false.

An alarm of a calendar with the alarm mute on does not notify, and its
snooze does not fire, while the mute holds. The line then says "calendar
muted", and the JSON field "calendar_muted" is true. At the unmute, an
alarm that came due during the mute shows here as fired. It does not
notify.

Text output columns:
  [ID]  TRIGGER_TIME  ACTION  TITLE  (snoozed to HH:MM)

JSON output fields (-o json):
  id, type, alarm_id, event_id/todo_id, title, action, trigger_at, fired_at,
  snoozed_to, calendar_muted
  Default alarm items add "default": true, "trigger", and "eligible", and
  carry a null "alarm_id".

Dismissed alarms are permanently removed from this list.`,
		Example: `  # List pending alarms
  chroncal alarm list

  # List as JSON (useful for scripts)
  chroncal alarm list -o json

  # Typical workflow: check for due alarms, review, then act
  chroncal alarm check          # fire any due alarms
  chroncal alarm list           # see what fired
  chroncal alarm dismiss 5      # clear event alarm state #5
  chroncal alarm dismiss t3     # clear todo alarm state #3
  chroncal alarm snooze 3       # remind again in 15 minutes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()

			pending, err := a.Alarms.ListPending(ctx)
			if err != nil {
				return fmt.Errorf("list pending alarms: %w", err)
			}
			pendingTodos, err := a.Alarms.ListPendingTodoAlarms(ctx)
			if err != nil {
				return fmt.Errorf("list pending todo alarms: %w", err)
			}
			pendingDefaults, err := a.Alarms.ListPendingDefaultAlarms(ctx)
			if err != nil {
				return fmt.Errorf("list pending default alarms: %w", err)
			}

			w := cmd.OutOrStdout()

			if len(pending) == 0 && len(pendingTodos) == 0 && len(pendingDefaults) == 0 {
				if outputFmt != "text" {
					return printOutput(w, []any{})
				}
				fmt.Fprintln(w, "No pending alarms found.")
				return nil
			}

			// A row of a muted calendar does not notify, and its snooze
			// does not fire, while the mute holds. Each line names it.
			cals, err := a.Calendars.List(ctx)
			if err != nil {
				return fmt.Errorf("list calendars: %w", err)
			}
			mutedCals := map[int64]bool{}
			for _, c := range cals {
				mutedCals[c.ID] = c.AlarmsMuted
			}

			// Enrich each event alarm state with title and action.
			type pendingInfo struct {
				ID            string // display ID: "3" or "t3"
				State         storage.AlarmState
				Title         string
				Action        string
				CalendarMuted bool
			}
			var enriched []pendingInfo
			for _, s := range pending {
				info := pendingInfo{
					ID:    fmt.Sprintf("%d", s.ID),
					State: s,
					Title: fmt.Sprintf("event#%d", s.EventID),
				}
				if evt, err := a.Events.Get(ctx, s.EventID); err == nil {
					info.Title = evt.Title
					info.CalendarMuted = mutedCals[evt.CalendarID]
					if alarms, err := a.Events.ListAlarms(ctx, evt.ID); err == nil {
						for _, al := range alarms {
							if al.ID == s.AlarmID {
								info.Action = al.Action
								break
							}
						}
					}
				}
				enriched = append(enriched, info)
			}

			// Enrich each todo alarm state.
			type pendingTodoInfo struct {
				ID            string // display ID: "t3"
				State         storage.TodoAlarmState
				Title         string
				Action        string
				CalendarMuted bool
			}
			var enrichedTodos []pendingTodoInfo
			for _, s := range pendingTodos {
				info := pendingTodoInfo{
					ID:    fmt.Sprintf("t%d", s.ID),
					State: s,
					Title: fmt.Sprintf("todo#%d", s.TodoID),
				}
				if td, err := a.Todos.Get(ctx, s.TodoID); err == nil {
					info.Title = td.Summary
					info.CalendarMuted = mutedCals[td.CalendarID]
					if alarms, err := a.Todos.ListAlarms(ctx, td.ID); err == nil {
						for _, al := range alarms {
							if al.ID == s.AlarmID {
								info.Action = al.Action
								break
							}
						}
					}
				}
				enrichedTodos = append(enrichedTodos, info)
			}

			// Enrich each default (virtual) alarm state. The action and
			// trigger live on the state row, because a config edit between
			// fire and list must not change what the row displays.
			type pendingDefaultInfo struct {
				ID            string // display ID: "d3"
				State         storage.DefaultAlarmState
				Title         string
				Eligible      bool
				CalendarMuted bool
			}
			enrichedDefaults := make([]pendingDefaultInfo, 0, len(pendingDefaults))
			for _, p := range pendingDefaults {
				title := p.Event.Title
				if title == "" {
					title = fmt.Sprintf("event#%d", p.State.EventID)
				}
				enrichedDefaults = append(enrichedDefaults, pendingDefaultInfo{
					ID:            fmt.Sprintf("d%d", p.State.ID),
					State:         p.State,
					Title:         title,
					Eligible:      p.Eligible,
					CalendarMuted: p.CalendarMuted,
				})
			}

			if outputFmt != "text" {
				var items []map[string]any
				for _, p := range enriched {
					items = append(items, map[string]any{
						"id":             p.ID,
						"type":           "event",
						"alarm_id":       p.State.AlarmID,
						"event_id":       p.State.EventID,
						"title":          p.Title,
						"action":         p.Action,
						"trigger_at":     p.State.TriggerAt,
						"fired_at":       storage.NullableToString(p.State.FiredAt),
						"snoozed_to":     storage.NullableToString(p.State.SnoozedTo),
						"calendar_muted": p.CalendarMuted,
					})
				}
				for _, p := range enrichedTodos {
					items = append(items, map[string]any{
						"id":             p.ID,
						"type":           "todo",
						"alarm_id":       p.State.AlarmID,
						"todo_id":        p.State.TodoID,
						"title":          p.Title,
						"action":         p.Action,
						"trigger_at":     p.State.TriggerAt,
						"fired_at":       storage.NullableToString(p.State.FiredAt),
						"snoozed_to":     storage.NullableToString(p.State.SnoozedTo),
						"calendar_muted": p.CalendarMuted,
					})
				}
				for _, p := range enrichedDefaults {
					items = append(items, map[string]any{
						"id":             p.ID,
						"type":           "event",
						"default":        true,
						"alarm_id":       nil,
						"trigger":        p.State.TriggerValue,
						"event_id":       p.State.EventID,
						"title":          p.Title,
						"action":         p.State.Action,
						"trigger_at":     p.State.TriggerAt,
						"fired_at":       storage.NullableToString(p.State.FiredAt),
						"snoozed_to":     storage.NullableToString(p.State.SnoozedTo),
						"eligible":       p.Eligible,
						"calendar_muted": p.CalendarMuted,
					})
				}
				return printOutput(w, items)
			}

			for _, p := range enriched {
				triggerLocal := p.State.TriggerAt
				if t, err := time.Parse(time.RFC3339, p.State.TriggerAt); err == nil {
					triggerLocal = t.Local().Format("2006-01-02 15:04")
				}
				snoozed := ""
				if p.State.SnoozedTo != nil {
					snz := *p.State.SnoozedTo
					if t, err := time.Parse(time.RFC3339, snz); err == nil {
						snz = t.Local().Format("15:04")
					}
					snoozed = fmt.Sprintf(" (snoozed to %s)", snz)
				}
				if p.CalendarMuted {
					snoozed += " (calendar muted)"
				}
				writePendingAlarmLine(w, p.ID, triggerLocal, p.Action, p.Title, false, snoozed)
			}
			for _, p := range enrichedTodos {
				triggerLocal := p.State.TriggerAt
				if t, err := time.Parse(time.RFC3339, p.State.TriggerAt); err == nil {
					triggerLocal = t.Local().Format("2006-01-02 15:04")
				}
				snoozed := ""
				if p.State.SnoozedTo != nil {
					snz := *p.State.SnoozedTo
					if t, err := time.Parse(time.RFC3339, snz); err == nil {
						snz = t.Local().Format("15:04")
					}
					snoozed = fmt.Sprintf(" (snoozed to %s)", snz)
				}
				if p.CalendarMuted {
					snoozed += " (calendar muted)"
				}
				writePendingAlarmLine(w, p.ID, triggerLocal, p.Action, p.Title, true, snoozed)
			}
			for _, p := range enrichedDefaults {
				triggerLocal := p.State.TriggerAt
				if t, err := time.Parse(time.RFC3339, p.State.TriggerAt); err == nil {
					triggerLocal = t.Local().Format("2006-01-02 15:04")
				}
				// The row stays in the list after it stops notifying, so the
				// user can dismiss it. Say so on the line.
				suffix := " (default)"
				if p.State.SnoozedTo != nil {
					snz := *p.State.SnoozedTo
					if t, err := time.Parse(time.RFC3339, snz); err == nil {
						snz = t.Local().Format("15:04")
					}
					suffix += fmt.Sprintf(" (snoozed to %s)", snz)
				}
				// Name the true reason. A row that can never fire again
				// says so. A row of a muted calendar names the mute.
				switch {
				case !p.Eligible:
					suffix += " (will not fire again)"
				case p.CalendarMuted:
					suffix += " (calendar muted)"
				}
				writePendingAlarmLine(w, p.ID, triggerLocal, p.State.Action, p.Title, false, suffix)
			}
			return nil
		},
	}
	return cmd
}

func alarmDismissCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dismiss <state-id>",
		Short: "Dismiss a fired alarm",
		Long: `Acknowledge a fired alarm so it no longer appears in "alarm list".

The state ID is shown in the output of "alarm list" (the number in
brackets). Dismissing an alarm marks it as acknowledged and is
permanent; use "alarm snooze" instead if you want to be reminded again
later.

For todo alarms, use the "t" prefix shown in "alarm list" (e.g. t3).
For default alarms, use the "d" prefix (e.g. d3).`,
		Example: `  # Dismiss event alarm state #5
  chroncal alarm dismiss 5

  # Dismiss todo alarm state #3
  chroncal alarm dismiss t3

  # Dismiss default alarm state #3
  chroncal alarm dismiss d3`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()

			stateID, kind, err := parseStateID(args[0])
			if err != nil {
				return err
			}

			ctx := context.Background()
			switch kind {
			case stateTodo:
				if err := a.Alarms.DismissTodoAlarm(ctx, stateID); err != nil {
					return fmt.Errorf("dismiss todo alarm: %w", err)
				}
			case stateDefault:
				if err := a.Alarms.DismissDefault(ctx, stateID); err != nil {
					return fmt.Errorf("dismiss alarm: %w", err)
				}
			default:
				if err := a.Alarms.Dismiss(ctx, stateID); err != nil {
					return fmt.Errorf("dismiss alarm: %w", err)
				}
			}

			displayID := args[0]
			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				return printOutput(w, map[string]any{"dismissed": true, "id": displayID})
			}
			fmt.Fprintf(w, "Dismissed alarm state %s.\n", displayID)
			return nil
		},
	}
	return cmd
}

func alarmSnoozeCmd() *cobra.Command {
	var forDur string
	var untilStart bool
	cmd := &cobra.Command{
		Use:   "snooze <state-id>",
		Short: "Snooze a fired alarm",
		Long: `Postpone a fired alarm so it can fire again after a delay.

The state ID is shown in the output of "alarm list" (the number in
brackets, e.g. [5], [t5], or [d5]). Only fired, non-dismissed alarms can
be snoozed. For todo alarms, use the "t" prefix (e.g. t5). For default
alarms, use the "d" prefix (e.g. d5).

For event alarms, the snooze time is bounded by the event timeline: if
the requested duration would place the reminder after the event ends,
it is automatically capped to the event's end time. If the event has
already ended, the snooze is rejected.

Use --until-start to snooze until the moment the event begins (event
alarms only; not supported for todo alarms).

The alarm remains in the pending list (shown by "alarm list") with the
snooze-until time recorded. When "alarm check" runs after the snooze
expires, the alarm fires again. The default snooze duration is 15
minutes.

Note: snooze state is local to chroncal and is not exported to .ics files.
Exporting and re-importing a calendar will not preserve snooze times.`,
		Example: `  # Snooze for the default 15 minutes
  chroncal alarm snooze 5

  # Snooze a todo alarm for 1 hour
  chroncal alarm snooze t3 --for 1h

  # Snooze until the event starts (event alarms only)
  chroncal alarm snooze 5 --until-start

  # Snooze and get JSON output (for scripting)
  chroncal alarm snooze 5 --for 1h -o json

  # Check snooze status in the pending list
  chroncal alarm list`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()

			stateID, kind, err := parseStateID(args[0])
			if err != nil {
				return err
			}

			ctx := context.Background()
			w := cmd.OutOrStdout()
			now := time.Now()
			displayID := args[0]

			// Todo alarm snooze: simple duration-based, no event bounds.
			if kind == stateTodo {
				if untilStart {
					return errInvalidInputf("--until-start is not supported for todo alarms")
				}
				dur, err := parseCLIDuration("for", forDur)
				if err != nil {
					return err
				}
				if dur <= 0 {
					return errInvalidInputf("--for: snooze duration must be positive (e.g. 5m, 1h)")
				}
				until := now.Add(dur)
				if err := a.Alarms.SnoozeTodoAlarm(ctx, stateID, until); err != nil {
					return fmt.Errorf("snooze todo alarm: %w", err)
				}
				if outputFmt != "text" {
					return printOutput(w, map[string]any{
						"snoozed": true,
						"id":      displayID,
						"until":   until.UTC().Format(time.RFC3339),
					})
				}
				fmt.Fprintf(w, "Snoozed todo alarm state %s until %s.\n", displayID, until.Local().Format("15:04"))
				return nil
			}

			// Default alarm snooze: the same event bounds as a stored
			// event alarm, against default_alarm_state.
			if kind == stateDefault {
				var res alarm.SnoozeResult
				if untilStart {
					res, err = a.Alarms.SnoozeDefaultUntilStart(ctx, stateID, now)
					if err != nil {
						return fmt.Errorf("snooze until start: %w", err)
					}
				} else {
					dur, err := parseCLIDuration("for", forDur)
					if err != nil {
						return err
					}
					if dur <= 0 {
						return errInvalidInputf("--for: snooze duration must be positive (e.g. 5m, 1h)")
					}
					res, err = a.Alarms.ComputeDefaultSnooze(ctx, stateID, dur, now)
					if err != nil {
						return fmt.Errorf("compute snooze: %w", err)
					}
				}
				if err := a.Alarms.SnoozeDefault(ctx, stateID, res.Until); err != nil {
					return fmt.Errorf("snooze alarm: %w", err)
				}
				if outputFmt != "text" {
					return printOutput(w, map[string]any{
						"snoozed":    true,
						"id":         displayID,
						"until":      res.Until.UTC().Format(time.RFC3339),
						"capped":     res.Capped,
						"past_start": res.PastStart,
					})
				}
				fmt.Fprintf(w, "Snoozed alarm state %s until %s.\n", displayID, res.Until.Local().Format("15:04"))
				return nil
			}

			// Event alarm snooze: bounded by event timeline.
			var res alarm.SnoozeResult
			if untilStart {
				res, err = a.Alarms.SnoozeUntilStart(ctx, stateID, now)
				if err != nil {
					return fmt.Errorf("snooze until start: %w", err)
				}
			} else {
				dur, err := parseCLIDuration("for", forDur)
				if err != nil {
					return err
				}
				if dur <= 0 {
					return errInvalidInputf("--for: snooze duration must be positive (e.g. 5m, 1h)")
				}
				res, err = a.Alarms.ComputeSnooze(ctx, stateID, dur, now)
				if err != nil {
					return fmt.Errorf("compute snooze: %w", err)
				}
			}

			if err := a.Alarms.Snooze(ctx, stateID, res.Until); err != nil {
				return fmt.Errorf("snooze alarm: %w", err)
			}

			if outputFmt != "text" {
				return printOutput(w, map[string]any{
					"snoozed":    true,
					"id":         displayID,
					"until":      res.Until.UTC().Format(time.RFC3339),
					"capped":     res.Capped,
					"past_start": res.PastStart,
				})
			}

			if res.Capped {
				fmt.Fprintf(os.Stderr, "chroncal: snooze capped at event end (%s)\n",
					res.EventEnd.Local().Format("15:04"))
			} else if res.PastStart {
				fmt.Fprintf(os.Stderr, "chroncal: note: alarm will fire after event starts (%s)\n",
					res.EventStart.Local().Format("15:04"))
			}
			fmt.Fprintf(w, "Snoozed alarm state %s until %s.\n", displayID, res.Until.Local().Format("15:04"))
			return nil
		},
	}
	cmd.Flags().StringVar(&forDur, "for", "15m", "snooze duration (e.g. 15m, 1h)")
	cmd.Flags().BoolVar(&untilStart, "until-start", false, "snooze until the event starts (event alarms only)")
	mutuallyExclusive(cmd, "for", "until-start")
	return cmd
}

// todoDueAlarmToDueAlarm converts a TodoDueAlarm into a DueAlarm with a
// synthetic event populated from the todo's summary, location, and due/start
// date. FormatNotification then produces meaningful output.
func todoDueAlarmToDueAlarm(tda alarm.TodoDueAlarm) alarm.DueAlarm {
	evt := event.Event{
		Title:    tda.Todo.Summary,
		Location: tda.Todo.Location,
	}
	// A date-only value is stored as an all-day event is, so the
	// notification shows its date (event.Event.LocalStart).
	dateStr := tda.Todo.DueDate
	if dateStr == "" {
		dateStr = tda.Todo.StartDate
	}
	evt.StartTime = timeutil.ParseDate(dateStr)
	evt.AllDay = timeutil.IsDateOnly(dateStr)
	return alarm.DueAlarm{
		Alarm:     tda.Alarm,
		TriggerAt: tda.TriggerAt,
		Event:     evt,
	}
}

func alarmMissedCmd() *cobra.Command {
	var days int
	cmd := &cobra.Command{
		Use:   "missed",
		Short: "Show alarms that were missed (never fired)",
		Long: `List alarms in the lookback window that never fired and that
"alarm check" does not fire anymore. The check skips such an alarm when
the system did not run at its trigger time:
  - The trigger is older than 24 hours (the stale threshold).
  - The trigger is a late catch-up of an event occurrence that ended.
    See "chroncal alarm check --help" for this rule.

Default alarms (issue #815) are included. A default alarm has no
event_alarms row, so the report gives the trigger spec instead of an alarm
ID.

In the JSON output, "age_seconds" gives the age of the alarm in
seconds. "age" gives the same age in nanoseconds.`,
		Example: `  chroncal alarm missed
  chroncal alarm missed --days 3
  chroncal alarm missed --days 14 --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if days <= 0 {
				return errInvalidInputf("--days must be a positive number of days, got %d", days)
			}

			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()

			now := time.Now()
			lookback := time.Duration(days) * 24 * time.Hour

			// "Missed" is inferred from the absence of an alarm-state row,
			// but the maintenance purge deletes acknowledged rows older
			// than the soft-delete retention — beyond that horizon a
			// dismissed alarm is indistinguishable from a missed one.
			// config.Load already resolved the default; PurgeDays<=0 means
			// purging is disabled, so history is retained indefinitely and
			// no retention warning applies.
			retentionDays := cfg.SoftDelete.PurgeDays
			if retentionDays > 0 && days > retentionDays {
				fmt.Fprintf(os.Stderr, "chroncal: warning: lookback of %d days exceeds the %d-day alarm-history retention; results older than %d days may include alarms that were actually dismissed\n",
					days, retentionDays, retentionDays)
			}

			missedEvents, missedTodos, missedDefaults, err := a.Alarms.CheckMissed(context.Background(), now, lookback)
			if err != nil {
				return fmt.Errorf("check missed: %w", err)
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				// Flat array with a "type" discriminator, matching the
				// shape of "alarm list"/"alarm check" so the
				// `... -o json | jq '.[]'` idiom works across all alarm
				// subcommands (issue #433). "age" stays in nanoseconds
				// (a Go time.Duration), because a script can read it.
				// "age_seconds" gives the same age in whole seconds.
				items := make([]map[string]any, 0, len(missedEvents)+len(missedTodos)+len(missedDefaults))
				for _, m := range missedEvents {
					items = append(items, map[string]any{
						"type":        "event",
						"alarm_id":    m.AlarmID,
						"title":       m.EventTitle,
						"trigger_at":  m.TriggerAt.UTC().Format(time.RFC3339),
						"age":         m.Age,
						"age_seconds": int64(m.Age / time.Second),
					})
				}
				for _, m := range missedTodos {
					items = append(items, map[string]any{
						"type":        "todo",
						"alarm_id":    m.AlarmID,
						"title":       m.TodoSummary,
						"trigger_at":  m.TriggerAt.UTC().Format(time.RFC3339),
						"age":         m.Age,
						"age_seconds": int64(m.Age / time.Second),
					})
				}
				for _, m := range missedDefaults {
					// A default alarm has no event_alarms row, so it
					// carries no alarm ID. The trigger spec identifies it.
					items = append(items, map[string]any{
						"type":        "event",
						"default":     true,
						"alarm_id":    nil,
						"action":      m.Action,
						"trigger":     m.TriggerValue,
						"title":       m.EventTitle,
						"trigger_at":  m.TriggerAt.UTC().Format(time.RFC3339),
						"age":         m.Age,
						"age_seconds": int64(m.Age / time.Second),
					})
				}
				return printOutput(w, items)
			}

			if len(missedEvents) == 0 && len(missedTodos) == 0 && len(missedDefaults) == 0 {
				fmt.Fprintln(w, "No missed alarms.")
				return nil
			}

			fmt.Fprintf(w, "Missed alarms (last %d days):\n\n", days)
			for _, m := range missedEvents {
				writeMissedAlarmLine(w, m.TriggerAt, m.EventTitle, "", m.Age)
			}
			for _, m := range missedTodos {
				writeMissedAlarmLine(w, m.TriggerAt, m.TodoSummary, "[todo] ", m.Age)
			}
			for _, m := range missedDefaults {
				writeMissedAlarmLine(w, m.TriggerAt, m.EventTitle+" (default "+m.TriggerValue+")", "[default] ", m.Age)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&days, "days", 7, "lookback window in days")
	return cmd
}
