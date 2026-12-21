package journal

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// The tests in this file cover issue #86 for a pull or an import. The
// provenance row of an occurrence delete lets a restore strip the EXDATE
// that the delete added. A pull or an import that writes a new EXDATE list
// on the master makes each EXDATE of the list a server or imported EXDATE.
// A later restore must then keep it.

const provSlot = "2026-04-15T23:59:59Z"

// seedDeletedOccurrence makes a weekly master with an override at provSlot,
// and deletes the override. The delete adds the EXDATE of provSlot to the
// master and records its provenance.
func seedDeletedOccurrence(t *testing.T, svc *Service) (masterUID string, overrideID int64) {
	t.Helper()
	ctx := context.Background()
	master, err := svc.UpsertByUID(ctx, provMasterParams(""))
	if err != nil {
		t.Fatalf("create master: %v", err)
	}
	override, err := svc.UpsertByUID(ctx, UpsertParams{
		UID: master.UID, CalendarID: 1, Summary: "Daily Journal (moved)",
		StartDate: provSlot, RecurrenceID: provSlot,
	})
	if err != nil {
		t.Fatalf("create override: %v", err)
	}
	if err := svc.Delete(ctx, override.ID); err != nil {
		t.Fatalf("delete override: %v", err)
	}
	got, err := svc.GetByUID(ctx, master.UID)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if !timeListHolds(got.ExDates, provSlot) {
		t.Fatalf("master ExDates = %q, want the EXDATE of the delete", got.ExDates)
	}
	return master.UID, override.ID
}

// provMasterParams gives the upsert of the master with the EXDATE list
// exdates, as a pull writes it.
func provMasterParams(exdates string) UpsertParams {
	return UpsertParams{
		UID: "prov-uid", CalendarID: 1, Summary: "Daily Journal",
		StartDate:      time.Date(2026, 4, 1, 23, 59, 59, 0, time.UTC).Format(time.RFC3339),
		RecurrenceRule: "FREQ=WEEKLY;COUNT=5",
		ExDates:        exdates,
	}
}

func timeListHolds(list, want string) bool {
	w, err := time.Parse(time.RFC3339, want)
	if err != nil {
		return false
	}
	return timeutil.TimeListHas(timeutil.ParseTimeList(list), w)
}

// TestUpsertChangedExdatesKeepsServerExdate: a pull writes a new EXDATE
// list that still holds the slot of the delete. The EXDATE of the slot now
// comes from the server, so the restore of the override keeps it.
func TestUpsertChangedExdatesKeepsServerExdate(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	uid, overrideID := seedDeletedOccurrence(t, svc)

	if _, err := svc.UpsertByUID(ctx, provMasterParams(provSlot+",2026-04-22T23:59:59Z")); err != nil {
		t.Fatalf("pull master: %v", err)
	}
	if err := svc.RestoreByID(ctx, overrideID); err != nil {
		t.Fatalf("RestoreByID: %v", err)
	}
	got, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if !timeListHolds(got.ExDates, provSlot) {
		t.Fatalf("master ExDates = %q: the restore stripped the server EXDATE of %s", got.ExDates, provSlot)
	}
}

// TestUpsertSameExdatesKeepsProvenance: a pull that echoes the same EXDATE
// set keeps the provenance, so the restore still strips the EXDATE of the
// delete.
func TestUpsertSameExdatesKeepsProvenance(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	uid, overrideID := seedDeletedOccurrence(t, svc)

	if _, err := svc.UpsertByUID(ctx, provMasterParams(provSlot)); err != nil {
		t.Fatalf("pull master: %v", err)
	}
	if err := svc.RestoreByID(ctx, overrideID); err != nil {
		t.Fatalf("RestoreByID: %v", err)
	}
	got, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if got.ExDates != "" {
		t.Fatalf("master ExDates = %q, want empty after the restore", got.ExDates)
	}
}

// TestUpsertChangedExdatesOfTrashedMaster: the master is in the trash when
// the pull writes a new EXDATE list. The upsert brings the master back. The
// restore of the override keeps the server EXDATE.
func TestUpsertChangedExdatesOfTrashedMaster(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	uid, overrideID := seedDeletedOccurrence(t, svc)

	if err := svc.DeleteSeries(ctx, uid); err != nil {
		t.Fatalf("DeleteSeries: %v", err)
	}
	if _, err := svc.UpsertByUID(ctx, provMasterParams(provSlot+",2026-04-22T23:59:59Z")); err != nil {
		t.Fatalf("pull master: %v", err)
	}
	if err := svc.RestoreByID(ctx, overrideID); err != nil {
		t.Fatalf("RestoreByID: %v", err)
	}
	got, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if !timeListHolds(got.ExDates, provSlot) {
		t.Fatalf("master ExDates = %q: the restore stripped the server EXDATE of %s", got.ExDates, provSlot)
	}
}

// TestUpsertNewMasterDropsStaleProvenance: a purge of the master leaves
// the provenance row of the deleted override. A pull or an import then
// writes a new master whose list holds the slot. The EXDATE comes from the
// server or the import, so the restore of the override keeps it.
func TestUpsertNewMasterDropsStaleProvenance(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	uid, overrideID := seedDeletedOccurrence(t, svc)

	master, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if err := svc.DeleteSeries(ctx, uid); err != nil {
		t.Fatalf("DeleteSeries: %v", err)
	}
	if err := svc.PurgeByID(ctx, master.ID); err != nil {
		t.Fatalf("PurgeByID master: %v", err)
	}
	if _, err := svc.UpsertByUID(ctx, provMasterParams(provSlot)); err != nil {
		t.Fatalf("pull master: %v", err)
	}
	if err := svc.RestoreByID(ctx, overrideID); err != nil {
		t.Fatalf("RestoreByID: %v", err)
	}
	got, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if !timeListHolds(got.ExDates, provSlot) {
		t.Fatalf("master ExDates = %q: the restore stripped the server EXDATE of %s", got.ExDates, provSlot)
	}
}

// TestUpsertNewMasterWithNoExdatesDropsStaleProvenance: a pull writes a new
// master with no EXDATE after a purge of the master. The user then adds the
// EXDATE of the slot by hand. The restore of the old override keeps it.
func TestUpsertNewMasterWithNoExdatesDropsStaleProvenance(t *testing.T) {
	svc := newTestService(t)
	ctx := context.Background()
	uid, overrideID := seedDeletedOccurrence(t, svc)

	old, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if err := svc.DeleteSeries(ctx, uid); err != nil {
		t.Fatalf("DeleteSeries: %v", err)
	}
	if err := svc.PurgeByID(ctx, old.ID); err != nil {
		t.Fatalf("PurgeByID master: %v", err)
	}
	p := provMasterParams("")
	master, err := svc.UpsertByUID(ctx, p)
	if err != nil {
		t.Fatalf("pull master: %v", err)
	}
	if _, err := svc.Update(ctx, master.ID, UpdateParams{
		Summary: p.Summary, StartDate: p.StartDate, RecurrenceRule: p.RecurrenceRule,
		CalendarID: 1, ExDates: provSlot,
	}); err != nil {
		t.Fatalf("add EXDATE: %v", err)
	}
	if err := svc.RestoreByID(ctx, overrideID); err != nil {
		t.Fatalf("RestoreByID: %v", err)
	}
	got, err := svc.GetByUID(ctx, uid)
	if err != nil {
		t.Fatalf("get master: %v", err)
	}
	if !timeListHolds(got.ExDates, provSlot) {
		t.Fatalf("master ExDates = %q: the restore stripped the EXDATE of the user at %s", got.ExDates, provSlot)
	}
}
