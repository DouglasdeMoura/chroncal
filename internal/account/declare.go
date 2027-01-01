package account

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/synclock"
)

// ErrDeclaredAccount reports a change of an account that an [[accounts]]
// entry of config.toml declares. The config entry manages the connection and
// the credential source. The user changes or removes the entry first.
var ErrDeclaredAccount = model.NewInputError(
	"an [[accounts]] entry in config.toml declares this account; change the config entry first")

// DeclaredAccountCalendar is one [[accounts.calendars]] entry from config.toml.
type DeclaredAccountCalendar struct {
	Name        string
	URL         string
	Color       string
	Description string
}

// DeclaredAccount is one [[accounts]] entry from config.toml. The credential
// fields hold file paths, never a secret.
type DeclaredAccount struct {
	Name            string
	ServerURL       string
	Username        string
	AuthType        string
	AllowInsecure   bool
	PasswordFile    string
	BearerTokenFile string
	Calendars       []DeclaredAccountCalendar
}

// IsDeclared reports whether Apply bound an [[accounts]] entry to an account
// with that exact name.
func (s *Service) IsDeclared(name string) bool {
	s.declaredMu.RLock()
	defer s.declaredMu.RUnlock()
	return s.declaredAccounts[name]
}

// IsDeclaredCalendar reports whether Apply bound an [[accounts]] entry to a
// calendar with that exact name.
func (s *Service) IsDeclaredCalendar(name string) bool {
	s.declaredMu.RLock()
	defer s.declaredMu.RUnlock()
	return s.declaredCalendars[name]
}

func (s *Service) setDeclared(accounts, calendars map[string]bool) {
	s.declaredMu.Lock()
	defer s.declaredMu.Unlock()
	s.declaredAccounts = accounts
	s.declaredCalendars = calendars
}

func (s *Service) bindDeclaredAccount(name string) {
	s.declaredMu.Lock()
	defer s.declaredMu.Unlock()
	if s.declaredAccounts == nil {
		s.declaredAccounts = make(map[string]bool)
	}
	s.declaredAccounts[name] = true
}

func (s *Service) bindDeclaredCalendar(name string) {
	s.declaredMu.Lock()
	defer s.declaredMu.Unlock()
	if s.declaredCalendars == nil {
		s.declaredCalendars = make(map[string]bool)
	}
	s.declaredCalendars[name] = true
}

// refuseDeclared returns ErrDeclaredAccount when the account is declared.
func (s *Service) refuseDeclared(name string) error {
	if s.IsDeclared(name) {
		return fmt.Errorf("account %q: %w", name, ErrDeclaredAccount)
	}
	return nil
}

