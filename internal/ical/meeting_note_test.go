package ical

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
)

func TestMeetingNoteExportRoundTrip(t *testing.T) {
	start := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	evt := event.Event{
		UID:         "meeting-note-test",
		CalendarID:  1,
		Title:       "With note",
		StartTime:   start,
		EndTime:     start.Add(time.Hour),
		MeetingNote: "https://www.notion.so/Notes-123",
	}
	evt.Status = "CONFIRMED"
	evt.Transp = "OPAQUE"
	evt.Class = "PUBLIC"

	out, err := ExportEvents([]event.Event{evt}, "Test")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if !strings.Contains(string(out), "X-CHRONCAL-MEETING-NOTE") || !strings.Contains(string(out), "https://www.notion.so/Notes-123") {
		t.Fatalf("export missing meeting note:\n%s", out)
	}

	res, err := ImportFile(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if len(res.Events) != 1 {
		t.Fatalf("import events = %d, want 1", len(res.Events))
	}
	if got := res.Events[0].MeetingNote; got != "https://www.notion.so/Notes-123" {
		t.Fatalf("imported MeetingNote = %q", got)
	}
}
