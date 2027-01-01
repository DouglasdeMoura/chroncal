package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeConfigFile(t *testing.T, content string) {
	t.Helper()
	dir := t.TempDir()
	configDir := filepath.Join(dir, "chroncal")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.toml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", dir)
}

func TestLoadDeclaredAccounts(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "password")
	token := filepath.Join(t.TempDir(), "token")
	writeConfigFile(t, `
[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
auth = "basic"
password_file = `+strconv.Quote(secret)+`

[[accounts.calendars]]
name = "Work"
url = "https://cal.example.com/alice/work/"
color = "#0f766e"
description = "Office"

[[accounts]]
name = "radicale"
server = "http://10.0.0.1:5232/"
username = "bob"
auth = "bearer"
allow_insecure = true
bearer_token_file = `+strconv.Quote(token)+`

[[accounts.calendars]]
name = "Calendar"
url = "http://10.0.0.1:5232/bob/calendar/"
`)
	cfg := mustLoad(t)
	if len(cfg.Accounts) != 2 {
		t.Fatalf("len(Accounts) = %d, want 2", len(cfg.Accounts))
	}
	work := cfg.Accounts[0]
	if work.Name != "work" || work.Server != "https://cal.example.com/" || work.Auth != "basic" || work.PasswordFile != secret {
		t.Errorf("work account = %+v", work)
	}
	if len(work.Calendars) != 1 {
		t.Fatalf("len(work.Calendars) = %d, want 1", len(work.Calendars))
	}
	if c := work.Calendars[0]; c.Name != "Work" || c.URL != "https://cal.example.com/alice/work/" || c.Color != "#0F766E" || c.Description != "Office" {
		t.Errorf("work calendar = %+v", c)
	}
	radicale := cfg.Accounts[1]
	if !radicale.AllowInsecure || radicale.BearerTokenFile != token || radicale.Auth != "bearer" {
		t.Errorf("radicale account = %+v", radicale)
	}
}

func TestLoadDeclaredAccountsRejectsInvalid(t *testing.T) {
	cases := map[string]struct {
		config string
		want   string
	}{
		"missing name": {
			config: `[[accounts]]
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
`,
			want: "name is required",
		},
		"duplicate account": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts]]
name = "WORK"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
`,
			want: "duplicate name",
		},
		"basic without source": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
`,
			want: "basic auth needs password_file",
		},
		"relative secret path": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "secrets/password"
`,
			want: "must be absolute",
		},
		"bearer without token file": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
auth = "bearer"
`,
			want: "bearer_token_file",
		},
		"bearer with password file": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
auth = "bearer"
password_file = "/run/secrets/password"
bearer_token_file = "/run/secrets/token"
`,
			want: "only valid with auth",
		},
		"basic with bearer token file": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
bearer_token_file = "/run/secrets/token"
`,
			want: "only valid with auth",
		},
		"oauth2 rejected": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
auth = "oauth2"
`,
			want: "oauth2 is interactive",
		},
		"http without allow_insecure": {
			config: `[[accounts]]
name = "work"
server = "http://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
`,
			want: "allow_insecure",
		},
		"cross-origin collection url": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts.calendars]]
name = "Work"
url = "http://cal.example.com/alice/work/"
`,
			want: "same origin",
		},
		"cross-host collection url": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts.calendars]]
name = "Work"
url = "https://other.example.com/alice/work/"
`,
			want: "same origin",
		},
		"invalid collection url": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts.calendars]]
name = "Work"
url = "/relative/collection/"
`,
			want: "HTTP or HTTPS",
		},
		"duplicate calendar name": {
			config: `[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts.calendars]]
name = "Shared"
url = "https://cal.example.com/a/"
[[accounts.calendars]]
name = "shared"
url = "https://cal.example.com/b/"
`,
			want: "duplicate calendar name",
		},
		"calendar name clashes with declared local calendar": {
			config: `[[calendars]]
name = "Shared"

[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts.calendars]]
name = "shared"
url = "https://cal.example.com/a/"
`,
			want: "duplicate calendar name",
		},
		"calendar name clashes under Unicode case folding": {
			config: `[[calendars]]
name = "Σ"

[[accounts]]
name = "work"
server = "https://cal.example.com/"
username = "alice"
password_file = "/run/secrets/password"
[[accounts.calendars]]
name = "ς"
url = "https://cal.example.com/a/"
`,
			want: "duplicate calendar name",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			writeConfigFile(t, tc.config)
			_, err := Load()
			if err == nil {
				t.Fatalf("Load() returned no error, want one containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}
