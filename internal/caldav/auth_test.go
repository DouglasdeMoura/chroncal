package caldav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/retry"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestNewClientFromCredential_RefreshesExpiredOAuthToken(t *testing.T) {
	prevRefresh := refreshGoogleTokenFn
	refreshCalls := 0
	refreshGoogleTokenFn = func(ctx context.Context, clientID, clientSecret, refreshToken string) (*auth.GoogleOAuthResult, error) {
		refreshCalls++
		return &auth.GoogleOAuthResult{
			AccessToken:  "fresh-token",
			RefreshToken: refreshToken,
			Expiry:       time.Now().Add(time.Hour),
		}, nil
	}
	t.Cleanup(func() {
		refreshGoogleTokenFn = prevRefresh
	})

	prevDefaultClient := defaultHTTPClient
	var tokens []string
	defaultHTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			tokens = append(tokens, r.Header.Get("Authorization"))
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(http.NoBody),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}
	t.Cleanup(func() {
		defaultHTTPClient = prevDefaultClient
	})

	var persisted auth.Credential
	client, err := NewClientFromCredential("https://example.com", auth.Credential{
		AccountID:     7,
		AccessToken:   "stale-token",
		RefreshToken:  "refresh-token",
		TokenExpiry:   time.Now().Add(-time.Hour).Format(time.RFC3339),
		OAuthClientID: "client-id",
	}, func(updated auth.Credential) error {
		persisted = updated
		return nil
	})
	if err != nil {
		t.Fatalf("NewClientFromCredential: %v", err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/resource", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	if resp, err := client.httpClient.Do(req); err != nil {
		t.Fatalf("Do first request: %v", err)
	} else {
		resp.Body.Close()
	}

	req, err = http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/resource", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext second: %v", err)
	}
	if resp, err := client.httpClient.Do(req); err != nil {
		t.Fatalf("Do second request: %v", err)
	} else {
		resp.Body.Close()
	}

	if refreshCalls != 1 {
		t.Fatalf("refreshCalls = %d, want 1", refreshCalls)
	}
	if len(tokens) != 2 {
		t.Fatalf("saw %d requests, want 2", len(tokens))
	}
	if tokens[0] != "Bearer fresh-token" || tokens[1] != "Bearer fresh-token" {
		t.Fatalf("Authorization headers = %#v, want fresh token on both requests", tokens)
	}
	if persisted.AccessToken != "fresh-token" {
		t.Fatalf("persisted access token = %q, want fresh-token", persisted.AccessToken)
	}
	if persisted.TokenExpiry == "" {
		t.Fatal("persisted token expiry should be updated")
	}
}

func TestOAuth2HTTPClient_FailsFastOnNonTransientRefreshError(t *testing.T) {
	prevRefresh := refreshGoogleTokenFn
	refreshGoogleTokenFn = func(ctx context.Context, clientID, clientSecret, refreshToken string) (*auth.GoogleOAuthResult, error) {
		return nil, errors.New("token refresh failed (400): invalid_grant")
	}
	t.Cleanup(func() { refreshGoogleTokenFn = prevRefresh })

	prevDefaultClient := defaultHTTPClient
	transportCalled := false
	defaultHTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			transportCalled = true
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(http.NoBody),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}
	t.Cleanup(func() { defaultHTTPClient = prevDefaultClient })

	client, err := NewClientFromCredential("https://example.com", auth.Credential{
		AccountID:     1,
		AccessToken:   "stale-token",
		RefreshToken:  "revoked-refresh",
		TokenExpiry:   time.Now().Add(-time.Hour).Format(time.RFC3339),
		OAuthClientID: "client-id",
	}, nil)
	if err != nil {
		t.Fatalf("NewClientFromCredential: %v", err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/resource", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := client.httpClient.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected error from non-transient refresh failure, got nil")
	}
	if transportCalled {
		t.Fatal("transport should not have been called after non-transient refresh failure")
	}
}

