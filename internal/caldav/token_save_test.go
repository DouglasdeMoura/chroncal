package caldav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/retry"
)

const tokenSaveTestAccount = 9001

// rotatingOAuth is a token endpoint that replaces the refresh token on each
// refresh and refuses each old one, with a credential store that can fail.
type rotatingOAuth struct {
	t         *testing.T
	stored    auth.Credential
	saveErr   error
	saveWait  time.Duration
	saves     int
	valid     string // the one refresh token that the endpoint accepts
	refreshes int
	bearer    string // the Authorization header of the last request
	events    []TokenSaveEvent
}

func newRotatingOAuth(t *testing.T) *rotatingOAuth {
	t.Helper()
	h := &rotatingOAuth{t: t, valid: "refresh-0", stored: auth.Credential{
		AccountID: tokenSaveTestAccount, Username: "me@example.com",
		AccessToken: "access-0", RefreshToken: "refresh-0", OAuthClientID: "client-id",
		TokenExpiry: time.Now().Add(-time.Hour).Format(time.RFC3339),
	}}
	prevRefresh, prevClient := refreshGoogleTokenFn, defaultHTTPClient
	refreshGoogleTokenFn = func(_ context.Context, _, _, token string) (*auth.GoogleOAuthResult, error) {
		if token != h.valid {
			return nil, retry.NewHTTPError(400, errors.New("token refresh failed (400): invalid_grant"))
		}
		h.refreshes++
		h.valid = fmt.Sprintf("refresh-%d", h.refreshes)
		return &auth.GoogleOAuthResult{
			AccessToken:  fmt.Sprintf("access-%d", h.refreshes),
			RefreshToken: h.valid,
			Expiry:       time.Now().Add(time.Hour),
		}, nil
	}
	defaultHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		h.bearer = r.Header.Get("Authorization")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(http.NoBody), Header: make(http.Header), Request: r}, nil
	})}
	SetTokenSaveReporter(func(e TokenSaveEvent) { h.events = append(h.events, e) })
	t.Cleanup(func() {
		refreshGoogleTokenFn, defaultHTTPClient = prevRefresh, prevClient
		SetTokenSaveReporter(nil)
		unsavedTokens.end(auth.Credential{AccountID: tokenSaveTestAccount}, true)
	})
	return h
}

// client makes a client as each operation does: from the stored credential.
func (h *rotatingOAuth) client() *Client {
	h.t.Helper()
	c, err := NewClientFromCredential("https://example.com", h.stored, func(cred auth.Credential) error {
		h.saves++
		time.Sleep(h.saveWait)
		if h.saveErr != nil {
			return h.saveErr
		}
		h.stored = cred
		return nil
	})
	if err != nil {
		h.t.Fatalf("NewClientFromCredential: %v", err)
	}
	return c
}

// get sends one request and checks the access token that it carries.
func (h *rotatingOAuth) get(c *Client, wantToken string) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.com/r", nil)
	if err != nil {
		h.t.Fatal(err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		h.t.Fatalf("Do: %v", err)
	}
	_ = resp.Body.Close()
	if h.bearer != "Bearer "+wantToken {
		h.t.Fatalf("Authorization = %q, want the token %q", h.bearer, wantToken)
	}
}

func (h *rotatingOAuth) wantEvents(want ...TokenSaveEvent) {
	h.t.Helper()
	if len(h.events) != len(want) {
		h.t.Fatalf("events = %+v, want %+v", h.events, want)
	}
	for i := range want {
		if h.events[i] != want[i] {
			h.t.Fatalf("event %d = %+v, want %+v", i, h.events[i], want[i])
		}
	}
}

var errKeyringLocked = errors.New("keyring locked")

var (
	savedEvent  = TokenSaveEvent{AccountID: tokenSaveTestAccount, Username: "me@example.com"}
	failedEvent = TokenSaveEvent{AccountID: tokenSaveTestAccount, Username: "me@example.com", Err: errKeyringLocked, Rotated: true}
)

// The next operation makes a new client from the stored credential. It must
// use the token that the store did not save, because the server refuses the
// stored one. The user gets one report of the failure and one of its end
// (issue #1030).
func TestUnsavedTokenServesTheNextClient(t *testing.T) {
	h := newRotatingOAuth(t)
	h.saveErr = errKeyringLocked
	h.get(h.client(), "access-1")
	h.get(h.client(), "access-1")
	h.wantEvents(failedEvent)

	h.saveErr = nil
	h.get(h.client(), "access-1")
	h.wantEvents(failedEvent, savedEvent)
	if h.stored.RefreshToken != "refresh-1" || h.stored.AccessToken != "access-1" {
		t.Fatalf("the store does not hold the newest token after the recovery")
	}
	if h.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", h.refreshes)
	}
}

