package event

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// TestUpsertByUID_KeepsNotionFieldsWhenAbsent checks that a body with no
// event type keeps the stored meeting note and event type. A server can
// drop an X- property. A body with a type sets both, so a cleared note
// and a type set back to EVENT reach the row.
func TestUpsertByUID_KeepsNotionFieldsWhenAbsent(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q)
	ctx := context.Background()
	start := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	upsert := func(note, typ string) Event {
		t.Helper()
		e, err := svc.UpsertByUID(ctx, UpsertParams{
			UID: "notion-fields", CalendarID: 1, Title: "Focus", StartTime: start, EndTime: start.Add(time.Hour),
			MeetingNote: note, EventType: typ,
		})
		if err != nil {
			t.Fatalf("UpsertByUID(%q, %q): %v", note, typ, err)
		}
		got, err := svc.Get(ctx, e.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		return got
	}

	if e := upsert("", ""); e.EventType != "EVENT" || e.MeetingNote != "" {
		t.Fatalf("new row = %q %q, want EVENT and no note", e.EventType, e.MeetingNote)
	}
	if e := upsert("https://n.so/a", "FOCUS"); e.EventType != "FOCUS" || e.MeetingNote != "https://n.so/a" {
		t.Fatalf("set = %q %q", e.EventType, e.MeetingNote)
	}
	if e := upsert("", ""); e.EventType != "FOCUS" || e.MeetingNote != "https://n.so/a" {
		t.Fatalf("absent = %q %q, want the stored FOCUS and note", e.EventType, e.MeetingNote)
	}
	if e := upsert("https://n.so/b", "OOO"); e.EventType != "OOO" || e.MeetingNote != "https://n.so/b" {
		t.Fatalf("changed = %q %q", e.EventType, e.MeetingNote)
	}
	if e := upsert("", "EVENT"); e.EventType != "EVENT" || e.MeetingNote != "" {
		t.Fatalf("cleared = %q %q, want EVENT and no note", e.EventType, e.MeetingNote)
	}
}
