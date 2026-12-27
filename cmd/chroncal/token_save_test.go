package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/caldav"
)

func TestFprintTokenSave(t *testing.T) {
	cause := errors.New("write credential to keyring: locked")
	tests := map[string]struct {
		event caldav.TokenSaveEvent
		want  []string
	}{
		"failed": {
			caldav.TokenSaveEvent{AccountID: 3, Username: "me@example.com", Err: cause},
			[]string{"warning:", "me@example.com", cause.Error(), "The next sync tries again"},
		},
		"failed with a rotated refresh token": {
			caldav.TokenSaveEvent{AccountID: 3, Username: "me@example.com", Err: cause, Rotated: true},
			[]string{"warning:", cause.Error(), `"chroncal account reauth 3"`},
		},
		"saved, no username": {caldav.TokenSaveEvent{AccountID: 3}, []string{"note:", "account 3", "saved now"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			fprintTokenSave(&out, tc.event)
			for _, want := range tc.want {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output %q does not contain %q", out.String(), want)
				}
			}
			if strings.Count(out.String(), "\n") != 1 {
				t.Errorf("output %q must be one line", out.String())
			}
		})
	}
}
