package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEventAddBusyFreeAliases(t *testing.T) {
	setupCalendarCLITestEnv(t)

	stdout, stderr, err := runChroncalCommand(t,
		"event", "add", "Busy meeting",
		"--date", "2026-04-10", "--time", "09:00",
		"--transparency", "TRANSPARENT", "--busy", "--output", "json",
	)
	if err != nil {
		t.Fatalf("add --busy: %v (stderr=%q stdout=%q)", err, stderr, stdout)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &created); err != nil {
		t.Fatalf("decode add %q: %v", stdout, err)
	}
	if got, _ := created["transp"].(string); got != "OPAQUE" {
		t.Fatalf("transp = %q, want OPAQUE", got)
	}
}

func TestEventAddFreeVisibilityAliases(t *testing.T) {
	setupCalendarCLITestEnv(t)

	_, stderr, err := runChroncalCommand(t,
		"event", "add", "Free meeting",
		"--date", "2026-04-10", "--time", "10:00",
		"--free", "--visibility", "private",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("add --free --visibility: %v (stderr=%q)", err, stderr)
	}
	listOut, stderr, err := runChroncalCommand(t, "event", "list", "--from", "2026-04-10", "--to", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("list: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(listOut, "TRANSPARENT") {
		t.Fatalf("expected TRANSPARENT in list output, got: %s", listOut)
	}
	if !strings.Contains(listOut, "PRIVATE") {
		t.Fatalf("expected PRIVATE in list output, got: %s", listOut)
	}
}

func TestEventAddBusyFreeMutuallyExclusive(t *testing.T) {
	setupCalendarCLITestEnv(t)
	_, stderr, err := runChroncalCommand(t,
		"event", "add", "Bad meeting",
		"--date", "2026-04-10", "--time", "09:00",
		"--busy", "--free",
	)
	if err == nil {
		t.Fatalf("expected mutually exclusive error, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "mutually exclusive") {
		t.Fatalf("expected mutual exclusive message, got: %s", stderr)
	}
}

func TestEventNextPrev(t *testing.T) {
	setupCalendarCLITestEnv(t)
	for _, args := range [][]string{
		{"calendar", "create", "Work"},
		{"calendar", "create", "Home"},
		{"event", "add", "Home first", "--date", "2026-04-10", "--time", "08:00", "--calendar", "Home"},
		{"event", "add", "Work later", "--date", "2026-04-10", "--time", "09:00", "--calendar", "Work"},
	} {
		if _, stderr, err := runChroncalCommand(t, args...); err != nil {
			t.Fatalf("%v: %v (stderr=%q)", args, err, stderr)
		}
	}

	jump := func(args ...string) map[string]any {
		t.Helper()
		out, stderr, err := runChroncalCommand(t, append(args, "--output", "json")...)
		if err != nil {
			t.Fatalf("%v: %v (stderr=%q)", args, err, stderr)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("%v: decode %q: %v", args, out, err)
		}
		return got
	}

	if got := jump("event", "next", "--after", "2026-04-10"); got["title"] != "Home first" {
		t.Fatalf("next = %v, want Home first", got)
	}
	if got := jump("event", "next", "--after", "2026-04-10", "--calendar", "Work"); got["title"] != "Work later" {
		t.Fatalf("next --calendar Work = %v, want Work later", got)
	}
	if got := jump("event", "prev", "--before", "2026-04-11", "--calendar", "Home"); got["title"] != "Home first" {
		t.Fatalf("prev --calendar Home = %v, want Home first", got)
	}
	if got := jump("event", "prev", "--before", "2026-04-10"); got["found"] != false {
		t.Fatalf("prev before the first event = %v, want found false", got)
	}
}

// TestEventNextAllDay checks that an all-day event of the day of --after
// is the next event. Its start is local midnight of its date in any zone.
func TestEventNextAllDay(t *testing.T) {
	setupCalendarCLITestEnv(t)
	t.Setenv("TZ", "America/Sao_Paulo")
	if _, stderr, err := runChroncalCommand(t, "event", "add", "Holiday", "--date", "2026-04-10"); err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	out, stderr, err := runChroncalCommand(t, "event", "next", "--after", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("next: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(out, `"Holiday"`) || !strings.Contains(out, `"2026-04-10"`) {
		t.Fatalf("next = %s, want Holiday on 2026-04-10", out)
	}
}

func TestTrashList(t *testing.T) {
	setupCalendarCLITestEnv(t)

	addOut, stderr, err := runChroncalCommand(t,
		"event", "add", "Trash me",
		"--date", "2026-04-10", "--time", "09:00", "--output", "json",
	)
	if err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(addOut)), &created); err != nil {
		t.Fatalf("decode add %q: %v", addOut, err)
	}
	idStr := strconv.FormatInt(int64(created["id"].(float64)), 10)
	if _, stderr, err := runChroncalCommand(t, "event", "delete", "--yes", idStr); err != nil {
		t.Fatalf("delete: %v (stderr=%q)", err, stderr)
	}
	// With no --calendar, the list reads the trash of every calendar.
	trashOut, stderr, err := runChroncalCommand(t, "trash", "list", "--output", "json")
	if err != nil {
		t.Fatalf("trash list: %v (stderr=%q)", err, stderr)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(trashOut)), &rows); err != nil {
		t.Fatalf("decode trash %q: %v", trashOut, err)
	}
	if len(rows) != 1 || rows[0]["title"] != "Trash me" || rows[0]["kind"] != "event" {
		t.Fatalf("trash rows = %v, want the deleted event", rows)
	}
	if got := strconv.FormatInt(int64(rows[0]["id"].(float64)), 10); got != idStr {
		t.Fatalf("trash id = %s, want %s", got, idStr)
	}
}

