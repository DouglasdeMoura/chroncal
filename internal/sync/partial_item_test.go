package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/todo"
)

// unreadOverride returns an override of uid on the second day of
// createSeries that the import cannot read.
func unreadOverride(uid string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260401T000000Z\r\nRECURRENCE-ID:20260519T090000Z\r\nDTSTART:broken\r\nSUMMARY:Unread part\r\nEND:VEVENT\r\n"
}

// addRemotePart appends part to the object at path, as another client does.
func addRemotePart(srv *icloudFakeServer, path, part string) {
	srv.setRemoteBody(path, strings.Replace(srv.body(path), "END:VCALENDAR", part+"END:VCALENDAR", 1))
}

// partialSeries gives a pushed series in calA whose server object holds an
// override that the import cannot read. The last pull read it.
func partialSeries(t *testing.T, engine *Engine, srv *icloudFakeServer, calA int64) (master event.Event, path string) {
	t.Helper()
	master = createSeries(t, engine, calA)
	cleanPush(t, engine, calA)
	path = "/cal/a/" + master.UID + ".ics"
	addRemotePart(srv, path, unreadOverride(master.UID))
	pullSource(t, engine, srv, calA, master.UID)
	return master, path
}

// uncheckedSeries gives a pushed series in calA with a sync row from before
// migration 069.
func uncheckedSeries(t *testing.T, engine *Engine, q *storage.Queries, calA int64) (master event.Event, path string) {
	t.Helper()
	master = createSeries(t, engine, calA)
	cleanPush(t, engine, calA)
	path = "/cal/a/" + master.UID + ".ics"
	setState(t, q, calA, master.UID, storage.ImportUnchecked)
	return master, path
}

// seenEtag stores the current etag of the object at path in the sync row, as
// a pull of an older build did.
func seenEtag(t *testing.T, q *storage.Queries, srv *icloudFakeServer, calID int64, uid, path string) {
	t.Helper()
	if err := q.SetSyncResourceEtag(context.Background(), storage.SetSyncResourceEtagParams{Etag: strings.Trim(srv.etag(path), `"`), CalendarID: calID, Uid: uid}); err != nil {
		t.Fatal(err)
	}
}

func setState(t *testing.T, q *storage.Queries, calID int64, uid string, state int64) {
	t.Helper()
	if err := q.SetSyncResourceImportState(context.Background(), storage.SetSyncResourceImportStateParams{ImportState: state, CalendarID: calID, Uid: uid}); err != nil {
		t.Fatal(err)
	}
}

func syncRow(t *testing.T, q *storage.Queries, calID int64, uid string) storage.SyncResource {
	t.Helper()
	sr, err := q.GetSyncResource(context.Background(), storage.GetSyncResourceParams{CalendarID: calID, Uid: uid})
	if err != nil {
		t.Fatalf("GetSyncResource: %v", err)
	}
	return sr
}

func seriesParams(master event.Event, title string) event.UpdateParams {
	return event.UpdateParams{
		CalendarID: master.CalendarID, Title: title, StartTime: master.StartTime, EndTime: master.EndTime,
		RecurrenceRule: master.RecurrenceRule, Status: master.Status, Transp: master.Transp, Class: master.Class,
	}
}

func renameSeries(t *testing.T, engine *Engine, master event.Event, title string) {
	t.Helper()
	if _, err := engine.events.Update(context.Background(), master.ID, seriesParams(master, title)); err != nil {
		t.Fatalf("Update: %v", err)
	}
}

func wantBody(t *testing.T, srv *icloudFakeServer, path string, want ...string) {
	t.Helper()
	body := srv.body(path)
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("object %s has no %q:\n%s", path, w, body)
		}
	}
}

func cleanPush(t *testing.T, engine *Engine, calID int64) *SyncResult {
	t.Helper()
	res, err := engine.PushLocalEdits(context.Background(), calID)
	if err != nil || len(res.Errors) != 0 || res.Conflicts != 0 {
		t.Fatalf("push = %+v, %v; want a clean push", res, err)
	}
	return res
}

