package trash

import (
	"context"
	"errors"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/testutil"
	"github.com/douglasdemoura/chroncal/internal/todo"
)

// TestRestoreAllSkipsGoneTodoAndJournalEntries checks that RestoreAll
// continues after an entry that another process restored. The todo service
// and the journal service give their own ErrNotDeleted. RestoreAll must not
// stop the passes on these errors.
func TestRestoreAllSkipsGoneTodoAndJournalEntries(t *testing.T) {
	cases := []struct {
		name   string
		create func(ctx context.Context, todos *todo.Service, journals *journal.Service, summary string) (int64, error)
		del    func(ctx context.Context, todos *todo.Service, journals *journal.Service, id int64) error
		live   func(ctx context.Context, todos *todo.Service, journals *journal.Service, id int64) error
	}{
		{
			name: "todo",
			create: func(ctx context.Context, todos *todo.Service, _ *journal.Service, summary string) (int64, error) {
				td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: summary})
				return td.ID, err
			},
			del: func(ctx context.Context, todos *todo.Service, _ *journal.Service, id int64) error {
				return todos.Delete(ctx, id)
			},
			live: func(ctx context.Context, todos *todo.Service, _ *journal.Service, id int64) error {
				_, err := todos.Get(ctx, id)
				return err
			},
		},
		{
			name: "journal",
			create: func(ctx context.Context, _ *todo.Service, journals *journal.Service, summary string) (int64, error) {
				j, err := journals.Create(ctx, journal.CreateParams{CalendarID: 1, Summary: summary, StartDate: "2026-05-03"})
				return j.ID, err
			},
			del: func(ctx context.Context, _ *todo.Service, journals *journal.Service, id int64) error {
				return journals.Delete(ctx, id)
			},
			live: func(ctx context.Context, _ *todo.Service, journals *journal.Service, id int64) error {
				_, err := journals.Get(ctx, id)
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, q := testutil.NewTestDB(t)
			todos := todo.NewService(db, q)
			journals := journal.NewService(db, q)
			svc := NewService(event.NewService(db, q), todos, journals)
			ctx := context.Background()

			a, err := tc.create(ctx, todos, journals, "A")
			if err != nil {
				t.Fatalf("create A: %v", err)
			}
			b, err := tc.create(ctx, todos, journals, "B")
			if err != nil {
				t.Fatalf("create B: %v", err)
			}
			for _, id := range []int64{a, b} {
				if err := tc.del(ctx, todos, journals, id); err != nil {
					t.Fatalf("delete %d: %v", id, err)
				}
			}
			entries, err := svc.List(ctx, 1)
			if err != nil || len(entries) != 2 {
				t.Fatalf("List = %+v, %v; want 2 entries", entries, err)
			}
			byID := map[int64]Entry{}
			for _, e := range entries {
				byID[e.ID] = e
			}
			// Another process restores A after the read of the trash.
			if err := svc.Restore(ctx, byID[a]); err != nil {
				t.Fatalf("restore A: %v", err)
			}
			n, err := svc.RestoreAll(ctx, []Entry{byID[a], byID[b]})
			if err != nil {
				t.Fatalf("RestoreAll = %d, %v; want 2, nil", n, err)
			}
			if n != 2 {
				t.Fatalf("RestoreAll = %d, want 2", n)
			}
			if err := tc.live(ctx, todos, journals, b); err != nil {
				t.Fatalf("B is not live after RestoreAll: %v", err)
			}
		})
	}
}

// TestRestoreAllKeepsErrorOfPurgedEntry checks that RestoreAll does not count
// a todo or a journal that another process purged as restored. RestoreAll
// restores the other entries and returns the ErrNotDeleted of the purged
// entry.
func TestRestoreAllKeepsErrorOfPurgedEntry(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	todos := todo.NewService(db, q)
	journals := journal.NewService(db, q)
	svc := NewService(event.NewService(db, q), todos, journals)
	ctx := context.Background()

	td, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "T"})
	if err != nil {
		t.Fatalf("create todo: %v", err)
	}
	j, err := journals.Create(ctx, journal.CreateParams{CalendarID: 1, Summary: "J", StartDate: "2026-05-03"})
	if err != nil {
		t.Fatalf("create journal: %v", err)
	}
	keep, err := todos.Create(ctx, todo.CreateParams{CalendarID: 1, Summary: "K"})
	if err != nil {
		t.Fatalf("create todo: %v", err)
	}
	for _, id := range []int64{td.ID, keep.ID} {
		if err := todos.Delete(ctx, id); err != nil {
			t.Fatalf("delete todo %d: %v", id, err)
		}
	}
	if err := journals.Delete(ctx, j.ID); err != nil {
		t.Fatalf("delete journal: %v", err)
	}
	entries, err := svc.List(ctx, 1)
	if err != nil || len(entries) != 3 {
		t.Fatalf("List = %+v, %v; want 3 entries", entries, err)
	}
	// Another process purges the todo T and the journal J after the read
	// of the trash.
	if err := todos.PurgeByID(ctx, td.ID); err != nil {
		t.Fatalf("purge todo: %v", err)
	}
	if err := journals.PurgeByID(ctx, j.ID); err != nil {
		t.Fatalf("purge journal: %v", err)
	}
	n, err := svc.RestoreAll(ctx, entries)
	if n != 1 {
		t.Fatalf("RestoreAll = %d, %v; want 1", n, err)
	}
	if !errors.Is(err, todo.ErrNotDeleted) && !errors.Is(err, journal.ErrNotDeleted) {
		t.Fatalf("RestoreAll error = %v; want the ErrNotDeleted of a purged entry", err)
	}
	if _, err := todos.Get(ctx, keep.ID); err != nil {
		t.Fatalf("K is not live after RestoreAll: %v", err)
	}
}
