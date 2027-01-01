package config

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/douglasdemoura/chroncal/internal/fsutil"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/secretcmd"
	"github.com/spf13/viper"
)

// SMTPConfig holds SMTP connection settings for EMAIL action alarms.
type SMTPConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	// PasswordCommand holds a shell command that prints the SMTP password
	// on its first standard-output line. It keeps the password out of the
	// config file. Password and PasswordCommand are mutually exclusive.
	PasswordCommand string `mapstructure:"password_cmd"`
	From            string `mapstructure:"from"`
	// TLSMode controls how TLS is established for the SMTP connection.
	// Valid values:
	//   ""           – auto-detect: port 465 uses implicit TLS (SMTPS), all
	//                  other ports use STARTTLS via smtp.SendMail.
	//   "implicit"   – always use implicit TLS (tls.Dial before the SMTP
	//                  handshake); required for SMTPS / port 465.
	//   "starttls"   – always use STARTTLS (smtp.SendMail); explicit override
	//                  that disables the port-465 auto-detection.
	//   "none"       – skip implicit TLS; delegates to smtp.SendMail which
	//                  still negotiates STARTTLS when the server offers it.
	TLSMode string `mapstructure:"tls"`
}

type SyncConfig struct {
	Interval         string `mapstructure:"interval"`
	ConflictStrategy string `mapstructure:"conflict_strategy"`
	// HTTPTimeout bounds one CalDAV request, as a Go duration string (for
	// example "5m"). An empty value keeps the built-in default of the caldav
	// package. Raise it for a server that answers a large multiget slowly.
	// Lower it to fail faster against a hung server.
	HTTPTimeout string `mapstructure:"http_timeout"`
}

type SecurityConfig struct {
	AllowUnsafeAlarmAudioAttach    bool `mapstructure:"allow_unsafe_alarm_audio_attach"`
	AllowUnsafeAlarmEmailAttendees bool `mapstructure:"allow_unsafe_alarm_email_attendees"`
	// AllowPlaintext opts in to the plaintext credential-store fallback when
	// no OS keyring is available. Defaults to false: without it, credential
	// writes fail rather than silently persisting secrets in cleartext. The
	// --allow-plaintext flag also enables it.
	AllowPlaintext bool `mapstructure:"allow_plaintext"`
}

// SoftDeleteConfig tunes the soft-delete retention window. Rows soft-deleted
// more than PurgeDays days ago are purged (hard-deleted, children cascaded)
// by the background purge job. Zero disables automatic purge. `chroncal
// event purge-deleted` remains available for manual cleanup.
type SoftDeleteConfig struct {
	PurgeDays int `mapstructure:"purge_days"`
}

// UIConfig holds hand-editable TUI appearance preferences. Distinct from
// UIState (state.go), which tracks machine-written session state.
type UIConfig struct {
	// Theme is the name of a built-in theme under internal/tui/themes/
	// (e.g. "default", "system"). Empty falls back to the default.
	Theme string `mapstructure:"theme"`
	// WeekStart is the first day of the week in the TUI month view, week
	// view, and mini-calendar. Valid values: "sunday" (default), "monday".
	WeekStart string `mapstructure:"week_start"`
	// ListFormat controls the default text format for list and search commands.
	// Valid values are "detail" and "compact", in any case.
	ListFormat string `mapstructure:"list_format"`
	// EventListDays sets the default forward window for event list.
	EventListDays int `mapstructure:"event_list_days"`
	// ConfirmQuit controls the "Quit chroncal?" prompt in the TUI. True
	// (default) makes the q and ctrl+c keys open the prompt. False makes
	// both keys quit at once.
	ConfirmQuit bool `mapstructure:"confirm_quit"`
}

// AlarmsConfig holds the default-alarm preferences (issue #815). The alarm
// engine applies the default triggers at check time to events without
// alarms. The triggers are never written to the event, so a default alarm
// never syncs back to the server. A per-calendar setting
// (calendars.default_alarms, via "chroncal calendar update --default-alarm")
// overrides the global list for one calendar.
type AlarmsConfig struct {
	// Default holds the trigger specs. Each entry is a trigger duration
	// ("-PT30M") or an action-prefixed trigger ("AUDIO:-PT5M"). An empty
	// list disables default alarms globally. Load validates each entry.
	Default []string `mapstructure:"default"`
	// SkipAllDay excludes all-day events from default alarms. All-day
	// events start at midnight, so a "-PT15M" trigger fires the evening
	// before. The default is false.
	SkipAllDay bool `mapstructure:"skip_all_day"`
}

