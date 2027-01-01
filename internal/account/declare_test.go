package account

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/synclock"
	"github.com/douglasdemoura/chroncal/internal/testutil"
)

func newDeclaredFixture(t *testing.T) (*Service, *calendar.Service, *memoryCredentialStore, *storage.Queries, func(string, ...any)) {
	t.Helper()
	db, q := testutil.NewTestDB(t)
	t.Cleanup(func() { _ = db.Close() })
	svc := NewService(db, q)
	calSvc := calendar.NewService(db, q)
	svc.SetDeclaredGuard(calSvc.IsDeclared)
	calSvc.SetAccountDeclaredGuard(svc.IsDeclaredCalendar)
	store := newMemoryCredentialStore()
	exec := func(query string, args ...any) {
		if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}
	return svc, calSvc, store, q, exec
}

func calendarNamed(t *testing.T, cals []calendar.Calendar, name string) calendar.Calendar {
	t.Helper()
	for _, c := range cals {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("calendar %q not found in %+v", name, cals)
	return calendar.Calendar{}
}

func accountNamed(t *testing.T, accounts []Account, name string) Account {
	t.Helper()
	for _, a := range accounts {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("account %q not found in %+v", name, accounts)
	return Account{}
}

func listAccounts(t *testing.T, q *storage.Queries) []Account {
	t.Helper()
	rows, err := q.ListAccounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]Account, len(rows))
	for i, r := range rows {
		out[i] = fromStorage(r)
	}
	return out
}

func declaredWork() DeclaredAccount {
	return DeclaredAccount{
		Name:         "work",
		ServerURL:    "https://cal.example.com/",
		Username:     "alice",
		AuthType:     "basic",
		PasswordFile: "/run/secrets/caldav/work-password",
		Calendars: []DeclaredAccountCalendar{{
			Name:        "Work",
			URL:         "https://cal.example.com/alice/work/",
			Color:       "#0F766E",
			Description: "Office",
		}},
	}
}

func TestApplyCreatesDeclaredAccountCalendarAndCredential(t *testing.T) {
	svc, calSvc, store, q, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	warnings, err := svc.Apply(context.Background(), declared, store)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("Apply() warnings = %v, want none", warnings)
	}
	accounts := listAccounts(t, q)
	if len(accounts) != 1 {
		t.Fatalf("got %d accounts, want 1", len(accounts))
	}
	acct := accountNamed(t, accounts, "work")
	if acct.Name != "work" || acct.ServerURL != "https://cal.example.com/" || acct.Username != "alice" || acct.AuthType != "basic" {
		t.Errorf("account = %+v", acct)
	}
	cred, ok := store.credentials[acct.ID]
	if !ok {
		t.Fatal("no credential stored for declared account")
	}
	if cred.PasswordFile != declared[0].PasswordFile || cred.Username != "alice" || cred.Password != "" {
		t.Errorf("stored credential = %+v, want file path only", cred)
	}
	if cred.AccountFingerprint != acct.CredentialFingerprint() {
		t.Errorf("credential fingerprint = %q, want %q", cred.AccountFingerprint, acct.CredentialFingerprint())
	}
	cals, err := calSvc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cal := calendarNamed(t, cals, "Work")
	if cal.Name != "Work" || cal.AccountID != acct.ID || cal.RemoteURL != declared[0].Calendars[0].URL ||
		cal.Color != "#0F766E" || cal.Description != "Office" || cal.OwnerEmail != "alice" {
		t.Errorf("calendar = %+v", cal)
	}
	if !svc.IsDeclared("work") || !calSvc.IsAccountDeclared("Work") {
		t.Error("declared guards were not bound")
	}

	// A repeated apply is idempotent and keeps one account and one calendar.
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("second Apply() error = %v", err)
	}
	accounts = listAccounts(t, q)
	cals, _ = calSvc.List(context.Background())
	if len(accounts) != 1 || len(cals) != 2 {
		t.Fatalf("after second Apply: %d accounts, %d calendars; want 1 and 2", len(accounts), len(cals))
	}
	calendarNamed(t, cals, "Work")
}

