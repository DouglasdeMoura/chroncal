package trash

import (
	"context"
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