// CalendarConfig is one [[calendars]] entry (issue #809). It declares a
// local calendar, so a tool such as home-manager can write the calendar
// list into config.toml. Name is the key: chroncal creates a calendar with
// that name when none exists. Color, Description, and Path update the
// stored calendar when they have a value. An empty field keeps the stored
// value. The config never deletes a calendar.
type CalendarConfig struct {
	Name        string `mapstructure:"name"`
	Color       string `mapstructure:"color"`
	Description string `mapstructure:"description"`
	// Path is the directory of .ics files that feeds the calendar. A sync
	// tool such as vdirsyncer or pimsync writes one .ics file for each
	// event there. "chroncal ical import" without a path argument imports
	// every calendar that has one. Load resolves a "~" at the start and
	// makes the path absolute.
	Path string `mapstructure:"path"`
}

// AccountCalendarConfig is one [[accounts.calendars]] entry. It declares one
// local calendar linked to a remote CalDAV collection of the account. The
// URL is the collection URL; chroncal does not need to run discovery to link
// it. Color and Description update the stored calendar when they have a
// value; an empty field keeps the stored value.
type AccountCalendarConfig struct {
	Name        string `mapstructure:"name"`
	URL         string `mapstructure:"url"`
	Color       string `mapstructure:"color"`
	Description string `mapstructure:"description"`
}

// AccountConfig is one [[accounts]] entry. It declares a CalDAV account, its
// collection links, and where its credential comes from. The account name is
// the key. The credential source is a file path, never a secret:
// password_file and bearer_token_file name files whose first line is the
// secret, so a tool such as sops-nix can materialize the secret at runtime.
type AccountConfig struct {
	Name          string `mapstructure:"name"`
	Server        string `mapstructure:"server"`
	Username      string `mapstructure:"username"`
	Auth          string `mapstructure:"auth"`
	AllowInsecure bool   `mapstructure:"allow_insecure"`
	// PasswordFile is the path to a file whose first line is the basic-auth
	// password. Declarative accounts keep secrets in files only.
	PasswordFile string `mapstructure:"password_file"`
	// BearerTokenFile is the path to a file whose first line is the bearer
	// access token. Only bearer accounts use it.
	BearerTokenFile string                  `mapstructure:"bearer_token_file"`
	Calendars       []AccountCalendarConfig `mapstructure:"calendars"`
}

type Config struct {
	DB         string           `mapstructure:"db"`
	ProductID  string           `mapstructure:"product_id"`
	SMTP       SMTPConfig       `mapstructure:"smtp"`
	Sync       SyncConfig       `mapstructure:"sync"`
	Security   SecurityConfig   `mapstructure:"security"`
	Alarms     AlarmsConfig     `mapstructure:"alarms"`
	SoftDelete SoftDeleteConfig `mapstructure:"soft_delete"`
	UI         UIConfig         `mapstructure:"ui"`
	// Keys is the raw [keys] table. It maps a TUI action name to the keys
	// that trigger it (issue #797). An entry replaces the default keys of
	// that action. KeyActions lists the action names. Load keeps the raw
	// value, so a value of the wrong type does not stop the CLI, sync, or
	// the alarm daemon. tui.Run reads it with ParseKeys and ValidateKeys.
	Keys any `mapstructure:"keys"`
	// Calendars is the [[calendars]] array. Only the config file sets it.
	// initApp applies it to the database on every launch.
	Calendars []CalendarConfig `mapstructure:"calendars"`
	// Accounts is the [[accounts]] array. Only the config file sets it.
	// initApp applies it to the database on every launch.
	Accounts []AccountConfig `mapstructure:"accounts"`
}

