package sync

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

// TestPushOfAnEventWithAnOrganizer creates and edits an event of the own
// calendar with each form of organizer (issue #958). Only an invitation, an
// event of another organizer that lists the user as an attendee, stays on
// the device. The result then names it.
func TestPushOfAnEventWithAnOrganizer(t *testing.T) {
	t.Parallel()
	guest := model.Attendee{Email: "me@example.com", Role: "REQ-PARTICIPANT"}
	for _, tc := range []struct {
		name, organizer string
		extra           []model.Attendee
		wantLine        string // "" means that the event stays on the device
	}{
		{"bare name", "test", nil, "mailto:test"},
		{"bare name with the user as attendee", "test", []model.Attendee{guest}, "mailto:test"},
		{"own address", "ME@example.com", nil, "mailto:ME@example.com"},
		{"own address with scheme", "mailto:me@example.com", nil, "mailto:me@example.com"},
		{"other address", "boss@example.com", nil, "mailto:boss@example.com"},
		{"other address with scheme", "mailto:boss@example.com", nil, "mailto:boss@example.com"},
		{"invitation", "boss@example.com", []model.Attendee{guest}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			engine, q, srv, calA, _ := newICloudPairEngine(t)
			if err := q.UpdateCalendarOwnerEmail(ctx, storage.UpdateCalendarOwnerEmailParams{ID: calA, OwnerEmail: "me@example.com"}); err != nil {
				t.Fatal(err)
			}
			attendees := append([]model.Attendee{{Email: tc.organizer, Organizer: true, Role: "CHAIR"}}, tc.extra...)
			check := func(evt event.Event, res *SyncResult, puts int) {
				t.Helper()
				if tc.wantLine == "" {
					if res.Pushed != 0 || len(res.NotSent) != 1 || res.NotSent[0].UID != evt.UID {
						t.Fatalf("push = %+v, want one edit that is not sent", res)
					}
					return
				}
				if res.Pushed != 1 || len(res.NotSent) != 0 {
					t.Fatalf("push = %+v, want one push", res)
				}
				wantBody(t, srv, "/cal/a/"+evt.UID+".ics", ":"+tc.wantLine+"\r\n")
				if got, _ := srv.counts(); got != puts {
					t.Errorf("PUTs = %d, want %d", got, puts)
				}
			}

			start := time.Date(2026, 4, 3, 10, 0, 0, 0, time.UTC)
			created, err := engine.events.Create(ctx, event.CreateParams{CalendarID: calA, Title: "New", StartTime: start, EndTime: start.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			if err := engine.events.ReplaceAttendees(ctx, created.ID, attendees); err != nil {
				t.Fatal(err)
			}
			check(created, cleanPush(t, engine, calA), 1)

			// The second case of the issue: the event is on the server, and an
			// update adds the organizer.
			pushed := createPushedEvent(t, engine, calA)
			puts, _ := srv.counts()
			if err := engine.events.ReplaceAttendees(ctx, pushed.ID, attendees); err != nil {
				t.Fatal(err)
			}
			check(pushed, cleanPush(t, engine, calA), puts+1)
		})
	}
}
