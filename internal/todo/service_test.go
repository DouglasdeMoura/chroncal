package todo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	db, q := testutil.NewTestDB(t)
	return NewService(db, q)
}

func createTodo(t *testing.T, svc *Service) Todo {
	t.Helper()
	td, err := svc.Create(context.Background(), CreateParams{
		CalendarID: 1,
		Summary:    "Test Todo",
		DueDate:    time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("create todo: %v", err)
	}
	return td
}

func TestTodoService_Create(t *testing.T) {
	svc := newTestService(t)
	td := createTodo(t, svc)

	if td.ID == 0 {
		t.Error("ID is 0")
	}
	if td.UID == "" {
		t.Error("UID is empty")
	}
	if td.Summary != "Test Todo" {
		t.Errorf("Summary = %q, want %q", td.Summary, "Test Todo")
	}
	if td.Status != "NEEDS-ACTION" {
		t.Errorf("Status = %q, want %q", td.Status, "NEEDS-ACTION")
	}
	if td.Class != "PUBLIC" {
		t.Errorf("Class = %q, want %q", td.Class, "PUBLIC")
	}
}

func TestTodoService_Get(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	created := createTodo(t, svc)

	got, err := svc.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get error: %v", err)
	}
	if got.Summary != created.Summary {
		t.Errorf("Summary = %q, want %q", got.Summary, created.Summary)
	}

	_, err = svc.Get(ctx, 999)
	if err == nil {
		t.Error("Get(999) expected error")
	}
}

func TestTodoService_List(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	createTodo(t, svc)

	// Create a completed todo
	td2, _ := svc.Create(ctx, CreateParams{CalendarID: 1, Summary: "Done"})
	svc.Complete(ctx, td2.ID)

	todos, _ := svc.List(ctx)
	if len(todos) != 1 {
		t.Errorf("List (incomplete) = %d, want 1", len(todos))
	}
}

