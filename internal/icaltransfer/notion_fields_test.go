package icaltransfer_test

import (
	"context"
	"fmt"
	"testing"
)

// TestImport_KeepsMeetingNoteAndEventType checks that an import stores the
// meeting note and the event type of the file. The note is a TEXT value,
// so an escaped comma and semicolon come back as plain characters.
func TestImport_KeepsMeetingNoteAndEventType(t *testing.T) {
	ctx := context.Background()
	a := newTestApp(t)
	cal, err := a.Calendars.Create(ctx, "Notes", "", "")
	if err != nil {
		t.Fatalf("create calendar: %v", err)
	}
	data := []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" +
		"BEGIN:VEVENT\r\nUID:note@test\r\nDTSTAMP:20260401T000000Z\r\n" +
		"DTSTART:20260410T090000Z\r\nDTEND:20260410T100000Z\r\nSUMMARY:Focus block\r\n" +
		"X-CHRONCAL-MEETING-NOTE:https://n.so/a?x=1\\,y\\;z\r\n" +
		"X-CHRONCAL-EVENT-TYPE:FOCUS\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n")
	importFixture(t, a, cal.ID, data)

	got, err := a.Events.GetByUID(ctx, "note@test")
	if err != nil {
		t.Fatalf("GetByUID: %v", err)
	}
	if got.MeetingNote != "https://n.so/a?x=1,y;z" {
		t.Errorf("MeetingNote = %q, want %q", got.MeetingNote, "https://n.so/a?x=1,y;z")
	}
	if got.EventType != "FOCUS" {
		t.Errorf("EventType = %q, want FOCUS", got.EventType)
	}
}

// TestImport_FileWithoutChroncalPropsKeepsFields checks a file with no
// X-CHRONCAL properties, such as a copy from a server that drops them. The
// import keeps the stored note and type and counts the event unchanged, so
// SEQUENCE stays (issue #883).
func TestImport_FileWithoutChroncalPropsKeepsFields(t *testing.T) {
	ctx := context.Background()
	a := newTestApp(t)
	cal, err := a.Calendars.Create(ctx, "Notes", "", "")
	if err != nil {
		t.Fatalf("create calendar: %v", err)
	}
	body := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" +
		"BEGIN:VEVENT\r\nUID:keep@test\r\nDTSTAMP:20260401T000000Z\r\n" +
		"DTSTART:20260410T090000Z\r\nDTEND:20260410T100000Z\r\nSUMMARY:Focus block\r\n" +
		"%sEND:VEVENT\r\nEND:VCALENDAR\r\n"
	importFixture(t, a, cal.ID, []byte(fmt.Sprintf(body,
		"X-CHRONCAL-MEETING-NOTE:https://n.so/a\r\nX-CHRONCAL-EVENT-TYPE:FOCUS\r\n")))
	before, err := a.Events.GetByUID(ctx, "keep@test")
	if err != nil {
		t.Fatalf("GetByUID: %v", err)
	}

	s := importFixture(t, a, cal.ID, []byte(fmt.Sprintf(body, "")))
	if s.UnchangedEvents != 1 {
		t.Errorf("unchanged events = %d, want 1", s.UnchangedEvents)
	}
	got, err := a.Events.GetByUID(ctx, "keep@test")
	if err != nil {
		t.Fatalf("GetByUID: %v", err)
	}
	if got.MeetingNote != "https://n.so/a" || got.EventType != "FOCUS" || got.Sequence != before.Sequence {
		t.Fatalf("after import = %q %q seq %d, want the stored note, FOCUS, seq %d",
			got.MeetingNote, got.EventType, got.Sequence, before.Sequence)
	}
}
