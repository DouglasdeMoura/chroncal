package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestConfigAccountsAppliedOnLaunch verifies that [[accounts]] entries reach
// the database and the credential store on the next command, and that the
// declared account and calendar refuse CLI mutations.
func TestConfigAccountsAppliedOnLaunch(t *testing.T) {
	setupCalendarCLITestEnv(t)
	configDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "chroncal")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	content := `[[accounts]]
name = "Radicale"
server = "http://10.100.0.1:5232/"
username = "koral"
auth = "basic"
allow_insecure = true
password_file = "/run/secrets/radicale-password"

[[accounts.calendars]]
name = "Calendar"
url = "http://10.100.0.1:5232/koral/calendar/"
color = "#123456"
description = "Declared remote calendar"
`
	configPath := filepath.Join(configDir, "config.toml")
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	// The calendar list trigger runs initApp, which applies [[accounts]].
	cal := calendarJSONByName(t, "Calendar")
	if cal.AccountID == 0 {
		t.Fatalf("Calendar account ID = 0, want the declared account link")
	}
	if cal.RemoteURL != "http://10.100.0.1:5232/koral/calendar/" {
		t.Errorf("Calendar remote URL = %q", cal.RemoteURL)
	}
	if cal.Color != "#123456" || cal.Description != "Declared remote calendar" {
		t.Errorf("Calendar = %+v, want declared color and description", cal)
	}

	stdout, _, err := runChroncalCommand(t, "account", "list", "--output", "json")
	if err != nil {
		t.Fatalf("account list: %v", err)
	}
	var accounts []map[string]any
	if err := json.Unmarshal([]byte(stdout), &accounts); err != nil {
		t.Fatalf("decode account list: %v\n%s", err, stdout)
	}
	if len(accounts) != 1 || accounts[0]["name"] != "Radicale" {
		t.Fatalf("account list = %v, want one Radicale account", accounts)
	}
	if accounts[0]["auth_type"] != "basic" || accounts[0]["server_url"] != "http://10.100.0.1:5232/" {
		t.Errorf("account = %v", accounts[0])
	}

	if _, _, err := runChroncalCommand(t, "calendar", "update", "Calendar", "--name", "Renamed"); err == nil || !strings.Contains(err.Error(), "declares this calendar") {
		t.Errorf("calendar update rename error = %v, want declared-calendar refusal", err)
	}
	if _, _, err := runChroncalCommand(t, "calendar", "delete", strconv.FormatInt(cal.ID, 10), "--yes"); err == nil || !strings.Contains(err.Error(), "declares this calendar") {
		t.Errorf("calendar delete error = %v, want declared-calendar refusal", err)
	}
	if _, _, err := runChroncalCommand(t, "account", "remove", "Radicale", "--yes"); err == nil || !strings.Contains(err.Error(), "declares this account") {
		t.Errorf("account remove error = %v, want declared-account refusal", err)
	}

	// Removing the entry leaves the account and the calendar in place and
	// frees them for CLI mutations.
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	if _, _, err := runChroncalCommand(t, "calendar", "update", "Calendar", "--name", "Renamed"); err != nil {
		t.Errorf("calendar update after removing the entry: %v", err)
	}
}
