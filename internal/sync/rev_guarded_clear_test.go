package sync

import (
	"context"
	"fmt"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

func TestClearSyncResourceDirtyIfRevKeepsNewerEdit(t *testing.T) {
	_, q := testutil.NewTestDB(t)
	ctx := context.Background()
	if err := q.UpsertSyncResource(ctx, storage.UpsertSyncResourceParams{
		CalendarID: 1, Uid: "uid-rev", OwnerType: "event",
		RemoteUrl: "x.ics", Etag: "e1", Dirty: 1, SyncStrategy: "sync-token",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := q.MarkSyncResourceDirty(ctx, storage.MarkSyncResourceDirtyParams{CalendarID: 1, Uid: "uid-rev"}); err != nil {
		t.Fatalf("mark dirty: %v", err)
	}
	row, err := q.GetSyncResource(ctx, storage.GetSyncResourceParams{CalendarID: 1, Uid: "uid-rev"})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	n, err := q.ClearSyncResourceDirtyIfRev(ctx, storage.ClearSyncResourceDirtyIfRevParams{
		CalendarID: 1, Uid: "uid-rev", Etag: "e1", RowID: row.ID, Rev: row.Rev - 1,
	})
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if n != 0 {
		t.Fatalf("clear count = %d, want 0", n)
	}
	row, _ = q.GetSyncResource(ctx, storage.GetSyncResourceParams{CalendarID: 1, Uid: "uid-rev"})
	if row.Dirty == 0 {
		t.Fatal("dirty = 0, want 1 for a stale rev")
	}
}

// pushWithEditBeforeClear marks the row of uid dirty, pushes calID, and
// lands a local edit (a rev bump) between the read of the row and the clear
// of its dirty flag. It returns the row after the push.
func pushWithEditBeforeClear(t *testing.T, engine *Engine, q *storage.Queries, calID int64, uid string, hooks *engineTestHooks) storage.SyncResource {
	t.Helper()
	ctx := context.Background()
	mark := storage.MarkSyncResourceDirtyParams{CalendarID: calID, Uid: uid}
	if err := q.MarkSyncResourceDirty(ctx, mark); err != nil {
		t.Fatalf("MarkSyncResourceDirty: %v", err)
	}
	called := false
	hooks.beforeDirtyClear = func() {
		called = true
		if err := q.MarkSyncResourceDirty(ctx, mark); err != nil {
			t.Errorf("MarkSyncResourceDirty in the hook: %v", err)
		}
	}
	engine.testHooks = hooks
	_, err := engine.PushLocalEdits(ctx, calID)
	engine.testHooks = nil
	if err != nil {
		t.Fatalf("PushLocalEdits: %v", err)
	}
	if !called {
		t.Fatal("the push did not reach the clear of the dirty flag")
	}
	sr, err := q.GetSyncResource(ctx, storage.GetSyncResourceParams{CalendarID: calID, Uid: uid})
	if err != nil {
		t.Fatalf("GetSyncResource: %v", err)
	}
	return sr
}

// TestGatedPushKeepsAConcurrentEdit pushes an event that another user
// organizes. A local edit lands before the organizer gate clears the dirty
// flag. The row must stay dirty, so the next push sees the edit.
func TestGatedPushKeepsAConcurrentEdit(t *testing.T) {
	t.Parallel()
	engine, q, _, calA, _ := newICloudPairEngine(t)
	evt := createPushedEvent(t, engine, calA)
	if err := engine.events.ReplaceAttendeesForSync(context.Background(), evt.ID, []model.Attendee{
		{Email: "mailto:boss@example.com", Organizer: true, Role: "CHAIR"},
		{Email: "user", Role: "REQ-PARTICIPANT"},
	}); err != nil {
		t.Fatalf("ReplaceAttendeesForSync: %v", err)
	}
	sr := pushWithEditBeforeClear(t, engine, q, calA, evt.UID, &engineTestHooks{})
	if sr.Dirty != 1 {
		t.Fatalf("dirty = %d, want 1: the gate cleared a newer edit", sr.Dirty)
	}
}

// TestMissingResourcePushKeepsAConcurrentEdit pushes a row whose local
// item is missing. A restore lands before the push clears the dirty flag.
// The row must stay dirty, so the next push sends the restored item.
func TestMissingResourcePushKeepsAConcurrentEdit(t *testing.T) {
	t.Parallel()
	engine, q, _, calA, _ := newICloudPairEngine(t)
	evt := createPushedEvent(t, engine, calA)
	sr := pushWithEditBeforeClear(t, engine, q, calA, evt.UID, &engineTestHooks{
		exportFailure: fmt.Errorf("%w: event uid %s", errResourceMissing, evt.UID),
	})
	if sr.Dirty != 1 {
		t.Fatalf("dirty = %d, want 1: the push cleared a newer edit", sr.Dirty)
	}
}

// TestMissingResourcePushKeepsARecreatedRow pushes a row whose local item is
// missing. Before the clear, a delete of the sync row and a new import create
// the row again with the same rev. The clear must not take the new row: it
// is another row with its own dirty mark.
func TestMissingResourcePushKeepsARecreatedRow(t *testing.T) {
	t.Parallel()
	engine, q, _, calA, _ := newICloudPairEngine(t)
	ctx := context.Background()
	evt := createPushedEvent(t, engine, calA)
	key := storage.GetSyncResourceParams{CalendarID: calA, Uid: evt.UID}
	if err := q.MarkSyncResourceDirty(ctx, storage.MarkSyncResourceDirtyParams{CalendarID: calA, Uid: evt.UID}); err != nil {
		t.Fatalf("MarkSyncResourceDirty: %v", err)
	}
	old, err := q.GetSyncResource(ctx, key)
	if err != nil {
		t.Fatalf("GetSyncResource: %v", err)
	}
	called := false
	engine.testHooks = &engineTestHooks{
		exportFailure: fmt.Errorf("%w: event uid %s", errResourceMissing, evt.UID),
		beforeDirtyClear: func() {
			called = true
			if err := q.DeleteSyncResource(ctx, storage.DeleteSyncResourceParams{CalendarID: calA, Uid: evt.UID}); err != nil {
				t.Errorf("DeleteSyncResource: %v", err)
			}
			if err := q.UpsertDirtySyncResourceOfCalendar(ctx, storage.UpsertDirtySyncResourceOfCalendarParams{
				CalendarID: calA, Uid: evt.UID, OwnerType: "event",
			}); err != nil {
				t.Errorf("UpsertDirtySyncResourceOfCalendar: %v", err)
			}
			// The new row reaches the rev that the push read.
			if _, err := engine.db.ExecContext(ctx, `UPDATE sync_resources SET rev = ? WHERE calendar_id = ? AND uid = ?`, old.Rev, calA, evt.UID); err != nil {
				t.Errorf("set rev: %v", err)
			}
		},
	}
	_, err = engine.PushLocalEdits(ctx, calA)
	engine.testHooks = nil
	if err != nil {
		t.Fatalf("PushLocalEdits: %v", err)
	}
	if !called {
		t.Fatal("the push did not reach the clear of the dirty flag")
	}
	sr, err := q.GetSyncResource(ctx, key)
	if err != nil {
		t.Fatalf("GetSyncResource: %v", err)
	}
	if sr.ID == old.ID {
		t.Fatal("the hook did not create a new row")
	}
	if sr.Dirty != 1 {
		t.Fatalf("dirty = %d, want 1: the push cleared a row that it did not read", sr.Dirty)
	}
}
