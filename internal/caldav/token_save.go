package caldav

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/emersion/go-webdav"

	"github.com/douglasdemoura/chroncal/internal/auth"
)

// tokenSaveRetryDelay is the minimum time between a failed save and the next
// save attempt on a request of the same client. A locked keyring can block
// each attempt for a long time, so a request must not repeat it each time. A
// new client does not wait: it tries the save at once.
const tokenSaveRetryDelay = time.Minute

// fastTokenSave is the longest save attempt that finalSave repeats. A slow
// attempt shows a store that blocks, for example a locked keyring.
const fastTokenSave = 2 * time.Second

// TokenSaveEvent tells the user interface about the save of a refreshed
// OAuth token. It never holds a token.
type TokenSaveEvent struct {
	AccountID int64
	Username  string
	// Err is the cause of a failed save. A nil Err ends an earlier failure:
	// a later save worked, or the user signed in again.
	Err error
	// Rotated reports that the server also replaced the refresh token. The
	// saved sign-in can then stop working when this process ends.
	Rotated bool
}

// SetTokenSaveReporter sets the function that receives each TokenSaveEvent.
// A failure of one account gives one event until a save works again. The
// function runs on the goroutine of the CalDAV request. A nil function drops
// the events.
//
// The TUI and the CLI set it at startup, so every path that refreshes a
// token reports a failed save.
func SetTokenSaveReporter(report func(TokenSaveEvent)) {
	unsavedTokens.mu.Lock()
	defer unsavedTokens.mu.Unlock()
	unsavedTokens.report = report
}

// UnsavedTokenError returns the cause when this process holds a refreshed
// token of the account that the credential store did not save. It returns nil
// when the store holds a good credential.
func UnsavedTokenError(accountID int64) error {
	unsavedTokens.mu.Lock()
	defer unsavedTokens.mu.Unlock()
	if entry := unsavedTokens.byAccount[accountID]; entry.reported {
		return entry.cause
	}
	return nil
}

// unsavedToken is a refreshed token that the credential store did not save.
type unsavedToken struct {
	// stored is the credential that the store still holds.
	stored auth.Credential
	// newest is the credential that the store must hold.
	newest auth.Credential
	// cause is the error of the last save attempt.
	cause error
	// reported is true while the user knows about the failure.
	reported bool
}

func (u unsavedToken) rotated() bool {
	return u.newest.RefreshToken != u.stored.RefreshToken
}

// apply returns cred with the newest token. The second result is false when
// cred is not the credential that the token replaces.
//
// A credential with another refresh token comes from a new sign-in or from
// another process, so it wins. A credential with the same refresh token and
// another access token is newer too. It keeps its access token, but it takes
// a rotated refresh token, because the server can refuse the old one.
func (u unsavedToken) apply(cred auth.Credential) (auth.Credential, bool) {
	if cred.RefreshToken == "" || cred.RefreshToken != u.stored.RefreshToken {
		return cred, false
	}
	if cred.AccessToken == u.stored.AccessToken {
		cred.AccessToken = u.newest.AccessToken
		cred.TokenExpiry = u.newest.TokenExpiry
	} else if !u.rotated() {
		return cred, false
	}
	cred.RefreshToken = u.newest.RefreshToken
	return cred, true
}

// unsavedTokenSet keeps the unsaved token of each account for the life of
// the process. Each operation makes its own client from the stored
// credential. Without this set, the next client sends a refresh token that
// the server can already refuse.
type unsavedTokenSet struct {
	mu        sync.Mutex
	byAccount map[int64]unsavedToken
	report    func(TokenSaveEvent)
}

var unsavedTokens = &unsavedTokenSet{byAccount: map[int64]unsavedToken{}}

// load returns the newest form of cred, a credential that the caller just
// read from the store. The second result reports an unsaved token.
//
// A cred that the unsaved token does not replace is a newer one, for example
// from a new sign-in. The failure then ends for the user. The set keeps the
// token: a failed reconnect puts the earlier credential back, and that
// credential still needs the token.
func (s *unsavedTokenSet) load(cred auth.Credential) (auth.Credential, bool) {
	newest, ok := s.peek(cred)
	if !ok {
		s.end(cred, false)
	}
	return newest, ok
}

// peek is load for a credential that is possibly old. It ends no failure.
func (s *unsavedTokenSet) peek(cred auth.Credential) (auth.Credential, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.byAccount[cred.AccountID]
	if !ok {
		return cred, false
	}
	return entry.apply(cred)
}

// keep records a failed save. It reports the first failure only.
func (s *unsavedTokenSet) keep(stored, newest auth.Credential, cause error) {
	entry := unsavedToken{stored: stored, newest: newest, cause: cause, reported: true}
	s.mu.Lock()
	known := s.byAccount[newest.AccountID].reported
	s.byAccount[newest.AccountID] = entry
	report := s.report
	s.mu.Unlock()
	if !known && report != nil {
		report(TokenSaveEvent{
			AccountID: newest.AccountID, Username: newest.Username,
			Err: cause, Rotated: entry.rotated(),
		})
	}
}

