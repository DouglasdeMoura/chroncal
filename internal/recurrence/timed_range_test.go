package recurrence

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/testutil"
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
