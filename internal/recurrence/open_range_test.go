package recurrence

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/testutil"
	"github.com/douglasdemoura/chroncal/internal/todo"
)

func countBySummary[T any](items []T, summary func(T) string) map[string]int {
	counts := map[string]int{}
	for _, item := range items {
		counts[summary(item)]++
	}
	return counts
}

func recurringTodoKeys(todos []todo.Todo) []string {
	keys := make([]string, 0, len(todos))
	for _, td := range todos {
		if !td.RecurrenceTime.IsZero() {
			keys = append(keys, fmt.Sprintf("%s@%s", td.Summary, td.DueDate))
		}
	}
	sort.Strings(keys)
	return keys
}

func recurringJournalKeys(journals []journal.Journal) []string {
	keys := make([]string, 0, len(journals))
	for _, j := range journals {
		if !j.RecurrenceTime.IsZero() {
			keys = append(keys, fmt.Sprintf("%s@%s", j.Summary, j.StartDate))
		}
	}
	sort.Strings(keys)
	return keys
}

func TestListFilteredTodosOpenUpperBoundExpandsRecurring(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	todoSvc := todo.NewService(db, q)
	recurSvc := NewService(db, q)
	ctx := context.Background()
	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		summary string
		due     string
		rule    string
		status  string
	}{
		{"infinite", "2026-04-01", "FREQ=DAILY", "NEEDS-ACTION"},
		{"counted", "2026-04-02", "FREQ=DAILY;COUNT=3", "NEEDS-ACTION"},
		{"until", "2026-04-04T00:00:00Z", "FREQ=DAILY;UNTIL=20260406T000000Z", "NEEDS-ACTION"},
		{"completed", "2026-04-01", "FREQ=DAILY", "COMPLETED"},
	} {
		if _, err := todoSvc.Create(ctx, todo.CreateParams{
			CalendarID: 1, Summary: tc.summary, DueDate: tc.due,
			RecurrenceRule: tc.rule, Status: tc.status,
		}); err != nil {
			t.Fatalf("create %s: %v", tc.summary, err)
		}
	}

	open, err := recurSvc.ListFilteredTodos(ctx, TodoListParams{From: from, HideCompleted: true})
	if err != nil {
		t.Fatalf("ListFilteredTodos open: %v", err)
	}
	counts := countBySummary(open, func(td todo.Todo) string { return td.Summary })
	if counts["infinite"] != 30 || counts["counted"] != 3 || counts["until"] != 3 || counts["completed"] != 0 {
		t.Fatalf("open counts = %v, want infinite:30 counted:3 until:3 completed:0", counts)
	}

	bounded, err := recurSvc.ListFilteredTodos(ctx, TodoListParams{From: from, To: from.AddDate(0, 0, 30), HideCompleted: true})
	if err != nil {
		t.Fatalf("ListFilteredTodos bounded: %v", err)
	}
	assertSameSet(t, "open and bounded recurring todos", recurringTodoKeys(open), recurringTodoKeys(bounded))

	completed, err := recurSvc.ListFilteredTodos(ctx, TodoListParams{From: from, Status: "COMPLETED"})
	if err != nil {
		t.Fatalf("ListFilteredTodos completed: %v", err)
	}
	if got := countBySummary(completed, func(td todo.Todo) string { return td.Summary })["completed"]; got != 30 {
		t.Fatalf("completed instances = %d, want 30", got)
	}
}

func TestListFilteredJournalsOpenUpperBoundExpandsRecurring(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	journalSvc := journal.NewService(db, q)
	recurSvc := NewService(db, q)
	ctx := context.Background()
	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		summary string
		start   string
		rule    string
		status  string
	}{
		{"infinite", "2026-04-01", "FREQ=DAILY", "FINAL"},
		{"counted", "2026-04-02", "FREQ=DAILY;COUNT=3", "FINAL"},
		{"until", "2026-04-04T00:00:00Z", "FREQ=DAILY;UNTIL=20260406T000000Z", "FINAL"},
		{"draft", "2026-04-01", "FREQ=DAILY", "DRAFT"},
		{"cancelled", "2026-04-01", "FREQ=DAILY", "CANCELLED"},
	} {
		if _, err := journalSvc.Create(ctx, journal.CreateParams{
			CalendarID: 1, Summary: tc.summary, StartDate: tc.start,
			RecurrenceRule: tc.rule, Status: tc.status,
		}); err != nil {
			t.Fatalf("create %s: %v", tc.summary, err)
		}
	}

	open, err := recurSvc.ListFilteredJournals(ctx, JournalListParams{From: from, HideCancelled: true})
	if err != nil {
		t.Fatalf("ListFilteredJournals open: %v", err)
	}
	counts := countBySummary(open, func(j journal.Journal) string { return j.Summary })
	if counts["infinite"] != 30 || counts["counted"] != 3 || counts["until"] != 3 || counts["draft"] != 30 || counts["cancelled"] != 0 {
		t.Fatalf("open counts = %v, want infinite:30 counted:3 until:3 draft:30 cancelled:0", counts)
	}

	bounded, err := recurSvc.ListFilteredJournals(ctx, JournalListParams{From: from, To: from.AddDate(0, 0, 30), HideCancelled: true})
	if err != nil {
		t.Fatalf("ListFilteredJournals bounded: %v", err)
	}
	assertSameSet(t, "open and bounded recurring journals", recurringJournalKeys(open), recurringJournalKeys(bounded))

	draft, err := recurSvc.ListFilteredJournals(ctx, JournalListParams{From: from, Status: "DRAFT"})
	if err != nil {
		t.Fatalf("ListFilteredJournals draft: %v", err)
	}
	if got := countBySummary(draft, func(j journal.Journal) string { return j.Summary })["draft"]; got != 30 {
		t.Fatalf("draft instances = %d, want 30", got)
	}
}

