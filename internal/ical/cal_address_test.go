package ical

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
)

// TestCalAddressRoundTrip exports and imports each form of a calendar
// address (issue #958). A URI and a path keep their value. Each other value
// gets the mailto: scheme once.
func TestCalAddressRoundTrip(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]struct{ line, stored string }{
		"a@example.com":                      {"mailto:a@example.com", "a@example.com"},
		" MAILTO:a@example.com":              {"mailto:a@example.com", "a@example.com"},
		"test":                               {"mailto:test", "test"},
		"Team: north":                        {"mailto:Team: north", "Team: north"},
		"urn:uuid:7c1f0e5a-0000-4000-8000-1": {"urn:uuid:7c1f0e5a-0000-4000-8000-1", "urn:uuid:7c1f0e5a-0000-4000-8000-1"},
		"/principals/users/a/":               {"/principals/users/a/", "/principals/users/a/"},
		"https://example.com/u/a@b":          {"https://example.com/u/a@b", "https://example.com/u/a@b"},
		"invalid:nomail":                     {"invalid:nomail", "invalid:nomail"},
	} {
		start := time.Date(2026, 4, 3, 10, 0, 0, 0, time.UTC)
		person := model.Attendee{Email: in, RSVPStatus: "ACCEPTED", Role: "REQ-PARTICIPANT", SentBy: in, DelegatedTo: in, DelegatedFrom: in, Member: in}
		organizer := person
		organizer.Organizer = true
		guest := person
		guest.Email = "guest@example.com"
		body, err := ExportEvents([]event.Event{{
			UID: "u", Title: "T", StartTime: start, EndTime: start.Add(time.Hour), CreatedAt: start, UpdatedAt: start,
			Attendees: []model.Attendee{organizer, guest},
			Alarms:    []model.Alarm{{Action: "EMAIL", TriggerValue: "-PT5M", Summary: "S", Description: "D", Attendees: []model.AlarmAttendee{{Email: in}}}},
		}}, "")
		if err != nil {
			t.Fatalf("%q: export: %v", in, err)
		}
		lines := strings.ReplaceAll(string(body), "\r\n ", "")
		if n := strings.Count(lines, ":"+want.line+"\r\n"); n != 3 || strings.Contains(lines, "mailto:"+want.line) {
			t.Errorf("%q: %d lines hold %q, want the organizer, the attendee, and the alarm attendee:\n%s", in, n, want.line, lines)
		}
		res, err := ImportFile(bytes.NewReader(body))
		if err != nil || len(res.Events) != 1 {
			t.Fatalf("%q: import = %+v, %v", in, res, err)
		}
		got := res.Events[0]
		var stored []string
		for _, a := range got.Attendees {
			if a.Organizer {
				stored = append(stored, a.Email, a.SentBy)
			} else {
				stored = append(stored, a.SentBy, a.DelegatedTo, a.DelegatedFrom, a.Member)
			}
		}
		if len(got.Alarms) != 1 || len(got.Alarms[0].Attendees) != 1 {
			t.Fatalf("%q: alarms = %+v", in, got.Alarms)
		}
		stored = append(stored, got.Alarms[0].Attendees[0].Email)
		for _, s := range stored {
			if s != want.stored {
				t.Errorf("%q: the round trip gives %q, want %q", in, stored, want.stored)
				break
			}
		}
	}
}
