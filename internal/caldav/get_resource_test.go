package caldav

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/retry"
)

// TestGetResourceTellsUndecodableFromFailed separates an object that does not
// decode from a failed request (issue #1022).
func TestGetResourceTellsUndecodableFromFailed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		contentType, body, length string
		status                    int
		undecodable               bool
	}{
		"no calendar data": {"text/calendar; charset=utf-8", "garbage", "", 200, true},
		"empty":            {"text/calendar", "", "", 200, true},
		"login page":       {"text/html", "<html>", "", 200, false},
		"cut body":         {"text/calendar", "BEGIN:VCALENDAR\r\n", "500", 200, false},
		"server error":     {"text/calendar", "garbage", "", 503, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", tc.contentType)
			w.Header().Set("ETag", `"e1"`)
			if tc.length != "" {
				w.Header().Set("Content-Length", tc.length)
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		client, err := NewClient(srv.Client(), srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.GetResource(context.Background(), "/a.ics")
		srv.Close()
		var u *UndecodableError
		if err == nil || errors.As(err, &u) != tc.undecodable {
			t.Errorf("%s: err = %v, want undecodable = %v", name, err, tc.undecodable)
		}
		if tc.undecodable && u != nil && (u.ETag != "e1" || u.Body == "") {
			t.Errorf("%s: error = %+v, want the etag and a body", name, u)
		}
		if tc.status != 200 && retry.StatusCode(err) != tc.status {
			t.Errorf("%s: status = %d, want %d", name, retry.StatusCode(err), tc.status)
		}
	}
}
