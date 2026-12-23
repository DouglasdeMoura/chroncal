package event

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// TestUpdateWithRelations_Attachments checks the Attachments field of
// UpdateParams. Nil keeps the stored rows. A list replaces them in the
// update transaction, so a failed attachment write rolls back the edit.
func TestUpdateWithRelations_Attachments(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q)
	ctx := context.Background()
	start := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	e, err := svc.Create(ctx, CreateParams{CalendarID: 1, Title: "Before", StartTime: start, EndTime: start.Add(time.Hour)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := svc.ReplaceAttachments(ctx, e.ID, []model.Attachment{{URI: "https://x/old.pdf"}}); err != nil {
		t.Fatalf("ReplaceAttachments: %v", err)
	}
	params := func(title string) UpdateParams {
		return UpdateParams{CalendarID: 1, Title: title, StartTime: start, EndTime: start.Add(time.Hour)}
	}

	if _, err := svc.UpdateWithRelations(ctx, e.ID, params("Kept"), nil, nil); err != nil {
		t.Fatalf("update with nil attachments: %v", err)
	}
	if got, _ := svc.ListAttachments(ctx, e.ID); len(got) != 1 || got[0].URI != "https://x/old.pdf" {
		t.Fatalf("attachments after nil update = %+v, want the old one", got)
	}

	p := params("Replaced")
	p.Attachments = &[]model.Attachment{{URI: "https://x/new.pdf"}}
	if _, err := svc.UpdateWithRelations(ctx, e.ID, p, nil, nil); err != nil {
		t.Fatalf("update with attachments: %v", err)
	}
	if got, _ := svc.ListAttachments(ctx, e.ID); len(got) != 1 || got[0].URI != "https://x/new.pdf" {
		t.Fatalf("attachments after update = %+v, want the new one", got)
	}

	if _, err := db.ExecContext(ctx, `DROP TABLE event_attachments`); err != nil {
		t.Fatalf("drop event_attachments: %v", err)
	}
	p = params("Rolled back")
	p.Attachments = &[]model.Attachment{{URI: "https://x/fail.pdf"}}
	if _, err := svc.UpdateWithRelations(ctx, e.ID, p, nil, nil); err == nil {
		t.Fatal("update succeeded, want the attachment write error")
	}
	got, err := svc.Get(ctx, e.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Replaced" {
		t.Fatalf("title after failed update = %q, want Replaced", got.Title)
	}
}

// TestUpdateInstanceWithRelations_Attachments checks that a new override
// takes the attachment list of UpdateParams.
func TestUpdateInstanceWithRelations_Attachments(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q)
	ctx := context.Background()
	start := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	master, err := svc.Create(ctx, CreateParams{CalendarID: 1, Title: "Series", StartTime: start, EndTime: start.Add(time.Hour), RecurrenceRule: "FREQ=DAILY;COUNT=5"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	inst := start.AddDate(0, 0, 2)
	p := UpdateParams{CalendarID: 1, Title: "Moved", StartTime: inst, EndTime: inst.Add(time.Hour)}
	p.Attachments = &[]model.Attachment{{URI: "https://x/a.pdf"}}
	ov, err := svc.UpdateInstanceWithRelations(ctx, 1, master.UID, inst, p, nil, nil)
	if err != nil {
		t.Fatalf("UpdateInstanceWithRelations: %v", err)
	}
	if ov.ID == master.ID {
		t.Fatalf("update wrote the master, want a new override")
	}
	if got, _ := svc.ListAttachments(ctx, ov.ID); len(got) != 1 || got[0].URI != "https://x/a.pdf" {
		t.Fatalf("override attachments = %+v", got)
	}
}

// TestCreate_AttachmentsInTransaction checks that Create writes the
// attachments in its transaction, so a failed write leaves no event.
func TestCreate_AttachmentsInTransaction(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q)
	ctx := context.Background()
	start := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	p := CreateParams{CalendarID: 1, Title: "With file", StartTime: start, EndTime: start.Add(time.Hour),
		Attachments: []model.Attachment{{URI: "https://x/a.pdf"}}}
	e, err := svc.Create(ctx, p)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got, _ := svc.ListAttachments(ctx, e.ID); len(got) != 1 {
		t.Fatalf("attachments = %+v, want one", got)
	}

	if _, err := db.ExecContext(ctx, `DROP TABLE event_attachments`); err != nil {
		t.Fatalf("drop event_attachments: %v", err)
	}
	p.Title = "Rolled back"
	if _, err := svc.Create(ctx, p); err == nil {
		t.Fatal("Create succeeded, want the attachment write error")
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM events WHERE title = 'Rolled back'`); n != 0 {
		t.Fatalf("event rows after a failed create = %d, want 0", n)
	}
}