// DefaultSoftDeletePurgeDays is applied by Load when the purge_days key is
// genuinely unset. An explicit purge_days=0 is preserved as 0 (disabled) per
// the SoftDeleteConfig contract.
const DefaultSoftDeletePurgeDays = 30

// DefaultUIListFormat is used when ui.list_format is unset.
const DefaultUIListFormat = ListFormatDetail

// DefaultUIEventListDays is used when ui.event_list_days is unset.
const DefaultUIEventListDays = 30

// DefaultSMTPPort is applied when SMTP.Port is unset. It matches the
// documented default (587, submission with STARTTLS).
const DefaultSMTPPort = 587

// Load reads configuration with precedence: env > config file > defaults.
// The caller is responsible for flag overrides on top.
func Load() (Config, error) {
	v := newViper()

	if dir, err := configDir(); err == nil {
		v.AddConfigPath(filepath.Join(dir, "chroncal"))
	}

	// The config file is optional: a missing file is fine and falls back to
	// env/defaults. A *malformed* file, however, must surface an error rather
	// than be silently treated like an absent one — otherwise a typo anywhere
	// in config.toml would revert db/security/SMTP/etc. to defaults and could
	// open the wrong (default) database without warning.
	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if !errors.As(err, &notFound) {
			return Config{}, fmt.Errorf("read config file: %w", err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse config file: %w", err)
	}
	if cfg.SMTP.Port == 0 {
		cfg.SMTP.Port = DefaultSMTPPort
	}
	// Apply the purge-days default only when the key is genuinely unset.
	// An explicit purge_days=0 means "disable automatic purging" per the
	// documented contract, so it must survive as 0 rather than be rewritten
	// to the default. viper.IsSet distinguishes unset from an explicit 0.
	if !v.IsSet("soft_delete.purge_days") {
		cfg.SoftDelete.PurgeDays = DefaultSoftDeletePurgeDays
	}
	// Load does not validate ui.list_format or ui.event_list_days. A bad
	// display value must not stop the TUI, sync, or the alarm service. The
	// list commands that read these keys validate them (ParseListFormat and
	// ValidateEventListDays).
	if strings.TrimSpace(cfg.UI.ListFormat) == "" {
		cfg.UI.ListFormat = DefaultUIListFormat
	}
	if !v.IsSet("ui.event_list_days") {
		cfg.UI.EventListDays = DefaultUIEventListDays
	}
	// Validate the default-alarm specs at load time. A bad trigger must
	// fail the command with a clear error, not silently disable the user's
	// reminders. Each entry may itself carry a comma-separated list, which
	// is how the CHRONCAL_ALARMS_DEFAULT environment variable expresses
	// several specs in one value.
	expanded := make([]string, 0, len(cfg.Alarms.Default))
	for _, entry := range cfg.Alarms.Default {
		expanded = append(expanded, strings.Split(entry, ",")...)
	}
	cfg.Alarms.Default = nil
	for _, spec := range expanded {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		if _, err := model.ParseDefaultAlarmSpec(spec); err != nil {
			return Config{}, fmt.Errorf("alarms.default: %w", err)
		}
		cfg.Alarms.Default = append(cfg.Alarms.Default, spec)
	}
	if err := cfg.SMTP.Validate(); err != nil {
		return Config{}, err
	}
	if err := validateCalendars(cfg.Calendars); err != nil {
		return Config{}, err
	}
	if err := validateAccounts(cfg.Accounts, cfg.Calendars); err != nil {
		return Config{}, err
	}
	// Load does not validate the [keys] table. Only the TUI reads it, so a
	// bad remap must not stop the CLI, sync, or the alarm daemon. The TUI
	// calls ValidateKeys when it starts (see tui.Run).
	return cfg, nil
}

// validateCalendars checks the [[calendars]] entries and resolves each
// path in place. An entry without a name stops the load, because the name
// is the key that ties the entry to a stored calendar. Two entries with one
// name stop the load, because the second entry would undo the first on
// every launch. A relative path stops the load, because the working
// directory of a launch is not stable.
func validateCalendars(entries []CalendarConfig) error {
	// Names compare with strings.EqualFold, the same fold that the apply
	// and the CLI calendar lookup use. Two entries that fold to one name
	// would both bind to one row and undo each other on every launch.
	for i := range entries {
		e := &entries[i]
		e.Name = strings.TrimSpace(e.Name)
		if e.Name == "" {
			return fmt.Errorf("calendars[%d]: name is required", i)
		}
		for _, earlier := range entries[:i] {
			if strings.EqualFold(earlier.Name, e.Name) {
				return fmt.Errorf("calendars[%d]: duplicate name %q", i, e.Name)
			}
		}
		e.Color = strings.TrimSpace(e.Color)
		if e.Color != "" {
			if err := model.ValidateHexColor(e.Color); err != nil {
				return fmt.Errorf("calendars[%d] (%s): %w", i, e.Name, err)
			}
			e.Color = model.NormalizeHexColor(e.Color)
		}
		e.Description = strings.TrimSpace(e.Description)
		raw := strings.TrimSpace(e.Path)
		if raw == "" {
			e.Path = ""
			continue
		}
		// The rule runs before the resolution, so a relative path gets
		// the rule's message and no working-directory lookup. The "~user"
		// form gets its own message.
		if strings.HasPrefix(raw, "~") && !fsutil.IsAbsOrHome(raw) {
			return fmt.Errorf("calendars[%d] (%s): path %q: %w", i, e.Name, raw, fsutil.ErrOtherUserHome)
		}
		if !fsutil.IsAbsOrHome(raw) {
			return fmt.Errorf("calendars[%d] (%s): path %q must be absolute, or be ~ or start with ~/", i, e.Name, raw)
		}
		resolved, err := fsutil.ExpandHome(raw)
		if err != nil {
			return fmt.Errorf("calendars[%d] (%s): path %q: %w", i, e.Name, raw, err)
		}
		// The import reads a directory and its subdirectories, so two
		// entries on one tree would import the same files. The check
		// compares the spellings and touches no file system: Load runs
		// before every command, and the service checks the resolved trees
		// when a path lands.
		for _, earlier := range entries[:i] {
			if fsutil.SameResolvedTree(earlier.Path, resolved) {
				return fmt.Errorf("calendars[%d] (%s): path %q overlaps the path of %q", i, e.Name, raw, earlier.Name)
			}
		}
		e.Path = resolved
	}
	return nil
}

// validateAccounts checks the [[accounts]] entries and resolves their secret
// file paths in place. An account name is its key, so a missing or duplicate
// name stops the load. A basic account needs exactly one of password_file and
// password_cmd; a bearer account needs bearer_token_file. OAuth2 stays
// interactive because its refresh token needs a writable credential store.
func validateAccounts(entries []AccountConfig, localCalendars []CalendarConfig) error {
	type namedSource struct {
		name   string
		source string
	}
	calendarNames := make([]namedSource, 0, len(localCalendars))
	for _, c := range localCalendars {
		calendarNames = append(calendarNames, namedSource{name: c.Name, source: "calendars"})
	}
	findCalendarName := func(name string) (string, bool) {
		for _, earlier := range calendarNames {
			if strings.EqualFold(earlier.name, name) {
				return earlier.source, true
			}
		}
		return "", false
	}
	for i := range entries {
		e := &entries[i]
		e.Name = strings.TrimSpace(e.Name)
		if e.Name == "" {
			return fmt.Errorf("accounts[%d]: name is required", i)
		}
		if strings.HasPrefix(e.Name, "__calendar_") {
			return fmt.Errorf("accounts[%d]: account name uses reserved prefix \"__calendar_\"", i)
		}
		for _, earlier := range entries[:i] {
			if strings.EqualFold(earlier.Name, e.Name) {
				return fmt.Errorf("accounts[%d]: duplicate name %q", i, e.Name)
			}
		}
		e.Server = strings.TrimSpace(e.Server)
		serverURL, err := validateAccountServerURL(e.Server, e.AllowInsecure)
		if err != nil {
			return fmt.Errorf("accounts[%d] (%s): %w", i, e.Name, err)
		}
		e.Server = serverURL
		e.Username = strings.TrimSpace(e.Username)
		if e.Username == "" {
			return fmt.Errorf("accounts[%d] (%s): username is required", i, e.Name)
		}
		e.Auth = strings.ToLower(strings.TrimSpace(e.Auth))
		if e.Auth == "" {
			e.Auth = "basic"
		}
		e.PasswordFile = strings.TrimSpace(e.PasswordFile)
		e.BearerTokenFile = strings.TrimSpace(e.BearerTokenFile)
		switch e.Auth {
		case "basic":
			if e.PasswordFile == "" {
				return fmt.Errorf("accounts[%d] (%s): basic auth needs password_file", i, e.Name)
			}
			if e.BearerTokenFile != "" {
				return fmt.Errorf("accounts[%d] (%s): bearer_token_file is only valid with auth = \"bearer\"", i, e.Name)
			}
		case "bearer":
			if e.PasswordFile != "" {
				return fmt.Errorf("accounts[%d] (%s): password_file is only valid with auth = \"basic\"", i, e.Name)
			}
			if e.BearerTokenFile == "" {
				return fmt.Errorf("accounts[%d] (%s): bearer auth needs bearer_token_file", i, e.Name)
			}
		case "oauth2":
			return fmt.Errorf("accounts[%d] (%s): oauth2 is interactive and cannot be declared in config.toml; use basic or bearer", i, e.Name)
		default:
			return fmt.Errorf("accounts[%d] (%s): invalid auth type %q", i, e.Name, e.Auth)
		}
		if e.PasswordFile != "" {
			resolved, err := resolveAccountSecretPath("password_file", e.PasswordFile)
			if err != nil {
				return fmt.Errorf("accounts[%d] (%s): %w", i, e.Name, err)
			}
			e.PasswordFile = resolved
		}
		if e.BearerTokenFile != "" {
			resolved, err := resolveAccountSecretPath("bearer_token_file", e.BearerTokenFile)
			if err != nil {
				return fmt.Errorf("accounts[%d] (%s): %w", i, e.Name, err)
			}
			e.BearerTokenFile = resolved
		}
		for j := range e.Calendars {
			c := &e.Calendars[j]
			c.Name = strings.TrimSpace(c.Name)
			if c.Name == "" {
				return fmt.Errorf("accounts[%d] (%s): calendars[%d]: name is required", i, e.Name, j)
			}
			if owner, exists := findCalendarName(c.Name); exists {
				return fmt.Errorf("accounts[%d] (%s): calendars[%d]: duplicate calendar name %q (already declared in %s)", i, e.Name, j, c.Name, owner)
			}
			source := fmt.Sprintf("accounts[%d].calendars", i)
			calendarNames = append(calendarNames, namedSource{name: c.Name, source: source})
			c.URL = strings.TrimSpace(c.URL)
			collectionURL, err := validateAccountCollectionURL(c.URL, serverURL)
			if err != nil {
				return fmt.Errorf("accounts[%d] (%s): calendars[%d] (%s): %w", i, e.Name, j, c.Name, err)
			}
			c.URL = collectionURL
			c.Color = strings.TrimSpace(c.Color)
			if c.Color != "" {
				if err := model.ValidateHexColor(c.Color); err != nil {
					return fmt.Errorf("accounts[%d] (%s): calendars[%d] (%s): %w", i, e.Name, j, c.Name, err)
				}
				c.Color = model.NormalizeHexColor(c.Color)
			}
			c.Description = strings.TrimSpace(c.Description)
		}
	}
	return nil
}

func resolveAccountSecretPath(field, raw string) (string, error) {
	if strings.HasPrefix(raw, "~") && !fsutil.IsAbsOrHome(raw) {
		return "", fmt.Errorf("%s %q: %w", field, raw, fsutil.ErrOtherUserHome)
	}
	if !fsutil.IsAbsOrHome(raw) {
		return "", fmt.Errorf("%s %q must be absolute, or be ~ or start with ~/", field, raw)
	}
	resolved, err := fsutil.ExpandHome(raw)
	if err != nil {
		return "", fmt.Errorf("%s %q: %w", field, raw, err)
	}
	return resolved, nil
}

func validateAccountServerURL(raw string, allowInsecure bool) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse server URL: %w", err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("server URL must include scheme and host")
	}
	if parsed.Scheme != "https" && (!allowInsecure || parsed.Scheme != "http") {
		return "", fmt.Errorf("server URL must use HTTPS; allow_insecure is required for HTTP")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("server URL must not include credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("server URL must not include query or fragment")
	}
	return parsed.String(), nil
}