func TestOAuth2HTTPClient_ProceedsWithStaleTokenOnTransientRefreshError(t *testing.T) {
	prevRefresh := refreshGoogleTokenFn
	refreshGoogleTokenFn = func(ctx context.Context, clientID, clientSecret, refreshToken string) (*auth.GoogleOAuthResult, error) {
		// Match the production contract: google.go returns a typed status
		// so IsTransient classifies without scraping the message.
		return nil, retry.NewHTTPError(503, errors.New("token refresh failed (503): Service Unavailable"))
	}
	t.Cleanup(func() { refreshGoogleTokenFn = prevRefresh })

	prevDefaultClient := defaultHTTPClient
	var gotAuth string
	defaultHTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotAuth = r.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(http.NoBody),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}
	t.Cleanup(func() { defaultHTTPClient = prevDefaultClient })

	client, err := NewClientFromCredential("https://example.com", auth.Credential{
		AccountID:     2,
		AccessToken:   "stale-token",
		RefreshToken:  "refresh-token",
		TokenExpiry:   time.Now().Add(-time.Hour).Format(time.RFC3339),
		OAuthClientID: "client-id",
	}, nil)
	if err != nil {
		t.Fatalf("NewClientFromCredential: %v", err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/resource", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := client.httpClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v (should proceed with stale token on transient refresh failure)", err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer stale-token" {
		t.Fatalf("Authorization = %q, want Bearer stale-token", gotAuth)
	}
}

func TestNewClientFromCredential_UsesBoundedHTTPClient(t *testing.T) {
	client, err := NewClientFromCredential("https://example.com", auth.Credential{
		AccessToken:   "token",
		OAuthClientID: "client-id",
	}, nil)
	if err != nil {
		t.Fatalf("NewClientFromCredential: %v", err)
	}

	boundedClient, ok := client.httpClient.(boundedHTTPClient)
	if !ok {
		t.Fatalf("httpClient type = %T, want boundedHTTPClient", client.httpClient)
	}
	oauthClient, ok := boundedClient.inner.(*oauth2HTTPClient)
	if !ok {
		t.Fatalf("inner client type = %T, want *oauth2HTTPClient", boundedClient.inner)
	}
	if oauthClient.inner.Timeout != defaultHTTPTimeout {
		t.Fatalf("inner timeout = %s, want %s", oauthClient.inner.Timeout, defaultHTTPTimeout)
	}
}

// A basic-auth credential with a password command sends the first stdout
// line of the command as the password.
func TestHTTPClientFromCredential_RunsThePasswordCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test uses a POSIX shell")
	}
	httpClient, err := httpClientFromCredential(auth.Credential{
		Username:        "alice",
		PasswordCommand: `printf 'from-command\nlogin: alice\n'`,
	}, nil)
	if err != nil {
		t.Fatalf("httpClientFromCredential: %v", err)
	}

	var gotUser, gotPassword string
	var ok bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser, gotPassword, ok = r.BasicAuth()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()

	if !ok {
		t.Fatal("the request carried no basic-auth header")
	}
	if gotUser != "alice" || gotPassword != "from-command" {
		t.Fatalf("basic auth = %q/%q, want alice/from-command", gotUser, gotPassword)
	}
}

func TestHTTPClientFromCredential_RejectsBothPasswordSources(t *testing.T) {
	_, err := httpClientFromCredential(auth.Credential{
		Username:        "alice",
		Password:        "secret123",
		PasswordCommand: "true",
	}, nil)
	if !errors.Is(err, auth.ErrPasswordSourceConflict) {
		t.Fatalf("httpClientFromCredential error = %v, want ErrPasswordSourceConflict", err)
	}
}

// An access-token credential stays on the OAuth path. A stray password
// command must not divert it to basic auth.
func TestHTTPClientFromCredential_AccessTokenIgnoresThePasswordCommand(t *testing.T) {
	httpClient, err := httpClientFromCredential(auth.Credential{
		AccessToken:     "token",
		PasswordCommand: "exit 1",
	}, nil)
	if err != nil {
		t.Fatalf("httpClientFromCredential: %v", err)
	}
	if _, ok := httpClient.(*oauth2HTTPClient); !ok {
		t.Fatalf("client type = %T, want *oauth2HTTPClient", httpClient)
	}
}

// noExpiryOAuth holds a client with a token of unknown age, the server URL,
// the Authorization header of each request, and the count of refreshes.
type noExpiryOAuth struct {
	client    *oauth2HTTPClient
	url       string
	seen      []string
	refreshes int
}

