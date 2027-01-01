package sync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

// TestApplyRelinkWaitsForInFlightPutAndClearsOldIdentity pauses a create PUT
// against the old collection while the declared account apply changes the
// collection. The apply must wait for the sync lifecycle lock, then clear the
// href and ETag that the old PUT finalized. Without the lock the old PUT
// writes its identifiers back after the reset and the new collection inherits
// stale server state.
func TestApplyRelinkWaitsForInFlightPutAndClearsOldIdentity(t *testing.T) {
	engine, db, q := newTestEngine(t)
	ctx := context.Background()

	putStarted := make(chan struct{})
	releasePut := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/old/relink-put.ics" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		close(putStarted)
		<-releasePut
		w.Header().Set("ETag", `"old-etag"`)
		w.WriteHeader(http.StatusCreated)
	}))
	defer server.Close()

	acctSvc := account.NewService(db, q)
	calSvc := calendar.NewService(db, q)
	acctSvc.SetDeclaredGuard(calSvc.IsDeclared)
	calSvc.SetAccountDeclaredGuard(acctSvc.IsDeclaredCalendar)

	declared := []account.DeclaredAccount{{
		Name:          "work",
		ServerURL:     server.URL + "/",
		Username:      "user",
		AuthType:      "basic",
		AllowInsecure: true,
		PasswordFile:  "/run/secrets/password",
		Calendars: []account.DeclaredAccountCalendar{{
			Name: "Work",
			URL:  server.URL + "/old/",
		}},
	}}
	if _, err := acctSvc.Apply(ctx, declared, engine.credStore); err != nil {
		t.Fatalf("initial Apply: %v", err)
	}
	accounts, err := q.ListAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var accountID int64
	for _, a := range accounts {
		if a.Name == "work" {
			accountID = a.ID
		}
	}
	if accountID == 0 {
		t.Fatal("declared account was not created")
	}
	engine.credStore.(*mockCredStore).creds[accountID] = auth.Credential{
		AccountID: accountID, Username: "user", Password: "pw",
	}
	cals, err := q.ListCalendars(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var calendarID int64
	for _, c := range cals {
		if c.Name == "Work" {
			calendarID = c.ID
		}
	}
	if calendarID == 0 {
		t.Fatal("declared calendar was not created")
	}

	insertTestEvent(t, db, calendarID, "relink-put")
	if err := q.UpsertSyncResource(ctx, storage.UpsertSyncResourceParams{
		CalendarID:   calendarID,
		Uid:          "relink-put",
		OwnerType:    "event",
		RemoteUrl:    "",
		Etag:         "",
		Dirty:        1,
		SyncStrategy: "sync-token",
	}); err != nil {
		t.Fatalf("UpsertSyncResource: %v", err)
	}

	pushDone := make(chan error, 1)
	go func() {
		_, pushErr := engine.PushLocalEdits(ctx, calendarID)
		pushDone <- pushErr
	}()
	select {
	case <-putStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the old-collection PUT did not start")
	}

	updated := declared
	updated[0].Calendars = []account.DeclaredAccountCalendar{{
		Name: "Work",
		URL:  server.URL + "/new/",
	}}
	applyDone := make(chan error, 1)
	go func() {
		_, applyErr := acctSvc.Apply(ctx, updated, engine.credStore)
		applyDone <- applyErr
	}()
	select {
	case err := <-applyDone:
		t.Fatalf("Apply finished while the old-collection PUT was in flight: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(releasePut)
	select {
	case err := <-pushDone:
		if err != nil {
			t.Fatalf("PushLocalEdits: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PushLocalEdits did not finish")
	}
	select {
	case err := <-applyDone:
		if err != nil {
			t.Fatalf("Apply after PUT: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Apply did not finish after the PUT completed")
	}

	sr, err := q.GetSyncResource(ctx, storage.GetSyncResourceParams{
		CalendarID: calendarID,
		Uid:        "relink-put",
	})
	if err != nil {
		t.Fatalf("GetSyncResource: %v", err)
	}
	if sr.RemoteUrl != "" || sr.Etag != "" {
		t.Fatalf("sync resource kept old-collection identity: href=%q etag=%q", sr.RemoteUrl, sr.Etag)
	}
	if sr.Dirty != 1 {
		t.Fatalf("Dirty = %d after relink, want 1 so the next push creates the object in the new collection", sr.Dirty)
	}
	cal, err := q.GetCalendar(ctx, calendarID)
	if err != nil {
		t.Fatal(err)
	}
	if got := storage.NullableToString(cal.RemoteUrl); got != server.URL+"/new/" {
		t.Errorf("calendar remote URL = %q, want the new collection", got)
	}
}
