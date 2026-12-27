package caldav

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/douglasdemoura/chroncal/internal/retry"
	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
)

// RemoteCalendar holds info about a calendar discovered on a CalDAV server.
type RemoteCalendar struct {
	Path                  string
	Name                  string
	Description           string
	Color                 string
	Access                CalendarAccess
	SupportedComponentSet []string // e.g. ["VEVENT", "VTODO", "VJOURNAL"]
}

// Resource represents a single iCal resource fetched from the server.
type Resource struct {
	Path string
	ETag string
	Data *ical.Calendar
}

// Change represents a changed or deleted resource from a sync-collection report.
type Change struct {
	Path    string
	ETag    string
	Deleted bool
}

// defaultHTTPTimeout bounds one CalDAV request, from the dial to the last
// byte of the body. A large server needs a long time for one full-calendar
// multiget. iCloud answers such a report in 30 to 35 seconds for a calendar
// with a few hundred resources. The former 30-second ceiling killed every
// pull before the headers arrived (issue #768).
//
// Five minutes is a ceiling for a hung server, not an expectation. A healthy
// server answers in under one second. Set sync.http_timeout in config.toml,
// or CHRONCAL_SYNC_HTTP_TIMEOUT, to change it.
const defaultHTTPTimeout = 5 * time.Minute
const maxHTTPResponseBytes = 8 << 20
const maxRedirects = 10

// defaultHTTPClient has its own transport, a clone of
// http.DefaultTransport with the same settings. Code that calls
// CloseIdleConnections on http.DefaultTransport, for example
// httptest.Server.Close in a parallel test, then cannot break a CalDAV
// request that takes an idle connection (issue #936).
var defaultHTTPClient = &http.Client{
	Transport:     http.DefaultTransport.(*http.Transport).Clone(),
	Timeout:       defaultHTTPTimeout,
	CheckRedirect: checkRedirect,
}

// SetHTTPTimeout replaces the request timeout of the shared CalDAV HTTP
// client. A value of zero or less keeps the current timeout.
//
// Call it once at startup, before the first CalDAV request. The client is a
// package-level value, so a later call races with a request in flight.
func SetHTTPTimeout(d time.Duration) {
	if d <= 0 {
		return
	}
	defaultHTTPClient.Timeout = d
}

// HTTPTimeout reports the request timeout of the shared CalDAV HTTP client.
func HTTPTimeout() time.Duration {
	return defaultHTTPClient.Timeout
}

// RequestBudget returns a parent deadline that holds n sequential CalDAV
// requests at the current request timeout.
//
// Every context that wraps a CalDAV call must take its deadline from this
// function. The request timeout is configurable (sync.http_timeout), so a
// fixed parent constant can become shorter than one request. The parent
// deadline then expires first and the pull dies again, which is the failure
// of issue #768. A derived budget grows with the configured timeout.
//
// Pick n from the number of requests that the operation sends in sequence.
// A caller that wraps another budgeted operation must use a larger n than
// the operation it wraps, or the inner budget never binds.
func RequestBudget(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	return time.Duration(n) * HTTPTimeout()
}

// interactiveProbeCeiling caps an interactive probe. One minute is long
// enough for a slow server and short enough that a person keeps waiting.
const interactiveProbeCeiling = time.Minute

// InteractiveProbeBudget returns the deadline for one CalDAV request that a
// person waits for in front of a dialog or a shell prompt. The "Test
// connection" probe and the metadata PROPFIND of a calendar link both use
// it.
//
// Such a probe sends one request, so the budget stays far below a sync
// budget. It still tracks the configured request timeout (sync.http_timeout).
// A fixed short budget made the probe fail against a slow server while the
// later sync succeeded, which is confusing at the moment of setup. The
// budget is therefore the smaller of one request timeout and the ceiling.
func InteractiveProbeBudget() time.Duration {
	if d := HTTPTimeout(); d < interactiveProbeCeiling {
		return d
	}
	return interactiveProbeCeiling
}

