package recurrence

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/testutil"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
	"github.com/douglasdemoura/chroncal/internal/todo"
)

// TestTimedRangeFilters_EveryZone checks that a range of one local day
// holds the timed todos and journals of that day, in every zone. A timed
// value is RFC 3339 UTC text. A compare with the local date text put the
// value on the wrong day near UTC midnight.
func TestTimedRangeFilters_EveryZone(t *testing.T) {
	testutil.ForEachLocalZone(t, func(t *testing.T) {
		db, q := testutil.NewTestDB(t)
		ctx := context.Background()
		svc := NewService(db, q)
		todos := todo.NewService(db, q)
		journals := journal.NewService(db, q)

		at := func(d, h, m int) string {
			return time.Date(2026, 4, d, h, m, 0, 0, time.Local).UTC().Format(time.RFC3339)
		}
		values := map[string]string{
			"early":    at(22, 0, 30),
			"late":     at(22, 23, 30),
			"date":     "2026-04-22",
			"before":   at(21, 23, 30),
			"after":    at(23, 0, 30),
			"dateNext": "2026-04-23",
		}
		for summary, v := range values {
			if _, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: summary, DueDate: v}); err != nil {
				t.Fatalf("create todo %s: %v", summary, err)
			}
			if _, err := journals.Create(ctx, journal.CreateParams{CalendarID: 1, Summary: summary, StartDate: v}); err != nil {
				t.Fatalf("create journal %s: %v", summary, err)
			}
		}
		want := []string{"early", "late", "date"}
		from, to := localDays(day(4, 22), day(4, 22))

		filtered, err := svc.ListFilteredTodos(ctx, TodoListParams{From: from, To: to})
		if err != nil {
			t.Fatalf("ListFilteredTodos: %v", err)
		}
		assertSameSet(t, "ListFilteredTodos", summaries(filtered, func(td todo.Todo) string { return td.Summary }), want)

		expanded, err := svc.ListExpandedTodosByDueDateRange(ctx, from, to)
		if err != nil {
			t.Fatalf("ListExpandedTodosByDueDateRange: %v", err)
		}
		assertSameSet(t, "ListExpandedTodosByDueDateRange", summaries(expanded, func(td todo.Todo) string { return td.Summary }), want)

		js, err := svc.ListFilteredJournals(ctx, JournalListParams{From: from, To: to})
		if err != nil {
			t.Fatalf("ListFilteredJournals: %v", err)
		}
		assertSameSet(t, "ListFilteredJournals", summaries(js, func(j journal.Journal) string { return j.Summary }), want)
	})
}

func summaries[T any](items []T, summary func(T) string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, summary(it))
	}
	return out
}

// TestZeroLengthEvent_AtTheWindowStart checks that an event with no length
// is on the local day that it starts, also at midnight. An import of a
// VEVENT with no DTEND stores such an event. An event that ends at midnight
// must stay off the next day.
func TestZeroLengthEvent_AtTheWindowStart(t *testing.T) {
	testutil.ForEachLocalZone(t, func(t *testing.T) {
		db, q := testutil.NewTestDB(t)
		ctx := context.Background()
		svc := NewService(db, q)
		events := event.NewService(db, q)

		at := func(d, h int) time.Time {
			return timeutil.InZone(time.Date(2026, 4, d, h, 0, 0, 0, time.UTC), time.Local)
		}
		for title, span := range map[string][2]time.Time{
			"midnight": {at(22, 0), at(22, 0)},
			"noon":     {at(22, 12), at(22, 12)},
			"evening":  {at(21, 22), at(22, 0)},
			"next":     {at(23, 0), at(23, 0)},
		} {
			if _, err := events.Create(ctx, event.CreateParams{
				CalendarID: 1, Title: title, StartTime: span[0], EndTime: span[1],
			}); err != nil {
				t.Fatalf("create %s: %v", title, err)
			}
		}
		want := []string{"midnight", "noon"}
		from, to := localDays(day(4, 22), day(4, 22))

		listed, err := svc.ListFilteredEvents(ctx, EventListParams{From: from, To: to})
		if err != nil {
			t.Fatalf("ListFilteredEvents: %v", err)
		}
		assertSameSet(t, "ListFilteredEvents", titles(listed), want)

		expanded, err := svc.ListExpandedEvents(ctx, from, to)
		if err != nil {
			t.Fatalf("ListExpandedEvents: %v", err)
		}
		assertSameSet(t, "ListExpandedEvents", summaries(expanded, func(e ExpandedEvent) string { return e.Title }), want)

		byDate, err := events.ListByDateRange(ctx, from, to)
		if err != nil {
			t.Fatalf("ListByDateRange: %v", err)
		}
		assertSameSet(t, "ListByDateRange", titles(byDate), want)
	})
}
