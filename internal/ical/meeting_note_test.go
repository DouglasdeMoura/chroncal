package ical

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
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
	// The parser reads both chroncal properties into fields, so neither
	// stays as an extra property that the export would write twice.
	if xp := res.Events[0].XProperties; len(xp) != 0 {
		t.Fatalf("imported XProperties = %+v, want none", xp)
	}
	if got := res.Events[0].EventType; got != "EVENT" {
		t.Fatalf("imported EventType = %q, want EVENT (the export always writes it)", got)
	}
}

// TestSameContentIgnoresChroncalProps checks that a server body with no
// X-CHRONCAL properties has the same content as the sent body. Google
// drops X- properties, and the create of the same item must still link
// to the object (issue #918).
func TestSameContentIgnoresChroncalProps(t *testing.T) {
	start := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	evt := event.Event{UID: "same-focus", Title: "Focus", StartTime: start, EndTime: start.Add(time.Hour),
		MeetingNote: "https://n.so/a", EventType: "FOCUS", Status: "CONFIRMED", Transp: "OPAQUE", Class: "PUBLIC"}
	sent, err := ExportEvents([]event.Event{evt}, "")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	var kept []string
	for _, line := range strings.Split(string(sent), "\r\n") {
		if !strings.HasPrefix(line, "X-CHRONCAL-") {
			kept = append(kept, line)
		}
	}
	server := strings.Join(kept, "\r\n")
	if server == string(sent) {
		t.Fatal("the export has no X-CHRONCAL line to drop")
	}
	if !SameContent(sent, decodeForTest(t, server)) {
		t.Fatalf("SameContent = false for a body without the chroncal properties")
	}
}

// TestSameContentComparesChroncalPropsOnBothSides checks that two bodies
// that both carry the chroncal properties differ when the notes differ.
func TestSameContentComparesChroncalPropsOnBothSides(t *testing.T) {
	start := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	base := event.Event{UID: "same-note", Title: "Focus", StartTime: start, EndTime: start.Add(time.Hour),
		Status: "CONFIRMED", Transp: "OPAQUE", Class: "PUBLIC", EventType: "EVENT"}
	a, b := base, base
	a.MeetingNote, b.MeetingNote = "https://n.so/1", "https://n.so/2"
	sent, err := ExportEvents([]event.Event{a}, "")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	server, err := ExportEvents([]event.Event{b}, "")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if SameContent(sent, decodeForTest(t, string(server))) {
		t.Fatal("SameContent = true for two different meeting notes")
	}
}

// TestExportSkipsStoredChroncalXProps checks an event that an older build
// stored with the chroncal properties as extra properties. The export
// writes each one once, from the columns.
func TestExportSkipsStoredChroncalXProps(t *testing.T) {
	start := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	evt := event.Event{UID: "old-xprops", Title: "Focus", StartTime: start, EndTime: start.Add(time.Hour),
		EventType: "OOO", MeetingNote: "https://n.so/new",
		XProperties: []model.XProperty{
			{Name: "X-CHRONCAL-EVENT-TYPE", Value: "FOCUS", Params: "{}"},
			{Name: "X-CHRONCAL-MEETING-NOTE", Value: "https://n.so/old", Params: "{}"},
		}}
	out, err := ExportEvents([]event.Event{evt}, "")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	s := string(out)
	if strings.Count(s, "X-CHRONCAL-EVENT-TYPE") != 1 || strings.Contains(s, "FOCUS") || strings.Contains(s, "n.so/old") {
		t.Fatalf("export writes a stale chroncal property:\n%s", s)
	}
}

// TestDecodeInlineAttachmentAtTheLimit checks that a file of exactly the
// limit decodes. DecodedLen counts the base64 padding.
func TestDecodeInlineAttachmentAtTheLimit(t *testing.T) {
	for _, n := range []int{model.MaxInlineAttachmentBytes - 2, model.MaxInlineAttachmentBytes - 1, model.MaxInlineAttachmentBytes} {
		enc := base64.StdEncoding.EncodeToString(make([]byte, n))
		if data, err := decodeInlineAttachment(enc); err != nil || len(data) != n {
			t.Fatalf("size %d: len %d, %v", n, len(data), err)
		}
	}
	enc := base64.StdEncoding.EncodeToString(make([]byte, model.MaxInlineAttachmentBytes+1))
	if _, err := decodeInlineAttachment(enc); err == nil {
		t.Fatal("a file over the limit decodes")
	}
}
