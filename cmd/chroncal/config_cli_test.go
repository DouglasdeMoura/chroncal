package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/config"
)

func TestConfigPrefsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "xdg-state"))
	setupCalendarCLITestEnv(t)

	if _, stderr, err := runChroncalCommand(t, "config", "list"); err != nil {
		t.Fatalf("config list: %v (stderr=%q)", err, stderr)
	}

	stdout, stderr, err := runChroncalCommand(t, "config", "set", "--key", "week-start", "--value", "monday")
	if err != nil {
		t.Fatalf("config set: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stdout, "monday") {
		t.Fatalf("set output = %q, want monday", stdout)
	}

	stdout, stderr, err = runChroncalCommand(t, "config", "get", "week-start")
	if err != nil {
		t.Fatalf("config get: %v (stderr=%q)", err, stderr)
	}
	if strings.TrimSpace(stdout) != "monday" {
		t.Fatalf("get week-start = %q, want monday", stdout)
	}
	if got := config.LoadUIState().WeekStart; got != "monday" {
		t.Fatalf("UIState.WeekStart = %q, want monday", got)
	}

	stdout, stderr, err = runChroncalCommand(t, "config", "set", "--key", "sidebar", "--value", "off")
	if err != nil {
		t.Fatalf("config set sidebar: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stdout, "off") {
		t.Fatalf("set sidebar output = %q, want off", stdout)
	}
	if config.LoadUIState().ShowSidebar {
		t.Fatal("UIState.ShowSidebar = true, want false after set off")
	}

	stdout, stderr, err = runChroncalCommand(t, "config", "get", "view-mode")
	if err != nil {
		t.Fatalf("config get view-mode: %v (stderr=%q)", err, stderr)
	}
	if strings.TrimSpace(stdout) != "month" {
		t.Fatalf("get view-mode = %q, want month (default)", stdout)
	}

	_, stderr, err = runChroncalCommand(t, "config", "get", "bogus")
	if err == nil {
		t.Fatalf("expected invalid key error, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "invalid key") {
		t.Fatalf("expected invalid key message, got: %s", stderr)
	}

	stdout, stderr, err = runChroncalCommand(t, "config", "set", "--key", "week-numbers", "--value", "on")
	if err != nil {
		t.Fatalf("config set week-numbers: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stdout, "on") {
		t.Fatalf("set week-numbers output = %q, want on", stdout)
	}
	if !config.LoadUIState().ShowWeekNumbers {
		t.Fatal("UIState.ShowWeekNumbers = false, want true after set on")
	}

	stdout, stderr, err = runChroncalCommand(t, "config", "set", "--key", "weekends", "--value", "off")
	if err != nil {
		t.Fatalf("config set weekends: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stdout, "off") {
		t.Fatalf("set weekends output = %q, want off", stdout)
	}
	if config.LoadUIState().ShowWeekends {
		t.Fatal("UIState.ShowWeekends = true, want false after set off")
	}

	stdout, stderr, err = runChroncalCommand(t, "config", "get", "declined-events")
	if err != nil {
		t.Fatalf("config get declined: %v (stderr=%q)", err, stderr)
	}
	if strings.TrimSpace(stdout) != "on" {
		t.Fatalf("get declined-events = %q, want on (default)", stdout)
	}

	_, stderr, err = runChroncalCommand(t, "config", "set", "--key", "declined-events", "--value", "off")
	if err != nil {
		t.Fatalf("config set declined: %v (stderr=%q)", err, stderr)
	}
	if config.LoadUIState().ShowDeclinedEvents {
		t.Fatal("UIState.ShowDeclinedEvents = true, want false after set off")
	}
	_ = stderr
}

func TestConfigRejectsBadWeekStart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "xdg-state"))
	setupCalendarCLITestEnv(t)
	_, stderr, err := runChroncalCommand(t, "config", "set", "--key", "week-start", "--value", "wednesday")
	if err == nil {
		t.Fatalf("expected invalid value error, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "invalid value") {
		t.Fatalf("expected invalid value message, got: %s", stderr)
	}
}

func TestEventJump(t *testing.T) {
	setupCalendarCLITestEnv(t)
	if _, stderr, err := runChroncalCommand(t, "event", "add", "Jump target", "--date", "2026-04-10", "--time", "09:00"); err != nil {
		t.Fatalf("add: %v (stderr=%q)", err, stderr)
	}
	stdout, stderr, err := runChroncalCommand(t, "event", "jump", "2026-04-10")
	if err != nil {
		t.Fatalf("jump: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stdout, "Jump target") {
		t.Fatalf("jump output missing title, got: %s", stdout)
	}
	if !strings.Contains(stdout, "2026-04-10") {
		t.Fatalf("jump output missing date, got: %s", stdout)
	}
	stdout, stderr, err = runChroncalCommand(t, "event", "jump", "2026-04-10", "--output", "json")
	if err != nil {
		t.Fatalf("jump json: %v (stderr=%q)", err, stderr)
	}
	if !strings.Contains(stdout, "Jump target") {
		t.Fatalf("jump json missing title, got: %s", stdout)
	}
	_, stderr, err = runChroncalCommand(t, "event", "jump", "2026-04-10", "--calendar", "NoSuchCalendarXYZ")
	if err == nil {
		t.Fatalf("expected unknown calendar error, got none (stderr=%q)", stderr)
	}
	if !strings.Contains(stderr, "calendar") {
		t.Fatalf("expected calendar error, got: %s", stderr)
	}
}

func TestRootCommandRegistersConfig(t *testing.T) {
	for _, cmd := range rootCmd.Commands() {
		if cmd.Name() == "config" {
			return
		}
	}
	t.Fatal("root command is missing config")
}

// TestConfigSetPositional checks the form `config set <key> <value>`,
// which the config help shows, and refuses a half form.
func TestConfigSetPositional(t *testing.T) {
	setupCalendarCLITestEnv(t)
	if _, stderr, err := runChroncalCommand(t, "config", "set", "sidebar", "off"); err != nil {
		t.Fatalf("config set sidebar off: %v (stderr=%q)", err, stderr)
	}
	stdout, stderr, err := runChroncalCommand(t, "config", "get", "sidebar")
	if err != nil || strings.TrimSpace(stdout) != "off" {
		t.Fatalf("config get sidebar = %q, %v (stderr=%q), want off", stdout, err, stderr)
	}
	if _, _, err := runChroncalCommand(t, "config", "set", "sidebar"); err == nil {
		t.Fatal("config set with a key and no value succeeded")
	}
}

// TestConfigSetKeepsAnUnreadableState checks that config set does not
// replace a state file that it cannot read.
func TestConfigSetKeepsAnUnreadableState(t *testing.T) {
	setupCalendarCLITestEnv(t)
	if err := config.SaveUIState(config.UIState{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("XDG_STATE_HOME"), "chroncal", "state.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := runChroncalCommand(t, "config", "set", "sidebar", "off"); err == nil || !strings.Contains(stderr, "state.json") {
		t.Fatalf("config set = %v (stderr=%q), want an error that names the file", err, stderr)
	}
	if data, _ := os.ReadFile(path); string(data) != "{broken" {
		t.Fatalf("state = %q, want it kept", data)
	}
}

func TestConfigSetViewModeYear(t *testing.T) {
	setupCalendarCLITestEnv(t)
	if _, stderr, err := runChroncalCommand(t, "config", "set", "view-mode", "year"); err != nil {
		t.Fatalf("config set view-mode year: %v (stderr=%q)", err, stderr)
	}
	stdout, stderr, err := runChroncalCommand(t, "config", "get", "view-mode")
	if err != nil || strings.TrimSpace(stdout) != "year" {
		t.Fatalf("get view-mode = %q, %v (stderr=%q), want year", stdout, err, stderr)
	}
	if _, stderr, err = runChroncalCommand(t, "config", "set", "view-mode", "decade"); err == nil || !strings.Contains(stderr, "or year") {
		t.Fatalf("set view-mode decade: %v (stderr=%q), want the list of the modes", err, stderr)
	}
}