// Apply reconciles the [[accounts]] entries into the database. For each entry
// it creates a missing account and updates a changed server, auth type, or
// username. It stores the credential source (a file path, never a secret) in
// the credential store. It creates missing declared calendars and links them
// to their account and collection. An unlinked or foreign calendar with the
// same name is skipped with a warning; Apply never adopts or deletes an
// existing local calendar. Removing an entry from config.toml leaves the
// account, the credential source, and the calendars in place; the user
// removes them with the CLI or TUI.
//
// Apply runs on every launch, so it must stay idempotent and cheap. It reads
// the calendars once per account and writes only rows that differ.
func (s *Service) Apply(ctx context.Context, declared []DeclaredAccount, store auth.CredentialStore) (warnings []string, err error) {
	s.setDeclared(make(map[string]bool, len(declared)), make(map[string]bool))
	if len(declared) == 0 {
		return nil, nil
	}
	if store == nil {
		return nil, fmt.Errorf("credential store is required to apply [[accounts]]")
	}
	seenAccounts := make(map[string]bool, len(declared))
	seenCalendars := make([]string, 0)
	for i := range declared {
		d := declared[i]
		name := strings.TrimSpace(d.Name)
		if name == "" {
			return nil, fmt.Errorf("accounts: an entry has no name")
		}
		if strings.HasPrefix(name, legacyHiddenPrefix) {
			return nil, fmt.Errorf("account %q: account name uses reserved prefix %q", name, legacyHiddenPrefix)
		}
		for earlier := range seenAccounts {
			if strings.EqualFold(earlier, name) {
				return nil, fmt.Errorf("accounts: duplicate name %q", name)
			}
		}
		seenAccounts[name] = true
		d.Name = name
		d.Username = strings.TrimSpace(d.Username)
		d.AuthType = strings.ToLower(strings.TrimSpace(d.AuthType))
		if d.AuthType == "" {
			d.AuthType = "basic"
		}
		serverURL, validateErr := validateServerURL(d.ServerURL, d.AllowInsecure)
		if validateErr != nil {
			return nil, fmt.Errorf("account %q: %w", name, validateErr)
		}
		d.ServerURL = serverURL
		if d.Username == "" {
			return nil, fmt.Errorf("account %q: username is required", name)
		}
		switch d.AuthType {
		case "basic":
		case "bearer":
		case "oauth2":
			return nil, fmt.Errorf("account %q: oauth2 is interactive and cannot be declared in config.toml", name)
		default:
			return nil, fmt.Errorf("account %q: invalid auth type %q", name, d.AuthType)
		}
		desiredCred := auth.Credential{
			Username:        d.Username,
			PasswordFile:    strings.TrimSpace(d.PasswordFile),
			BearerTokenFile: strings.TrimSpace(d.BearerTokenFile),
		}
		if d.AuthType == "basic" {
			if desiredCred.BearerTokenFile != "" {
				return nil, fmt.Errorf("account %q: bearer_token_file is only valid with auth = \"bearer\"", name)
			}
			if !desiredCred.HasPasswordFile() {
				return nil, fmt.Errorf("account %q: basic auth needs password_file", name)
			}
		} else {
			if desiredCred.HasPasswordFile() {
				return nil, fmt.Errorf("account %q: password_file is only valid with auth = \"basic\"", name)
			}
			if desiredCred.BearerTokenFile == "" {
				return nil, fmt.Errorf("account %q: bearer auth needs bearer_token_file", name)
			}
		}
		for _, c := range d.Calendars {
			calName := strings.TrimSpace(c.Name)
			if calName == "" {
				return nil, fmt.Errorf("account %q: a declared calendar has no name", name)
			}
			for _, earlier := range seenCalendars {
				if strings.EqualFold(earlier, calName) {
					return nil, fmt.Errorf("account %q: duplicate calendar name %q", name, calName)
				}
			}
			seenCalendars = append(seenCalendars, calName)
		}
		warnings, err = s.applyAccount(ctx, declaredAccount{account: d, credential: desiredCred}, store, warnings)
		if err != nil {
			return warnings, err
		}
	}
	return warnings, nil
}

type declaredAccount struct {
	account    DeclaredAccount
	credential auth.Credential
}