func TestTodoService_Complete_MarksResourceDirty(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	// Link calendar 1 to an account so sync tracking is active.
	account, err := svc.q.CreateAccount(ctx, storage.CreateAccountParams{
		Name: "test", ServerUrl: "https://example.com", AuthType: "basic", Username: "u",
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	remote := "https://example.com/cal/"
	if err := svc.q.LinkCalendarToAccount(ctx, storage.LinkCalendarToAccountParams{
		AccountID: &account.ID, RemoteUrl: &remote, ID: 1,
	}); err != nil {
		t.Fatalf("LinkCalendarToAccount: %v", err)
	}

	td := createTodo(t, svc)

	// Creation dirties the row; clear it so the test isolates Complete.
	if err := svc.q.ClearSyncResourceDirty(ctx, storage.ClearSyncResourceDirtyParams{
		Etag: "", CalendarID: td.CalendarID, Uid: td.UID,
	}); err != nil {
		t.Fatalf("ClearSyncResourceDirty: %v", err)
	}
	if dirty, _ := svc.q.ListDirtySyncResources(ctx, td.CalendarID); len(dirty) != 0 {
		t.Fatalf("precondition: expected 0 dirty resources, got %d", len(dirty))
	}

	if _, err := svc.Complete(ctx, td.ID); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	dirty, err := svc.q.ListDirtySyncResources(ctx, td.CalendarID)
	if err != nil {
		t.Fatalf("ListDirtySyncResources: %v", err)
	}
	if len(dirty) != 1 || dirty[0].Uid != td.UID {
		t.Fatalf("Complete did not mark resource dirty: got %d dirty resources", len(dirty))
	}
}

// TestTodoService_Complete_MarksResourceDirtyUnderTx asserts that when Complete
// runs on a WithTx-bound service, the dirty mark joins the outer transaction.
// It survives the commit. Before the fix Complete marked dirty on s.db rather
// than the transaction. A second connection (or the single pool connection that
// testutil.NewTestDB pins, already held by the outer tx) could never take the
// write lock the outer tx holds. MarkResourceDirty's discarded error then
// meant the completion never synced, in silence.
func TestTodoService_Complete_MarksResourceDirtyUnderTx(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	testutil.LinkCalendarToAccount(t, svc.db)

	td := createTodo(t, svc)

	// Creation dirties the row; clear it so the test isolates Complete.
	if err := svc.q.ClearSyncResourceDirty(ctx, storage.ClearSyncResourceDirtyParams{
		Etag: "", CalendarID: td.CalendarID, Uid: td.UID,
	}); err != nil {
		t.Fatalf("ClearSyncResourceDirty: %v", err)
	}
	if dirty, _ := svc.q.ListDirtySyncResources(ctx, td.CalendarID); len(dirty) != 0 {
		t.Fatalf("precondition: expected 0 dirty resources, got %d", len(dirty))
	}

	// Bound the Complete call so the buggy path (which blocks on the pool
	// connection held by the outer tx) fails fast instead of deadlocking.
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	tx, err := svc.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback()

	if _, err := svc.WithTx(tx).Complete(callCtx, td.ID); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	dirty, err := svc.q.ListDirtySyncResources(ctx, td.CalendarID)
	if err != nil {
		t.Fatalf("ListDirtySyncResources: %v", err)
	}
	if len(dirty) != 1 || dirty[0].Uid != td.UID {
		t.Fatalf("Complete under tx did not mark resource dirty: got %d dirty resources", len(dirty))
	}
}

func TestTodoService_ListAll(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	createTodo(t, svc)

	td2, _ := svc.Create(ctx, CreateParams{CalendarID: 1, Summary: "Done"})
	svc.Complete(ctx, td2.ID)

	todos, _ := svc.ListAll(ctx)
	if len(todos) != 2 {
		t.Errorf("ListAll = %d, want 2", len(todos))
	}
}

func TestTodoService_ListByCalendar(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	createTodo(t, svc)

	todos, _ := svc.ListByCalendar(ctx, 1)
	if len(todos) != 1 {
		t.Errorf("calendar 1: %d, want 1", len(todos))
	}

	todos2, _ := svc.ListByCalendar(ctx, 999)
	if len(todos2) != 0 {
		t.Errorf("calendar 999: %d, want 0", len(todos2))
	}
}

func TestTodoService_ListByStatus(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	createTodo(t, svc)

	todos, _ := svc.ListByStatus(ctx, "NEEDS-ACTION")
	if len(todos) != 1 {
		t.Errorf("NEEDS-ACTION: %d, want 1", len(todos))
	}

	todos2, _ := svc.ListByStatus(ctx, "COMPLETED")
	if len(todos2) != 0 {
		t.Errorf("COMPLETED: %d, want 0", len(todos2))
	}
}

func TestTodoService_ListByDueDateRange(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	createTodo(t, svc) // due April 1

	from := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
	todos, _ := svc.ListByDueDateRange(ctx, from, to)
	if len(todos) != 1 {
		t.Errorf("in-range: %d, want 1", len(todos))
	}

	from2 := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	to2 := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	todos2, _ := svc.ListByDueDateRange(ctx, from2, to2)
	if len(todos2) != 0 {
		t.Errorf("out-of-range: %d, want 0", len(todos2))
	}
}

func TestTodoService_Update(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	created := createTodo(t, svc)

	updated, err := svc.Update(ctx, created.ID, UpdateParams{
		Summary:         "Updated Summary",
		DueDate:         created.DueDate,
		Status:          "IN-PROCESS",
		CalendarID:      1,
		Class:           "PRIVATE",
		PercentComplete: 50,
	})
	if err != nil {
		t.Fatalf("Update error: %v", err)
	}
	if updated.Summary != "Updated Summary" {
		t.Errorf("Summary = %q", updated.Summary)
	}
	if updated.Status != "IN-PROCESS" {
		t.Errorf("Status = %q", updated.Status)
	}
	if updated.PercentComplete != 50 {
		t.Errorf("PercentComplete = %d", updated.PercentComplete)
	}
	if updated.Sequence != 1 {
		t.Errorf("Sequence = %d, want 1", updated.Sequence)
	}
}

func TestTodoService_Complete(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	created := createTodo(t, svc)

	completed, err := svc.Complete(ctx, created.ID)
	if err != nil {
		t.Fatalf("Complete error: %v", err)
	}
	if completed.Status != "COMPLETED" {
		t.Errorf("Status = %q, want COMPLETED", completed.Status)
	}
	if completed.PercentComplete != 100 {
		t.Errorf("PercentComplete = %d, want 100", completed.PercentComplete)
	}
	if completed.CompletedAt == "" {
		t.Error("CompletedAt is empty")
	}
}

func TestTodoService_CreateCompleted(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	td, err := svc.Create(ctx, CreateParams{
		CalendarID: 1,
		Summary:    "Already done",
		Status:     "COMPLETED",
	})
	if err != nil {
		t.Fatalf("Create COMPLETED: %v", err)
	}
	if td.Status != "COMPLETED" {
		t.Errorf("Status = %q, want COMPLETED", td.Status)
	}
	if td.PercentComplete != 100 {
		t.Errorf("PercentComplete = %d, want 100", td.PercentComplete)
	}
	if td.CompletedAt == "" {
		t.Error("CompletedAt should be auto-set when status=COMPLETED")
	}
	if _, err := time.Parse(time.RFC3339, td.CompletedAt); err != nil {
		t.Errorf("CompletedAt not valid RFC3339: %q", td.CompletedAt)
	}
}

func TestTodoService_UpdateToCompleted(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	created := createTodo(t, svc)

	updated, err := svc.Update(ctx, created.ID, UpdateParams{
		Summary:    created.Summary,
		DueDate:    created.DueDate,
		CalendarID: 1,
		Status:     "COMPLETED",
	})
	if err != nil {
		t.Fatalf("Update to COMPLETED: %v", err)
	}
	if updated.PercentComplete != 100 {
		t.Errorf("PercentComplete = %d, want 100", updated.PercentComplete)
	}
	if updated.CompletedAt == "" {
		t.Error("CompletedAt should be auto-set when updating to COMPLETED")
	}
}

func TestTodoService_ReopenCompletedClearsCompletion(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	created := createTodo(t, svc)

	completed, err := svc.Update(ctx, created.ID, UpdateParams{
		Summary:    created.Summary,
		DueDate:    created.DueDate,
		CalendarID: 1,
		Status:     "COMPLETED",
	})
	if err != nil {
		t.Fatalf("Update to COMPLETED: %v", err)
	}
	if completed.CompletedAt == "" || completed.PercentComplete != 100 {
		t.Fatalf("precondition: want completed_at set and 100%%, got %q / %d",
			completed.CompletedAt, completed.PercentComplete)
	}

	reopened, err := svc.Update(ctx, created.ID, UpdateParams{
		Summary:         created.Summary,
		DueDate:         created.DueDate,
		CalendarID:      1,
		Status:          "IN-PROCESS",
		CompletedAt:     completed.CompletedAt,
		PercentComplete: completed.PercentComplete,
	})
	if err != nil {
		t.Fatalf("Update to IN-PROCESS: %v", err)
	}
	if reopened.CompletedAt != "" {
		t.Errorf("CompletedAt = %q, want cleared when reopening", reopened.CompletedAt)
	}
	if reopened.PercentComplete == 100 {
		t.Errorf("PercentComplete = 100, want reset when reopening")
	}
}

func TestTodoService_UpsertByUID(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	p := UpsertParams{
		UID:        "test-upsert-uid",
		CalendarID: 1,
		Summary:    "Original",
		DueDate:    "2026-04-01T23:59:59Z",
	}

	first, _ := svc.UpsertByUID(ctx, p)
	p.Summary = "Updated"
	second, _ := svc.UpsertByUID(ctx, p)

	if second.ID != first.ID {
		t.Errorf("upsert created new row: ID %d != %d", second.ID, first.ID)
	}
	if second.Summary != "Updated" {
		t.Errorf("Summary = %q, want %q", second.Summary, "Updated")
	}
}

func TestTodoService_Delete(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	created := createTodo(t, svc)

	if err := svc.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete error: %v", err)
	}
	_, err := svc.Get(ctx, created.ID)
	if err == nil {
		t.Error("Get after Delete expected error")
	}
}

func TestDelete_MasterWithOverridesRefused(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	svc.UpsertByUID(ctx, UpsertParams{
		UID: "del-master", CalendarID: 1, Summary: "Weekly Review",
		DueDate:        time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceRule: "FREQ=WEEKLY",
	})
	svc.UpsertByUID(ctx, UpsertParams{
		UID: "del-master", CalendarID: 1, Summary: "Weekly Review (moved)",
		DueDate:      time.Date(2026, 4, 8, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceID: "2026-04-08T23:59:59Z",
	})

	master, _ := svc.GetByUID(ctx, "del-master")
	err := svc.Delete(ctx, master.ID)
	if !errors.Is(err, ErrHasOverrides) {
		t.Fatalf("Delete master with overrides: got %v, want ErrHasOverrides", err)
	}
}

// TestDelete_RDateMasterWithOverridesRefused covers an RDATE-only recurring
// master (no RRULE). Its overrides must still block single-row deletion;
// otherwise the master is soft-deleted and the override rows are orphaned
// (issue #415).
func TestDelete_RDateMasterWithOverridesRefused(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	svc.UpsertByUID(ctx, UpsertParams{
		UID: "del-rdate-master", CalendarID: 1, Summary: "RDATE series",
		DueDate: time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RDates:  "2026-04-08T23:59:59Z",
	})
	svc.UpsertByUID(ctx, UpsertParams{
		UID: "del-rdate-master", CalendarID: 1, Summary: "RDATE series (moved)",
		DueDate:      time.Date(2026, 4, 8, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceID: "2026-04-08T23:59:59Z",
	})

	master, _ := svc.GetByUID(ctx, "del-rdate-master")
	err := svc.Delete(ctx, master.ID)
	if !errors.Is(err, ErrHasOverrides) {
		t.Fatalf("Delete RDATE master with overrides: got %v, want ErrHasOverrides", err)
	}
}

func TestDelete_MasterNoOverridesSucceeds(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	svc.UpsertByUID(ctx, UpsertParams{
		UID: "del-solo", CalendarID: 1, Summary: "Solo Recurring",
		DueDate:        time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceRule: "FREQ=WEEKLY",
	})

	master, _ := svc.GetByUID(ctx, "del-solo")
	if err := svc.Delete(ctx, master.ID); err != nil {
		t.Fatalf("Delete solo master: %v", err)
	}
	_, err := svc.Get(ctx, master.ID)
	if err == nil {
		t.Error("expected error after deletion")
	}
}

func TestDelete_OverrideAddsEXDATE(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	svc.UpsertByUID(ctx, UpsertParams{
		UID: "exd-test", CalendarID: 1, Summary: "Weekly",
		DueDate:        time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceRule: "FREQ=WEEKLY",
	})
	svc.UpsertByUID(ctx, UpsertParams{
		UID: "exd-test", CalendarID: 1, Summary: "Weekly (moved)",
		DueDate:      time.Date(2026, 4, 8, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceID: "2026-04-08T23:59:59Z",
	})

	override, _ := svc.GetByUIDAndRecurrenceID(ctx, "exd-test", "2026-04-08T23:59:59Z")
	if err := svc.Delete(ctx, override.ID); err != nil {
		t.Fatalf("Delete override: %v", err)
	}

	master, _ := svc.GetByUID(ctx, "exd-test")
	exdates := master.ParseExDates()
	if len(exdates) != 1 {
		t.Fatalf("exdates count = %d, want 1", len(exdates))
	}
}

func TestDelete_OverridePreservesExistingEXDATEs(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	svc.UpsertByUID(ctx, UpsertParams{
		UID: "pre-exd", CalendarID: 1, Summary: "Weekly",
		DueDate:        time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceRule: "FREQ=WEEKLY",
		ExDates:        "2026-04-15T23:59:59Z",
	})
	svc.UpsertByUID(ctx, UpsertParams{
		UID: "pre-exd", CalendarID: 1, Summary: "Weekly (moved)",
		DueDate:      time.Date(2026, 4, 8, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceID: "2026-04-08T23:59:59Z",
	})

	override, _ := svc.GetByUIDAndRecurrenceID(ctx, "pre-exd", "2026-04-08T23:59:59Z")
	if err := svc.Delete(ctx, override.ID); err != nil {
		t.Fatalf("Delete override: %v", err)
	}

	master, _ := svc.GetByUID(ctx, "pre-exd")
	exdates := master.ParseExDates()
	if len(exdates) != 2 {
		t.Fatalf("exdates count = %d, want 2", len(exdates))
	}
}

func TestDeleteSeries_CascadesAll(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()

	svc.UpsertByUID(ctx, UpsertParams{
		UID: "series-del", CalendarID: 1, Summary: "Weekly",
		DueDate:        time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceRule: "FREQ=WEEKLY",
	})
	for _, recID := range []string{"2026-04-08T23:59:59Z", "2026-04-15T23:59:59Z"} {
		svc.UpsertByUID(ctx, UpsertParams{
			UID: "series-del", CalendarID: 1, Summary: "Override",
			DueDate:      time.Date(2026, 4, 8, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
			RecurrenceID: recID,
		})
	}

	if err := svc.DeleteSeries(ctx, "series-del"); err != nil {
		t.Fatalf("DeleteSeries: %v", err)
	}

	_, err := svc.GetByUID(ctx, "series-del")
	if err == nil {
		t.Error("master should be deleted")
	}
	overrides, _ := svc.ListOverridesByUID(ctx, "series-del")
	if len(overrides) != 0 {
		t.Errorf("overrides remaining = %d, want 0", len(overrides))
	}
}

func TestTodoService_Alarms(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	alarms, _ := svc.ListAlarms(ctx, td.ID)
	if len(alarms) != 0 {
		t.Fatalf("initial alarms = %d", len(alarms))
	}

	svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{Action: "DISPLAY", TriggerValue: "-PT15M"},
	})
	alarms, _ = svc.ListAlarms(ctx, td.ID)
	if len(alarms) != 1 {
		t.Errorf("after replace: alarms = %d, want 1", len(alarms))
	}
}

func TestTodoService_Attendees(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	svc.ReplaceAttendees(ctx, td.ID, []model.Attendee{
		{Email: "user@example.com", Name: "User", RSVPStatus: "ACCEPTED", Role: "REQ-PARTICIPANT"},
	})
	attendees, _ := svc.ListAttendees(ctx, td.ID)
	if len(attendees) != 1 {
		t.Errorf("attendees = %d, want 1", len(attendees))
	}
	if attendees[0].Email != "user@example.com" {
		t.Errorf("email = %q", attendees[0].Email)
	}
}

// TestTodoService_ReplaceAlarms_RejectsInvalidAlarm guards the service
// boundary contract from issue #578. A bad Action or Related must fail
// with model.ErrInvalidAlarm before the write, not with the CHECK
// constraint. The service must store no partial alarm row.
func TestTodoService_ReplaceAlarms_RejectsInvalidAlarm(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	err := svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{Action: "DISPLAY", TriggerValue: "-PT15M", Related: "end"},
	})
	if !errors.Is(err, model.ErrInvalidAlarm) {
		t.Fatalf("invalid related: err = %v, want model.ErrInvalidAlarm", err)
	}

	alarms, err := svc.ListAlarms(ctx, td.ID)
	if err != nil {
		t.Fatalf("ListAlarms: %v", err)
	}
	if len(alarms) != 0 {
		t.Errorf("alarms = %d, want 0 (a rejected write must store no row)", len(alarms))
	}

	// A preserved foreign action passes. Migration 044 widened the action
	// constraint, so the boundary accepts it (issue #579).
	if err := svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{Action: "NONE", TriggerValue: "-PT5M"},
	}); err != nil {
		t.Fatalf("preserved action: err = %v, want nil", err)
	}
}