func TestListFilteredEventsOpenUpperBoundExpandsRecurring(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	eventSvc := event.NewService(db, q)
	recurSvc := NewService(db, q)
	ctx := context.Background()
	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	for _, p := range []event.CreateParams{
		{CalendarID: 1, Title: "Endless", StartTime: from, EndTime: from.Add(time.Hour), RecurrenceRule: "FREQ=DAILY"},
		{CalendarID: 1, Title: "Three", StartTime: from, EndTime: from.Add(time.Hour), RecurrenceRule: "FREQ=DAILY;COUNT=3"},
		{CalendarID: 1, Title: "Single", StartTime: from.AddDate(0, 6, 0), EndTime: from.AddDate(0, 6, 0).Add(time.Hour)},
	} {
		if _, err := eventSvc.Create(ctx, p); err != nil {
			t.Fatalf("create event: %v", err)
		}
	}

	got, err := recurSvc.ListFilteredEvents(ctx, EventListParams{From: from})
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	counts := countBySummary(got, func(e event.Event) string { return e.Title })
	if counts["Endless"] != 30 || counts["Three"] != 3 || counts["Single"] != 1 {
		t.Errorf("open counts = %v, want 30 Endless, 3 Three, 1 Single", counts)
	}
}

func TestListFilteredOpenUpperBoundKeepsExceptionsAndOverrides(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	todoSvc := todo.NewService(db, q)
	journalSvc := journal.NewService(db, q)
	recurSvc := NewService(db, q)
	ctx := context.Background()
	from := time.Date(2026, 4, 6, 0, 0, 0, 0, time.UTC)

	todoMaster, err := todoSvc.Create(ctx, todo.CreateParams{
		CalendarID: 1, Summary: "Weekly todo", DueDate: "2026-04-06",
		RecurrenceRule: "FREQ=WEEKLY;BYDAY=MO", ExDates: "2026-04-13T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create todo master: %v", err)
	}
	if _, err := todoSvc.UpsertByUID(ctx, todo.UpsertParams{
		UID: todoMaster.UID, CalendarID: 1, Summary: "Todo moved", DueDate: "2026-04-22",
		RecurrenceID: "2026-04-20T00:00:00Z",
	}); err != nil {
		t.Fatalf("create todo override: %v", err)
	}

	journalMaster, err := journalSvc.Create(ctx, journal.CreateParams{
		CalendarID: 1, Summary: "Weekly journal", StartDate: "2026-04-06",
		RecurrenceRule: "FREQ=WEEKLY;BYDAY=MO", ExDates: "2026-04-13T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("create journal master: %v", err)
	}
	if _, err := journalSvc.UpsertByUID(ctx, journal.UpsertParams{
		UID: journalMaster.UID, CalendarID: 1, Summary: "Journal moved", StartDate: "2026-04-22",
		RecurrenceID: "2026-04-20T00:00:00Z",
	}); err != nil {
		t.Fatalf("create journal override: %v", err)
	}

	todos, err := recurSvc.ListFilteredTodos(ctx, TodoListParams{From: from})
	if err != nil {
		t.Fatalf("ListFilteredTodos: %v", err)
	}
	wantTodos := []string{
		"Todo moved@2026-04-22",
		"Weekly todo@2026-04-06",
		"Weekly todo@2026-04-27",
		"Weekly todo@2026-05-04",
	}
	assertSameSet(t, "open todo exceptions and overrides", recurringTodoKeys(todos), wantTodos)

	journals, err := recurSvc.ListFilteredJournals(ctx, JournalListParams{From: from})
	if err != nil {
		t.Fatalf("ListFilteredJournals: %v", err)
	}
	wantJournals := []string{
		"Journal moved@2026-04-22",
		"Weekly journal@2026-04-06",
		"Weekly journal@2026-04-27",
		"Weekly journal@2026-05-04",
	}
	assertSameSet(t, "open journal exceptions and overrides", recurringJournalKeys(journals), wantJournals)
}

func TestListFilteredOpenUpperBoundKeepsFloatingAndZonedTimes(t *testing.T) {
	nyc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("America/New_York timezone not available")
	}
	testutil.ForEachLocalZone(t, func(t *testing.T) {
		db, q := testutil.NewTestDB(t)
		todoSvc := todo.NewService(db, q)
		journalSvc := journal.NewService(db, q)
		recurSvc := NewService(db, q)
		ctx := context.Background()

		if _, err := todoSvc.Create(ctx, todo.CreateParams{
			CalendarID: 1, Summary: "floating todo", DueDate: "2026-10-24",
			RecurrenceRule: "FREQ=DAILY",
		}); err != nil {
			t.Fatalf("create floating todo: %v", err)
		}
		if _, err := journalSvc.Create(ctx, journal.CreateParams{
			CalendarID: 1, Summary: "floating journal", StartDate: "2026-10-24",
			RecurrenceRule: "FREQ=DAILY",
		}); err != nil {
			t.Fatalf("create floating journal: %v", err)
		}

		zonedStart := time.Date(2026, 3, 1, 14, 0, 0, 0, time.UTC).Format(time.RFC3339)
		if _, err := todoSvc.Create(ctx, todo.CreateParams{
			CalendarID: 1, Summary: "zoned todo", DueDate: zonedStart,
			RecurrenceRule: "FREQ=WEEKLY;COUNT=4", Timezone: "America/New_York",
		}); err != nil {
			t.Fatalf("create zoned todo: %v", err)
		}
		if _, err := journalSvc.Create(ctx, journal.CreateParams{
			CalendarID: 1, Summary: "zoned journal", StartDate: zonedStart,
			RecurrenceRule: "FREQ=WEEKLY;COUNT=4", Timezone: "America/New_York",
		}); err != nil {
			t.Fatalf("create zoned journal: %v", err)
		}

		floatingFrom := time.Date(2026, 10, 24, 0, 0, 0, 0, time.Local)
		todos, err := recurSvc.ListFilteredTodos(ctx, TodoListParams{From: floatingFrom})
		if err != nil {
			t.Fatalf("ListFilteredTodos floating: %v", err)
		}
		if got := countBySummary(todos, func(td todo.Todo) string { return td.Summary })["floating todo"]; got != 30 {
			t.Fatalf("floating todo instances = %d, want 30", got)
		}
		journals, err := recurSvc.ListFilteredJournals(ctx, JournalListParams{From: floatingFrom})
		if err != nil {
			t.Fatalf("ListFilteredJournals floating: %v", err)
		}
		if got := countBySummary(journals, func(j journal.Journal) string { return j.Summary })["floating journal"]; got != 30 {
			t.Fatalf("floating journal instances = %d, want 30", got)
		}

		zonedFrom := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		zonedTodos, err := recurSvc.ListFilteredTodos(ctx, TodoListParams{From: zonedFrom})
		if err != nil {
			t.Fatalf("ListFilteredTodos zoned: %v", err)
		}
		zonedJournals, err := recurSvc.ListFilteredJournals(ctx, JournalListParams{From: zonedFrom})
		if err != nil {
			t.Fatalf("ListFilteredJournals zoned: %v", err)
		}
		if got := countBySummary(zonedTodos, func(td todo.Todo) string { return td.Summary })["zoned todo"]; got != 4 {
			t.Fatalf("zoned todo instances = %d, want 4", got)
		}
		if got := countBySummary(zonedJournals, func(j journal.Journal) string { return j.Summary })["zoned journal"]; got != 4 {
			t.Fatalf("zoned journal instances = %d, want 4", got)
		}
		for _, td := range zonedTodos {
			if td.Summary == "zoned todo" && td.ParseDueDate().In(nyc).Hour() != 9 {
				t.Fatalf("zoned todo due %s is not 9:00 in New York", td.DueDate)
			}
		}
		for _, j := range zonedJournals {
			if j.Summary == "zoned journal" && j.ParseStartDate().In(nyc).Hour() != 9 {
				t.Fatalf("zoned journal start %s is not 9:00 in New York", j.StartDate)
			}
		}
	})
}