// newNoExpiryOAuth returns a client with a token of unknown age. Each
// refresh gives the token "fresh" and the expiry that next gives, or the
// error that next gives.
func newNoExpiryOAuth(t *testing.T, next func() (time.Time, error)) *noExpiryOAuth {
	t.Helper()
	h := &noExpiryOAuth{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.seen = append(h.seen, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	h.client = &oauth2HTTPClient{
		inner:       srv.Client(),
		accessToken: "stale",
		refreshFn: func(context.Context) (string, time.Time, error) {
			h.refreshes++
			expiry, err := next()
			if err != nil && !errors.Is(err, errPersistRefresh) {
				return "", time.Time{}, err
			}
			return "fresh", expiry, err
		},
	}
	return h
}

func (h *noExpiryOAuth) do(t *testing.T) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, h.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	_ = resp.Body.Close()
}

func (h *noExpiryOAuth) check(t *testing.T, wantRefreshes int, wantAuth string) {
	t.Helper()
	if h.refreshes != wantRefreshes {
		t.Fatalf("refreshes = %d, want %d", h.refreshes, wantRefreshes)
	}
	for i, got := range h.seen {
		if got != wantAuth {
			t.Fatalf("request %d Authorization = %q, want %q", i, got, wantAuth)
		}
	}
}

// A token with no expiry has an unknown age. The first request refreshes
// it, and the next request uses the expiry of the refresh.
func TestOAuthClientRefreshesWithNoExpiry(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) { return time.Now().Add(time.Hour), nil })
	h.do(t)
	h.do(t)
	h.check(t, 1, "Bearer fresh")
}

// A refresh that gives no expiry too must not refresh again on each request.
func TestOAuthClientNoExpiryAfterRefreshDoesNotRefreshAgain(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) { return time.Time{}, nil })
	h.do(t)
	h.do(t)
	h.do(t)
	h.check(t, 1, "Bearer fresh")
}

// A token with no expiry can still be valid. A transient refresh failure
// sends the stored token, and no request tries again.
func TestOAuthClientNoExpiryTransientFailureSendsStoredToken(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) {
		return time.Time{}, retry.NewHTTPError(503, errors.New("token refresh failed (503)"))
	})
	h.do(t)
	h.do(t)
	h.check(t, 1, "Bearer stale")
}

// A failure with no HTTP status from the token endpoint, for example a
// reply that does not parse or a TLS error, is not a refusal. The stored
// token can still be valid, so the client sends it.
func TestOAuthClientNoExpiryNonHTTPFailureSendsStoredToken(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) {
		return time.Time{}, errors.New("parse refresh response: invalid character '<'")
	})
	h.do(t)
	h.do(t)
	h.check(t, 1, "Bearer stale")
}

// The server accepted the refresh, so a failed save still sends the new
// token, and no request refreshes again.
func TestOAuthClientNoExpiryFailedSaveSendsNewToken(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) {
		return time.Now().Add(time.Hour), fmt.Errorf("%w: %w", errPersistRefresh, errors.New("keyring locked"))
	})
	h.do(t)
	h.do(t)
	h.check(t, 1, "Bearer fresh")
}

// The expired-token path keeps the new token too when the save fails. The
// server can already refuse the old refresh token, so a second refresh can
// end the sign-in (issue #1020). The text of the save error does not count:
// a store error can read as a transient network error.
func TestOAuthClientExpiredTokenFailedSaveSendsNewToken(t *testing.T) {
	t.Parallel()
	for _, saveErr := range []string{"keyring locked", "dial unix /run/user/1000/bus: connection refused"} {
		h := newNoExpiryOAuth(t, func() (time.Time, error) {
			return time.Now().Add(time.Hour), fmt.Errorf("%w: %w", errPersistRefresh, errors.New(saveErr))
		})
		h.client.expiry = time.Now().Add(-time.Hour)
		h.do(t)
		h.do(t)
		h.check(t, 1, "Bearer fresh")
	}
}

// A canceled request does not use up the one refresh of the client.
func TestOAuthClientNoExpiryCanceledRequestKeepsTheAttempt(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) { return time.Now().Add(time.Hour), nil })
	refresh := h.client.refreshFn
	h.client.refreshFn = func(ctx context.Context) (string, time.Time, error) {
		if err := ctx.Err(); err != nil {
			return "", time.Time{}, err
		}
		return refresh(ctx)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := h.client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("Do: want the cancel error, got nil")
	}
	h.do(t)
	h.check(t, 1, "Bearer fresh")
}