func validateAccountCollectionURL(raw, serverURL string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse collection URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("collection URL must use HTTP or HTTPS")
	}
	if parsed.Host == "" {
		return "", fmt.Errorf("collection URL must include a host")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("collection URL must not include credentials")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("collection URL must not include query or fragment")
	}
	server, err := url.Parse(serverURL)
	if err != nil {
		return "", fmt.Errorf("parse server URL: %w", err)
	}
	if !strings.EqualFold(server.Scheme, parsed.Scheme) || !strings.EqualFold(server.Host, parsed.Host) {
		return "", fmt.Errorf("collection URL must be on the same origin as the account server")
	}
	return parsed.String(), nil
}

// ErrSMTPPasswordSourceConflict reports a config that sets both an SMTP
// password and an SMTP password command. Two sources hide which secret the
// program sends, so Load rejects the pair.
var ErrSMTPPasswordSourceConflict = errors.New(
	"smtp.password and smtp.password_cmd are mutually exclusive; set only one")

// Validate reports a conflict between the two SMTP password sources.
func (c SMTPConfig) Validate() error {
	if strings.TrimSpace(c.Password) != "" && strings.TrimSpace(c.PasswordCommand) != "" {
		return ErrSMTPPasswordSourceConflict
	}
	return nil
}

