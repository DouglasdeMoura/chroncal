package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mustParseKeys returns the parsed [keys] table of cfg.
func mustParseKeys(t *testing.T, cfg Config) map[string][]string {
	t.Helper()
	keys, err := ParseKeys(cfg.Keys)
	if err != nil {
		t.Fatalf("ParseKeys() error = %v", err)
	}
	return keys
}

// loadWithConfigFile writes body to config.toml in a temporary
// XDG_CONFIG_HOME and calls Load.
func loadWithConfigFile(t *testing.T, body string) (Config, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "chroncal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chroncal", "config.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
	return Load()
}

func TestLoad_KeysFromFile(t *testing.T) {
	cfg, err := loadWithConfigFile(t, `
[keys]
quit = ["z"]
month_view = ["M", "ctrl+m"]
`)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	keys := ResolveKeys(mustParseKeys(t, cfg))
	if got := strings.Join(keys["quit"], ","); got != "z" {
		t.Errorf("quit = %q, want z", got)
	}
	if got := strings.Join(keys["month_view"], ","); got != "M,ctrl+m" {
		t.Errorf("month_view = %q, want M,ctrl+m", got)
	}
	if got := strings.Join(keys["week_view"], ","); got != "w" {
		t.Errorf("week_view = %q, want the default w", got)
	}
}

func TestValidateKeys_Errors(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want string
	}{
		{"unknown action", "[keys]\nfly = [\"f\"]\n", `unknown action "fly"`},
		{"empty list", "[keys]\nquit = []\n", "keys.quit: the key list is empty"},
		{"empty key", "[keys]\nquit = [\" \"]\n", "keys.quit: a key is empty"},
		{"uppercase modifier", "[keys]\nquit = [\"Ctrl+Q\"]\n", `keys.quit: "Ctrl+Q" never matches a key press; write "ctrl+q"`},
		{"uppercase key name", "[keys]\nswitch_focus = [\"Tab\"]\n", `keys.switch_focus: "Tab" never matches a key press; write "tab"`},
		{"duplicate between overrides", "[keys]\nquit = [\"z\"]\nsync = [\"z\"]\n", `key "z" is bound to both quit and sync`},
		{"duplicate with a default", "[keys]\nquit = [\"m\"]\n", `key "m" is bound to both quit and month_view`},
		{"duplicate shift alias", "[keys]\nsync = [\"shift+w\"]\n", "bound to both week_start and sync"},
		{"duplicate upper shift alias", "[keys]\nsync = [\"shift+W\"]\n", "bound to both week_start and sync"},
		{"main view key", "[keys]\nsync = [\"j\"]\n", `keys.sync: chroncal reserves "j", because the month, week, day, agenda, and year views use it`},
		{"main view enter", "[keys]\ncreate = [\"enter\"]\n", `keys.create: chroncal reserves "enter"`},
		{"agenda key", "[keys]\nundo = [\"o\"]\n", `keys.undo: chroncal reserves "o"`},
		{"global key", "[keys]\nhelp = [\"esc\"]\n", `keys.help: chroncal reserves "esc"`},
		{"calendar manager key", "[keys]\nagenda_view = [\"A\"]\ncalendars = [\"a\"]\n", `keys.calendars: chroncal reserves "a", because the calendar manager uses it`},
		{"calendar manager shift alias", "[keys]\ncalendars = [\"shift+j\"]\n", `keys.calendars: chroncal reserves "shift+j"`},
		{"sidebar key", "[keys]\nsync = [\"K\"]\n", `keys.sync: chroncal reserves "K", because the sidebar uses it`},
		{"trash view key", "[keys]\nhelp = [\"r\"]\n", `keys.help: chroncal reserves "r", because the trash view uses it`},
		{"day dialog key", "[keys]\ncreate = [\"n\"]\n", `keys.create: chroncal reserves "n", because the day dialog uses it`},
		{"sidebar stop key", "[keys]\nswitch_focus = [\"ctrl+o\"]\nsync = [\"tab\"]\n", `keys.sync: chroncal reserves "tab", because the sidebar uses it to move between its stops`},
		{"sidebar stop key shift", "[keys]\nswitch_focus = [\"ctrl+o\"]\nhelp = [\"shift+tab\"]\n", `keys.help: chroncal reserves "shift+tab", because the sidebar uses it to move between its stops`},
		{"event dialog key", "[keys]\nhelp = [\"p\"]\n", `keys.help: chroncal reserves "p"`},
		{"help dialog key", "[keys]\nhelp = [\"G\"]\n", `keys.help: chroncal reserves "G", because the help dialog uses it`},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Load accepts the table, so the CLI, sync, and the alarm
			// daemon continue to work. The TUI checks it with ValidateKeys.
			cfg, err := loadWithConfigFile(t, c.body)
			if err != nil {
				t.Fatalf("Load() error = %v, want nil", err)
			}
			err = ValidateKeys(mustParseKeys(t, cfg))
			if err == nil {
				t.Fatalf("ValidateKeys() error = nil, want %q", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("ValidateKeys() error = %q, want it to contain %q", err, c.want)
			}
		})
	}
}

func TestLoad_KeysSwapIsValid(t *testing.T) {
	// A swap moves two keys at once. The check uses the effective keys, so
	// the swap is valid.
	cfg, err := loadWithConfigFile(t, "[keys]\nmonth_view = [\"w\"]\nweek_view = [\"m\"]\n")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if err := ValidateKeys(mustParseKeys(t, cfg)); err != nil {
		t.Fatalf("ValidateKeys() error = %v", err)
	}
}

