package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestEventTypeAddAndUpdate(t *testing.T) {
	setupCalendarCLITestEnv(t)

	_, stderr, err := runChroncalCommand(t,
		"event", "add", "Focus block",
		"--date", "2026-04-10", "--time", "09:00",
		"--type", "focus",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("add focus: %v (stderr=%q)", err, stderr)
	}
	listOut, stderr, err := runChroncalCommand(t, "event", "list", "--from", "2026-04-10", "--to", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("list: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(listOut, "event_type") || !strings.Contains(listOut, "FOCUS") {
		t.Fatalf("list missing FOCUS, got: %s", listOut)
	}

	var events []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(listOut)), &events); err != nil || len(events) == 0 {
		t.Fatalf("list output: %s", listOut)
	}
	id := strconv.FormatInt(int64(events[0]["id"].(float64)), 10)

	_, stderr, err = runChroncalCommand(t, "event", "update", id, "--type", "ooo")
	if err != nil {
		t.Fatalf("update ooo: %v (stderr=%q)", err, stderr)
	}
	got, stderr, err := runChroncalCommand(t, "event", "get", id, "--output", "json")
	if err != nil {
		t.Fatalf("get: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(got, "OOO") {
		t.Fatalf("get missing OOO, got: %s", got)
	}

	_, stderr, err = runChroncalCommand(t, "event", "update", id, "--type", "party")
	if err == nil {
		t.Fatalf("expected invalid --type error, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "--type") {
		t.Fatalf("expected --type error, got: %s", stderr)
	}
}

func TestEventTypeDefaultsToEvent(t *testing.T) {
	setupCalendarCLITestEnv(t)
	if _, stderr, err := runChroncalCommand(t,
		"event", "add", "Plain event",
		"--date", "2026-04-10", "--time", "10:00",
	); err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	listOut, stderr, err := runChroncalCommand(t, "event", "list", "--from", "2026-04-10", "--to", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("list: %v (stderr=%q)", err, stderr)
	}
	var events []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(listOut)), &events); err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, e := range events {
		if e["title"] == "Plain event" {
			found = true
			// Default EVENT is omitted from JSON? No, omitempty hides empty only; EVENT is non-empty.
			if e["event_type"] != "EVENT" {
				t.Fatalf("event_type = %v, want EVENT", e["event_type"])
			}
		}
	}
	if !found {
		t.Fatalf("plain event missing in list: %s", listOut)
	}
}
