package sync

import (
	"context"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/storage"
)

// TestEnginePullFailedSyncRowIsRetried covers issue #1023. The import of a
// body succeeds, and the write of its sync row fails. The pull must count
// the resource as failed: the sync token stays, and the next pull imports
// the body again. The failed import must leave no dirty mark, or the next
// push gets 412 and records a conflict between two equal bodies.
func TestEnginePullFailedSyncRowIsRetried(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, uid, href string }{
		{"known resource", "stuck", knownMissHref},
		{"first pull", "fresh", "/calendar/fresh.ics"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			engine, db, q := newTestEngine(t)
			ctx := context.Background()
			calendarID := seedKnownMissCalendar(t, db, q)

			// Only the sync row of the import carries the etag of the server.
			if _, err := db.ExecContext(ctx, `CREATE TRIGGER fail_sync_row BEFORE INSERT ON sync_resources
				WHEN NEW.etag = 'etag' BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
				t.Fatalf("create trigger: %v", err)
			}
			client := newScriptedClient(t,
				func(string) string { return syncCollectionXML("tok1", tt.href) },
				func(int, string) string {
					return multigetXML(map[string]string{tt.href: testEventICS(tt.uid, "New title")}, nil)
				})

			res, err := engine.pull(ctx, client, calendarID, "/calendar/", ConflictPrompt)
			if err != nil {
				t.Fatalf("pull: %v", err)
			}
			if len(res.errors) != 1 || res.pulled != 0 {
				t.Errorf("pull = %d pulled, errors %v; want 0 and one incomplete-pull error", res.pulled, res.errors)
			}
			if got := calendarToken(t, q, calendarID); got != "" {
				t.Errorf("sync token = %q after a failed sync row, want it withheld", got)
			}
			if dirty, err := q.ListDirtySyncResources(ctx, calendarID); err != nil || len(dirty) != 0 {
				t.Errorf("dirty rows = %+v, %v; want none", dirty, err)
			}

			if _, err := db.ExecContext(ctx, `DROP TRIGGER fail_sync_row`); err != nil {
				t.Fatalf("drop trigger: %v", err)
			}
			res, err = engine.pull(ctx, client, calendarID, "/calendar/", ConflictPrompt)
			if err != nil || len(res.errors) != 0 || res.pulled != 1 {
				t.Fatalf("second pull = %+v, %v; want one clean import", res, err)
			}
			if got := calendarToken(t, q, calendarID); got != "tok1" {
				t.Errorf("sync token = %q, want tok1", got)
			}
			sr, err := q.GetSyncResource(ctx, storage.GetSyncResourceParams{CalendarID: calendarID, Uid: tt.uid})
			if err != nil || sr.Etag != "etag" || sr.RemoteUrl != tt.href || sr.Dirty != 0 {
				t.Errorf("sync row = %+v, %v; want a clean row with the server etag", sr, err)
			}
		})
	}
}