func (s *Service) applyAccount(ctx context.Context, d declaredAccount, store auth.CredentialStore, warnings []string) ([]string, error) {
	name := d.account.Name
	release, err := s.lockDeclaredCalendars(ctx, name, d.account.Calendars)
	if err != nil {
		return warnings, fmt.Errorf("lock declared calendars of account %q: %w", name, err)
	}
	defer release()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return warnings, fmt.Errorf("begin account apply: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)

	row, getErr := qtx.GetAccountByName(ctx, name)
	created := false
	identityChanged := false
	switch {
	case errors.Is(getErr, sql.ErrNoRows):
		row, err = qtx.CreateAccount(ctx, storage.CreateAccountParams{
			Name:      name,
			ServerUrl: d.account.ServerURL,
			AuthType:  d.account.AuthType,
			Username:  d.account.Username,
		})
		if err != nil {
			return warnings, fmt.Errorf("create account %q: %w", name, err)
		}
		if err := qtx.AdvanceCurrentCredentialAccountWatermark(ctx, row.ID); err != nil {
			return warnings, fmt.Errorf("advance credential account watermark: %w", err)
		}
		created = true
		identityChanged = true
	case getErr != nil:
		return warnings, fmt.Errorf("get account %q: %w", name, getErr)
	default:
		oldFingerprint := auth.AccountFingerprint(row.ServerUrl, row.AuthType, row.Username)
		newFingerprint := auth.AccountFingerprint(d.account.ServerURL, d.account.AuthType, d.account.Username)
		if row.ServerUrl != d.account.ServerURL || row.AuthType != d.account.AuthType || row.Username != d.account.Username {
			if err := qtx.UpdateAccount(ctx, storage.UpdateAccountParams{
				ID:        row.ID,
				Name:      row.Name,
				ServerUrl: d.account.ServerURL,
				AuthType:  d.account.AuthType,
				Username:  d.account.Username,
			}); err != nil {
				return warnings, fmt.Errorf("update account %q: %w", name, err)
			}
			row.ServerUrl, row.AuthType, row.Username = d.account.ServerURL, d.account.AuthType, d.account.Username
			identityChanged = oldFingerprint != newFingerprint
			if identityChanged {
				linked, err := qtx.ListCalendarsByAccount(ctx, &row.ID)
				if err != nil {
					return warnings, fmt.Errorf("list account %q calendars: %w", name, err)
				}
				for _, cal := range linked {
					if err := qtx.ClearCalendarSyncHealth(ctx, cal.ID); err != nil {
						return warnings, fmt.Errorf("clear sync health of calendar %q: %w", cal.Name, err)
					}
				}
			}
		}
	}

	account := fromStorage(row)
	declaredNames := make([]string, 0, len(d.account.Calendars))
	for _, c := range d.account.Calendars {
		calName := strings.TrimSpace(c.Name)
		for _, earlier := range declaredNames {
			if strings.EqualFold(earlier, calName) {
				return warnings, fmt.Errorf("account %q: duplicate calendar name %q", name, calName)
			}
		}
		declaredNames = append(declaredNames, calName)
	}
	rows, err := qtx.ListCalendars(ctx)
	if err != nil {
		return warnings, fmt.Errorf("list calendars: %w", err)
	}
	boundCalendars := make([]string, 0, len(d.account.Calendars))
	for _, c := range d.account.Calendars {
		var bound bool
		warnings, bound, err = s.applyDeclaredCalendar(ctx, qtx, account, c, &rows, warnings)
		if err != nil {
			return warnings, err
		}
		if bound {
			boundCalendars = append(boundCalendars, strings.TrimSpace(c.Name))
		}
	}

	if err := tx.Commit(); err != nil {
		return warnings, fmt.Errorf("commit account apply %q: %w", name, err)
	}
	s.bindDeclaredAccount(row.Name)
	for _, calName := range boundCalendars {
		s.bindDeclaredCalendar(calName)
	}

	fingerprint := auth.AccountFingerprint(account.ServerURL, account.AuthType, account.Username)
	desired := d.credential
	desired.AccountID = account.ID
	desired.Username = account.Username
	desired.AccountFingerprint = fingerprint
	if err := desired.ValidatePasswordSources(); err != nil {
		return warnings, fmt.Errorf("account %q credentials: %w", name, err)
	}
	if err := desired.ValidateTokenSources(); err != nil {
		return warnings, fmt.Errorf("account %q credentials: %w", name, err)
	}
	needSet := created || identityChanged
	if !needSet {
		stored, getCredErr := store.Get(account.ID, fingerprint)
		switch {
		case getCredErr == nil:
			needSet = !credentialMatchesDeclared(stored, desired)
		case errors.Is(getCredErr, auth.ErrCredentialNotFound), errors.Is(getCredErr, auth.ErrCredentialIdentityMismatch):
			needSet = true
		default:
			return warnings, fmt.Errorf("read account %q credentials: %w", name, getCredErr)
		}
	}
	if needSet {
		if err := store.Set(desired); err != nil {
			return warnings, fmt.Errorf("store account %q credentials: %w", name, err)
		}
	}
	return warnings, nil
}

func (s *Service) applyDeclaredCalendar(
	ctx context.Context,
	qtx *storage.Queries,
	acct Account,
	c DeclaredAccountCalendar,
	rows *[]storage.Calendar,
	warnings []string,
) ([]string, bool, error) {
	calName := strings.TrimSpace(c.Name)
	rawURL := strings.TrimSpace(c.URL)
	var existing *storage.Calendar
	var caseMatch *storage.Calendar
	for i := range *rows {
		row := &(*rows)[i]
		if row.Name == calName {
			existing = row
			break
		}
		if strings.EqualFold(row.Name, calName) {
			caseMatch = row
		}
	}
	if existing == nil && caseMatch != nil {
		warnings = append(warnings, fmt.Sprintf("calendar %q: another calendar %q differs only in case; rename it first", calName, caseMatch.Name))
		return warnings, false, nil
	}
	explicitColor := strings.TrimSpace(c.Color) != ""
	color := strings.TrimSpace(c.Color)
	if color == "" {
		color = calendar.DefaultColor
	}
	desc := strings.TrimSpace(c.Description)
	if existing == nil {
		links, err := calendar.LoadCollectionLinks(ctx, qtx)
		if err != nil {
			return warnings, false, err
		}
		if other, linked := links.Find(rawURL, acct.ServerURL, acct.Username, calendar.CollectionLinkScope{}); linked {
			warnings = append(warnings, fmt.Sprintf("calendar %q: %v", calName, calendar.CollectionLinkedError(other.Name)))
			return warnings, false, nil
		}
		created, err := qtx.CreateDiscoveredCalendar(ctx, storage.CreateDiscoveredCalendarParams{
			Name:             calName,
			Color:            color,
			Description:      storage.StringToNullable(desc),
			AccountID:        &acct.ID,
			RemoteUrl:        storage.StringToNullable(rawURL),
			RemoteName:       calName,
			RemoteAccess:     "unknown",
			RemoteComponents: "",
			OwnerEmail:       acct.Username,
		})
		if err != nil {
			return warnings, false, fmt.Errorf("create calendar %q: %w", calName, err)
		}
		if explicitColor {
			if err := qtx.MarkCalendarColorDirty(ctx, created.ID); err != nil {
				return warnings, false, fmt.Errorf("mark calendar %q color dirty: %w", calName, err)
			}
			created.ColorDirty = 1
		}
		count, err := qtx.CountDefaultCalendars(ctx)
		if err != nil {
			return warnings, false, fmt.Errorf("count default calendars: %w", err)
		}
		if count == 0 {
			if err := qtx.SetCalendarAsDefault(ctx, created.ID); err != nil {
				return warnings, false, fmt.Errorf("set default calendar: %w", err)
			}
		}
		*rows = append(*rows, created)
		return warnings, true, nil
	}
	if existing.AccountID == nil || *existing.AccountID != acct.ID {
		warnings = append(warnings, fmt.Sprintf("calendar %q: already exists and is not linked to account %q; remove it or rename it first", calName, acct.Name))
		return warnings, false, nil
	}
	updated := false
	currentURL := storage.NullableToString(existing.RemoteUrl)
	collectionChanged := calendar.CollectionKey(currentURL, acct.ServerURL) != calendar.CollectionKey(rawURL, acct.ServerURL)
	if collectionChanged {
		links, err := calendar.LoadCollectionLinks(ctx, qtx)
		if err != nil {
			return warnings, false, err
		}
		if other, linked := links.Find(rawURL, acct.ServerURL, acct.Username, calendar.CollectionLinkScope{CalendarID: existing.ID}); linked {
			warnings = append(warnings, fmt.Sprintf("calendar %q: %v", calName, calendar.CollectionLinkedError(other.Name)))
			return warnings, false, nil
		}
		preserveColorDirty := existing.ColorDirty != 0 || explicitColor
		if err := calendar.ResetRemoteState(ctx, qtx, existing.ID, preserveColorDirty); err != nil {
			return warnings, false, fmt.Errorf("clear remote state of calendar %q: %w", existing.Name, err)
		}
		if err := qtx.LinkCalendarToAccount(ctx, storage.LinkCalendarToAccountParams{
			ID:             existing.ID,
			AccountID:      &acct.ID,
			RemoteUrl:      storage.StringToNullable(rawURL),
			SameCollection: 0,
		}); err != nil {
			return warnings, false, fmt.Errorf("link calendar %q: %w", existing.Name, err)
		}
		if err := qtx.MarkLocalItemsDirtyInCalendar(ctx, existing.ID); err != nil {
			return warnings, false, fmt.Errorf("mark calendar %q items dirty: %w", existing.Name, err)
		}
		if err := qtx.MarkMovedCopiesDirtyInCalendar(ctx, existing.ID); err != nil {
			return warnings, false, fmt.Errorf("mark calendar %q moved copies dirty: %w", existing.Name, err)
		}
		updated = true
	} else if currentURL != rawURL {
		if err := qtx.LinkCalendarToAccount(ctx, storage.LinkCalendarToAccountParams{
			ID:             existing.ID,
			AccountID:      &acct.ID,
			RemoteUrl:      storage.StringToNullable(rawURL),
			SameCollection: 1,
		}); err != nil {
			return warnings, false, fmt.Errorf("update calendar %q collection URL: %w", existing.Name, err)
		}
		updated = true
	}
	newColor := existing.Color
	colorChanged := false
	if strings.TrimSpace(c.Color) != "" && !strings.EqualFold(c.Color, existing.Color) {
		newColor = c.Color
		colorChanged = true
	}
	existingDesc := storage.NullableToString(existing.Description)
	newDesc := existingDesc
	descChanged := false
	if desc != "" && desc != existingDesc {
		newDesc = desc
		descChanged = true
	}
	if colorChanged || descChanged {
		if _, err := qtx.UpdateCalendar(ctx, storage.UpdateCalendarParams{
			ID:          existing.ID,
			Name:        existing.Name,
			Color:       newColor,
			Description: storage.StringToNullable(newDesc),
		}); err != nil {
			return warnings, false, fmt.Errorf("update calendar %q: %w", existing.Name, err)
		}
		if colorChanged {
			if err := qtx.MarkCalendarColorDirty(ctx, existing.ID); err != nil {
				return warnings, false, fmt.Errorf("mark calendar %q color dirty: %w", existing.Name, err)
			}
		}
		updated = true
	}
	if existing.OwnerEmail != acct.Username {
		if err := qtx.UpdateCalendarOwnerEmail(ctx, storage.UpdateCalendarOwnerEmailParams{
			OwnerEmail: acct.Username,
			ID:         existing.ID,
		}); err != nil {
			return warnings, false, fmt.Errorf("update calendar %q owner email: %w", existing.Name, err)
		}
		updated = true
	}
	if updated {
		refreshed, err := qtx.GetCalendar(ctx, existing.ID)
		if err != nil {
			return warnings, false, fmt.Errorf("get updated calendar %q: %w", existing.Name, err)
		}
		*existing = refreshed
	}
	return warnings, true, nil
}

// lockDeclaredCalendars acquires the calendar lifecycle locks before the
// apply transaction. A sync that is in flight finishes before Apply resets or
// relinks a declared calendar, and a calendar move that touches the set is
// locked too. The resolver runs again after a lock, so a calendar whose set
// changed while Apply waited is locked again.
func (s *Service) lockDeclaredCalendars(ctx context.Context, accountName string, calendars []DeclaredAccountCalendar) (func(), error) {
	if len(calendars) == 0 {
		return func() {}, nil
	}
	names := make([]string, len(calendars))
	for i, c := range calendars {
		names[i] = strings.TrimSpace(c.Name)
	}
	resolve := func(ctx context.Context) (map[int64]int64, error) {
		var accountID int64
		if acct, err := s.q.GetAccountByName(ctx, accountName); err == nil {
			accountID = acct.ID
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		rows, err := s.q.ListCalendars(ctx)
		if err != nil {
			return nil, err
		}
		locks := make(map[int64]int64)
		for _, row := range rows {
			matched := accountID != 0 && row.AccountID != nil && *row.AccountID == accountID
			if !matched {
				for _, name := range names {
					if strings.EqualFold(row.Name, name) {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
			related, err := storage.MoveLockSet(s.q, row.ID)(ctx)
			if err != nil {
				return nil, err
			}
			for id, lockID := range related {
				locks[id] = lockID
			}
		}
		return locks, nil
	}
	return synclock.Calendars(ctx, s.db, resolve)
}

func credentialMatchesDeclared(stored, desired auth.Credential) bool {
	return stored.Username == desired.Username &&
		stored.Password == desired.Password &&
		stored.PasswordCommand == desired.PasswordCommand &&
		stored.PasswordFile == desired.PasswordFile &&
		stored.AccessToken == desired.AccessToken &&
		stored.BearerTokenFile == desired.BearerTokenFile
}