// dumpDB returns the text of each row of each table.
func dumpDB(t *testing.T, db *sql.DB) string {
	t.Helper()
	names := queryStrings(t, db, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT LIKE '%_fts%' ORDER BY name`)
	var b strings.Builder
	for _, name := range names {
		dumpTable(t, db, &b, name)
	}
	return b.String()
}

func dumpTable(t *testing.T, db *sql.DB, b *strings.Builder, name string) {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `SELECT * FROM `+name) //nolint:gosec // table names from the schema
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(b, name, vals)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func queryStrings(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestPartialItemRefusesEachEdit runs each edit path of each domain on a
// partial item. Each one is refused, and the database stays the same (issue
// #1022).
func TestPartialItemRefusesEachEdit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, _, calA, calB := newICloudPairEngine(t)
	evs, tds, jns := engine.events, engine.todos, engine.journals

	master := createSeries(t, engine, calA)
	day := func(n int) time.Time { return master.StartTime.AddDate(0, 0, n) }
	occ := func(n int, title string) event.UpdateParams {
		return event.UpdateParams{CalendarID: calA, Title: title, StartTime: day(n), EndTime: day(n).Add(time.Hour)}
	}
	over, err := evs.UpdateInstance(ctx, calA, master.UID, day(1), occ(1, "Override"))
	if err != nil {
		t.Fatal(err)
	}
	gone, err := evs.UpdateInstance(ctx, calA, master.UID, day(3), occ(3, "Gone"))
	if err != nil {
		t.Fatal(err)
	}
	undo, err := evs.DeleteInstanceWithUndo(ctx, calA, master.UID, day(3))
	if err != nil {
		t.Fatal(err)
	}

	const recID, goneID = "2026-05-19T09:00:00Z", "2026-05-20T09:00:00Z"
	td, err := tds.Create(ctx, todo.CreateParams{CalendarID: calA, Summary: "Todo", StartDate: "2026-05-18T09:00:00Z", DueDate: "2026-05-18T10:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	tdOver, err := tds.CreateOverride(ctx, td.UID, recID, todo.UpdateParams{Summary: "Override", DueDate: "2026-05-19T11:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	tdGone, err := tds.DeleteInstance(ctx, td.UID, goneID, todo.UpdateParams{Summary: "Gone", DueDate: "2026-05-20T11:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	jn, err := jns.Create(ctx, journal.CreateParams{CalendarID: calA, Summary: "Journal", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	jnOver, err := jns.CreateOverride(ctx, jn.UID, recID, journal.UpdateParams{Summary: "Override", StartDate: "2026-05-19T11:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	jnGone, err := jns.DeleteInstance(ctx, jn.UID, goneID, journal.UpdateParams{Summary: "Gone", StartDate: "2026-05-20T11:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{master.UID, td.UID, jn.UID} {
		setState(t, q, calA, uid, storage.ImportPartial)
	}

	people := []model.Attendee{{Email: "guest@example.com", RSVPStatus: "ACCEPTED", Role: "REQ-PARTICIPANT"}}
	alarms := []model.Alarm{{Action: "DISPLAY", TriggerValue: "-PT5M", Description: "x", Related: "START"}}
	files := []model.Attachment{{URI: "https://example.com/a"}}
	rels := []model.Relation{{RelType: "PARENT", RelUID: "x"}}
	xs := []model.XProperty{{Name: "X-A", Value: "b", Params: "{}"}}
	move := seriesParams(master, "Moved")
	move.CalendarID = calB
	synced := storage.NewImport(true)
	first := func(_ any, err error) error { return err }

	for name, edit := range map[string]func() error{
		"event edit": func() error { return first(evs.Update(ctx, master.ID, seriesParams(master, "New"))) },
		"event edit with people": func() error {
			return first(evs.UpdateWithRelations(ctx, master.ID, seriesParams(master, "New"), people, alarms))
		},
		"event override edit":     func() error { return first(evs.Update(ctx, over.ID, occ(1, "New"))) },
		"event occurrence edit":   func() error { return first(evs.UpdateInstance(ctx, calA, master.UID, day(2), occ(2, "New"))) },
		"event following edit":    func() error { return first(evs.UpdateFromInstance(ctx, calA, master.UID, day(2), occ(2, "New"))) },
		"event occurrence delete": func() error { return evs.DeleteInstance(ctx, calA, master.UID, day(2)) },
		"event override delete":   func() error { return evs.Delete(ctx, over.ID) },
		"event following delete":  func() error { return evs.DeleteFromInstance(ctx, calA, master.UID, day(2)) },
		"event undo":              func() error { return evs.RestoreUndo(ctx, undo) },
		"event restore":           func() error { return evs.RestoreByID(ctx, gone.ID) },
		"event move":              func() error { return first(evs.Update(ctx, master.ID, move)) },
		"event import": func() error {
			return first(evs.UpsertByUID(ctx, event.UpsertParams{UID: master.UID, CalendarID: calA, Title: "New", StartTime: day(0), EndTime: day(0).Add(time.Hour), Import: synced}))
		},
		"event RSVP":        func() error { return evs.ReplaceAttendees(ctx, master.ID, people) },
		"event alarms":      func() error { return evs.ReplaceAlarms(ctx, master.ID, alarms) },
		"event attachments": func() error { return evs.ReplaceAttachments(ctx, master.ID, files) },
		"event comments":    func() error { return evs.ReplaceComments(ctx, master.ID, []string{"x"}) },
		"event contacts":    func() error { return evs.ReplaceContacts(ctx, master.ID, []string{"x"}) },
		"event resources":   func() error { return evs.ReplaceResources(ctx, master.ID, []string{"x"}) },
		"event relations":   func() error { return evs.ReplaceRelations(ctx, master.ID, rels) },
		"event x-props":     func() error { return evs.ReplaceXProperties(ctx, master.ID, xs) },

		"todo edit": func() error {
			return first(tds.Update(ctx, td.ID, todo.UpdateParams{CalendarID: calA, Summary: "New"}))
		},
		"todo complete": func() error { return first(tds.Complete(ctx, td.ID)) },
		"todo occurrence edit": func() error {
			return first(tds.CreateOverride(ctx, td.UID, "2026-05-21T09:00:00Z", todo.UpdateParams{Summary: "New"}))
		},
		"todo occurrence delete": func() error {
			return first(tds.DeleteInstance(ctx, td.UID, "2026-05-21T09:00:00Z", todo.UpdateParams{Summary: "New"}))
		},
		"todo override delete": func() error { return tds.Delete(ctx, tdOver.ID) },
		"todo restore":         func() error { return tds.RestoreByID(ctx, tdGone.ID) },
		"todo restore by UID":  func() error { return tds.RestoreByUID(ctx, td.UID) },
		"todo move": func() error {
			return first(tds.Update(ctx, td.ID, todo.UpdateParams{CalendarID: calB, Summary: "New"}))
		},
		"todo import": func() error {
			return first(tds.UpsertByUID(ctx, todo.UpsertParams{UID: td.UID, CalendarID: calA, Summary: "New", Import: synced}))
		},
		"todo attendees":   func() error { return tds.ReplaceAttendees(ctx, td.ID, people) },
		"todo alarms":      func() error { return tds.ReplaceAlarms(ctx, td.ID, alarms) },
		"todo attachments": func() error { return tds.ReplaceAttachments(ctx, td.ID, files) },
		"todo comments":    func() error { return tds.ReplaceComments(ctx, td.ID, []string{"x"}) },
		"todo contacts":    func() error { return tds.ReplaceContacts(ctx, td.ID, []string{"x"}) },
		"todo resources":   func() error { return tds.ReplaceResources(ctx, td.ID, []string{"x"}) },
		"todo relations":   func() error { return tds.ReplaceRelations(ctx, td.ID, rels) },
		"todo x-props":     func() error { return tds.ReplaceXProperties(ctx, td.ID, xs) },

		"journal edit": func() error {
			return first(jns.Update(ctx, jn.ID, journal.UpdateParams{CalendarID: calA, Summary: "New"}))
		},
		"journal occurrence edit": func() error {
			return first(jns.CreateOverride(ctx, jn.UID, "2026-05-21T09:00:00Z", journal.UpdateParams{Summary: "New"}))
		},
		"journal occurrence delete": func() error {
			return first(jns.DeleteInstance(ctx, jn.UID, "2026-05-21T09:00:00Z", journal.UpdateParams{Summary: "New"}))
		},
		"journal override delete": func() error { return jns.Delete(ctx, jnOver.ID) },
		"journal restore":         func() error { return jns.RestoreByID(ctx, jnGone.ID) },
		"journal restore by UID":  func() error { return jns.RestoreByUID(ctx, jn.UID) },
		"journal move": func() error {
			return first(jns.Update(ctx, jn.ID, journal.UpdateParams{CalendarID: calB, Summary: "New"}))
		},
		"journal import": func() error {
			return first(jns.UpsertByUID(ctx, journal.UpsertParams{UID: jn.UID, CalendarID: calA, Summary: "New", Import: synced}))
		},
		"journal attendees":   func() error { return jns.ReplaceAttendees(ctx, jn.ID, people) },
		"journal attachments": func() error { return jns.ReplaceAttachments(ctx, jn.ID, files) },
		"journal comments":    func() error { return jns.ReplaceComments(ctx, jn.ID, []string{"x"}) },
		"journal contacts":    func() error { return jns.ReplaceContacts(ctx, jn.ID, []string{"x"}) },
		"journal relations":   func() error { return jns.ReplaceRelations(ctx, jn.ID, rels) },
		"journal x-props":     func() error { return jns.ReplaceXProperties(ctx, jn.ID, xs) },
	} {
		before := dumpDB(t, engine.db)
		if err := edit(); !errors.Is(err, storage.ErrPartialItem) {
			t.Errorf("%s = %v, want ErrPartialItem", name, err)
		}
		if dumpDB(t, engine.db) != before {
			t.Errorf("%s changed the database", name)
		}
	}
}

// TestPartialItemWholeDelete deletes a partial item. An undo before the push
// brings it back and keeps the lock. A push sends the DELETE.
func TestPartialItemWholeDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, path := partialSeries(t, engine, srv, calA)

	undo, err := engine.events.DeleteSeriesWithUndo(ctx, calA, master.UID)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := engine.events.RestoreUndo(ctx, undo); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if _, err := engine.events.Get(ctx, master.ID); err != nil {
		t.Fatalf("event after the undo: %v", err)
	}
	if sr := syncRow(t, q, calA, master.UID); sr.Dirty != 0 || sr.ImportState != storage.ImportPartial {
		t.Fatalf("sync row after the undo = %+v, want clean and partial", sr)
	}
	cleanPush(t, engine, calA)
	wantBody(t, srv, path, "SUMMARY:Unread part")

	if err := engine.events.DeleteSeries(ctx, calA, master.UID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	cleanPush(t, engine, calA)
	if srv.has(path) {
		t.Error("the object stays on the server after the delete")
	}
}

// TestPartialTodoAndJournalUndo restores a deleted partial series row by row,
// in both orders, and by UID.
func TestPartialTodoAndJournalUndo(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, _, calA, _ := newICloudPairEngine(t)
	const recID = "2026-05-19T09:00:00Z"
	td, err := engine.todos.Create(ctx, todo.CreateParams{CalendarID: calA, Summary: "Todo", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	tdOver, err := engine.todos.CreateOverride(ctx, td.UID, recID, todo.UpdateParams{Summary: "Override", StartDate: recID})
	if err != nil {
		t.Fatal(err)
	}
	jn, err := engine.journals.Create(ctx, journal.CreateParams{CalendarID: calA, Summary: "Journal", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	jnOver, err := engine.journals.CreateOverride(ctx, jn.UID, recID, journal.UpdateParams{Summary: "Override", StartDate: recID})
	if err != nil {
		t.Fatal(err)
	}
	cleanPush(t, engine, calA)
	type domain struct {
		uid              string
		master, override int64
		del, byUID       func(context.Context, string) error
		byID             func(context.Context, int64) error
	}
	for name, d := range map[string]domain{
		"todo":    {td.UID, td.ID, tdOver.ID, engine.todos.DeleteSeries, engine.todos.RestoreByUID, engine.todos.RestoreByID},
		"journal": {jn.UID, jn.ID, jnOver.ID, engine.journals.DeleteSeries, engine.journals.RestoreByUID, engine.journals.RestoreByID},
	} {
		setState(t, q, calA, d.uid, storage.ImportPartial)
		for order, restore := range map[string]func() error{
			"by UID":         func() error { return d.byUID(ctx, d.uid) },
			"master first":   func() error { return errors.Join(d.byID(ctx, d.master), d.byID(ctx, d.override)) },
			"override first": func() error { return errors.Join(d.byID(ctx, d.override), d.byID(ctx, d.master)) },
		} {
			if err := d.del(ctx, d.uid); err != nil {
				t.Fatalf("%s delete: %v", name, err)
			}
			if err := restore(); err != nil {
				t.Errorf("%s restore %s: %v", name, order, err)
			}
			if ts, err := q.ListTombstonesByCalendar(ctx, calA); err != nil || len(ts) != 0 {
				t.Errorf("%s restore %s leaves the tombstones %+v, %v", name, order, ts, err)
			}
			if sr := syncRow(t, q, calA, d.uid); sr.Dirty != 0 {
				t.Errorf("%s restore %s marks the row dirty", name, order)
			}
		}
	}
}

// TestPartialRestoreInTheTrash restores one occurrence of a partial series
// whose master is in the trash. The tombstone of the series stays until the
// master comes back. The restore of an occurrence that an earlier delete hid
// changes the series, so the lock refuses it and nothing changes (issue
// #1022).
func TestPartialRestoreInTheTrash(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	const rec1, rec2 = "2026-05-19T09:00:00Z", "2026-05-20T09:00:00Z"
	td, err := engine.todos.Create(ctx, todo.CreateParams{CalendarID: calA, Summary: "Todo", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	jn, err := engine.journals.Create(ctx, journal.CreateParams{CalendarID: calA, Summary: "Journal", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	overrides := map[string][2]int64{}
	for i, rec := range []string{rec1, rec2} {
		o, err := engine.todos.CreateOverride(ctx, td.UID, rec, todo.UpdateParams{Summary: "Override", StartDate: rec})
		if err != nil {
			t.Fatal(err)
		}
		p, err := engine.journals.CreateOverride(ctx, jn.UID, rec, journal.UpdateParams{Summary: "Override", StartDate: rec})
		if err != nil {
			t.Fatal(err)
		}
		ids := overrides["todo"]
		ids[i] = o.ID
		overrides["todo"] = ids
		ids = overrides["journal"]
		ids[i] = p.ID
		overrides["journal"] = ids
	}
	// The first occurrence goes alone, and the server knows it.
	if err := errors.Join(engine.todos.Delete(ctx, overrides["todo"][0]), engine.journals.Delete(ctx, overrides["journal"][0])); err != nil {
		t.Fatal(err)
	}
	cleanPush(t, engine, calA)

	for _, d := range []struct {
		name, uid string
		master    int64
		del       func(context.Context, string) error
		byID      func(context.Context, int64) error
	}{
		{"todo", td.UID, td.ID, engine.todos.DeleteSeries, engine.todos.RestoreByID},
		{"journal", jn.UID, jn.ID, engine.journals.DeleteSeries, engine.journals.RestoreByID},
	} {
		setState(t, q, calA, d.uid, storage.ImportPartial)
		if err := d.del(ctx, d.uid); err != nil {
			t.Fatalf("%s delete: %v", d.name, err)
		}
		tombstones := func() int {
			ts, err := q.ListTombstonesByCalendar(ctx, calA)
			if err != nil {
				t.Fatal(err)
			}
			return len(ts)
		}
		before := dumpDB(t, engine.db)
		if err := d.byID(ctx, overrides[d.name][0]); !errors.Is(err, storage.ErrPartialItem) {
			t.Errorf("%s restore of an earlier delete = %v, want ErrPartialItem", d.name, err)
		}
		if dumpDB(t, engine.db) != before {
			t.Errorf("%s: the refused restore changed the database", d.name)
		}
		if err := d.byID(ctx, overrides[d.name][1]); err != nil {
			t.Errorf("%s restore of the same delete = %v", d.name, err)
		}
		if n := tombstones(); n != 1 {
			t.Errorf("%s: %d tombstones while the master is in the trash, want 1", d.name, n)
		}
		if err := d.byID(ctx, d.master); err != nil {
			t.Errorf("%s restore of the master = %v", d.name, err)
		}
		if n := tombstones(); n != 0 {
			t.Errorf("%s: %d tombstones after the restore of the master, want none", d.name, n)
		}
		if sr := syncRow(t, q, calA, d.uid); sr.Dirty != 0 {
			t.Errorf("%s: the row is dirty after the undo", d.name)
		}
	}
	cleanPush(t, engine, calA)
	for _, uid := range []string{td.UID, jn.UID} {
		if !srv.has("/cal/a/" + uid + ".ics") {
			t.Errorf("the object of %s is gone from the server", uid)
		}
	}
}

// TestRepairedObjectUnlocksItem repairs the object on the server. The next
// pull unlocks the item, and an edit then reaches the server.
func TestRepairedObjectUnlocksItem(t *testing.T) {
	t.Parallel()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, path := partialSeries(t, engine, srv, calA)
	if sr := syncRow(t, q, calA, master.UID); sr.ImportState != storage.ImportPartial || !strings.Contains(sr.ImportProblem, "VEVENT") {
		t.Fatalf("sync row = %+v, want partial with a reason", sr)
	}
	srv.setRemoteBody(path, strings.Replace(srv.body(path), "DTSTART:broken", "DTSTART:20260519T120000Z", 1))
	pullSource(t, engine, srv, calA, master.UID)
	renameSeries(t, engine, master, "Renamed")
	cleanPush(t, engine, calA)
	wantBody(t, srv, path, "SUMMARY:Renamed", "SUMMARY:Unread part")
}

// noDTStamp is an unread part that the encoder of go-ical rejects too.
func noDTStamp(uid string) string {
	return strings.Replace(unreadOverride(uid), "DTSTAMP:20260401T000000Z\r\n", "", 1)
}

// TestUncheckedItemAsksBeforeTheWrite edits an item whose row is from before
// migration 069. The object has an unread part, so the push sends nothing and
// records a conflict. Each pick settles for good. The whole test runs with a
// body that the encoder rejects, and with an object that holds nothing
// readable of the item.
func TestUncheckedItemAsksBeforeTheWrite(t *testing.T) {
	t.Parallel()
	for _, body := range []string{"part", "unencodable part", "nothing readable", "no calendar data", "empty"} {
		for _, pick := range []string{"local", "server"} {
			t.Run(body+"/"+pick, func(t *testing.T) {
				t.Parallel()
				ctx := context.Background()
				engine, q, srv, calA, _ := newICloudPairEngine(t)
				svc := newICloudPairService(engine, q)
				master, path := uncheckedSeries(t, engine, q, calA)
				switch body {
				case "part":
					addRemotePart(srv, path, unreadOverride(master.UID))
				case "unencodable part":
					addRemotePart(srv, path, noDTStamp(master.UID))
				case "nothing readable":
					srv.setRemoteBody(path, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\n"+strings.Replace(noDTStamp(master.UID), "RECURRENCE-ID:20260519T090000Z\r\n", "", 1)+"END:VCALENDAR\r\n")
				case "no calendar data":
					srv.setRemoteBody(path, "SUMMARY:Unread part\r\nnot a calendar\r\n")
				case "empty":
					srv.setRemoteBody(path, "")
				}
				seenEtag(t, q, srv, calA, master.UID, path)
				renameSeries(t, engine, master, "Renamed")
				puts, _ := srv.counts()
				res, err := engine.PushLocalEdits(ctx, calA)
				if err != nil || res.Conflicts != 1 || len(res.Errors) != 0 {
					t.Fatalf("push = %+v, %v; want one conflict", res, err)
				}
				if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Message, "cannot read") {
					t.Errorf("warnings = %+v, want the reason", res.Warnings)
				}
				if n, _ := srv.counts(); n != puts {
					t.Errorf("the push sent %d PUTs, want none", n-puts)
				}
				conflicts, err := svc.ListConflicts(ctx)
				if err != nil || len(conflicts) != 1 || conflicts[0].ServerUnread == "" {
					t.Fatalf("conflicts = %+v, %v; want one with the reason", conflicts, err)
				}
				warnings, err := svc.ResolveConflict(ctx, conflicts[0].ID, pick)
				if err != nil {
					t.Fatalf("ResolveConflict: %v", err)
				}
				if len(warnings) == 0 {
					t.Error("the pick gives no warning")
				}
				cleanPush(t, engine, calA)
				if pick == "local" {
					wantBody(t, srv, path, "SUMMARY:Renamed")
					if strings.Contains(srv.body(path), "Unread part") {
						t.Error("the unread part is still on the server")
					}
					// The item is editable again.
					renameSeries(t, engine, master, "Again")
					cleanPush(t, engine, calA)
					wantBody(t, srv, path, "SUMMARY:Again")
					return
				}
				if body != "empty" {
					wantBody(t, srv, path, "SUMMARY:Unread part")
				}
				if sr := syncRow(t, q, calA, master.UID); sr.Dirty != 0 || sr.ImportState != storage.ImportPartial {
					t.Errorf("sync row = %+v, want clean and partial", sr)
				}
				if _, err := engine.events.Update(ctx, master.ID, seriesParams(master, "Again")); !errors.Is(err, storage.ErrPartialItem) {
					t.Errorf("edit after the server pick = %v, want ErrPartialItem", err)
				}
				if left, err := svc.ListConflicts(ctx); err != nil || len(left) != 0 {
					t.Errorf("open conflicts = %+v, %v; want none", left, err)
				}
			})
		}
	}
}

// TestUncheckedCompleteItemPushes edits an item from before migration 069
// whose object is complete. The push goes on, and the check runs once.
func TestUncheckedCompleteItemPushes(t *testing.T) {
	t.Parallel()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, path := uncheckedSeries(t, engine, q, calA)
	renameSeries(t, engine, master, "Renamed")
	cleanPush(t, engine, calA)
	wantBody(t, srv, path, "SUMMARY:Renamed")
	if sr := syncRow(t, q, calA, master.UID); sr.ImportState != storage.ImportComplete {
		t.Errorf("import state = %d, want complete", sr.ImportState)
	}
}

// TestDoctorPushRecordsUnreadConflict checks the force path of the doctor. It
// sends nothing, records the conflict, and counts no push failure.
func TestDoctorPushRecordsUnreadConflict(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, path := uncheckedSeries(t, engine, q, calA)
	addRemotePart(srv, path, unreadOverride(master.UID))
	seenEtag(t, q, srv, calA, master.UID, path)
	renameSeries(t, engine, master, "Renamed")
	if _, err := engine.DoctorPush(ctx, calA, master.UID, nil); !errors.Is(err, storage.ErrPartialItem) || !strings.Contains(err.Error(), "sync resolve") {
		t.Fatalf("DoctorPush = %v, want ErrPartialItem with the next step", err)
	}
	wantBody(t, srv, path, "SUMMARY:Unread part")
	if open, err := q.ListSyncConflictsByCalendar(ctx, calA); err != nil || len(open) != 1 || !strings.Contains(open[0].LocalIcal, "Renamed") {
		t.Fatalf("open conflicts = %+v, %v; want one with the local edit", open, err)
	}
	if sr := syncRow(t, q, calA, master.UID); sr.PushFailCount != 0 || sr.Dirty != 1 {
		t.Errorf("sync row = %+v, want dirty with no push failure", sr)
	}
}

// TestServerWinsKeepsUnreadConflictOpen runs server-wins passes over a local
// edit whose server object has an unread part. Nobody changed the server, so
// the pass keeps the edit, and the user picks a side.
func TestServerWinsKeepsUnreadConflictOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, path := uncheckedSeries(t, engine, q, calA)
	addRemotePart(srv, path, unreadOverride(master.UID))
	seenEtag(t, q, srv, calA, master.UID, path)
	renameSeries(t, engine, master, "Renamed")
	res, err := engine.SyncCalendar(ctx, calA, ConflictServerWins)
	if err != nil || res.Conflicts != 1 || res.AutoResolved != 0 || len(res.Errors) != 0 {
		t.Fatalf("server-wins pass = %+v, %v; want one open conflict", res, err)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0].Message, "cannot read") {
		t.Errorf("warnings = %+v, want the reason", res.Warnings)
	}
	if _, err := engine.SyncCalendar(ctx, calA, ConflictServerWins); err != nil {
		t.Fatal(err)
	}
	if got, err := engine.events.Get(ctx, master.ID); err != nil || got.Title != "Renamed" {
		t.Errorf("event = %+v, %v; want the edit", got, err)
	}
	if open, err := q.ListSyncConflictsByCalendar(ctx, calA); err != nil || len(open) != 1 {
		t.Errorf("open conflicts = %+v, %v; want one", open, err)
	}
	wantBody(t, srv, path, "SUMMARY:Unread part")
}

// TestUnreadCheckRetriesAFailedRequest gives an HTTP error for the check. That
// tells nothing about the object, so the push records no conflict.
func TestUnreadCheckRetriesAFailedRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, path := uncheckedSeries(t, engine, q, calA)
	renameSeries(t, engine, master, "Renamed")
	srv.setGetStatus(path, 403)
	res, err := engine.PushLocalEdits(ctx, calA)
	if err != nil || res.Conflicts != 0 || len(res.Errors) != 1 {
		t.Fatalf("push = %+v, %v; want one error and no conflict", res, err)
	}
}

// TestDeleteOfMovedPartialItem moves an unchecked item and deletes the copy
// before the push. The delete is a delete of the whole item, so the source
// object goes, and the item does not come back.
func TestDeleteOfMovedPartialItem(t *testing.T) {
	t.Parallel()
	for _, generic := range []bool{false, true} {
		t.Run(fmt.Sprintf("generic=%v", generic), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			engine, q, srv, calA, calB := newICloudPairEngine(t)
			srv.setGeneric(generic)
			master, source := uncheckedSeries(t, engine, q, calA)
			addRemotePart(srv, source, unreadOverride(master.UID))
			seenEtag(t, q, srv, calA, master.UID, source)
			moved := master
			moved.CalendarID = calB
			renameSeries(t, engine, moved, "Moved")
			if err := engine.events.DeleteSeries(ctx, calB, master.UID); err != nil {
				t.Fatal(err)
			}
			cleanPush(t, engine, calB)
			cleanPush(t, engine, calA)
			if srv.has(source) {
				t.Error("the source object stays on the server")
			}
		})
	}
}

// TestRestoreOfOverrideOnLockedItem restores a deleted override whose EXDATE
// the server owns, on an item that is locked now. The restore changes the
// series, so the lock refuses it.
func TestRestoreOfOverrideOnLockedItem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, _, calA, _ := newICloudPairEngine(t)
	const recID = "2026-05-19T09:00:00Z"
	td, err := engine.todos.Create(ctx, todo.CreateParams{CalendarID: calA, Summary: "Todo", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	tdOver, err := engine.todos.CreateOverride(ctx, td.UID, recID, todo.UpdateParams{Summary: "Override", StartDate: recID})
	if err != nil {
		t.Fatal(err)
	}
	jn, err := engine.journals.Create(ctx, journal.CreateParams{CalendarID: calA, Summary: "Journal", StartDate: "2026-05-18T09:00:00Z", RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatal(err)
	}
	jnOver, err := engine.journals.CreateOverride(ctx, jn.UID, recID, journal.UpdateParams{Summary: "Override", StartDate: recID})
	if err != nil {
		t.Fatal(err)
	}
	// A prune of a pull hides the override and records no EXDATE.
	for _, table := range []string{"todos", "journals"} {
		if _, err := engine.db.ExecContext(ctx, `UPDATE `+table+` SET deleted_at = '2026-05-01T00:00:00Z', delete_token = 9 WHERE recurrence_id != ''`); err != nil {
			t.Fatal(err)
		}
	}
	setState(t, q, calA, td.UID, storage.ImportPartial)
	setState(t, q, calA, jn.UID, storage.ImportPartial)
	before := dumpDB(t, engine.db)
	for name, restore := range map[string]func() error{
		"todo by ID":     func() error { return engine.todos.RestoreByID(ctx, tdOver.ID) },
		"todo by UID":    func() error { return engine.todos.RestoreByUID(ctx, td.UID) },
		"journal by ID":  func() error { return engine.journals.RestoreByID(ctx, jnOver.ID) },
		"journal by UID": func() error { return engine.journals.RestoreByUID(ctx, jn.UID) },
	} {
		if err := restore(); !errors.Is(err, storage.ErrPartialItem) {
			t.Errorf("%s = %v, want ErrPartialItem", name, err)
		}
	}
	if dumpDB(t, engine.db) != before {
		t.Error("a refused restore changed the database")
	}
}

// TestMoveOfUncheckedItem moves an item from before migration 069 whose
// object has an unread part. The source delete does not go out. The push
// records a move conflict, and each pick settles it.
func TestMoveOfUncheckedItem(t *testing.T) {
	t.Parallel()
	for _, generic := range []bool{false, true} {
		for _, pick := range []string{"local", "server"} {
			for _, unencodable := range []bool{false, true} {
				t.Run(fmt.Sprintf("generic=%v/%s/unencodable=%v", generic, pick, unencodable), func(t *testing.T) {
					t.Parallel()
					ctx := context.Background()
					engine, q, srv, calA, calB := newICloudPairEngine(t)
					srv.setGeneric(generic)
					svc := newICloudPairService(engine, q)
					master, source := uncheckedSeries(t, engine, q, calA)
					part := unreadOverride(master.UID)
					if unencodable {
						part = noDTStamp(master.UID)
					}
					addRemotePart(srv, source, part)
					seenEtag(t, q, srv, calA, master.UID, source)
					moved := master
					moved.CalendarID = calB
					renameSeries(t, engine, moved, "Moved")
					conflicts := 0
					for _, cal := range []int64{calB, calA} {
						res, err := engine.PushLocalEdits(ctx, cal)
						if err != nil || len(res.Errors) != 0 {
							t.Fatalf("push = %+v, %v", res, err)
						}
						conflicts += res.Conflicts
					}
					if conflicts != 1 {
						t.Fatalf("conflicts = %d, want 1", conflicts)
					}
					wantBody(t, srv, source, "SUMMARY:Unread part")
					c := wantMoveConflict(t, q, calA, calB, master.UID)
					warnings, err := svc.ResolveConflict(ctx, c.ID, pick)
					if err != nil {
						t.Fatalf("ResolveConflict: %v", err)
					}
					if len(warnings) == 0 {
						t.Error("the pick gives no warning")
					}
					for _, cal := range []int64{calB, calA, calB} {
						cleanPush(t, engine, cal)
					}
					target := "/cal/b/" + master.UID + ".ics"
					if pick == "local" {
						wantBody(t, srv, target, "SUMMARY:Moved")
						if srv.has(source) {
							t.Error("the source object stays after the local pick")
						}
						return
					}
					wantBody(t, srv, source, "SUMMARY:Unread part")
					if srv.has(target) {
						t.Error("the copy stays after the server pick")
					}
					if sr := syncRow(t, q, calA, master.UID); sr.Dirty != 0 || sr.ImportState != storage.ImportPartial {
						t.Errorf("source row = %+v, want clean and partial", sr)
					}
				})
			}
		}
	}
}

// TestHeldEditMeetsPartialObject edits an item while another client adds an
// unread part. The 412 records a conflict, and the pull keeps the edit.
func TestHeldEditMeetsPartialObject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, _, srv, calA, _ := newICloudPairEngine(t)
	master := createSeries(t, engine, calA)
	cleanPush(t, engine, calA)
	path := "/cal/a/" + master.UID + ".ics"
	addRemotePart(srv, path, unreadOverride(master.UID))
	renameSeries(t, engine, master, "Renamed")
	res, err := engine.PushLocalEdits(ctx, calA)
	if err != nil || res.Conflicts != 1 {
		t.Fatalf("push = %+v, %v; want one conflict", res, err)
	}
	if _, err := engine.SyncCalendar(ctx, calA, ConflictPrompt); err != nil {
		t.Fatal(err)
	}
	if got, err := engine.events.Get(ctx, master.ID); err != nil || got.Title != "Renamed" {
		t.Errorf("event = %+v, %v; want the held edit", got, err)
	}
	wantBody(t, srv, path, "SUMMARY:Unread part")
}

// TestEditWithoutAccountChecksAfterRelink edits a partial item whose calendar
// lost its account. The edit goes on, and the row asks for a check.
func TestEditWithoutAccountChecksAfterRelink(t *testing.T) {
	t.Parallel()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	master, _ := partialSeries(t, engine, srv, calA)
	if _, err := engine.db.ExecContext(context.Background(), `UPDATE calendars SET account_id = NULL, relink_pending = 1 WHERE id = ?`, calA); err != nil {
		t.Fatal(err)
	}
	renameSeries(t, engine, master, "Renamed")
	if sr := syncRow(t, q, calA, master.UID); sr.Dirty != 1 || sr.ImportState != storage.ImportUnchecked {
		t.Errorf("sync row = %+v, want dirty and not checked", sr)
	}
}