// ReplaceFireableAlarms reads the stored rows and writes them back in one
// transaction, like the event method. The carry-over must keep a preserved
// sync-only row that the caller cannot state (issue #579).
func TestTodoService_ReplaceFireableAlarms_CarriesSyncOnlyRows(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	if err := svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{Action: "NONE", TriggerValue: "-PT5M"},
		{Action: "DISPLAY", TriggerValue: "-PT15M"},
	}); err != nil {
		t.Fatalf("seed alarms: %v", err)
	}

	if err := svc.ReplaceFireableAlarms(ctx, td.ID, []model.Alarm{
		{Action: "DISPLAY", TriggerValue: "-PT30M"},
	}); err != nil {
		t.Fatalf("ReplaceFireableAlarms: %v", err)
	}

	alarms, err := svc.ListAlarms(ctx, td.ID)
	if err != nil {
		t.Fatalf("ListAlarms: %v", err)
	}
	if len(alarms) != 2 {
		t.Fatalf("alarms = %d, want 2 (the new fireable one and the carried row); got %+v", len(alarms), alarms)
	}
	var foundSyncOnly, foundNew bool
	for _, a := range alarms {
		if a.Action == "NONE" && a.TriggerValue == "-PT5M" {
			foundSyncOnly = true
		}
		if a.Action == "DISPLAY" && a.TriggerValue == "-PT30M" {
			foundNew = true
		}
	}
	if !foundSyncOnly {
		t.Errorf("the preserved sync-only row is gone; alarms = %+v", alarms)
	}
	if !foundNew {
		t.Errorf("the stated fireable alarm is missing; alarms = %+v", alarms)
	}
}

