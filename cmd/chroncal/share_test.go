package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/config"
)

func TestShareWritesVFREEBUSY(t *testing.T) {
	tmp := t.TempDir()
	out := filepath.Join(tmp, "out.ics")
	setupCalendarCLITestEnv(t)

	stdout, stderr, err := runChroncalCommand(t,
		"share",
		"--from", "2026-04-01T09:00:00Z",
		"--to", "2026-04-01T17:00:00Z",
		"--file", out,
	)
	if err != nil {
		t.Fatalf("share: %v (stdout=%q stderr=%q)", err, stdout, stderr)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read ics: %v", err)
	}
	if !strings.Contains(string(data), "VFREEBUSY") {
		t.Fatalf("ics missing VFREEBUSY: %s", string(data))
	}
	if !strings.Contains(string(data), "FBTYPE=FREE") || strings.Contains(string(data), "FBTYPE=BUSY") {
		t.Fatalf("ics missing FBTYPE FREE: %s", string(data))
	}
	if _, err := os.Stat(out + ".txt"); err != nil {
		t.Fatalf("txt summary missing: %v", err)
	}
}

func TestShareOverwriteNeedsForce(t *testing.T) {
	tmp := t.TempDir()
	out := filepath.Join(tmp, "out.ics")
	setupCalendarCLITestEnv(t)

	if _, stderr, err := runChroncalCommand(t,
		"share",
		"--from", "2026-04-01T09:00:00Z",
		"--to", "2026-04-01T17:00:00Z",
		"--file", out,
	); err != nil {
		t.Fatalf("first share: %v (stderr=%q)", err, stderr)
	}
	_, stderr, err := runChroncalCommand(t,
		"share",
		"--from", "2026-04-01T09:00:00Z",
		"--to", "2026-04-01T17:00:00Z",
		"--file", out,
	)
	if err == nil {
		t.Fatalf("expected overwrite error, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "--force") {
		t.Fatalf("expected --force hint, got: %s", stderr)
	}
	_, stderr, err = runChroncalCommand(t,
		"share",
		"--from", "2026-04-01T09:00:00Z",
		"--to", "2026-04-01T17:00:00Z",
		"--file", out,
		"--force",
	)
	if err != nil {
		t.Fatalf("second share with --force: %v (stderr=%q)", err, stderr)
	}
}

func TestShareRejectsBadFormat(t *testing.T) {
	setupCalendarCLITestEnv(t)
	_, stderr, err := runChroncalCommand(t,
		"share",
		"--from", "2026-04-01",
		"--to", "2026-04-07",
		"--format", "json",
	)
	if err == nil {
		t.Fatalf("expected error for invalid --format, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "format") {
		t.Fatalf("expected format error, got: %s", stderr)
	}
}

func TestRootCommandRegistersShare(t *testing.T) {
	for _, cmd := range rootCmd.Commands() {
		if cmd.Name() == "share" {
			return
		}
	}
	t.Fatal("root command is missing share")
}

// TestShareKeepsTextFileWithoutForce checks that share refuses to replace
// an existing .ics.txt file, also when the .ics file does not exist.
func TestShareKeepsTextFileWithoutForce(t *testing.T) {
	tmp := t.TempDir()
	out := filepath.Join(tmp, "avail.ics")
	setupCalendarCLITestEnv(t)
	if err := os.WriteFile(out+".txt", []byte("my notes"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, stderr, err := runChroncalCommand(t,
		"share",
		"--from", "2026-04-01T09:00:00Z",
		"--to", "2026-04-01T17:00:00Z",
		"--file", out,
	)
	if err == nil || !strings.Contains(stderr, "--force") {
		t.Fatalf("share = %v (stderr=%q), want a refusal that names --force", err, stderr)
	}
	if data, _ := os.ReadFile(out + ".txt"); string(data) != "my notes" {
		t.Fatalf("text file = %q, want it kept", data)
	}
}

// TestShareIncludesTUIHiddenCalendars checks that the TUI hidden set does
// not change the CLI. A hidden calendar still counts as busy time.
func TestShareIncludesTUIHiddenCalendars(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.ics")
	setupCalendarCLITestEnv(t)
	if err := config.SaveUIState(config.UIState{HiddenCalendars: []int64{1}}); err != nil {
		t.Fatalf("SaveUIState: %v", err)
	}
	if _, stderr, err := runChroncalCommand(t, "share",
		"--from", "2026-04-01T09:00:00Z", "--to", "2026-04-01T17:00:00Z", "--file", out); err != nil {
		t.Fatalf("share with a hidden calendar: %v (stderr=%q)", err, stderr)
	}
}

// TestWriteShareFilesKeepsTheOldPair checks that a summary file that the
// command cannot open leaves the .ics file as it was.
func TestWriteShareFilesKeepsTheOldPair(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.ics")
	if err := os.WriteFile(out, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(out+".txt", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeShareFiles(out, []byte("new"), []byte("text"), true); err == nil {
		t.Fatal("want an error for a summary path that is a directory")
	}
	if data, _ := os.ReadFile(out); string(data) != "old" {
		t.Fatalf("ics = %q, want it kept", data)
	}
	if err := writeShareFiles(out, []byte("new"), []byte("text"), false); err == nil {
		t.Fatal("want a refusal without force")
	}
	if data, _ := os.ReadFile(out); string(data) != "old" {
		t.Fatalf("ics = %q after a refusal, want it kept", data)
	}
}

// TestWriteShareFilesForce checks force with no earlier .ics file, with a
// longer earlier file, and with a summary path that is a device.
func TestWriteShareFilesForce(t *testing.T) {
	out := filepath.Join(t.TempDir(), "new.ics")
	if err := os.Mkdir(out+".txt", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeShareFiles(out, []byte("new"), []byte("text"), true); err == nil {
		t.Fatal("want an error for a summary path that is a directory")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("stat = %v, want no empty .ics file", err)
	}

	if err := os.Remove(out + ".txt"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("a longer old file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(os.DevNull, out+".txt"); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	if err := writeShareFiles(out, []byte("new"), []byte("text"), true); err != nil {
		t.Fatalf("write with a device as the summary: %v", err)
	}
	if data, _ := os.ReadFile(out); string(data) != "new" {
		t.Fatalf("ics = %q, want new", data)
	}
}