// end reports the end of the failure for the account of cred, because the
// store holds a good credential. With drop, it also forgets the token.
func (s *unsavedTokenSet) end(cred auth.Credential, drop bool) {
	s.mu.Lock()
	entry, ok := s.byAccount[cred.AccountID]
	known := entry.reported
	if drop {
		delete(s.byAccount, cred.AccountID)
	} else if ok {
		entry.reported = false
		s.byAccount[cred.AccountID] = entry
	}
	report := s.report
	s.mu.Unlock()
	if known && report != nil {
		report(TokenSaveEvent{AccountID: cred.AccountID, Username: cred.Username})
	}
}

// tokenSource refreshes the OAuth token of one client and saves it. The
// mutex of oauth2HTTPClient guards it.
type tokenSource struct {
	// cred is the newest credential, and stored is the one in the store.
	cred, stored auth.Credential
	persist      func(auth.Credential) error
	unsaved      bool
	nextSave     time.Time
	saveTime     time.Duration // the duration of the last save attempt
}

// newTokenSource returns the source for a credential that the caller just
// read from the store. When a save of an earlier client failed, it takes the
// token of that client and tries the save again.
func newTokenSource(cred auth.Credential, persist func(auth.Credential) error) *tokenSource {
	s := &tokenSource{stored: cred, persist: persist}
	s.cred, s.unsaved = unsavedTokens.load(cred)
	s.retrySave()
	return s
}

// refresh gets a new token and saves it. With errPersistRefresh, the token
// is good but the save failed. The user gets that failure from the
// TokenSaveEvent.
func (s *tokenSource) refresh(ctx context.Context) (string, time.Time, error) {
	// Another client can hold a newer token that the store does not have.
	if newest, ok := unsavedTokens.peek(s.stored); ok && newest.RefreshToken != s.cred.RefreshToken {
		s.cred, s.unsaved = newest, true
	}
	refreshed, err := refreshGoogleTokenFn(ctx, s.cred.OAuthClientID, s.cred.OAuthClientSecret, s.cred.RefreshToken)
	if err != nil {
		return "", time.Time{}, err
	}
	s.cred.AccessToken = refreshed.AccessToken
	if refreshed.RefreshToken != "" {
		s.cred.RefreshToken = refreshed.RefreshToken
	}
	// A reply with no expires_in gives an expiry at the time of the
	// refresh. Keep that expiry as unknown, or each request refreshes
	// again.
	expiry := refreshed.Expiry
	s.cred.TokenExpiry = ""
	if expiry.After(time.Now()) {
		s.cred.TokenExpiry = expiry.Format(time.RFC3339)
	} else {
		expiry = time.Time{}
	}
	return s.cred.AccessToken, expiry, s.save()
}

// save writes the newest credential to the store.
func (s *tokenSource) save() error {
	if s.persist == nil {
		return nil
	}
	start := time.Now()
	err := s.persist(s.cred)
	s.saveTime = time.Since(start)
	if err != nil {
		s.unsaved = true
		s.nextSave = time.Now().Add(tokenSaveRetryDelay)
		unsavedTokens.keep(s.stored, s.cred, err)
		return fmt.Errorf("%w: %w", errPersistRefresh, err)
	}
	s.stored, s.unsaved = s.cred, false
	unsavedTokens.end(s.cred, true)
	return nil
}

// retrySave saves an unsaved token again when the delay passed. A failure
// needs no action here: the token stays in unsavedTokens.
func (s *tokenSource) retrySave() {
	if !s.unsaved || time.Now().Before(s.nextSave) {
		return
	}
	// Another client can have saved a newer token. An old token must not
	// replace it.
	newest, ok := unsavedTokens.peek(s.stored)
	if !ok {
		s.unsaved = false
		return
	}
	s.cred = newest
	_ = s.save()
}

// finalSave tries an unsaved token once more at the end of an operation. A
// short CLI process has no later request, and the token goes when the process
// ends. It does nothing when the last attempt was slow.
func (s *tokenSource) finalSave() {
	if s.saveTime <= fastTokenSave {
		s.nextSave = time.Time{}
		s.retrySave()
	}
}

// finishTokenSave runs finalSave for a client of httpClientFromCredential.
// Another client has nothing to save.
func finishTokenSave(client webdav.HTTPClient) {
	if bounded, ok := client.(boundedHTTPClient); ok {
		client = bounded.inner
	}
	if c, ok := client.(*oauth2HTTPClient); ok && c.finalSave != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.finalSave()
	}
}

// Finish ends the use of the client. It tries the save of an unsaved OAuth
// token once more. Call it while you hold the account lock.
func (c *Client) Finish() { finishTokenSave(c.httpClient) }