func TestTodoService_ReplaceAlarms_UIDMatchPreservesRow(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	err := svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{UID: "todo-alarm-1", Action: "DISPLAY", TriggerValue: "-PT15M"},
	})
	if err != nil {
		t.Fatalf("ReplaceAlarms error: %v", err)
	}
	alarms, err := svc.ListAlarms(ctx, td.ID)
	if err != nil || len(alarms) != 1 {
		t.Fatalf("ListAlarms: %v (n=%d)", err, len(alarms))
	}
	origID := alarms[0].ID

	// Same UID, changed trigger: must update the row in place so
	// todo_alarm_state rows keyed to its ID survive.
	err = svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{UID: "todo-alarm-1", Action: "DISPLAY", TriggerValue: "-PT30M"},
	})
	if err != nil {
		t.Fatalf("ReplaceAlarms (trigger change) error: %v", err)
	}
	alarms, _ = svc.ListAlarms(ctx, td.ID)
	if len(alarms) != 1 || alarms[0].ID != origID {
		t.Errorf("UID-matched edit must update in place; got %+v want ID %d", alarms, origID)
	}
	if alarms[0].TriggerValue != "-PT30M" {
		t.Errorf("TriggerValue = %q, want -PT30M", alarms[0].TriggerValue)
	}

	// A different UID is a genuinely new alarm: row must be replaced.
	err = svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{
		{UID: "todo-alarm-2", Action: "DISPLAY", TriggerValue: "-PT45M"},
	})
	if err != nil {
		t.Fatalf("ReplaceAlarms (new uid) error: %v", err)
	}
	alarms, _ = svc.ListAlarms(ctx, td.ID)
	if len(alarms) != 1 || alarms[0].ID == origID {
		t.Errorf("different UID must create a new row; got %+v", alarms)
	}
}

