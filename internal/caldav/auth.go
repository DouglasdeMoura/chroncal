package caldav

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/emersion/go-webdav"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/retry"
)

var refreshGoogleTokenFn = auth.RefreshGoogleToken

// errPersistRefresh marks a refresh that the server accepted but that the
// credential store did not save. The refresh function then also gives the
// new token and its expiry.
var errPersistRefresh = errors.New("save refreshed credential")

// NewClientFromCredential creates a CalDAV client using the provided credential.
func NewClientFromCredential(endpoint string, cred auth.Credential, persist func(auth.Credential) error) (*Client, error) {
	httpClient, err := httpClientFromCredential(cred, persist)
	if err != nil {
		return nil, err
	}
	return NewClient(httpClient, endpoint)
}

func httpClientFromCredential(cred auth.Credential, persist func(auth.Credential) error) (webdav.HTTPClient, error) {
	tokens := newTokenSource(cred, persist)
	cred = tokens.cred
	switch {
	case cred.HasBearerSource():
		accessToken, err := cred.ResolveAccessToken()
		if err != nil {
			return nil, err
		}
		httpClient := &oauth2HTTPClient{
			inner:       defaultHTTPClient,
			accessToken: accessToken,
		}
		if cred.TokenExpiry != "" {
			if expiry, err := time.Parse(time.RFC3339, cred.TokenExpiry); err == nil {
				httpClient.expiry = expiry
			}
		}
		if cred.RefreshToken != "" && cred.OAuthClientID != "" {
			httpClient.refreshFn = tokens.refresh
			httpClient.retrySave = tokens.retrySave
			httpClient.finalSave = tokens.finalSave
		}
		return httpClient, nil
	case cred.HasPasswordSource():
		// Resolve the password here. A password file or command keeps the
		// secret out of the keyring, so it exists only in this client.
		password, err := cred.ResolvePassword(context.Background())
		if err != nil {
			return nil, err
		}
		return webdav.HTTPClientWithBasicAuth(defaultHTTPClient, cred.Username, password), nil
	default:
		return nil, fmt.Errorf("credential has no password or access token")
	}
}

// oauth2HTTPClient adds OAuth 2.0 Bearer token to requests.
// It supports token refresh when a refresh function is provided.
type oauth2HTTPClient struct {
	inner       *http.Client
	accessToken string
	expiry      time.Time
	refreshFn   func(ctx context.Context) (string, time.Time, error)
	// retrySave saves a token again after a failed save. It can be nil.
	retrySave func()
	// finalSave does the same at the end of an operation. It can be nil.
	finalSave func()
	// triedNoExpiry stops the refresh of a token with no expiry after one
	// attempt. The flag stays set after a failure too, so no request repeats
	// the attempt. A refresh of an expired token sets it too: the reply can
	// carry no expires_in, and the new token then needs no second refresh.
	triedNoExpiry bool
	// noExpiryErr keeps a refused refresh of a token with no expiry. Each
	// later request returns it, as the expiry path does.
	noExpiryErr error
	mu          sync.Mutex
}

func (c *oauth2HTTPClient) Do(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	switch {
	case c.refreshFn == nil:
	case c.expiry.IsZero():
		if err := c.refreshNoExpiry(req.Context()); err != nil {
			c.mu.Unlock()
			return nil, fmt.Errorf("oauth token refresh: %w", err)
		}
	case time.Now().After(c.expiry.Add(-30 * time.Second)):
		newToken, newExpiry, err := c.refreshFn(req.Context())
		if refreshAccepted(newToken, err) {
			c.accessToken = newToken
			c.expiry = newExpiry
			c.triedNoExpiry = true
		} else if !retry.IsTransient(err) {
			// Non-transient refresh failure (e.g. revoked token): fail fast
			// rather than sending a doomed request with a stale token.
			c.mu.Unlock()
			return nil, fmt.Errorf("oauth token refresh: %w", err)
		}
		// Transient failure after internal retries exhausted: proceed with
		// stale token and let the outer CalDAV retry handle the 401.
	}
	if c.retrySave != nil {
		c.retrySave()
	}
	token := c.accessToken
	c.mu.Unlock()

	req.Header.Set("Authorization", "Bearer "+token)
	return c.inner.Do(req)
}

// refreshAccepted reports whether the server accepted a refresh that gave
// token and err. A failed save of the new token does not change that: the
// token works, and the server can already refuse the old one.
func refreshAccepted(token string, err error) bool {
	return err == nil || errors.Is(err, errPersistRefresh) && token != ""
}

// refreshNoExpiry refreshes a token with no expiry once. The caller holds mu.
//
// The stored credential can lack the expiry, and the age of the token is
// then unknown. Without a refresh, the client sends the token until it
// fails. Nothing refreshes the token after a 401, so sync then stays broken.
//
// The rules for the result of the refresh:
//   - A success, or a failed save of an accepted refresh, gives the new
//     token. A refresh that gives no expiry does not cause a second refresh.
//   - A refused refresh returns its error on this request and on each later
//     request, as the expiry path does. The error then shows the user that
//     the login needs a new sign-in.
//   - A refusal is a reply of the token endpoint with a status that is not
//     transient, for example 400 invalid_grant.
//   - Each other failure sends the stored token, because the token can
//     still be valid. This includes a transient failure, a reply that does
//     not parse, and a TLS error. No later request on this client tries
//     again, so a slow token endpoint does not hold mu on each request.
//   - A canceled request does not use up the attempt.
func (c *oauth2HTTPClient) refreshNoExpiry(ctx context.Context) error {
	if c.noExpiryErr != nil {
		return c.noExpiryErr
	}
	if c.triedNoExpiry {
		return nil
	}
	newToken, newExpiry, err := c.refreshFn(ctx)
	switch {
	case refreshAccepted(newToken, err):
		c.accessToken = newToken
		c.expiry = newExpiry
	case ctx.Err() != nil:
		return err
	case retry.StatusCode(err) != 0 && !retry.IsTransient(err):
		// The token endpoint refused the refresh, for example with
		// invalid_grant.
		c.noExpiryErr = err
		return err
	}
	c.triedNoExpiry = true
	return nil
}