var errResponseTooLarge = errors.New("caldav response exceeds configured limits")

// checkRedirect governs redirects for defaultHTTPClient. It rejects any
// redirect that leaves the host of the first request, and any redirect
// from an HTTPS request to an HTTP URL. The scheme check compares the
// target with the request just before it, so a downgrade after an upgrade
// fails too.
//
// net/http copies the sensitive headers of the first request (Authorization,
// Cookie) before it calls this hook. It also forwards those headers to
// subdomains of the first host. An abort is therefore the only safe answer.
// The request then fails before it reaches the other host.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if len(via) > 0 {
		if !sameRedirectHost(req.URL, via[0].URL) {
			return fmt.Errorf("refuse redirect from host %q to host %q: a cross-host redirect can leak credentials", via[0].URL.Host, req.URL.Host)
		}
		if prev := via[len(via)-1].URL; downgradesToPlaintext(req.URL, prev) {
			return fmt.Errorf("refuse redirect from %q to %q: an HTTPS to HTTP redirect can leak credentials", prev.Scheme, req.URL.Scheme)
		}
	}
	return nil
}

// downgradesToPlaintext reports whether the redirect goes from an HTTPS
// request to an HTTP URL. Such a step sends the Authorization header over
// plaintext.
func downgradesToPlaintext(next, prev *url.URL) bool {
	return strings.EqualFold(prev.Scheme, "https") && strings.EqualFold(next.Scheme, "http")
}

// sameRedirectHost reports whether two URLs carry the same host name and
// port. The compare ignores case. A subdomain counts as a different host.
// This rule is stricter than the net/http default. That default forwards
// credentials to subdomains of the first host.
func sameRedirectHost(a, b *url.URL) bool {
	return strings.EqualFold(a.Host, b.Host)
}

// Client wraps the go-webdav CalDAV client with errors and auth.
type Client struct {
	httpClient webdav.HTTPClient
	inner      *caldav.Client
	endpoint   string
}

// NewClient creates a CalDAV client with the given HTTP client and endpoint.
// Use NewBasicAuthClient or NewBearerAuthClient for authenticated access.
func NewClient(httpClient webdav.HTTPClient, endpoint string) (*Client, error) {
	bounded := boundedHTTPClient{
		inner:            httpClient,
		maxResponseBytes: maxHTTPResponseBytes,
	}
	inner, err := caldav.NewClient(bounded, endpoint)
	if err != nil {
		return nil, fmt.Errorf("create caldav client: %w", err)
	}
	return &Client{httpClient: bounded, inner: inner, endpoint: endpoint}, nil
}

// NewBasicAuthClient creates a CalDAV client with HTTP basic authentication.
func NewBasicAuthClient(endpoint, username, password string) (*Client, error) {
	httpClient := webdav.HTTPClientWithBasicAuth(defaultHTTPClient, username, password)
	return NewClient(httpClient, endpoint)
}

// NewBearerAuthClient creates a CalDAV client with Bearer token authentication.
func NewBearerAuthClient(endpoint, token string) (*Client, error) {
	httpClient := &bearerHTTPClient{inner: defaultHTTPClient, token: token}
	return NewClient(httpClient, endpoint)
}

