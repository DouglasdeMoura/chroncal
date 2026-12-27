package ical

import (
	"strings"
	"testing"

	"github.com/emersion/go-ical"
)

func decodeText(t *testing.T, text string) *ical.Calendar {
	t.Helper()
	cal, err := ical.NewDecoder(strings.NewReader(text)).Decode()
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return cal
}

// TestUnreadPart names the part of an object that the import does not store
// (issue #1022).
func TestUnreadPart(t *testing.T) {
	t.Parallel()
	const good = "BEGIN:VEVENT\r\nUID:a\r\nDTSTAMP:20260401T000000Z\r\nDTSTART:20260401T000000Z\r\nEND:VEVENT\r\n"
	for name, tc := range map[string]struct{ body, want string }{
		"complete":      {good, ""},
		"bad component": {good + strings.Replace(good, "DTSTART:2026", "DTSTART:x", 1), "VEVENT: "},
		"unknown kind":  {good + "BEGIN:VPOLL\r\nUID:a\r\nEND:VPOLL\r\n", "VPOLL"},
	} {
		got := UnreadPartOfText("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:x\r\n" + tc.body + "END:VCALENDAR\r\n")
		if (tc.want == "") != (got == "") || !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: UnreadPart = %q, want %q", name, got, tc.want)
		}
	}
	for _, text := range []string{"\r\n", "garbage"} {
		if got := UnreadPartOfText(text); !strings.Contains(got, "no valid iCalendar data") {
			t.Errorf("text %q: UnreadPart = %q, want the reason", text, got)
		}
	}
	if got := UnreadPartOfText(""); got != "" {
		t.Errorf("empty text: UnreadPart = %q, want none", got)
	}
}

// TestServerTextKeepsAnUnencodableObject stores an object that the encoder
// rejects, and reads the same properties back.
func TestServerTextKeepsAnUnencodableObject(t *testing.T) {
	t.Parallel()
	text := ServerText(decodeText(t, "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:a\r\nSUMMARY;X-P=\"b;c\":One\\, two\r\nATTENDEE;CN=\"Doe, J\":mailto:a@example.com\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
	ev := decodeText(t, text).Children[0]
	if p := ev.Props.Get("SUMMARY"); p.Value != "One\\, two" || p.Params.Get("X-P") != "b;c" {
		t.Errorf("SUMMARY = %+v", p)
	}
	if p := ev.Props.Get("ATTENDEE"); p.Value != "mailto:a@example.com" || p.Params.Get("CN") != "Doe, J" {
		t.Errorf("ATTENDEE = %+v", p)
	}
}
