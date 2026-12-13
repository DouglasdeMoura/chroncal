package alarm

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
)

// These tests guard the ended-occurrence rule of issue #957
// (skipEndedCatchUp) on each path that applies it.

// createTimedEvent writes an event from start to end with the given alarms.
func createTimedEvent(t *testing.T, evtSvc *event.Service, title string, start, end time.Time, alarms ...model.Alarm) event.Event {
	t.Helper()
	ctx := context.Background()
	e, err := evtSvc.Create(ctx, event.CreateParams{
		CalendarID: 1,
		Title:      title,
		StartTime:  start,
		EndTime:    end,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(alarms) > 0 {
		if err := evtSvc.ReplaceAlarms(ctx, e.ID, alarms); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// A trigger that the check skips must show in the missed report at once,
// not 24 hours later, so the user learns that a reminder did not fire.
func TestCheckMissed_ReportsEndedCatchUpAlarm(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	now := time.Now().Truncate(time.Second)
	start := now.Add(-5 * time.Hour)
	createTimedEvent(t, evtSvc, "Finished Meeting", start, start.Add(time.Hour),
		model.Alarm{Action: "DISPLAY", TriggerValue: "-PT15M"})

	due, _, err := svc.Check(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("got %d due alarms, want 0", len(due))
	}

	missed, _, _, err := svc.CheckMissed(ctx, now, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(missed) != 1 {
		t.Fatalf("got %d missed alarms, want 1", len(missed))
	}
	if want := start.Add(-15 * time.Minute); !missed[0].TriggerAt.Equal(want) {
		t.Fatalf("missed trigger = %v, want %v", missed[0].TriggerAt, want)
	}
}

func TestCheckMissed_ReportsEndedCatchUpDefaultAlarm(t *testing.T) {
	svc, evtSvc := newDefaultAlarmService(t, DefaultAlarmConfig{
		Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "-PT30M"}},
	})
	now := time.Now().Truncate(time.Second)
	createEventAt(t, evtSvc, 1, "Finished meeting", now.Add(-5*time.Hour), false)

	_, _, missed, err := svc.CheckMissed(context.Background(), now, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(missed) != 1 {
		t.Fatalf("got %d missed default alarms, want 1", len(missed))
	}
}

// A check from a timer that runs every few minutes must not lose the alarm
// of a short event that ended a moment before the check.
func TestCheck_ShortEventKeepsAlarmWithinGrace(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	createTimedEvent(t, evtSvc, "Quick sync", start, start.Add(2*time.Minute),
		model.Alarm{Action: "DISPLAY", TriggerValue: "PT0S"},
		model.Alarm{Action: "DISPLAY", TriggerValue: "-PT1M", Related: "END"})

	// The timer ran at 09:58 and runs next at 10:03.
	due, _, err := svc.Check(ctx, start.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 2 {
		t.Fatalf("got %d due alarms, want 2", len(due))
	}

	// Past the grace, the same triggers are a catch-up and do not fire.
	due, _, err = svc.Check(ctx, start.Add(EndedCatchUpGrace+2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("got %d due alarms past the grace, want 0", len(due))
	}
}

// A repeat after the end of a START alarm must not fire on a catch-up: the
// rule decides from the first trigger of the alarm, not from each repeat.
func TestCheck_SkipsLateRepeatAfterEnd(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	// Triggers at 09:45, 10:15, 10:45, and 11:15.
	createTimedEvent(t, evtSvc, "Planning", start, start.Add(time.Hour),
		model.Alarm{Action: "DISPLAY", TriggerValue: "-PT15M", Repeat: 3, Duration: "PT30M"})

	boot := time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC)
	due, _, err := svc.Check(ctx, boot)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("got %d due alarms after downtime, want 0: %v", len(due), due)
	}
	missed, _, _, err := svc.CheckMissed(ctx, boot, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(missed) != 4 {
		t.Fatalf("got %d missed triggers, want 4", len(missed))
	}

	// A check on time still fires the repeat after the end.
	due, _, err = svc.Check(ctx, time.Date(2026, 6, 15, 11, 15, 30, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range due {
		if d.TriggerAt.Equal(time.Date(2026, 6, 15, 11, 15, 0, 0, time.UTC)) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the on-time repeat at 11:15 did not fire: %v", due)
	}
}

// An expired snooze of an occurrence that ended must not re-fire after
// downtime. The row stays pending, so the user can dismiss it.
func TestListExpiredSnoozed_SkipsLateSnoozeOfEndedEvent(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	e := createTimedEvent(t, evtSvc, "Standup", start, start.Add(time.Hour),
		model.Alarm{Action: "DISPLAY", TriggerValue: "-PT30M"})
	alarms, err := evtSvc.ListAlarms(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	stateID, err := svc.MarkFired(ctx, DueAlarm{Event: e, Alarm: alarms[0], TriggerAt: start.Add(-30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	snoozedTo := start.Add(-20 * time.Minute)
	if err := svc.Snooze(ctx, stateID, snoozedTo); err != nil {
		t.Fatal(err)
	}

	// On time, the snooze re-fires.
	due, err := svc.ListExpiredSnoozed(ctx, snoozedTo.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("got %d snoozes on time, want 1", len(due))
	}

	// After the event ended and the machine resumed, it does not.
	boot := time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC)
	due, _, err = svc.Check(ctx, boot)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("got %d due alarms after downtime, want 0: %v", len(due), due)
	}
	pending, err := svc.ListPending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("got %d pending alarms, want 1", len(pending))
	}
}

func TestListExpiredSnoozedDefaults_SkipsLateSnoozeOfEndedEvent(t *testing.T) {
	svc, evtSvc := newDefaultAlarmService(t, DefaultAlarmConfig{
		Triggers: []model.DefaultAlarm{{Action: "DISPLAY", TriggerValue: "-PT30M"}},
	})
	ctx := context.Background()

	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	createEventAt(t, evtSvc, 1, "Review", start, false)

	due, _, err := svc.Check(ctx, start.Add(-29*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("got %d due default alarms, want 1", len(due))
	}
	stateID, err := svc.MarkFired(ctx, due[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SnoozeDefault(ctx, stateID, start.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}

	boot := time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC)
	due, _, err = svc.Check(ctx, boot)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("got %d due alarms after downtime, want 0: %v", len(due), due)
	}
}

// A snooze of a repeat takes the first trigger of the alarm, not the time
// of the repeat. The 11:15 repeat of a -PT15M alarm on a 10:00-11:00 event
// belongs to an alarm whose first trigger (09:45) is before the end.
func TestListExpiredSnoozed_SnoozedRepeatUsesFirstTrigger(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	e := createTimedEvent(t, evtSvc, "Planning", start, start.Add(time.Hour),
		model.Alarm{Action: "DISPLAY", TriggerValue: "-PT15M", Repeat: 3, Duration: "PT30M"})
	alarms, err := evtSvc.ListAlarms(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	repeat := time.Date(2026, 6, 15, 11, 15, 0, 0, time.UTC)
	stateID, err := svc.MarkFired(ctx, DueAlarm{Event: e, Alarm: alarms[0], TriggerAt: repeat})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Snooze(ctx, stateID, repeat.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	due, err := svc.ListExpiredSnoozed(ctx, time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("got %d snoozes after downtime, want 0: %v", len(due), due)
	}
}

// When no occurrence of a series gives the stored trigger, the end of the
// occurrence is not known. The end of the master is the end of the first
// occurrence, so the rule must not use it, and the snooze fires.
func TestListExpiredSnoozed_UnknownOccurrenceKeepsSnooze(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 10, 10, 0, 0, 0, time.UTC)
	e, err := evtSvc.Create(ctx, event.CreateParams{
		CalendarID:     1,
		Title:          "Daily",
		StartTime:      start,
		EndTime:        start.Add(time.Hour),
		RecurrenceRule: "FREQ=DAILY",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := evtSvc.ReplaceAlarms(ctx, e.ID, []model.Alarm{{Action: "DISPLAY", TriggerValue: "-PT15M"}}); err != nil {
		t.Fatal(err)
	}
	alarms, err := evtSvc.ListAlarms(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	// No occurrence gives 09:50: the series changed after the alarm fired.
	// The trigger is before the end of the master, so the master end would
	// skip the snooze.
	stored := time.Date(2026, 6, 10, 9, 50, 0, 0, time.UTC)
	stateID, err := svc.MarkFired(ctx, DueAlarm{Event: e, Alarm: alarms[0], TriggerAt: stored})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Snooze(ctx, stateID, stored.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	due, err := svc.ListExpiredSnoozed(ctx, time.Date(2026, 6, 10, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("got %d snoozes, want 1 (unknown occurrence keeps the snooze)", len(due))
	}
}

// An alarm whose first trigger is at or after the end keeps the usual due
// and stale rules after downtime. An END alarm with a negative offset
// triggers before the end, so the rule skips it.
func TestCheck_BootAfterEndKeepsEndTriggers(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	createTimedEvent(t, evtSvc, "Workshop", start, start.Add(time.Hour),
		model.Alarm{Action: "DISPLAY", TriggerValue: "PT0S", Related: "END"},
		model.Alarm{Action: "DISPLAY", TriggerValue: "-PT15M", Related: "END"})

	due, _, err := svc.Check(ctx, time.Date(2026, 6, 15, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].Alarm.TriggerValue != "PT0S" {
		t.Fatalf("due = %v, want only the END PT0S alarm", due)
	}
}

// createSharedKeySeries writes a daily 10:00-11:00 series from June 15,
// 2026, with a -PT15M alarm that repeats once after 24 hours. The repeat of
// one occurrence then has the trigger time of the next occurrence, so the
// two share one state key.
func createSharedKeySeries(t *testing.T, evtSvc *event.Service) (event.Event, model.Alarm) {
	t.Helper()
	ctx := context.Background()
	start := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	e, err := evtSvc.Create(ctx, event.CreateParams{
		CalendarID:     1,
		Title:          "Daily",
		StartTime:      start,
		EndTime:        start.Add(time.Hour),
		RecurrenceRule: "FREQ=DAILY",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := evtSvc.ReplaceAlarms(ctx, e.ID, []model.Alarm{
		{Action: "DISPLAY", TriggerValue: "-PT15M", Repeat: 1, Duration: "PT24H"},
	}); err != nil {
		t.Fatal(err)
	}
	alarms, err := evtSvc.ListAlarms(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	return e, alarms[0]
}

// The missed report must not list a trigger key that the check can still
// fire for another occurrence.
func TestCheckMissed_SkipsKeyStillFireableForOtherOccurrence(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()
	createSharedKeySeries(t, evtSvc)

	now := time.Date(2026, 6, 16, 10, 30, 0, 0, time.UTC)
	shared := time.Date(2026, 6, 16, 9, 45, 0, 0, time.UTC)

	due, _, err := svc.Check(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	fires := false
	for _, d := range due {
		if d.TriggerAt.Equal(shared) {
			fires = true
		}
	}
	if !fires {
		t.Fatalf("the check does not fire %v: %v", shared, due)
	}

	missed, _, _, err := svc.CheckMissed(ctx, now, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range missed {
		if m.TriggerAt.Equal(shared) {
			t.Fatalf("missed report lists %v, which the check still fires", shared)
		}
	}
}

// A stored trigger that two occurrences give is ambiguous, so the snooze
// keeps the unknown-occurrence fallback and fires.
func TestListExpiredSnoozed_AmbiguousOccurrenceKeepsSnooze(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()
	e, a := createSharedKeySeries(t, evtSvc)

	stored := time.Date(2026, 6, 16, 9, 45, 0, 0, time.UTC)
	stateID, err := svc.MarkFired(ctx, DueAlarm{Event: e, Alarm: a, TriggerAt: stored})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Snooze(ctx, stateID, stored.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	due, err := svc.ListExpiredSnoozed(ctx, time.Date(2026, 6, 16, 10, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("got %d snoozes, want 1 (ambiguous occurrence keeps the snooze)", len(due))
	}
}

// Two ended occurrences that miss one shared key give one missed alarm.
func TestCheckMissed_ReportsSharedKeyOnce(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()
	createSharedKeySeries(t, evtSvc)

	now := time.Date(2026, 6, 16, 12, 0, 0, 0, time.UTC)
	shared := time.Date(2026, 6, 16, 9, 45, 0, 0, time.UTC)
	missed, _, _, err := svc.CheckMissed(ctx, now, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range missed {
		if m.TriggerAt.Equal(shared) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("missed report lists %v %d times, want 1", shared, n)
	}
}

// The occurrence lookup reaches every occurrence whose repeat can give the
// stored trigger, so a repeat from three days before still makes the
// trigger ambiguous, and the snooze fires.
func TestListExpiredSnoozed_LongRepeatMakesOccurrenceAmbiguous(t *testing.T) {
	svc, evtSvc := newTestServices(t)
	ctx := context.Background()

	start := time.Date(2026, 6, 13, 10, 0, 0, 0, time.UTC)
	e, err := evtSvc.Create(ctx, event.CreateParams{
		CalendarID:     1,
		Title:          "Daily",
		StartTime:      start,
		EndTime:        start.Add(time.Hour),
		RecurrenceRule: "FREQ=DAILY",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := evtSvc.ReplaceAlarms(ctx, e.ID, []model.Alarm{
		{Action: "DISPLAY", TriggerValue: "-PT15M", Repeat: 1, Duration: "PT72H"},
	}); err != nil {
		t.Fatal(err)
	}
	alarms, err := evtSvc.ListAlarms(ctx, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := time.Date(2026, 6, 16, 9, 45, 0, 0, time.UTC)
	stateID, err := svc.MarkFired(ctx, DueAlarm{Event: e, Alarm: alarms[0], TriggerAt: stored})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Snooze(ctx, stateID, time.Date(2026, 6, 16, 10, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	due, err := svc.ListExpiredSnoozed(ctx, time.Date(2026, 6, 16, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("got %d snoozes, want 1 (ambiguous occurrence keeps the snooze)", len(due))
	}
}