// DiscoverCalendars finds the user's calendars on the server.
//
// Calendar inventory and all per-calendar metadata (display name, color,
// access privileges, supported components) are fetched in a single Depth:1
// PROPFIND on the calendar-home-set. This avoids an N+1 round trip. Each
// discovered calendar would otherwise need its own Depth:0 PROPFIND to pick up
// calendar-color and current-user-privilege-set. The go-webdav collection
// list does not request those. Properties absent from a server's
// response fall back to best-effort zero values (empty color, Unknown access).
func (c *Client) DiscoverCalendars(ctx context.Context) ([]RemoteCalendar, error) {
	principal, err := c.inner.FindCurrentUserPrincipal(ctx)
	if err != nil {
		return nil, fmt.Errorf("find principal: %w", err)
	}

	homeSet, err := c.inner.FindCalendarHomeSet(ctx, principal)
	if err != nil {
		return nil, fmt.Errorf("find calendar home set: %w", err)
	}

	found, err := propfindCalendarCollections(ctx, c.httpClient, c.ResolveURL(homeSet))
	if err != nil {
		return nil, fmt.Errorf("find calendars: %w", err)
	}

	out := make([]RemoteCalendar, 0, len(found))
	for _, cal := range found {
		path, err := c.CanonicalCollectionRef(cal.Path)
		if err != nil {
			return nil, fmt.Errorf("canonicalize discovered calendar %q: %w", cal.Path, err)
		}
		out = append(out, RemoteCalendar{
			Path:                  path,
			Name:                  cal.Name,
			Description:           cal.Description,
			Color:                 cal.Color,
			Access:                cal.Access,
			SupportedComponentSet: cal.SupportedComponentSet,
		})
	}
	return out, nil
}