func TestTodoService_ReplaceAlarms_XPropertiesRoundTrip(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	err := svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{{
		UID: "todo-alarm-xp", Action: "DISPLAY", TriggerValue: "-PT15M",
		XProperties: []model.XProperty{{Name: "X-TEST-PROP", Value: "v1"}},
	}})
	if err != nil {
		t.Fatalf("ReplaceAlarms error: %v", err)
	}
	alarms, err := svc.ListAlarms(ctx, td.ID)
	if err != nil || len(alarms) != 1 {
		t.Fatalf("ListAlarms: %v (n=%d)", err, len(alarms))
	}
	if len(alarms[0].XProperties) != 1 || alarms[0].XProperties[0].Value != "v1" {
		t.Fatalf("XProperties = %+v, want X-TEST-PROP=v1", alarms[0].XProperties)
	}

	// nil XProperties = caller has no X-prop knowledge: stored rows survive.
	err = svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{{
		UID: "todo-alarm-xp", Action: "DISPLAY", TriggerValue: "-PT15M",
	}})
	if err != nil {
		t.Fatalf("ReplaceAlarms (nil xprops) error: %v", err)
	}
	alarms, _ = svc.ListAlarms(ctx, td.ID)
	if len(alarms) != 1 || len(alarms[0].XProperties) != 1 {
		t.Fatalf("nil XProperties must keep stored rows; got %+v", alarms)
	}

	// Empty non-nil slice = authoritative empty set: stored rows cleared.
	err = svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{{
		UID: "todo-alarm-xp", Action: "DISPLAY", TriggerValue: "-PT15M",
		XProperties: []model.XProperty{},
	}})
	if err != nil {
		t.Fatalf("ReplaceAlarms (empty xprops) error: %v", err)
	}
	alarms, _ = svc.ListAlarms(ctx, td.ID)
	if len(alarms) != 1 || len(alarms[0].XProperties) != 0 {
		t.Fatalf("empty XProperties must clear stored rows; got %+v", alarms[0].XProperties)
	}
}