// A refused refresh of a token with no expiry fails the request with the
// refresh error, as for an expired token. The TUI reads invalid_grant in
// that error to tell the user to sign in again.
func TestOAuthClientNoExpiryRefusedRefreshFails(t *testing.T) {
	t.Parallel()
	h := newNoExpiryOAuth(t, func() (time.Time, error) {
		return time.Time{}, retry.NewHTTPError(400, errors.New("token refresh failed (400): invalid_grant"))
	})
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, h.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := h.client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Do: want the refresh error, got nil")
	}
	if !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("Do error = %v, want invalid_grant", err)
	}
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodGet, h.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := h.client.Do(req2); err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("second Do error = %v, want invalid_grant", err)
	}
	if len(h.seen) != 0 {
		t.Fatalf("server got %d requests, want 0", len(h.seen))
	}
	if h.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", h.refreshes)
	}
}

// A refresh reply with no expires_in gives an expiry of the refresh time
// (see auth.RefreshGoogleToken). The client must read it as an unknown
// expiry. Else each request refreshes again, and the saved expiry makes
// each new client refresh on each request too.
func TestOAuthClientReplyWithoutExpiresInRefreshesOnce(t *testing.T) {
	expired := time.Now().Add(-time.Hour).Format(time.RFC3339)
	for name, expiry := range map[string]string{"no stored expiry": "", "expired token": expired} {
		t.Run(name, func(t *testing.T) { testReplyWithoutExpiresInRefreshesOnce(t, expiry) })
	}
}

func testReplyWithoutExpiresInRefreshesOnce(t *testing.T, storedExpiry string) {
	prevRefresh := refreshGoogleTokenFn
	refreshes := 0
	refreshGoogleTokenFn = func(context.Context, string, string, string) (*auth.GoogleOAuthResult, error) {
		refreshes++
		return &auth.GoogleOAuthResult{AccessToken: "fresh", RefreshToken: "refresh", Expiry: time.Now()}, nil
	}
	t.Cleanup(func() { refreshGoogleTokenFn = prevRefresh })

	prevDefaultClient := defaultHTTPClient
	defaultHTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(http.NoBody), Header: make(http.Header), Request: r}, nil
		}),
	}
	t.Cleanup(func() { defaultHTTPClient = prevDefaultClient })

	var persisted auth.Credential
	client, err := NewClientFromCredential("https://example.com", auth.Credential{
		AccountID:     3,
		AccessToken:   "stale",
		RefreshToken:  "refresh",
		TokenExpiry:   storedExpiry,
		OAuthClientID: "client-id",
	}, func(c auth.Credential) error { persisted = c; return nil })
	if err != nil {
		t.Fatalf("NewClientFromCredential: %v", err)
	}
	for range 3 {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/r", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.httpClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		_ = resp.Body.Close()
	}
	if refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", refreshes)
	}
	if persisted.TokenExpiry != "" {
		t.Fatalf("persisted TokenExpiry = %q, want empty", persisted.TokenExpiry)
	}
}

func TestHTTPClientFromCredential_BasicPasswordFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(path, []byte("file-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotUser, gotPassword string
	var gotOK bool
	prev := defaultHTTPClient
	defaultHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotUser, gotPassword, gotOK = r.BasicAuth()
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(http.NoBody), Header: make(http.Header), Request: r}, nil
	})}
	t.Cleanup(func() { defaultHTTPClient = prev })
	httpClient, err := httpClientFromCredential(auth.Credential{
		Username:     "alice",
		PasswordFile: path,
	}, nil)
	if err != nil {
		t.Fatalf("httpClientFromCredential: %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := httpClient.Do(req); err != nil {
		t.Fatalf("Do: %v", err)
	} else {
		resp.Body.Close()
	}
	if !gotOK || gotUser != "alice" || gotPassword != "file-secret" {
		t.Errorf("BasicAuth = (%q, %q, %v), want alice/file-secret", gotUser, gotPassword, gotOK)
	}
}

func TestHTTPClientFromCredential_BearerTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := defaultHTTPClient
	var gotAuth string
	defaultHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotAuth = r.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(http.NoBody), Header: make(http.Header), Request: r}, nil
	})}
	t.Cleanup(func() { defaultHTTPClient = prev })
	httpClient, err := httpClientFromCredential(auth.Credential{
		Username:        "alice",
		BearerTokenFile: path,
	}, nil)
	if err != nil {
		t.Fatalf("httpClientFromCredential: %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := httpClient.Do(req); err != nil {
		t.Fatalf("Do: %v", err)
	} else {
		resp.Body.Close()
	}
	if gotAuth != "Bearer file-token" {
		t.Errorf("Authorization = %q, want Bearer file-token", gotAuth)
	}
}
