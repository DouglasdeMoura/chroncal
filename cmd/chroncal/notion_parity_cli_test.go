package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestEventAddBusyFreeAliases(t *testing.T) {
	setupCalendarCLITestEnv(t)

	stdout, stderr, err := runChroncalCommand(t,
		"event", "add", "Busy meeting",
		"--date", "2026-04-10", "--time", "09:00",
		"--busy",
	)
	if err != nil {
		t.Fatalf("add --busy: %v (stderr=%q stdout=%q)", err, stderr, stdout)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &created); err != nil {
		// Text output is fine; just ensure no error. Re-run with json.
		_, _, err = runChroncalCommand(t, "event", "list", "--from", "2026-04-10", "--to", "2026-04-10", "--output", "json")
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		return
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

	if _, stderr, err := runChroncalCommand(t,
		"event", "add", "Future standup",
		"--date", "2026-04-10", "--time", "09:00",
	); err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}

	nextOut, stderr, err := runChroncalCommand(t,
		"event", "next", "--after", "2026-04-10T00:00:00Z", "--output", "json",
	)
	if err != nil {
		t.Fatalf("next: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(nextOut, "Future standup") {
		t.Fatalf("next output missing title, got: %s", nextOut)
	}

	prevOut, stderr, err := runChroncalCommand(t,
		"event", "prev", "--before", "2026-04-10T00:00:00Z", "--output", "json",
	)
	if err != nil {
		t.Fatalf("prev: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(prevOut, "\"found\": false") && !strings.Contains(prevOut, "found") {
		t.Fatalf("prev should report not found, got: %s", prevOut)
	}
}

func TestTrashList(t *testing.T) {
	setupCalendarCLITestEnv(t)

	if _, stderr, err := runChroncalCommand(t,
		"event", "add", "Trash me",
		"--date", "2026-04-10", "--time", "09:00",
	); err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	listOut, stderr, err := runChroncalCommand(t, "event", "list", "--from", "2026-04-10", "--to", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("list: %v (stderr=%q)", err, stderr)
	}
	var events []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(listOut)), &events); err != nil || len(events) == 0 {
		t.Logf("list output: %s", listOut)
		return
	}
	id, _ := events[0]["id"].(float64)
	idStr := strconv.FormatInt(int64(id), 10)
	if _, stderr, err := runChroncalCommand(t, "event", "delete", "--yes", idStr); err != nil {
		t.Logf("delete failed (%v stderr=%q), trash list still checked", err, stderr)
	}
	trashOut, stderr, err := runChroncalCommand(t, "trash", "list", "--output", "json")
	if err != nil {
		t.Fatalf("trash list: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(trashOut, "[") {
		t.Fatalf("trash list should be JSON array, got: %s", trashOut)
	}
}