// TestParseJumpTimeNow checks that "now" is the current time, not the
// start of the day.
func TestParseJumpTimeNow(t *testing.T) {
	now := time.Date(2026, 4, 10, 15, 0, 0, 0, time.Local)
	got, err := parseJumpTime("after", "now", now)
	if err != nil || !got.Equal(now) {
		t.Fatalf("parseJumpTime(now) = %v, %v; want %v", got, err, now)
	}
}

// TestEventJumpAcceptsRFC3339 checks that a timestamp selects its local day.
func TestEventJumpAcceptsRFC3339(t *testing.T) {
	setupCalendarCLITestEnv(t)
	t.Setenv("TZ", "America/Sao_Paulo")
	out, stderr, err := runChroncalCommand(t, "event", "jump", "2026-04-10T01:00:00Z", "--output", "json")
	if err != nil {
		t.Fatalf("jump: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(out, `"2026-04-09"`) {
		t.Fatalf("jump = %s, want the local day 2026-04-09", out)
	}
}

// TestEventNextReportsAnOverride checks is_override of a stored override.
func TestEventNextReportsAnOverride(t *testing.T) {
	setupCalendarCLITestEnv(t)
	out, stderr, err := runChroncalCommand(t, "event", "add", "Daily", "--date", "2026-04-10", "--time", "09:00",
		"--timezone", "UTC", "--rrule", "FREQ=DAILY;COUNT=3", "--output", "json")
	if err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &created); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	uid := created["uid"].(string)
	if _, stderr, err := runChroncalCommand(t, "event", "update", uid, "--recurrence-id", "2026-04-11T09:00:00Z", "--title", "Moved"); err != nil {
		t.Fatalf("update: %v (stderr=%q)", err, stderr)
	}
	for after, want := range map[string]bool{"2026-04-11T00:00:00Z": true, "2026-04-12T00:00:00Z": false} {
		out, stderr, err := runChroncalCommand(t, "event", "next", "--after", after, "--output", "json")
		if err != nil {
			t.Fatalf("next: %v (stderr=%q)", err, stderr)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
			t.Fatalf("decode %q: %v", out, err)
		}
		if got["is_override"] != want {
			t.Fatalf("next --after %s = %v, want is_override %v", after, got, want)
		}
	}
}