func TestApplyUpdatesAccountAndCalendar(t *testing.T) {
	svc, calSvc, store, q, exec := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	acct := accountNamed(t, listAccounts(t, q), "work")
	exec(`UPDATE calendars SET last_sync_error = 'old', ctag = 'old', sync_token = 'old', color_dirty = 0`)
	updated := declaredWork()
	updated.ServerURL = "https://new.example.com/"
	updated.Username = "bob"
	updated.PasswordFile = "/run/secrets/caldav/new-password"
	updated.Calendars[0].URL = "https://new.example.com/bob/new/"
	updated.Calendars[0].Color = "#112233"
	if _, err := svc.Apply(context.Background(), []DeclaredAccount{updated}, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	after := accountNamed(t, listAccounts(t, q), "work")
	if after.ID != acct.ID || after.ServerURL != updated.ServerURL || after.Username != "bob" {
		t.Errorf("account after update = %+v", after)
	}
	if after.CredentialFingerprint() == acct.CredentialFingerprint() {
		t.Error("credential fingerprint did not change with the account identity")
	}
	if cred := store.credentials[acct.ID]; cred.PasswordFile != updated.PasswordFile {
		t.Errorf("credential = %+v, want updated file path", cred)
	}
	cals, _ := calSvc.List(context.Background())
	cal := calendarNamed(t, cals, "Work")
	if cal.RemoteURL != updated.Calendars[0].URL || cal.Color != "#112233" || !cal.ColorDirty {
		t.Errorf("calendar after update = %+v", cal)
	}
	row, err := q.GetCalendar(context.Background(), cal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.LastSyncError != nil && *row.LastSyncError != "" {
		t.Errorf("last_sync_error = %q, want cleared", *row.LastSyncError)
	}
	if row.Ctag != nil && *row.Ctag != "" {
		t.Errorf("ctag = %q, want cleared", *row.Ctag)
	}
	if row.OwnerEmail != "bob" {
		t.Errorf("owner_email = %q, want bob", row.OwnerEmail)
	}
}

func TestApplyWarnsOnExistingLocalOrForeignCalendar(t *testing.T) {
	svc, calSvc, store, q, _ := newDeclaredFixture(t)
	if _, err := calSvc.Create(context.Background(), "Work", "#7C3AED", ""); err != nil {
		t.Fatal(err)
	}
	warnings, err := svc.Apply(context.Background(), []DeclaredAccount{declaredWork()}, store)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "already exists") {
		t.Fatalf("warnings = %v, want one about the existing calendar", warnings)
	}
	if svc.IsDeclaredCalendar("Work") {
		t.Error("a skipped calendar must not be bound as declared")
	}
	cals, _ := calSvc.List(context.Background())
	if cal := calendarNamed(t, cals, "Work"); cal.AccountID != 0 {
		t.Errorf("local calendar was linked: %+v", cal)
	}

	// A collection that another account links is also skipped with a warning.
	db := svc.db
	res, err := db.ExecContext(context.Background(),
		`INSERT INTO accounts (name, server_url, auth_type, username) VALUES ('other', 'https://cal.example.com/', 'basic', 'alice')`)
	if err != nil {
		t.Fatal(err)
	}
	foreignID, _ := res.LastInsertId()
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO calendars (name, color, account_id, remote_url, owner_email) VALUES ('Foreign', '#7C3AED', ?, 'https://cal.example.com/alice/other/', 'alice')`,
		foreignID); err != nil {
		t.Fatal(err)
	}
	declared := DeclaredAccount{
		Name:         "other-declared",
		ServerURL:    "https://cal.example.com/",
		Username:     "alice",
		AuthType:     "basic",
		PasswordFile: "/run/secrets/other-password",
		Calendars:    []DeclaredAccountCalendar{{Name: "Duplicate", URL: "https://cal.example.com/alice/other/"}},
	}
	warnings, err = svc.Apply(context.Background(), []DeclaredAccount{declared}, store)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "links this remote collection already") {
		t.Fatalf("warnings = %v, want one about the duplicate collection", warnings)
	}
	if accounts := listAccounts(t, q); len(accounts) != 3 {
		t.Errorf("got %d accounts, want 3", len(accounts))
	}
}

func TestApplyBearerAccountCredential(t *testing.T) {
	svc, _, store, q, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{{
		Name:            "token",
		ServerURL:       "https://cal.example.com/",
		Username:        "alice",
		AuthType:        "bearer",
		BearerTokenFile: "/run/secrets/caldav/token",
	}}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	acct := accountNamed(t, listAccounts(t, q), "token")
	cred := store.credentials[acct.ID]
	if cred.BearerTokenFile != declared[0].BearerTokenFile || cred.PasswordFile != "" || cred.AccessToken != "" {
		t.Errorf("credential = %+v, want bearer token file path only", cred)
	}
}

func TestDeclaredAccountAndCalendarRefuseMutations(t *testing.T) {
	svc, calSvc, store, q, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	acct := accountNamed(t, listAccounts(t, q), "work")
	cals, _ := calSvc.List(context.Background())
	cal := calendarNamed(t, cals, "Work")

	if _, err := svc.Create(context.Background(), CreateParams{Name: "work", ServerURL: "https://x.example/", Username: "a", AuthType: "basic"}, auth.Credential{PasswordCommand: "echo x"}, store); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("Create() error = %v, want ErrDeclaredAccount", err)
	}
	if _, err := svc.Rename(context.Background(), acct.ID, "renamed"); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("Rename() error = %v, want ErrDeclaredAccount", err)
	}
	if err := svc.StoreCredential(context.Background(), acct.ID, acct.CredentialFingerprint(), auth.Credential{Password: "secret"}, store); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("StoreCredential() error = %v, want ErrDeclaredAccount", err)
	}
	if err := svc.Delete(context.Background(), acct.ID, store); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("Delete() error = %v, want ErrDeclaredAccount", err)
	}
	if _, err := svc.RemoveWithCalendars(context.Background(), acct.ID, RemoveParams{}, store); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("RemoveWithCalendars() error = %v, want ErrDeclaredAccount", err)
	}
	discovery := Discovery{Account: acct}
	if _, err := svc.ReconcileSelection(context.Background(), discovery, SelectionParams{}, store); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("ReconcileSelection() error = %v, want ErrDeclaredAccount", err)
	}
	if _, err := svc.DiscoverWithCredential(context.Background(), acct.ID, auth.Credential{Password: "secret"}, store); !errors.Is(err, ErrDeclaredAccount) {
		t.Errorf("DiscoverWithCredential() error = %v, want ErrDeclaredAccount", err)
	}

	if _, err := calSvc.Update(context.Background(), cal.ID, "Renamed", cal.Color, cal.Description); !errors.Is(err, calendar.ErrDeclaredAccountCalendar) {
		t.Errorf("calendar Update rename error = %v, want ErrDeclaredAccountCalendar", err)
	}
	if err := calSvc.Delete(context.Background(), cal.ID); !errors.Is(err, calendar.ErrDeclaredAccountCalendar) {
		t.Errorf("calendar Delete() error = %v, want ErrDeclaredAccountCalendar", err)
	}
	if err := calSvc.Disconnect(context.Background(), cal, store); !errors.Is(err, calendar.ErrDeclaredAccountCalendar) {
		t.Errorf("calendar Disconnect() error = %v, want ErrDeclaredAccountCalendar", err)
	}
	if err := calSvc.LinkToAccount(context.Background(), cal.ID, acct.ID, "https://cal.example.com/other/"); !errors.Is(err, calendar.ErrDeclaredAccountCalendar) {
		t.Errorf("calendar LinkToAccount() error = %v, want ErrDeclaredAccountCalendar", err)
	}
}

func TestRemovedDeclarationBecomesMutable(t *testing.T) {
	svc, calSvc, store, q, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, err := svc.Apply(context.Background(), nil, store); err != nil {
		t.Fatalf("Apply(nil) error = %v", err)
	}
	if svc.IsDeclared("work") || calSvc.IsAccountDeclared("Work") {
		t.Error("guards stayed bound after the entry left the config")
	}
	acct := accountNamed(t, listAccounts(t, q), "work")
	if _, err := svc.Rename(context.Background(), acct.ID, "renamed"); err != nil {
		t.Errorf("Rename() after removal error = %v", err)
	}
	cals, _ := calSvc.List(context.Background())
	calendarNamed(t, cals, "Work")
}

func TestApplyMarksExplicitColorDirtyOnCreate(t *testing.T) {
	svc, calSvc, store, q, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	cals, _ := calSvc.List(context.Background())
	cal := calendarNamed(t, cals, "Work")
	row, err := q.GetCalendar(context.Background(), cal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.ColorDirty != 1 {
		t.Errorf("explicitly declared color_dirty = %d, want 1", row.ColorDirty)
	}
}

func TestApplyPreservesPendingColorDirtyOnCollectionChange(t *testing.T) {
	svc, calSvc, store, q, exec := newDeclaredFixture(t)
	declared := declaredWork()
	declared.Calendars[0].Color = ""
	if _, err := svc.Apply(context.Background(), []DeclaredAccount{declared}, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	cals, _ := calSvc.List(context.Background())
	cal := calendarNamed(t, cals, "Work")
	exec(`UPDATE calendars SET color_dirty = 1 WHERE id = ?`, cal.ID)

	updated := declaredWork()
	updated.Calendars[0].Color = ""
	updated.Calendars[0].URL = "https://cal.example.com/alice/new-work/"
	if _, err := svc.Apply(context.Background(), []DeclaredAccount{updated}, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	row, err := q.GetCalendar(context.Background(), cal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.ColorDirty != 1 {
		t.Errorf("color_dirty = %d after collection change, want pending edit preserved", row.ColorDirty)
	}

	// An explicit configured color marks the destination collection dirty
	// even when the local color already matches. The first declaration left
	// the calendar at calendar.DefaultColor, so declaring that same color
	// must still set the dirty latch on the new collection.
	exec(`UPDATE calendars SET color_dirty = 0 WHERE id = ?`, cal.ID)
	final := declaredWork()
	final.Calendars[0].Color = calendar.DefaultColor
	final.Calendars[0].URL = "https://cal.example.com/alice/final-work/"
	if _, err := svc.Apply(context.Background(), []DeclaredAccount{final}, store); err != nil {
		t.Fatalf("Apply() final error = %v", err)
	}
	row, err = q.GetCalendar(context.Background(), cal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.ColorDirty != 1 {
		t.Errorf("color_dirty = %d for an explicit color on a new collection, want 1", row.ColorDirty)
	}
}

func TestApplyWarnsOnSameAccountCollectionDuplicate(t *testing.T) {
	svc, calSvc, store, _, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	for _, url := range []string{
		declared[0].Calendars[0].URL,
		declared[0].Calendars[0].URL + "/",
	} {
		duplicate := declaredWork()
		duplicate.Calendars = []DeclaredAccountCalendar{{Name: "Work copy", URL: url}}
		warnings, err := svc.Apply(context.Background(), []DeclaredAccount{duplicate}, store)
		if err != nil {
			t.Fatalf("Apply() with duplicate %q error = %v", url, err)
		}
		if len(warnings) != 1 || !strings.Contains(warnings[0], "links this remote collection already") {
			t.Fatalf("Apply() with duplicate %q warnings = %v, want one duplicate-link warning", url, warnings)
		}
	}
	cals, _ := calSvc.List(context.Background())
	for _, cal := range cals {
		if cal.Name == "Work copy" {
			t.Fatal("duplicate declared calendar was created")
		}
	}
}

func TestApplyWarnsOnRelinkToLinkedCollection(t *testing.T) {
	svc, calSvc, store, _, _ := newDeclaredFixture(t)
	declared := declaredWork()
	declared.Calendars = append(declared.Calendars, DeclaredAccountCalendar{
		Name: "Work2",
		URL:  "https://cal.example.com/alice/work2/",
	})
	if _, err := svc.Apply(context.Background(), []DeclaredAccount{declared}, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	cals, _ := calSvc.List(context.Background())
	work := calendarNamed(t, cals, "Work")
	work2 := calendarNamed(t, cals, "Work2")

	// Changing Work2 to Work's collection must warn and keep the old link.
	declared.Calendars[1].URL = declared.Calendars[0].URL
	warnings, err := svc.Apply(context.Background(), []DeclaredAccount{declared}, store)
	if err != nil {
		t.Fatalf("Apply() relink error = %v", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "links this remote collection already") {
		t.Fatalf("warnings = %v, want one duplicate-link warning", warnings)
	}
	cals, _ = calSvc.List(context.Background())
	workNow := calendarNamed(t, cals, "Work")
	work2Now := calendarNamed(t, cals, "Work2")
	if workNow.RemoteURL != work.RemoteURL {
		t.Errorf("Work URL changed to %q", workNow.RemoteURL)
	}
	if work2Now.RemoteURL != work2.RemoteURL {
		t.Errorf("Work2 URL = %q after refused relink, want %q", work2Now.RemoteURL, work2.RemoteURL)
	}
}

func TestApplyWaitsForActiveCalendarLockBeforeRelink(t *testing.T) {
	svc, calSvc, store, q, _ := newDeclaredFixture(t)
	declared := []DeclaredAccount{declaredWork()}
	if _, err := svc.Apply(context.Background(), declared, store); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	cals, _ := calSvc.List(context.Background())
	work := calendarNamed(t, cals, "Work")

	release, err := synclock.Calendars(context.Background(), svc.db, storage.MoveLockSet(q, work.ID))
	if err != nil {
		t.Fatalf("acquire calendar lock: %v", err)
	}
	updated := declaredWork()
	updated.Calendars[0].URL = "https://cal.example.com/alice/relinked/"
	done := make(chan error, 1)
	go func() {
		_, applyErr := svc.Apply(context.Background(), []DeclaredAccount{updated}, store)
		done <- applyErr
	}()
	select {
	case err := <-done:
		release()
		t.Fatalf("Apply() finished while the calendar lock was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Apply() after release error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Apply() did not finish after releasing the calendar lock")
	}
	cals, _ = calSvc.List(context.Background())
	if got := calendarNamed(t, cals, "Work").RemoteURL; got != updated.Calendars[0].URL {
		t.Errorf("Work URL = %q, want %q", got, updated.Calendars[0].URL)
	}
}