// propfindCalendarCollections issues a single Depth:1 PROPFIND on the calendar
// home set. It requests display name, description, color, ACL, and supported
// components for every descendant calendar collection in one round trip.
// Servers that omit calendar-color or current-user-privilege-set leave those
// fields as zero values. Discovery then degrades gracefully.
func propfindCalendarCollections(ctx context.Context, httpClient webdav.HTTPClient, homeSetURL string) ([]RemoteCalendar, error) {
	const body = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:ic="http://apple.com/ns/ical/">
  <d:prop>
    <d:resourcetype/>
    <d:displayname/>
    <c:calendar-description/>
    <c:supported-calendar-component-set/>
    <ic:calendar-color/>
    <d:current-user-privilege-set/>
  </d:prop>
</d:propfind>`

	req, err := http.NewRequestWithContext(ctx, "PROPFIND", homeSetURL, strings.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("new discovery PROPFIND request: %w", err)
	}
	req.Header.Set("Depth", "1")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("discover calendars: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		return nil, httpError(resp)
	}

	var ms davMultiStatus[verifyProps]
	if err := xml.NewDecoder(resp.Body).Decode(&ms); err != nil {
		return nil, fmt.Errorf("decode discovery PROPFIND response: %w", err)
	}

	out := make([]RemoteCalendar, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		isCalendar := false
		remote := RemoteCalendar{}
		// RFC 4918 §9.1.2 lets a server split the properties of one
		// response across several 2xx propstats. Merge every 2xx
		// propstat per field; the first propstat that fills a field
		// wins.
		for _, ps := range allOKPropstats(r) {
			if remote.Name == "" {
				remote.Name = strings.TrimSpace(ps.DisplayName)
			}
			if remote.Description == "" {
				remote.Description = strings.TrimSpace(ps.CalendarDescription)
			}
			if remote.Color == "" {
				remote.Color = NormalizeCalendarColor(ps.CalendarColor)
			}
			if len(remote.SupportedComponentSet) == 0 {
				remote.SupportedComponentSet = componentNames(ps.SupportedComponents)
			}
			// calendarAccessFromPrivileges never returns "", so the first
			// successful propstat wins — matching the verify path.
			if remote.Access == "" {
				remote.Access = calendarAccessFromPrivileges(ps.CurrentPrivileges)
			}
			if ps.ResourceType.Calendar != nil {
				isCalendar = true
			}
		}
		if !isCalendar {
			continue
		}
		if remote.Access == "" {
			remote.Access = CalendarAccessUnknown
		}
		remote.Path = r.Href
		out = append(out, remote)
	}
	return out, nil
}

// componentNames flattens a supported-calendar-component-set into the component
// names a calendar accepts (e.g. VEVENT, VTODO). Returns nil when none are
// advertised so the caller can distinguish "no components" from "VEVENT only".
func componentNames(set verifySupportedCalendarComponentSet) []string {
	if len(set.Components) == 0 {
		return nil
	}
	names := make([]string, 0, len(set.Components))
	for _, comp := range set.Components {
		if name := strings.TrimSpace(comp.Name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

// QueryAll fetches every resource of a calendar with the calendar-query
// REPORT. A server without sync-collection support gets a full snapshot
// through this call. The result reports a resource whose calendar-data is
// missing or does not parse in Missing or Unparseable, so one bad body does
// not fail the whole snapshot (issue #853). See decodeTolerantReport.
func (c *Client) QueryAll(ctx context.Context, calendarPath string) (*ReportResult, error) {
	calendarPath, err := c.CanonicalCollectionRef(calendarPath)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, "REPORT", c.ResolveURL(calendarPath), strings.NewReader(calendarQueryBody))
	if err != nil {
		return nil, fmt.Errorf("new REPORT request: %w", err)
	}
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	req.Header.Set("Depth", "1")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query all: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusMultiStatus && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("REPORT calendar-query: %w", httpError(resp))
	}

	result, err := decodeTolerantReport(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("query all: %w", err)
	}
	return result, nil
}

// calendarQueryBody asks for every object of the collection with its ETag
// and its full body (RFC 4791 section 7.8). A bare calendar-data element
// returns the whole object.
const calendarQueryBody = `<?xml version="1.0" encoding="utf-8"?>
<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
  <d:prop>
    <d:getetag/>
    <c:calendar-data/>
  </d:prop>
  <c:filter>
    <c:comp-filter name="VCALENDAR"/>
  </c:filter>
</c:calendar-query>`

// PutResource uploads a single iCal resource. Returns the new ETag.
// If etag is non-empty, the server will reject the PUT if the resource was
// modified since (If-Match precondition).
func (c *Client) PutResource(ctx context.Context, path string, data *ical.Calendar, etag string) (string, error) {
	return c.put(ctx, path, data, etag, false)
}

// CreateResource uploads a new iCal resource. Returns the new ETag. The PUT
// sends If-None-Match: *, so the server refuses it with 412 when an object
// is at path already (RFC 7232 section 3.2). A create then cannot overwrite
// an object that another client wrote (issue #866).
func (c *Client) CreateResource(ctx context.Context, path string, data *ical.Calendar) (string, error) {
	return c.put(ctx, path, data, "", true)
}

// put sends one PUT. create adds the If-None-Match precondition, and a
// non-empty etag adds the If-Match precondition.
func (c *Client) put(ctx context.Context, path string, data *ical.Calendar, etag string, create bool) (string, error) {
	body, err := EncodeCalendar(data)
	if err != nil {
		return "", fmt.Errorf("encode calendar: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.ResolveURL(path), bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("new PUT request: %w", err)
	}
	req.Header.Set("Content-Type", ical.MIMEType)
	if create {
		req.Header.Set("If-None-Match", "*")
	} else if ifMatch := formatIfMatch(etag); ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("put resource: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		// RFC 4791 section 5.3.2.1: a duplicate UID gets 403 with the
		// CALDAV:no-uid-conflict precondition. Keep the typed 403 and mark
		// it, so the caller can tell it from a plain 403.
		body, truncated := readErrorBody(resp)
		err := httpErrorFromBody(resp, body, truncated)
		if hasNoUIDConflict(body) {
			return "", fmt.Errorf("put resource: %w: %w", errUIDConflict, err)
		}
		return "", fmt.Errorf("put resource: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("put resource: %w", httpError(resp))
	}

	return normalizeETag(resp.Header.Get("ETag")), nil
}

// ErrResourceGone reports that a DELETE targeted a resource the server no
// longer has (404 Not Found or 410 Gone). For tombstone process this is the
// desired end state, not a failure. The resource is already absent server-side.
// Callers can then clear their local sync records instead of a retry.
var ErrResourceGone = errors.New("caldav: resource already gone")

// DeleteResource removes a resource by path. A 404/410 response is reported as
// ErrResourceGone so callers can treat an already-absent resource as success.
//
// If etag is non-empty, the DELETE is made conditional via an If-Match
// precondition. The server then rejects it (412 Precondition Failed) when the
// resource was modified since we last saw it. A local tombstone push then
// cannot destroy a concurrent remote edit in silence. A 412 is
// returned as a typed conflict error (see IsConflict). Callers can then keep
// the remote change instead of a forced delete.
func (c *Client) DeleteResource(ctx context.Context, path, etag string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.ResolveURL(path), nil)
	if err != nil {
		return fmt.Errorf("new DELETE request: %w", err)
	}
	if ifMatch := formatIfMatch(etag); ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("delete resource: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrResourceGone
	case resp.StatusCode/100 == 2:
		return nil
	default:
		return fmt.Errorf("delete resource: %w", httpError(resp))
	}
}

// UndecodableError reports an object that the server sent whole, as
// text/calendar, and that does not decode. A new request gives the same
// body, so a retry does not help.
type UndecodableError struct {
	// Body is never empty: an empty object gives one line break.
	Body string
	ETag string
	Err  error
}

func (e *UndecodableError) Error() string { return "decode resource: " + e.Err.Error() }
func (e *UndecodableError) Unwrap() error { return e.Err }

// GetResource fetches a single calendar object by path. An HTTP error keeps
// its status (retry.HTTPError). A body that does not decode gives an
// *UndecodableError. A body of another media type, for example the login page
// of a proxy, is no calendar object and gives a plain error.
func (c *Client) GetResource(ctx context.Context, path string) (*Resource, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.ResolveURL(path), nil)
	if err != nil {
		return nil, fmt.Errorf("new GET request: %w", err)
	}
	req.Header.Set("Accept", ical.MIMEType)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get resource: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("get resource: %w", httpError(resp))
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return nil, fmt.Errorf("get resource: %w", err)
	}
	if !strings.EqualFold(mediaType, ical.MIMEType) {
		return nil, fmt.Errorf("get resource: expected Content-Type %q, got %q", ical.MIMEType, mediaType)
	}
	// Read the whole body first, so a broken connection is no decode failure.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("get resource: %w", err)
	}
	etag := normalizeETag(resp.Header.Get("ETag"))
	data, err := ical.NewDecoder(bytes.NewReader(body)).Decode()
	if err != nil {
		return nil, &UndecodableError{Body: cmp.Or(string(body), "\r\n"), ETag: etag, Err: err}
	}
	return &Resource{Path: path, ETag: etag, Data: data}, nil
}

// HTTPClient exposes the authenticated HTTP client for raw WebDAV requests.
func (c *Client) HTTPClient() webdav.HTTPClient {
	return c.httpClient
}

// ResolveURL resolves a discovered calendar href against the client's endpoint.
// CalDAV discovery commonly returns server-relative paths.
func (c *Client) ResolveURL(ref string) string {
	if ref == "" {
		return ref
	}
	if parsed, err := url.Parse(ref); err == nil && parsed.IsAbs() {
		return ref
	}

	base, err := url.Parse(c.endpoint)
	if err != nil {
		return ref
	}
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}
	rel, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return base.ResolveReference(rel).String()
}

// CanonicalCollectionRef resolves a calendar collection href against the
// configured endpoint, validates it stays on the CalDAV origin, and returns a
// normalized server-relative path. The path keeps its percent escapes, so
// it is the same string as the href on the wire and the stored RemoteUrl.
func (c *Client) CanonicalCollectionRef(ref string) (string, error) {
	return canonicalCollectionRefAt(c.endpoint, ref)
}

func canonicalCollectionRefAt(endpoint, ref string) (string, error) {
	endpointURL, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("parse CalDAV endpoint: %w", err)
	}
	if !endpointURL.IsAbs() {
		return "", fmt.Errorf("CalDAV endpoint must be absolute")
	}

	resolved, err := resolveRef(endpointURL, ref)
	if err != nil {
		return "", fmt.Errorf("parse calendar href: %w", err)
	}
	if resolved.RawQuery != "" || resolved.Fragment != "" {
		return "", fmt.Errorf("calendar href must not include query or fragment")
	}
	if !sameOrigin(endpointURL, resolved) {
		return "", fmt.Errorf("calendar href must stay on the configured CalDAV origin")
	}

	collectionPath := normalizePath(canonicalEscapes(resolved.EscapedPath()))
	if collectionPath == "" {
		collectionPath = "/"
	}
	if !strings.HasSuffix(collectionPath, "/") {
		collectionPath += "/"
	}
	return collectionPath, nil
}

// CanonicalObjectRef resolves a calendar object href against the linked
// calendar collection. It validates that the href stays on the configured
// CalDAV origin. It returns a normalized server-relative path with its
// percent escapes.
//
// We intentionally do not require the object path to stay within the
// calendar collection's URL prefix. Several CalDAV servers (GMX/Cosmo, for
// example) rewrite object hrefs at the server. A resource PUT at
// /cal/<user>/event.ics is reported back as /cal/<uuid>/event.ics. A forced
// collection prefix would reject those same-origin hrefs and corrupt sync.
// Same-origin remains the security boundary.
func (c *Client) CanonicalObjectRef(calendarRef, objectRef string) (string, error) {
	return CanonicalObjectRefAt(c.endpoint, calendarRef, objectRef)
}

// CanonicalObjectRefAt is CanonicalObjectRef for the CalDAV endpoint
// endpoint. It needs no client and no credential, so a caller can derive
// an href offline (the planned href of a first push).
func CanonicalObjectRefAt(endpoint, calendarRef, objectRef string) (string, error) {
	collectionPath, err := canonicalCollectionRefAt(endpoint, calendarRef)
	if err != nil {
		return "", err
	}

	endpointURL, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("parse CalDAV endpoint: %w", err)
	}
	baseURL, err := resolveRef(endpointURL, collectionPath)
	if err != nil {
		return "", fmt.Errorf("resolve calendar href: %w", err)
	}
	if !strings.HasSuffix(baseURL.Path, "/") {
		baseURL.Path += "/"
	}

	resolved, err := resolveRef(baseURL, objectRef)
	if err != nil {
		return "", fmt.Errorf("parse calendar object href: %w", err)
	}
	if resolved.RawQuery != "" || resolved.Fragment != "" {
		return "", fmt.Errorf("calendar object href must not include query or fragment")
	}
	if !sameOrigin(endpointURL, resolved) {
		return "", fmt.Errorf("calendar object href must stay on the configured CalDAV origin")
	}

	objectPath := normalizePath(canonicalEscapes(resolved.EscapedPath()))
	if objectPath == "" || strings.HasSuffix(objectPath, "/") {
		return "", fmt.Errorf("calendar object href must point to a resource, not a collection")
	}
	return objectPath, nil
}

func resolveRef(base *url.URL, ref string) (*url.URL, error) {
	rel, err := url.Parse(ref)
	if err != nil {
		return nil, err
	}
	return base.ResolveReference(rel), nil
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// canonicalEscapes gives one spelling to each escaped path. It keeps the
// escapes of '/', '?', '#', and '%', because the decoded byte changes the
// path structure. A "%23" decoded to "#" becomes a fragment at the next
// parse, and a "%2F" decoded to "/" lets path.Clean fold a ".." segment
// (issue #860). It decodes every other escape, and the URL encoder then
// escapes again only the bytes that are not legal in a path. A server that
// reports "%40" for "@" then matches the "@" of a stored RemoteUrl.
func canonicalEscapes(escaped string) string {
	var b strings.Builder
	b.Grow(len(escaped))
	for i := 0; i < len(escaped); i++ {
		if escaped[i] == '%' && i+2 < len(escaped) {
			if v, err := strconv.ParseUint(escaped[i+1:i+3], 16, 8); err == nil {
				switch c := byte(v); c {
				case '/', '?', '#', '%':
					fmt.Fprintf(&b, "%%%02X", c)
				default:
					b.WriteByte(c)
				}
				i += 2
				continue
			}
		}
		b.WriteByte(escaped[i])
	}
	// Each '%' left in b starts a kept escape, and the encoder writes each
	// one as "%25". Restore the single escapes.
	return strings.ReplaceAll((&url.URL{Path: b.String()}).EscapedPath(), "%25", "%")
}

func normalizePath(raw string) string {
	if raw == "" {
		return ""
	}
	cleaned := path.Clean(raw)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

type boundedHTTPClient struct {
	inner            webdav.HTTPClient
	maxResponseBytes int64
}

func (c boundedHTTPClient) Do(req *http.Request) (*http.Response, error) {
	resp, err := c.inner.Do(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = &limitedReadCloser{
		inner:     resp.Body,
		remaining: c.maxResponseBytes,
	}
	return resp, nil
}

type limitedReadCloser struct {
	inner     io.ReadCloser
	remaining int64
}

func (r *limitedReadCloser) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		var extra [1]byte
		n, err := r.inner.Read(extra[:])
		switch {
		case n > 0 || err == nil:
			return 0, errResponseTooLarge
		case err == io.EOF:
			return 0, io.EOF
		default:
			return 0, err
		}
	}

	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.inner.Read(p)
	r.remaining -= int64(n)
	return n, err
}

func (r *limitedReadCloser) Close() error {
	return r.inner.Close()
}

// EncodeCalendar serializes an ical.Calendar to bytes.
func EncodeCalendar(cal *ical.Calendar) ([]byte, error) {
	var buf bytes.Buffer
	enc := ical.NewEncoder(&buf)
	if err := enc.Encode(cal); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// statusErrorf wraps a formatted message in a typed retry.HTTPError.
// Transient and conflict classification then read the real status. Numeric
// tokens in the message (or a future wrap layer) do not hide it.
func statusErrorf(status int, format string, args ...any) error {
	return retry.NewHTTPError(status, fmt.Errorf(format, args...))
}

const httpErrorBodyLimit = 1024

// googleCalDAVForbiddenHint tells the user how to fix a Google CalDAV 403.
// CalendarList uses the Calendar JSON API. Event sync uses CalDAV. Google
// returns 403 from apidata.googleusercontent.com when caldav.googleapis.com
// is off on the OAuth client project (issue #628).
const googleCalDAVForbiddenHint = "enable caldav.googleapis.com on the Google Cloud project (the Calendar JSON API is not enough)"

func httpError(resp *http.Response) error {
	if resp == nil {
		return fmt.Errorf("HTTP 0")
	}

	body, truncated := readErrorBody(resp)
	return httpErrorFromBody(resp, body, truncated)
}

// readErrorBody reads at most httpErrorBodyLimit bytes of an error
// response body. truncated reports that the body can hold more bytes.
func readErrorBody(resp *http.Response) (body []byte, truncated bool) {
	if resp.Body == nil {
		return nil, false
	}
	lr := &io.LimitedReader{R: resp.Body, N: httpErrorBodyLimit}
	body, _ = io.ReadAll(lr)
	return body, lr.N == 0
}

// httpErrorFromBody builds the same typed HTTP error as httpError when the
// caller already consumed the response body. Sync-collection sniffs a 403
// for valid-sync-token and must still show the body (issue #628).
func httpErrorFromBody(resp *http.Response, body []byte, truncated bool) error {
	if resp == nil {
		return fmt.Errorf("HTTP 0")
	}

	status := strings.TrimSpace(resp.Status)
	if status == "" {
		status = fmt.Sprintf("%d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}

	bodyText := strings.TrimSpace(string(body))
	if !truncated && len(bodyText) > httpErrorBodyLimit {
		bodyText = bodyText[:httpErrorBodyLimit]
		truncated = true
	}
	if truncated && bodyText != "" && !strings.HasSuffix(bodyText, " […]") {
		bodyText += " […]"
	}

	msg := fmt.Sprintf("HTTP %s", status)
	if bodyText != "" {
		msg = fmt.Sprintf("HTTP %s: %s", status, bodyText)
	}
	err := annotateGoogleCalDAVForbidden(resp, retry.NewHTTPError(resp.StatusCode, errors.New(msg)))

	// Servers ask clients to back off via Retry-After (typically on 429 or
	// 503). Thread that hint out as a typed transient error so the retry
	// layer can honor it as a floor instead of hammering with fixed backoff.
	if retry.IsRetryableStatus(resp.StatusCode) {
		if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
			return &retry.TransientError{Err: err, RetryAfter: d}
		}
	}
	return err
}

func annotateGoogleCalDAVForbidden(resp *http.Response, err error) error {
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		return err
	}
	if resp.Request == nil || resp.Request.URL == nil {
		return err
	}
	if !IsGoogleCalendarEndpoint(resp.Request.URL.String()) {
		return err
	}
	return fmt.Errorf("%w; %s", err, googleCalDAVForbiddenHint)
}

// parseRetryAfter parses an HTTP Retry-After header value, which is either a
// non-negative delay in seconds or an HTTP-date. It returns the delay relative
// to now, clamped to be non-negative, and whether the value was understood.
func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(value); err == nil {
		if secs < 0 {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(value); err == nil {
		if d := t.Sub(now); d > 0 {
			return d, true
		}
		return 0, true
	}
	return 0, false
}

// normalizeETag strips whitespace around the tag and the outer quotes from an
// ETag. It keeps the weak "W/" marker (RFC 7232 §2.3). Callers can then tell a
// weak validator apart from a strong one. Weak tags stay quoted as
// `W/"<opaque>"`. Strong tags are bare `<opaque>`. Keep the quotes on weak
// tags. The representation then stays unambiguous. A strong validator may
// have an opaque value that starts with "W/" (for example `"W/abc"`
// normalized to `W/abc`). That would otherwise look the same as a weak
// `W/"abc"`. The weak
// marker is the literal "W/" *before* the open quote. Detect it before
// the quotes are stripped. Comparisons elsewhere are opaque equality. Both
// sides flow through this function, so that stays consistent. The
// function is idempotent. A stored normalized value re-normalizes to itself.
func normalizeETag(etag string) string {
	etag = strings.TrimSpace(etag)
	weak := false
	if rest, ok := strings.CutPrefix(etag, "W/"); ok {
		// A lenient tolerance for "W/ " (marker followed by space) matches some
		// servers; only treat it as weak when an opening quote follows.
		if trimmed := strings.TrimSpace(rest); strings.HasPrefix(trimmed, `"`) {
			weak = true
			etag = trimmed
		}
	}
	etag = strings.Trim(etag, `"`)
	if weak && etag != "" {
		return `W/"` + etag + `"`
	}
	return etag
}

// formatIfMatch renders an ETag for the If-Match request header, or returns ""
// when no precondition should be sent. RFC 7232 §3.1 mandates the strong
// comparison function for If-Match. A weak validator then never matches
// (not even itself). Assert a weak tag as strong and every push would 412.
// Weak validators therefore yield no precondition. Conflict detection then
// falls back to the sync-token/ctag pull comparison instead.
func formatIfMatch(etag string) string {
	etag = normalizeETag(etag)
	// A weak validator normalizes to `W/"<opaque>"`; the `W/"` prefix (marker
	// plus opening quote) distinguishes it from a strong opaque value that
	// merely begins with "W/".
	if etag == "" || strings.HasPrefix(etag, `W/"`) {
		return ""
	}
	return `"` + etag + `"`
}

// bearerHTTPClient adds a Bearer token to every request.
type bearerHTTPClient struct {
	inner *http.Client
	token string
}

func (c *bearerHTTPClient) Do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+c.token)
	return c.inner.Do(req)
}
