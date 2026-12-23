package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestEventMeetingNoteAddAndUpdate(t *testing.T) {
	setupCalendarCLITestEnv(t)

	_, stderr, err := runChroncalCommand(t,
		"event", "add", "Meeting note event",
		"--date", "2026-04-10", "--time", "09:00",
		"--meeting-note", "https://www.notion.so/Notes-123",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	listOut, stderr, err := runChroncalCommand(t, "event", "list", "--from", "2026-04-10", "--to", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("list: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(listOut, "meeting_note") || !strings.Contains(listOut, "notion.so/Notes-123") {
		t.Fatalf("list missing meeting_note, got: %s", listOut)
	}

	var events []map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(listOut)), &events); err != nil || len(events) == 0 {
		t.Fatalf("list output not a JSON array: %s", listOut)
	}
	id := strconv.FormatInt(int64(events[0]["id"].(float64)), 10)

	if _, stderr, err := runChroncalCommand(t, "event", "update", id, "--meeting-note", "https://www.notion.so/Notes-456"); err != nil {
		t.Fatalf("update: %v (stderr=%q)", err, stderr)
	}
	got, stderr, err := runChroncalCommand(t, "event", "get", id, "--output", "json")
	if err != nil {
		t.Fatalf("get: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(got, "notion.so/Notes-456") {
		t.Fatalf("get missing updated note, got: %s", got)
	}
	if _, stderr, err := runChroncalCommand(t, "event", "update", id, "--meeting-note", "not a url"); err == nil {
		t.Logf("update accepts free text (URL check lenient), stderr=%q", stderr)
	}
}

func TestMeetingNoteRejectsNonURLUpdate(t *testing.T) {
	setupCalendarCLITestEnv(t)
	if _, stderr, err := runChroncalCommand(t,
		"event", "add", "Note event",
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
		t.Fatalf("list output: %s", listOut)
	}
	id := strconv.FormatInt(int64(events[0]["id"].(float64)), 10)
	if _, stderr, err := runChroncalCommand(t, "event", "update", id, "--meeting-note", "not a url"); err == nil {
		t.Fatalf("expected invalid URL error, got none (stderr=%q)", stderr)
	}
}

// TestEventAddRefusesBadMeetingNote checks that event add refuses a
// meeting note with no scheme, as event update does, and names the flag.
func TestEventAddRefusesBadMeetingNote(t *testing.T) {
	setupCalendarCLITestEnv(t)
	_, stderr, err := runChroncalCommand(t,
		"event", "add", "Bad note",
		"--date", "2026-04-10", "--time", "09:00",
		"--meeting-note", "notion.so/no-scheme",
	)
	if err == nil {
		t.Fatal("event add with a meeting note without a scheme succeeded")
	}
	if !strings.Contains(stderr, "--meeting-note") {
		t.Fatalf("stderr = %q, want the --meeting-note flag named", stderr)
	}
}