// A span that carries the end past the storable range must fail at the
// service boundary. The database cannot read such a time back, and the
// value misorders the range queries (issue #582 round 5).
func TestValidateTiming_RejectsAnUnstorableEnd(t *testing.T) {
	if err := validateTiming("", "9999-12-01T00:00:00Z", "P365D"); err == nil {
		t.Error("a span whose end passes the storable range must fail")
	}
	// The same span on a normal start stays valid.
	if err := validateTiming("", "2026-04-01T00:00:00Z", "P365D"); err != nil {
		t.Errorf("a storable span must pass: %v", err)
	}
}

// The todo service shares the alarm UID rule with the event service: a
// preserved foreign alarm keeps an empty UID, on the first write and on a
// later write that content-matches the stored row (issue #586).
func TestTodoService_ReplaceAlarms_KeepsForeignAlarmUIDEmpty(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	foreign := model.Alarm{Action: "NONE", TriggerValue: "-PT5M", Related: "START"}
	fireable := model.Alarm{Action: "DISPLAY", TriggerValue: "-PT15M", Related: "START"}

	for _, pass := range []string{"first", "second"} {
		if err := svc.ReplaceAlarms(ctx, td.ID, []model.Alarm{foreign, fireable}); err != nil {
			t.Fatalf("%s write: %v", pass, err)
		}
		alarms, err := svc.ListAlarms(ctx, td.ID)
		if err != nil {
			t.Fatalf("ListAlarms: %v", err)
		}
		if len(alarms) != 2 {
			t.Fatalf("%s pass: alarms = %d, want 2", pass, len(alarms))
		}
		for _, a := range alarms {
			if a.Action == "NONE" && a.UID != "" {
				t.Errorf("%s pass: preserved alarm UID = %q, want empty", pass, a.UID)
			}
			if a.Action == "DISPLAY" && a.UID == "" {
				t.Errorf("%s pass: fireable alarm UID is empty, want a minted value", pass)
			}
		}
	}
}

