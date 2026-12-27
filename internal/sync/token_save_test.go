package sync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

// failingSaveStore is a credential store that refuses the next saves.
type failingSaveStore struct {
	*mockCredStore
	failSaves int
}

func (s *failingSaveStore) Set(cred auth.Credential) error {
	if s.failSaves > 0 {
		s.failSaves--
		return errors.New("keyring locked")
	}
	s.creds[cred.AccountID] = cred
	return nil
}

type tokenRoundTrip func(*http.Request) (*http.Response, error)

func (f tokenRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// fakeRotatingTokenEndpoint answers each Google token request with a new
// access token and a new refresh token. The test must not run in parallel.
func fakeRotatingTokenEndpoint(t *testing.T) {
	t.Helper()
	prev := http.DefaultTransport
	n := 0
	http.DefaultTransport = tokenRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "oauth2.googleapis.com" {
			return prev.RoundTrip(r)
		}
		n++
		body := fmt.Sprintf(`{"access_token":"access-%d","refresh_token":"refresh-%d","expires_in":3600}`, n, n)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = prev })
}

// A sync whose refreshed sign-in was not saved is clean, but the next process
// can fail. The sync health keeps a warning for each calendar of the account
// until a save works (issue #1030).
func TestSyncHealthWarnsAboutAnUnsavedSignIn(t *testing.T) {
	fakeRotatingTokenEndpoint(t)
	ctx := context.Background()
	store := &failingSaveStore{mockCredStore: &mockCredStore{creds: map[int64]auth.Credential{}}}
	engine, db, q := newFileTestEngine(t, store)
	srv := newFakeCalDAVServer(t)
	first := seedSyncedCalendar(t, db, q, store.mockCredStore, "one", srv)
	row, err := q.GetCalendar(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	accountID := *row.AccountID
	second := linkDirtyCalendar(t, db, q, "two", accountID, srv)
	expire := func() {
		cred := store.creds[accountID]
		cred.Password, cred.OAuthClientID = "", "client-id"
		cred.AccessToken, cred.RefreshToken = "old-access", "old-refresh"
		cred.TokenExpiry = time.Now().Add(-time.Hour).Format(time.RFC3339)
		store.creds[accountID] = cred
	}
	expire()
	health := func(id int64) (at, msg string) {
		t.Helper()
		row, err := q.GetCalendar(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return storage.NullableToString(row.LastSyncAt), storage.NullableToString(row.LastSyncError)
	}
	sync := func() {
		t.Helper()
		result, err := engine.SyncCalendar(ctx, first, ConflictPrompt)
		if err != nil || len(result.Errors) > 0 {
			t.Fatalf("SyncCalendar = %+v, %v; the request must not fail", result, err)
		}
	}

	store.failSaves = 1000
	sync()
	want := "sign-in not saved: keyring locked"
	at, msg := health(first)
	if msg != want || at == "" {
		t.Fatalf("first calendar: last_sync_at %q, last_sync_error %q; want a time and %q", at, msg, want)
	}
	if _, msg := health(second); msg != want {
		t.Fatalf("second calendar: last_sync_error = %q, want %q", msg, want)
	}

	store.failSaves = 0
	sync()
	for _, id := range []int64{first, second} {
		if _, msg := health(id); msg != "" {
			t.Fatalf("calendar %d: last_sync_error = %q after a good save, want none", id, msg)
		}
	}

	// A short failure ends inside the operation: the last attempt saves the
	// token, so a process that ends now loses nothing.
	expire()
	store.failSaves = 1
	if result, err := engine.PushLocalEdits(ctx, second); err != nil || result.Pushed != 1 {
		t.Fatalf("PushLocalEdits = %+v, %v; want one push", result, err)
	}
	if got := store.creds[accountID].RefreshToken; got == "old-refresh" {
		t.Fatal("the store still holds the refresh token that the server replaced")
	}

	// A real sync error is the more important fact.
	if _, err := db.ExecContext(ctx, `UPDATE calendars SET last_sync_error = 'pull: 500' WHERE id = ?`, second); err != nil {
		t.Fatal(err)
	}
	for _, saveErr := range []error{errors.New("keyring locked"), nil} {
		if err := storage.RecordTokenSave(ctx, q, accountID, saveErr); err != nil {
			t.Fatal(err)
		}
		if _, msg := health(second); msg != "pull: 500" {
			t.Fatalf("last_sync_error = %q, want the sync error kept", msg)
		}
	}
}