// One client saves the token again on a later request. It does not try on
// each request, because a locked keyring can block each attempt.
func TestUnsavedTokenIsSavedOnALaterRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRotatingOAuth(t)
		h.saveErr = errKeyringLocked
		c := h.client()
		h.get(c, "access-1")
		h.get(c, "access-1")
		if h.saves != 1 {
			t.Fatalf("saves = %d before the delay, want 1", h.saves)
		}
		time.Sleep(tokenSaveRetryDelay)
		h.get(c, "access-1")
		h.wantEvents(failedEvent)

		h.saveErr = nil
		time.Sleep(tokenSaveRetryDelay)
		h.get(c, "access-1")
		h.wantEvents(failedEvent, savedEvent)
		if h.stored.RefreshToken != "refresh-1" {
			t.Fatal("the store does not hold the newest refresh token")
		}
	})
}

// A client that exists before the failure must not send the old refresh
// token, and it must not save an old token over a newer one.
func TestUnsavedTokenReachesAnOlderClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRotatingOAuth(t)
		h.saveErr = errKeyringLocked
		a, b := h.client(), h.client()
		h.get(a, "access-1")
		h.get(b, "access-2")

		h.saveErr = nil
		h.client()
		time.Sleep(tokenSaveRetryDelay)
		h.get(a, "access-1")
		if h.stored.RefreshToken != "refresh-2" {
			t.Fatal("an older client replaced the newest refresh token")
		}
	})
}

// A new sign-in wins over an unsaved token, and it ends the failure. A
// failed reconnect puts the earlier credential back, and the unsaved token
// then serves again.
func TestUnsavedTokenYieldsToANewSignIn(t *testing.T) {
	h := newRotatingOAuth(t)
	h.saveErr = errKeyringLocked
	h.get(h.client(), "access-1")

	old := h.stored
	h.stored.AccessToken, h.stored.RefreshToken = "signed-in", "new-refresh"
	h.stored.TokenExpiry = time.Now().Add(time.Hour).Format(time.RFC3339)
	h.get(h.client(), "signed-in")
	h.wantEvents(failedEvent, savedEvent)

	h.stored = old
	h.get(h.client(), "access-1")
	h.wantEvents(failedEvent, savedEvent, failedEvent)
}

// A sign-in that returns no refresh token keeps the stored one. The server
// can refuse that one, so the client takes the rotated one with the new
// access token.
func TestUnsavedTokenRepairsAKeptRefreshToken(t *testing.T) {
	h := newRotatingOAuth(t)
	h.saveErr = errKeyringLocked
	h.get(h.client(), "access-1")

	h.saveErr = nil
	h.stored.AccessToken = "signed-in"
	h.stored.TokenExpiry = time.Now().Add(time.Hour).Format(time.RFC3339)
	h.get(h.client(), "signed-in")
	if h.stored.AccessToken != "signed-in" || h.stored.RefreshToken != "refresh-1" {
		t.Fatal("the store must hold the new access token with the rotated refresh token")
	}
}

// The end of an operation tries the save once more, because a short process
// has no later request. A slow failure shows a store that blocks, so the
// process does not wait for it again.
func TestFinishSavesAnUnsavedToken(t *testing.T) {
	for name, tc := range map[string]struct {
		wait      time.Duration
		wantSaves int
	}{"fast failure": {0, 2}, "slow failure": {25 * time.Second, 1}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newRotatingOAuth(t)
				h.saveErr, h.saveWait = errKeyringLocked, tc.wait
				c := h.client()
				h.get(c, "access-1")
				if UnsavedTokenError(tokenSaveTestAccount) == nil {
					t.Fatal("UnsavedTokenError = nil after a failed save")
				}
				h.saveErr = nil
				c.Finish()
				if h.saves != tc.wantSaves {
					t.Fatalf("saves = %d, want %d", h.saves, tc.wantSaves)
				}
				if saved := UnsavedTokenError(tokenSaveTestAccount) == nil; saved != (tc.wantSaves == 2) {
					t.Fatalf("saved = %v after Finish", saved)
				}
			})
		})
	}
}