// The todo service maps a malformed stored action as it reads the row,
// like the event service does (issue #607).
func TestTodoListAlarms_NormalizesMalformedStoredAction(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	td := createTodo(t, svc)

	// Write the row through SQL. The service write rule refuses this
	// value, so only an older build could store it.
	if _, err := svc.db.ExecContext(ctx,
		`INSERT INTO todo_alarms (todo_id, action, trigger_value, related) VALUES (?, 'NO NE', '-PT15M', 'START')`,
		td.ID); err != nil {
		t.Fatalf("seed the malformed row: %v", err)
	}

	alarms, err := svc.ListAlarms(ctx, td.ID)
	if err != nil {
		t.Fatalf("ListAlarms: %v", err)
	}
	if len(alarms) != 1 {
		t.Fatalf("alarms = %d, want 1", len(alarms))
	}
	if alarms[0].Action != model.UnsupportedAlarmAction {
		t.Errorf("action = %q, want %q", alarms[0].Action, model.UnsupportedAlarmAction)
	}

	// The row must still write back, so an edit of the todo cannot fail.
	if err := svc.ReplaceAlarms(ctx, td.ID, alarms); err != nil {
		t.Fatalf("the write must accept the normalized row: %v", err)
	}
}

// TestUpdateWithZeroCalendarKeepsCalendar updates a todo with no calendar
// in the params. Calendar 0 means "keep the calendar", so the row keeps
// its calendar.
func TestUpdateWithZeroCalendarKeepsCalendar(t *testing.T) {
	svc := newTestService(t)
	td := createTodo(t, svc)
	got, err := svc.Update(context.Background(), td.ID, UpdateParams{Summary: "Renamed", Status: td.Status, Class: td.Class})
	if err != nil {
		t.Fatalf("Update with calendar 0 = %v, want nil", err)
	}
	if got.CalendarID != td.CalendarID {
		t.Fatalf("calendar after the update = %d, want %d", got.CalendarID, td.CalendarID)
	}
}
