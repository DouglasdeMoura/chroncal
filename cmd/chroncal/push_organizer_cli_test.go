package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

// linkOrganizerCLICalendar links the calendar "Work" to a CalDAV stub and
// returns the bodies that the stub stores. Each PUT of an event with
// "refused" in it gets 403.
func linkOrganizerCLICalendar(t *testing.T) (bodies func() string) {
	t.Helper()
	dbPath := setupCalendarCLITestEnv(t)
	var mu sync.Mutex
	objects := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "refused") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		objects[r.URL.Path] = string(body)
		w.Header().Set("ETag", `"e1"`)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)

	a, err := app.New(dbPath)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer a.Close()
	ctx := context.Background()
	cal, err := a.Calendars.Create(ctx, "Work", "#7C3AED", "")
	if err != nil {
		t.Fatalf("calendar create: %v", err)
	}
	account, err := a.Queries.CreateAccount(ctx, storage.CreateAccountParams{
		Name: "__organizer_test", ServerUrl: srv.URL, AuthType: "bearer", Username: "me@example.com",
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	if err := a.Calendars.LinkToAccount(ctx, cal.ID, account.ID, srv.URL+"/calendars/work/"); err != nil {
		t.Fatalf("link calendar: %v", err)
	}
	store, err := auth.NewCredentialStore(a.CredentialNamespace, a.PreviousCredentialNamespaces, a.MigrateLegacyCredentials, true)
	if err != nil {
		t.Fatalf("credential store: %v", err)
	}
	if err := store.Set(auth.Credential{
		AccountID: account.ID, AccountFingerprint: auth.AccountFingerprint(srv.URL, "bearer", "me@example.com"), AccessToken: "test-token",
	}); err != nil {
		t.Fatalf("seed credential: %v", err)
	}
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		var all strings.Builder
		for _, body := range objects {
			all.WriteString(body)
		}
		return all.String()
	}
}

// TestEventWithOrganizerCLI runs the commands of issue #958. An event with
// an organizer goes to the server. A change that a rule or the server
// refuses gives a note with the reason, also in JSON mode.
func TestEventWithOrganizerCLI(t *testing.T) {
	bodies := linkOrganizerCLICalendar(t)
	add := func(title string, args ...string) (stdout, stderr string) {
		t.Helper()
		stdout, stderr, err := runChroncalCommand(t, append([]string{"event", "add", title, "--date", "2026-12-05", "--time", "10:00", "--calendar", "Work"}, args...)...)
		if err != nil {
			t.Fatalf("event add %s: %v", title, err)
		}
		return stdout, stderr
	}

	stdout, stderr := add("plain word", "--organizer", "test")
	if !strings.Contains(stdout, "pushed 1") || stderr != "" {
		t.Errorf("stdout = %q, stderr = %q; want a push", stdout, stderr)
	}
	if !strings.Contains(bodies(), "SUMMARY:plain word") || !strings.Contains(bodies(), "mailto:test") {
		t.Errorf("server bodies = %q, want the event with its organizer", bodies())
	}

	_, stderr = add("invited", "--organizer", "boss@example.com", "--attendee", "me@example.com", "--output", "json")
	if !strings.Contains(stderr, "not sent to the server") || !strings.Contains(stderr, "only its organizer") {
		t.Errorf("stderr = %q, want the reason that the change stays here", stderr)
	}

	_, stderr = add("refused", "--organizer", "boss@example.com", "--output", "json")
	if !strings.Contains(stderr, "1 error(s)") || !strings.Contains(stderr, "403") {
		t.Errorf("stderr = %q, want the refusal of the server", stderr)
	}
}
