package ical

import (
	"strings"
	"testing"

	goical "github.com/emersion/go-ical"
)

func TestParseUTCOffset(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    int
		wantErr bool
	}{
		{name: "positive hhmm", in: "+0530", want: 5*3600 + 30*60},
		{name: "negative hhmm", in: "-0800", want: -(8 * 3600)},
		{name: "zero", in: "+0000", want: 0},
		{name: "positive with seconds", in: "+005258", want: 52*60 + 58},
		{name: "negative with seconds", in: "-005258", want: -(52*60 + 58)},
		{name: "negative offset with seconds", in: "-103730", want: -(10*3600 + 37*60 + 30)},
		{name: "too short", in: "+05", wantErr: true},
		{name: "bad minutes", in: "+05XY", wantErr: true},
		{name: "bad seconds", in: "+0052ZZ", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseUTCOffset(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseUTCOffset(%q) = %d, want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseUTCOffset(%q) unexpected error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("parseUTCOffset(%q) = %d, want %d", tt.in, got, tt.want)
			}
		})
	}
}

func TestBuildTZMapCanadianWindowsZones(t *testing.T) {
	tests := []struct {
		tzid string
		want string
	}{
		{tzid: "Alberta Standard Time", want: "America/Edmonton"},
		{tzid: "British Columbia Standard Time", want: "America/Vancouver"},
	}

	for _, tt := range tests {
		t.Run(tt.tzid, func(t *testing.T) {
			// Exchange exports a single-year DST rule set for these zones; the
			// fixed-offset fallback must not be used when the name maps to IANA.
			body := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" +
				"BEGIN:VTIMEZONE\r\nTZID:" + tt.tzid + "\r\n" +
				"BEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:-0600\r\nTZOFFSETTO:-0700\r\nEND:STANDARD\r\n" +
				"BEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nTZOFFSETFROM:-0700\r\nTZOFFSETTO:-0600\r\nEND:DAYLIGHT\r\n" +
				"END:VTIMEZONE\r\nEND:VCALENDAR\r\n"
			cal, err := goical.NewDecoder(strings.NewReader(body)).Decode()
			if err != nil {
				t.Fatalf("decode: %v", err)
			}

			loc := buildTZMap(cal)[tt.tzid]
			if loc == nil {
				t.Fatalf("buildTZMap: no location for %q", tt.tzid)
			}
			if loc.String() != tt.want {
				t.Fatalf("buildTZMap(%q) = %q, want %q", tt.tzid, loc.String(), tt.want)
			}
		})
	}
}