// TestLoad_KeysReservedOnlyWhereTheActionRuns accepts a key that a dialog
// uses for an action that the dialog does not check. The day dialog uses
// n, but only the help and create keys reach the day dialog.
func TestLoad_KeysReservedOnlyWhereTheActionRuns(t *testing.T) {
	cfg, err := loadWithConfigFile(t, "[keys]\nsync = [\"n\"]\nagenda_view = [\"A\"]\nday_view = [\"a\"]\n")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if err := ValidateKeys(mustParseKeys(t, cfg)); err != nil {
		t.Fatalf("ValidateKeys() error = %v", err)
	}
}

func TestDefaultKeysHaveNoDuplicates(t *testing.T) {
	if err := ValidateKeys(nil); err != nil {
		t.Fatalf("ValidateKeys(nil) = %v", err)
	}
}

func TestResolveKeysTrimsAndRemovesRepeats(t *testing.T) {
	got := ResolveKeys(map[string][]string{"week_start": {" W ", "shift+w", "Z"}})["week_start"]
	if strings.Join(got, ",") != "W,Z" {
		t.Fatalf("week_start = %v, want [W Z]", got)
	}
}

// TestDefaultKeysAreNotReserved keeps the built-in keys valid: no reserved
// list holds a default key of an action that the list applies to.
func TestDefaultKeysAreNotReserved(t *testing.T) {
	for _, a := range KeyActions() {
		for _, k := range a.Defaults {
			if use := reservedKeyUse(a.Name, k); use != "" {
				t.Errorf("default key %q of %s is reserved, because %s", k, a.Name, use)
			}
		}
	}
}

// TestCanonicalKeyFoldsShiftedLetters gives one spelling to each name that
// a terminal or a user can give a shifted letter. "shift+W" is the same key
// as "shift+w" and "W".
func TestCanonicalKeyFoldsShiftedLetters(t *testing.T) {
	for in, want := range map[string]string{
		"shift+w":   "W",
		"shift+W":   "W",
		"W":         "W",
		"w":         "w",
		"shift+tab": "shift+tab",
		"shift+1":   "shift+1",
		"ctrl+w":    "ctrl+w",
	} {
		if got := CanonicalKey(in); got != want {
			t.Errorf("CanonicalKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestReadmeListsEachReservedKeyList counts the rows of the table of
// rejected keys in README.md. The table must have one row for each list in
// reservedKeys, so a new list also gets a README row.
func TestReadmeListsEachReservedKeyList(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	_, table, ok := strings.Cut(string(body), "| Part of the TUI | Actions | Rejected keys |\n")
	if !ok {
		t.Fatal("README.md has no table of rejected keys")
	}
	table, _, _ = strings.Cut(table, "\n\n")
	rows := strings.Count(table, "\n") // the separator row and each data row but the last
	if rows != len(reservedKeys) {
		t.Fatalf("README.md table of rejected keys has %d rows, want %d (one for each reserved list)", rows, len(reservedKeys))
	}
}

// TestLoad_KeysWithWrongTypeLoads gives the [keys] table values of the
// wrong type. Only the TUI reads the table, so Load must still work for
// the CLI, sync, and the alarm daemon. ParseKeys, which the TUI calls at
// start, must name the problem.
func TestLoad_KeysWithWrongTypeLoads(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want string
	}{
		{"inline table value", "[keys]\nquit = { key = \"x\" }\n", `keys.quit: the value must be a list of key names, for example ["x"]`},
		{"string value", "[keys]\nquit = \"x\"\n", `keys.quit: the value must be a list of key names, for example ["x"]`},
		{"list of numbers", "[keys]\nquit = [1]\n", `keys.quit: the value must be a list of key names, for example ["x"]`},
		{"keys is not a table", "keys = \"x\"\n", "keys: the value must be a table of actions"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := loadWithConfigFile(t, c.body)
			if err != nil {
				t.Fatalf("Load() error = %v, want nil", err)
			}
			_, err = ParseKeys(cfg.Keys)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("ParseKeys() error = %v, want %q", err, c.want)
			}
		})
	}
}

// The hour_lines action came after the [keys] table (issue #968). A
// table that already binds its default key H to another action must still
// load. The override keeps the key, and hour_lines has no key.
func TestValidateKeys_OverrideTakesTheHourLinesDefault(t *testing.T) {
	for _, override := range [][]string{{"H"}, {"shift+h"}, {"shift+H"}} {
		keys := map[string][]string{"help": override}
		if err := ValidateKeys(keys); err != nil {
			t.Fatalf("help=%v: ValidateKeys() = %v, want no error", override, err)
		}
		resolved := ResolveKeys(keys)
		if got := resolved["hour_lines"]; len(got) != 0 {
			t.Errorf("help=%v: hour_lines = %v, want no key", override, got)
		}
		if got := strings.Join(resolved["help"], ","); got != strings.Join(override, ",") {
			t.Errorf("help=%v: help = %q", override, got)
		}
	}

	// A default of an older action still refuses a clash.
	if err := ValidateKeys(map[string][]string{"quit": {"m"}}); err == nil {
		t.Error("quit=m: ValidateKeys() = nil, want the clash with month_view")
	}
}

// The year_view action came after the [keys] table too (issue #942). A
// table that binds y to another action still loads.
func TestValidateKeys_OverrideTakesTheYearViewDefault(t *testing.T) {
	keys := map[string][]string{"week_view": {"y"}}
	if err := ValidateKeys(keys); err != nil {
		t.Fatalf("ValidateKeys() = %v, want no error", err)
	}
	if got := ResolveKeys(keys)["year_view"]; len(got) != 0 {
		t.Errorf("year_view = %v, want no key", got)
	}
	if got := ResolveKeys(nil)["year_view"]; len(got) != 1 || got[0] != "y" {
		t.Errorf("default year_view = %v, want y", got)
	}
}
