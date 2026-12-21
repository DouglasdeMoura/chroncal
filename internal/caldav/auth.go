package caldav

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/emersion/go-webdav"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/retry"
)

var refreshGoogleTokenFn = auth.RefreshGoogleToken

// NewClientFromCredential creates a CalDAV client using the provided credential.
func NewClientFromCredential(endpoint string, cred auth.Credential, persist func(auth.Credential) error) (*Client, error) {
	httpClient, err := httpClientFromCredential(cred, persist)
	if err != nil {
		return nil, err
	}
	return NewClient(httpClient, endpoint)
}

func httpClientFromCredential(cred auth.Credential, persist func(auth.Credential) error) (webdav.HTTPClient, error) {
	switch {
	case cred.AccessToken != "":
		httpClient := &oauth2HTTPClient{
			inner:       defaultHTTPClient,
			accessToken: cred.AccessToken,
		}
		if cred.TokenExpiry != "" {
			if expiry, err := time.Parse(time.RFC3339, cred.TokenExpiry); err == nil {
				httpClient.expiry = expiry
			}
		}
		if cred.RefreshToken != "" && cred.OAuthClientID != "" {
			httpClient.refreshFn = func(ctx context.Context) (string, time.Time, error) {
				refreshed, err := refreshGoogleTokenFn(ctx, cred.OAuthClientID, cred.OAuthClientSecret, cred.RefreshToken)
				if err != nil {
					return "", time.Time{}, err
				}
				cred.AccessToken = refreshed.AccessToken
				if refreshed.RefreshToken != "" {
					cred.RefreshToken = refreshed.RefreshToken
				}
				cred.TokenExpiry = refreshed.Expiry.Format(time.RFC3339)
				if persist != nil {
					if err := persist(cred); err != nil {
						return "", time.Time{}, err
					}
				}
				return refreshed.AccessToken, refreshed.Expiry, nil
			}
		}
		return httpClient, nil
	case cred.Password != "" || cred.HasPasswordCommand():
		// Resolve the password here. A password command keeps the secret out
		// of the keyring, so it exists only in this client.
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
	// refreshed records a successful refresh. A token with no expiry then
	// refreshes once only, even when the refresh gives no expiry too.
	refreshed bool
	mu        sync.Mutex
}

// needsRefresh reports whether the next request must refresh the token.
// The caller holds mu.
//
// A token with no expiry refreshes once. The stored credential can lack
// the expiry, and the age of the token is then unknown. Without the
// refresh, the client sends the token until it fails, and it never gets a
// new token, because nothing refreshes the token after a 401.
func (c *oauth2HTTPClient) needsRefresh() bool {
	if c.refreshFn == nil {
		return false
	}
	if c.expiry.IsZero() {
		return !c.refreshed
	}
	return time.Now().After(c.expiry.Add(-30 * time.Second))
}

func (c *oauth2HTTPClient) Do(req *http.Request) (*http.Response, error) {
	c.mu.Lock()
	if c.needsRefresh() {
		newToken, newExpiry, err := c.refreshFn(req.Context())
		if err == nil {
			c.accessToken = newToken
			c.expiry = newExpiry
			c.refreshed = true
		} else if !retry.IsTransient(err) {
			// Non-transient refresh failure (e.g. revoked token): fail fast
			// rather than sending a doomed request with a stale token.
			c.mu.Unlock()
			return nil, fmt.Errorf("oauth token refresh: %w", err)
		}
		// Transient failure after internal retries exhausted: proceed with
		// stale token and let the outer CalDAV retry handle the 401.
	}
	token := c.accessToken
	c.mu.Unlock()

	req.Header.Set("Authorization", "Bearer "+token)
	return c.inner.Do(req)
}
