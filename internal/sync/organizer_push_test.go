package sync

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	icalPkg "github.com/douglasdemoura/chroncal/internal/ical"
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

// inviteOn gives a pushed event of calID with the organizer boss@example.com
// and the guests, and one unsent edit. client is the PRODID of the last
// client that wrote the server object. "" keeps the object of chroncal.
func inviteOn(t *testing.T, engine *Engine, srv *icloudFakeServer, q *storage.Queries, calID int64, client string, guests ...string) event.Event {
	t.Helper()
	evt := createPushedEvent(t, engine, calID)
	if client != "" {
		path := "/cal/a/" + evt.UID + ".ics"
		srv.setRemoteBody(path, strings.Replace(srv.body(path), icalPkg.ProductID, client, 1))
		seenEtag(t, q, srv, calID, evt.UID, path)
	}
	attendees := make([]model.Attendee, 0, 1+len(guests))
	attendees = append(attendees, model.Attendee{Email: "boss@example.com", Organizer: true, Role: "CHAIR"})
	for _, g := range guests {
		attendees = append(attendees, model.Attendee{Email: g, Role: "REQ-PARTICIPANT"})
	}
	if err := engine.events.ReplaceAttendees(context.Background(), evt.ID, attendees); err != nil {
		t.Fatal(err)
	}
	return evt
}

// TestOrganizerGateAndTheAddressesOfTheUser checks the rule table of
// AGENTS.md: each known address counts, and a calendar with no known address
// holds back only what the user possibly does not organize (issue #958).
func TestOrganizerGateAndTheAddressesOfTheUser(t *testing.T) {
	t.Parallel()
	const other = "-//Other//Client//EN"
	for _, tc := range []struct {
		name, owner, username, client string
		guests                        []string
		wantNote                      string // "" means that the edit goes out
	}{
		{"owner email is a guest", "me@example.com", "login@example.com", other, []string{"me@example.com"}, "only its organizer"},
		{"username is a guest", "me@example.com", "login@example.com", other, []string{"LOGIN@example.com"}, "only its organizer"},
		{"user is no guest", "me@example.com", "login@example.com", other, []string{"guest@example.com"}, ""},
		{"no address, guests", "", "jdoe", other, []string{"jdoe@example.com"}, "--email"},
		{"no username, guests", "", "", other, []string{"guest@example.com"}, "--email"},
		{"no address, no guest", "", "jdoe", other, nil, ""},
		{"no address, organizer again as guest", "", "jdoe", other, []string{"BOSS@example.com"}, ""},
		{"no address, object from chroncal", "", "jdoe", "", []string{"guest@example.com"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			engine, q, srv, calA, _ := newICloudPairEngine(t)
			if err := q.UpdateCalendarOwnerEmail(ctx, storage.UpdateCalendarOwnerEmailParams{ID: calA, OwnerEmail: tc.owner}); err != nil {
				t.Fatal(err)
			}
			if _, err := engine.db.ExecContext(ctx, `UPDATE accounts SET username = ?`, tc.username); err != nil {
				t.Fatal(err)
			}
			evt := inviteOn(t, engine, srv, q, calA, tc.client, tc.guests...)
			res := cleanPush(t, engine, calA)
			if tc.wantNote == "" {
				if res.Pushed != 1 || len(res.NotSent) != 0 {
					t.Fatalf("push = %+v, want one push", res)
				}
				return
			}
			if res.Pushed != 0 || len(res.NotSent) != 1 || !strings.Contains(res.NotSent[0].Message, tc.wantNote) {
				t.Fatalf("push = %+v, want one note with %q", res, tc.wantNote)
			}
			if sr := syncRow(t, q, calA, evt.UID); sr.Dirty != 0 {
				t.Error("the held edit stays dirty, so each sync reports it again")
			}
		})
	}
}

// TestServerWinsKeepsTheConflictOfAnUnreadInvitation holds an open conflict
// of an invitation. chroncal cannot read a part of the recorded server body,
// so a server-wins pass imports nothing and the user picks (issue #1022).
func TestServerWinsKeepsTheConflictOfAnUnreadInvitation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, q, srv, calA, _ := newICloudPairEngine(t)
	if err := q.UpdateCalendarOwnerEmail(ctx, storage.UpdateCalendarOwnerEmailParams{ID: calA, OwnerEmail: "me@example.com"}); err != nil {
		t.Fatal(err)
	}
	evt := inviteOn(t, engine, srv, q, calA, "", "me@example.com")
	path := "/cal/a/" + evt.UID + ".ics"
	server := strings.Replace(srv.body(path), "SUMMARY:Dentist", "SUMMARY:Server title", 1)
	server = strings.Replace(server, "END:VCALENDAR", unreadOverride(evt.UID)+"END:VCALENDAR", 1)
	srv.setRemoteBody(path, server)
	if _, err := q.CreateSyncConflict(ctx, storage.CreateSyncConflictParams{
		CalendarID: calA, OwnerType: "event", OwnerID: evt.ID, Uid: evt.UID, LocalIcal: "x", ServerIcal: server, ServerEtag: strings.Trim(srv.etag(path), `"`),
	}); err != nil {
		t.Fatal(err)
	}

	res, err := engine.SyncCalendar(ctx, calA, ConflictServerWins)
	if err != nil || len(res.Errors) != 0 || res.AutoResolved != 0 || res.SkippedConflicts != 1 {
		t.Fatalf("sync = %+v, %v; want one skipped conflict", res, err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0].Message, "sync resolve") {
		t.Errorf("warnings = %v, want the reason and the command", res.Warnings)
	}
	if _, err := q.GetOpenSyncConflict(ctx, storage.GetOpenSyncConflictParams{CalendarID: calA, Uid: evt.UID}); err != nil {
		t.Errorf("open conflict: %v", err)
	}
	if got, err := engine.events.Get(ctx, evt.ID); err != nil || got.Title != "Dentist" {
		t.Errorf("event = %q, %v; want the local version", got.Title, err)
	}
	if sr := syncRow(t, q, calA, evt.UID); sr.Dirty == 0 {
		t.Error("the row lost its dirty mark")
	}
}