// ResolvePassword returns the SMTP password. It runs smtp.password_cmd when
// that key has a value. The caller must not log or print the result.
func (c SMTPConfig) ResolvePassword(ctx context.Context) (string, error) {
	if err := c.Validate(); err != nil {
		return "", err
	}
	command := strings.TrimSpace(c.PasswordCommand)
	if command == "" {
		return c.Password, nil
	}
	secret, err := secretcmd.Run(ctx, command)
	if err != nil {
		return "", fmt.Errorf("resolve smtp.password_cmd: %w", err)
	}
	return secret, nil
}

// newViper creates a pre-configured Viper instance with CHRONCAL_ env prefix
// and bindings for all known config keys.
func newViper() *viper.Viper {
	v := viper.New()
	v.SetConfigName("config")
	v.SetConfigType("toml")
	v.SetEnvPrefix("CHRONCAL")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// Bind env vars so Unmarshal picks them up even without a config file.
	v.BindEnv("db")
	v.BindEnv("product_id")
	v.BindEnv("smtp.host")
	v.BindEnv("smtp.port")
	v.BindEnv("smtp.username")
	v.BindEnv("smtp.password")
	v.BindEnv("smtp.password_cmd")
	v.BindEnv("smtp.from")
	v.BindEnv("smtp.tls")
	// An unset conflict strategy must mean the safe mode: record the
	// conflict and wait for the user. Server-wins is an explicit opt-in.
	v.SetDefault("sync.conflict_strategy", "prompt")
	v.BindEnv("sync.interval")
	v.BindEnv("sync.conflict_strategy")
	v.BindEnv("sync.http_timeout")
	v.BindEnv("security.allow_unsafe_alarm_audio_attach")
	v.BindEnv("security.allow_unsafe_alarm_email_attendees")
	v.BindEnv("security.allow_plaintext")
	v.BindEnv("soft_delete.purge_days")
	v.BindEnv("alarms.default")
	v.BindEnv("alarms.skip_all_day")
	v.BindEnv("ui.theme")
	v.BindEnv("ui.week_start")
	v.BindEnv("ui.list_format")
	v.BindEnv("ui.event_list_days")
	// The quit prompt stays on unless the user turns it off. An explicit
	// false must reach Unmarshal, so the key needs a default and an env
	// binding like the other bool keys.
	v.SetDefault("ui.confirm_quit", true)
	v.BindEnv("ui.confirm_quit")

	return v
}

func configDir() (string, error) {
	return BaseDir("XDG_CONFIG_HOME", runtime.GOOS, ".config")
}
