// Command chroncal is a terminal calendar, todo, and journal manager.
// It supports RFC 5545 (iCalendar) and CalDAV sync. It offers a CLI for
// scripts and an interactive TUI. SQLite stores the data locally.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	accountpkg "github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/alarm"
	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/caldav"
	calendarpkg "github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/config"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/ical"
	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/maintenance"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
	"github.com/douglasdemoura/chroncal/internal/todo"
	"github.com/douglasdemoura/chroncal/internal/tui"
)

// cliError carries a machine-readable code alongside a human message. JSON
// and YAML output can emit `{"error": ..., "code": ...}` for the common
// failure categories. Code is one of: "not_found", "invalid_input",
// "aborted", "error" (default).
type cliError struct {
	Code string
	Msg  string
}

func (e *cliError) Error() string { return e.Msg }

// isInvalidInputSentinel reports a service error that marks itself as a
// request the user must change (model.InputError). printCLIError gives it
// the "invalid_input" code, so every command shares one rule and each
// domain service owns the classification of its own errors.
func isInvalidInputSentinel(err error) bool {
	var input model.InputError
	return errors.As(err, &input) && input.InvalidInput()
}

// notFoundErr wraps sql.ErrNoRows into a user-friendly message tagged with
// code "not_found" so machine consumers can dispatch on it.
func notFoundErr(err error, resource string, id any) error {
	return notFoundErrFor(err, resource, id, false)
}

// notFoundErrFor is notFoundErr for a command that may accept --calendar.
// acceptsCalendar is true only where --calendar names the series of a UID:
// event delete, and event update with --recurrence-id. Else the hint for a
// UID in two calendars names the row ID only, because the command ignores
// --calendar for the choice.
func notFoundErrFor(err error, resource string, id any, acceptsCalendar bool) error {
	if errors.Is(err, sql.ErrNoRows) {
		return &cliError{Code: "not_found", Msg: fmt.Sprintf("%s %v not found", resource, id)}
	}
	if errors.Is(err, event.ErrAmbiguousOverride) {
		return errInvalidInputf("%s %v: %v", resource, id, err)
	}
	if errors.Is(err, event.ErrAmbiguousUID) {
		// Two calendars can hold the same UID (issue #842). A bare UID
		// cannot name one series, so the command needs the row ID or the
		// calendar of the series.
		if acceptsCalendar {
			return errInvalidInputf("%s %v is in more than one calendar; use the ID of the row (for a series, the ID of its master), or pass --calendar NAME", resource, id)
		}
		return errInvalidInputf("%s %v is in more than one calendar; use the ID of the row (for a series, the ID of its master)", resource, id)
	}
	return err
}

// errInvalidInputf is the validation-error counterpart to notFoundErr. It
// produces a *cliError tagged with code "invalid_input". JSON and YAML
// consumers can then dispatch on bad-flag or bad-format failures separately
// from genuine internal errors. Use it for date or duration parse failures,
// empty required values, mutually exclusive flags, and similar cases.
func errInvalidInputf(format string, args ...any) error {
	return &cliError{Code: "invalid_input", Msg: fmt.Sprintf(format, args...)}
}

// errNotFoundf is the printf counterpart to notFoundErr. It produces a
// *cliError tagged with code "not_found". Use it when a command cannot
// find the row that the user named, for example on a restore or a purge.
func errNotFoundf(format string, args ...any) error {
	return &cliError{Code: "not_found", Msg: fmt.Sprintf(format, args...)}
}

// printCLIError writes err to stderr in the format that matches --output.
// Text mode keeps "Error: <msg>". JSON emits a structured payload.
// Aborted errors drop the "Error: " prefix in text mode. They come from
// a deliberate refusal, not a system failure.
//
// When the chain contains a *cliError we surface its Msg directly. The
// function strips fmt.Errorf wrap prefixes that would leak internal call
// sites (for example "get event: event 999 not found") into the user-facing
// message.
func printCLIError(err error) {
	code := "error"
	msg := err.Error()
	var ce *cliError
	if errors.As(err, &ce) {
		code = ce.Code
		msg = ce.Msg
	} else if isInvalidInputSentinel(err) {
		code = "invalid_input"
	}

	if outputFmt == "json" {
		payload := map[string]any{"error": msg, "code": code}
		if perr := printOutput(os.Stderr, payload); perr == nil {
			return
		}
		// Fall through to text if the encoder failed.
	}
	if code == "aborted" {
		fmt.Fprintln(os.Stderr, msg)
		return
	}
	fmt.Fprintf(os.Stderr, "Error: %s\n", msg)
}

var (
	// tuiOwnsTerminal is true once the root command decides to start the
	// TUI. initApp then keeps its warnings off stderr, because a write
	// there would print over the display.
	tuiOwnsTerminal bool
	outputFmt       string
	allowPlaintext  bool
	tuiEventRef     string
	tuiRecurrenceID string
	tuiAt           string
	cfg             config.Config
)

// groupRunE is RunE for a parent command with subcommands. Pair it with
// Args: rejectUnknownSubcommand so cobra validates args before RunE runs.
// Then `chroncal alarm tick` (no such subcommand) becomes a clean
// "unknown command" error with exit 1. Cobra does not print help with exit 0.
func groupRunE(cmd *cobra.Command, _ []string) error {
	return cmd.Help()
}

// rejectUnknownSubcommand is the Args validator for parent commands.
// Like cobra.NoArgs but tags the error with code "invalid_input" so
// --output json consumers can dispatch on it.
func rejectUnknownSubcommand(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return errInvalidInputf("unknown command %q for %q", args[0], cmd.CommandPath())
	}
	return nil
}

// atMostOneArg is cobra.MaximumNArgs(1) with the same "invalid_input" tag
// as exactOneArg. "ical import" takes an optional path (issue #809).
func atMostOneArg(cmd *cobra.Command, args []string) error {
	if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
		return &cliError{Code: "invalid_input", Msg: err.Error()}
	}
	return nil
}

// exactOneArg is cobra.ExactArgs(1) but re-tags the error as "invalid_input".
// Then --output json consumers see a uniform code field for arg-count
// failures instead of the catch-all "error". atMostOneArg is the variant
// for an optional argument.
func exactOneArg(cmd *cobra.Command, args []string) error {
	if err := cobra.ExactArgs(1)(cmd, args); err != nil {
		return &cliError{Code: "invalid_input", Msg: err.Error()}
	}
	return nil
}

// mutuallyExclusive enforces that at most one of the named flags is set.
// On conflict it returns a *cliError tagged "invalid_input". We use this
// instead of cobra.MarkFlagsMutuallyExclusive so the error lands in the
// same taxonomy as every other validation error.
func mutuallyExclusive(cmd *cobra.Command, flags ...string) {
	prev := cmd.PreRunE
	cmd.PreRunE = func(c *cobra.Command, args []string) error {
		set := make([]string, 0, len(flags))
		for _, name := range flags {
			if c.Flags().Changed(name) {
				set = append(set, "--"+name)
			}
		}
		if len(set) > 1 {
			return errInvalidInputf("%s are mutually exclusive", strings.Join(set, " and "))
		}
		if prev != nil {
			return prev(c, args)
		}
		return nil
	}
}

// registerRecurrenceAliases binds the hidden --rrule, --exdate, and
// --rdate alias flags to the same variables as --recurrence-rule,
// --exception-date-times, and --recurrence-date-times. Every add and
// update command of event, todo, and journal calls it. One call site per
// command then keeps the alias surface identical across the three
// domains.
func registerRecurrenceAliases(cmd *cobra.Command, rrule *string, exdates, rdates *[]string) {
	cmd.Flags().StringVar(rrule, "rrule", "", "alias for --recurrence-rule")
	cmd.Flags().StringArrayVar(exdates, "exdate", nil, "alias for --exception-date-times")
	cmd.Flags().StringArrayVar(rdates, "rdate", nil, "alias for --recurrence-date-times")
	cmd.Flags().MarkHidden("rrule")
	cmd.Flags().MarkHidden("exdate")
	cmd.Flags().MarkHidden("rdate")
}

const (
	groupPlanning    = "planning"
	groupIntegration = "integration"
	groupAutomation  = "automation"
)

var rootCmd = &cobra.Command{
	Use: "chroncal",
	// SilenceUsage stops cobra from emitting the full Examples/Flags block on
	// every RunE error. SilenceErrors hands error print to main() so we can
	// suppress the duplicate message for errAborted. That error already
	// printed its own user-facing line to stderr.
	SilenceUsage:  true,
	SilenceErrors: true,
	// rejectUnknownSubcommand replaces cobra's default legacyArgs so that
	// `chroncal foobar` returns a *cliError tagged "invalid_input" instead
	// of a plain string error. The --output json error shape then stays
	// uniform at the root, as it is on every subcommand group.
	Args:  rejectUnknownSubcommand,
	Short: "Terminal calendar with a TUI, scripting, and sync support",
	Long: `chroncal is a local-first terminal calendar backed by SQLite.

Run chroncal with no arguments to open the interactive TUI. Use subcommands
when you want copy-pasteable, scriptable access from the shell or an LLM.

Helpful conventions:
  Dates use YYYY-MM-DD or a relative word: today, tomorrow, yesterday, a
  weekday name (next occurrence, today counts), "next <weekday>" (first
  occurrence after today), or an offset like +3d, -2w, +1m. The
  --exception-date-times and --recurrence-date-times lists stay strict.
  Times use HH:MM in your local timezone unless a command accepts --timezone.
  Text output renders timestamps in your local timezone; --output json
  emits RFC 3339 UTC (e.g. 2026-04-01T09:00:00Z) so scripts can compare
  them without dealing with offsets.
  Machine-friendly output: --output json.
  Event, todo, and journal commands accept either a numeric ID or a UID.
  Recurring overrides can be targeted with --recurrence-id.`,
	Example: `  # Open the interactive terminal UI
  chroncal

  # Open the TUI on a specific event
  chroncal --event 42
  chroncal --event 42 --at 2026-04-17T14:00:00Z

  # See the next week of events
  chroncal event list --from 2026-04-01 --to 2026-04-07
  chroncal event list --from today --to +7d

  # Create a calendar, then add an event to it
  chroncal calendar create "Work"
  chroncal event add "Team Standup" --calendar Work --date 2026-04-06 --time 09:00 --duration 30m

  # Import an .ics file
  chroncal ical import ./calendar.ics

  # Sync linked CalDAV calendars
  chroncal sync run

  # Get machine-readable output for scripts or LLMs
  chroncal todo list --output json`,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		var err error
		cfg, err = config.Load()
		if err != nil {
			return err
		}
		if cfg.ProductID != "" {
			ical.ProductID = cfg.ProductID
		}
		applyCalDAVHTTPTimeout(cfg.Sync.HTTPTimeout)
		// The TUI replaces this reporter before it takes over the terminal.
		caldav.SetTokenSaveReporter(func(e caldav.TokenSaveEvent) {
			fprintTokenSave(os.Stderr, e)
		})
		switch outputFmt {
		case "text", "json":
			return nil
		default:
			return errInvalidInputf("invalid output format %q (must be text or json)", outputFmt)
		}
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		tuiOwnsTerminal = true
		a, err := initApp()
		if err != nil {
			return err
		}
		defer a.Close()

		// Start the soft-delete purge loop for long-running TUI sessions.
		// config.Load already resolved the default. PurgeDays=0 (or negative)
		// means the user disabled purge, so leave it off. Otherwise run once
		// up front, then every 24h. Detached goroutine. ctx is bound to process
		// lifetime via the signal handler in the TUI loop below.
		if purgeDays := cfg.SoftDelete.PurgeDays; purgeDays > 0 {
			purger := maintenance.NewPurger(a.Trash, a.Queries, purgeDays, config.SharedStateDirLogger())
			go purger.RunDaily(context.Background())
		}

		var openEvent event.Event
		if tuiEventRef != "" || tuiRecurrenceID != "" || tuiAt != "" {
			var openErr error
			openEvent, openErr = resolveTUIOpenEvent(context.Background(), a, tuiEventRef, tuiRecurrenceID, tuiAt)
			if openErr != nil {
				return openErr
			}
		}

		weekStart := time.Sunday
		if w, ok := config.ParseWeekStart(cfg.UI.WeekStart); ok {
			weekStart = w
		}
		return tui.Run(a, cfg.UI.Theme, tui.RunOptions{Event: openEvent, WeekStart: weekStart, SyncConflictStrategy: cfg.Sync.ConflictStrategy, SkipQuitConfirm: !cfg.UI.ConfirmQuit, Keys: cfg.Keys})
	},
}

// applyCalDAVHTTPTimeout sets the CalDAV request timeout from the config
// key sync.http_timeout. An empty value keeps the built-in default. The
// value is a Go duration string, for example "5m".
//
// A malformed or non-positive value gives a warning, and the program keeps
// the built-in default. It does not give an error. This key affects the
// CalDAV requests only, and this function runs for every command. An error
// here would stop a local command such as `chroncal event list`, which never
// opens a network connection.
func applyCalDAVHTTPTimeout(raw string) {
	if raw == "" {
		return
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		warnBadHTTPTimeout(raw, err.Error())
		return
	}
	if d <= 0 {
		warnBadHTTPTimeout(raw, "the timeout must be positive")
		return
	}
	caldav.SetHTTPTimeout(d)
}

// fprintTokenSave tells the user that the credential store did not save a
// refreshed sign-in, or that a later attempt saved it. The command itself
// continues with the new token.
func fprintTokenSave(w io.Writer, e caldav.TokenSaveEvent) {
	who := fmt.Sprintf("account %d", e.AccountID)
	if e.Username != "" {
		who = textsafe.Display(e.Username)
	}
	if e.Err == nil {
		fmt.Fprintf(w, "note: the sign-in for %s is saved now\n", who)
		return
	}
	next := "Fix the cause. The next sync tries again."
	if e.Rotated {
		// The server replaced the refresh token, so the saved sign-in can
		// stop working when this process ends.
		next = fmt.Sprintf("Fix the cause. If the next sync fails, run \"chroncal account reauth %d\" to sign in again.", e.AccountID)
	}
	fmt.Fprintf(w, "warning: chroncal could not save the sign-in for %s: %v. %s\n", who, e.Err, next)
}

// warnBadHTTPTimeout reports an unusable sync.http_timeout value. The
// program continues with the built-in default.
func warnBadHTTPTimeout(raw, reason string) {
	fmt.Fprintf(os.Stderr,
		"chroncal: warning: invalid sync.http_timeout %q (%s); chroncal uses the default of %s\n",
		raw, reason, caldav.HTTPTimeout())
}

func initApp() (*app.App, error) {
	// Precedence: CHRONCAL_DB env > config.toml > default
	path := cfg.DB
	if path == "" {
		var err error
		path, err = app.DefaultDBPath()
		if err != nil {
			return nil, fmt.Errorf("default db path: %w", err)
		}
	}
	a, err := app.New(path)
	if err != nil {
		return nil, err
	}
	// Permit the plaintext credential-store fallback only on explicit
	// opt-in, via config or the --allow-plaintext flag. Either one suffices.
	a.AllowPlaintext = cfg.Security.AllowPlaintext || allowPlaintext
	// Install the default-alarm preferences (issue #815). config.Load
	// validated each spec, so this parse cannot fail; the error path keeps
	// the alarm service total for a direct App construction.
	triggers := make([]model.DefaultAlarm, 0, len(cfg.Alarms.Default))
	for _, spec := range cfg.Alarms.Default {
		da, err := model.ParseDefaultAlarmSpec(spec)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("alarms.default: %w", err)
		}
		triggers = append(triggers, da)
	}
	a.Alarms.SetDefaultConfig(alarm.DefaultAlarmConfig{
		Triggers:   triggers,
		SkipAllDay: cfg.Alarms.SkipAllDay,
	})
	// Apply the [[calendars]] entries (issue #809). config.Load validated
	// each entry and resolved each path. The apply is idempotent, so it
	// runs on every launch and keeps the database in step with the file.
	if len(cfg.Calendars) > 0 {
		declared := make([]calendarpkg.Declared, 0, len(cfg.Calendars))
		for _, c := range cfg.Calendars {
			declared = append(declared, calendarpkg.Declared{
				Name:        c.Name,
				Color:       c.Color,
				Description: c.Description,
				Path:        c.Path,
			})
		}
		warnings, err := a.Calendars.Apply(context.Background(), declared)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("apply [[calendars]] from config: %w", err)
		}
		// A conflict in one entry is a warning, not a stop: a stop would
		// also block the commands that resolve the conflict. The warning
		// goes to the state-dir log always, and to stderr for a CLI
		// command. The TUI owns the terminal, so it must not print.
		for _, w := range warnings {
			config.SharedStateDirLogger().Warn("config [[calendars]]", "warning", w)
			if !tuiOwnsTerminal {
				fmt.Fprintf(os.Stderr, "chroncal: warning: [[calendars]]: %s\n", safeText(w))
			}
		}
	}
	// Apply the [[accounts]] entries. They declare CalDAV accounts, their
	// calendars, and the source of their credential (a file path, never a
	// secret). The apply is idempotent, so it runs on every launch and keeps
	// the database and the credential source in step with the file.
	if len(cfg.Accounts) > 0 {
		declared := make([]accountpkg.DeclaredAccount, 0, len(cfg.Accounts))
		for _, acct := range cfg.Accounts {
			cals := make([]accountpkg.DeclaredAccountCalendar, 0, len(acct.Calendars))
			for _, c := range acct.Calendars {
				cals = append(cals, accountpkg.DeclaredAccountCalendar{
					Name:        c.Name,
					URL:         c.URL,
					Color:       c.Color,
					Description: c.Description,
				})
			}
			declared = append(declared, accountpkg.DeclaredAccount{
				Name:            acct.Name,
				ServerURL:       acct.Server,
				Username:        acct.Username,
				AuthType:        acct.Auth,
				AllowInsecure:   acct.AllowInsecure,
				PasswordFile:    acct.PasswordFile,
				BearerTokenFile: acct.BearerTokenFile,
				Calendars:       cals,
			})
		}
		credStore, err := newCalendarCredentialStore(a.CredentialNamespace, a.PreviousCredentialNamespaces, a.MigrateLegacyCredentials, a.AllowPlaintext)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("open credential store for [[accounts]]: %w", err)
		}
		warnings, err := a.Accounts.Apply(context.Background(), declared, credStore)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("apply [[accounts]] from config: %w", err)
		}
		for _, w := range warnings {
			config.SharedStateDirLogger().Warn("config [[accounts]]", "warning", w)
			if !tuiOwnsTerminal {
				fmt.Fprintf(os.Stderr, "chroncal: warning: [[accounts]]: %s\n", safeText(w))
			}
		}
	}
	return a, nil
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&outputFmt, "output", "o", "text", "output format (text, json)")
	rootCmd.PersistentFlags().BoolVar(&allowPlaintext, "allow-plaintext", false, "permit storing credentials in plaintext when no OS keyring is available")
	rootCmd.Flags().StringVar(&tuiEventRef, "event", "", "open the TUI on this event (ID or UID)")
	rootCmd.Flags().StringVar(&tuiRecurrenceID, "recurrence-id", "", "open a recurrence override (use with a series UID)")
	rootCmd.Flags().StringVar(&tuiAt, "at", "", "open a generated occurrence at this time (RFC 3339, YYYY-MM-DD, or a relative date like tomorrow)")

	rootCmd.AddGroup(
		&cobra.Group{ID: groupPlanning, Title: "Planning and Scheduling"},
		&cobra.Group{ID: groupIntegration, Title: "Import, Sync, and Remote"},
		&cobra.Group{ID: groupAutomation, Title: "Alarms and Background Services"},
	)

	planningCommands := []*cobra.Command{eventCmd(), calendarCmd(), todoCmd(), journalCmd(), freebusyCmd(), shareCmd(), trashCmd(), configCmd()}
	for _, cmd := range planningCommands {
		cmd.GroupID = groupPlanning
		rootCmd.AddCommand(cmd)
	}

	integrationCommands := []*cobra.Command{accountCmd(), icalCmd(), syncCmd()}
	for _, cmd := range integrationCommands {
		cmd.GroupID = groupIntegration
		rootCmd.AddCommand(cmd)
	}

	automationCommands := []*cobra.Command{alarmCmd(), serviceCmd()}
	for _, cmd := range automationCommands {
		cmd.GroupID = groupAutomation
		rootCmd.AddCommand(cmd)
	}
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		printCLIError(err)
		os.Exit(1)
	}
}

// resolveRef looks up a resource by numeric ID, string UID, or UID +
// recurrence-id, using the three lookup functions for the resource kind. It
// is the shared body behind resolveEvent / resolveTodo / resolveJournal.
func resolveRef[T any](
	ctx context.Context,
	ref, recurrenceID, kind string,
	getByID func(context.Context, int64) (T, error),
	getByUID func(context.Context, string) (T, error),
	getByUIDAndRecurrenceID func(context.Context, string, string) (T, error),
	acceptsCalendar bool,
) (T, error) {
	var v T
	var err error
	if id, parseErr := strconv.ParseInt(ref, 10, 64); parseErr == nil {
		// A numeric ref addresses a single row by its unique ID. A
		// recurrence-id can only narrow a UID to one instance. A pair of
		// recurrence-id and ID is contradictory. If the command honors the ID,
		// it drops the recurrence-id. For delete or update, that acts on the
		// master while the prompt claims to touch one occurrence. Reject.
		// Do not guess. To target an override by recurrence-id, pass the series UID. See #114.
		if recurrenceID != "" {
			return v, errInvalidInputf("--recurrence-id cannot be combined with a numeric %s ID %q; use the series UID to address an override instance", kind, ref)
		}
		v, err = getByID(ctx, id)
	} else if recurrenceID != "" {
		v, err = getByUIDAndRecurrenceID(ctx, ref, recurrenceID)
	} else {
		v, err = getByUID(ctx, ref)
	}
	if err != nil {
		return v, notFoundErrFor(err, kind, ref, acceptsCalendar)
	}
	return v, nil
}

// resolveEvent looks up an event by numeric ID, string UID, or UID + recurrence-id.
func resolveEvent(ctx context.Context, a *app.App, ref, recurrenceID string) (event.Event, error) {
	return resolveEventFor(ctx, a, ref, recurrenceID, false)
}

// resolveEventFor is resolveEvent for a command that may accept --calendar
// (see notFoundErrFor).
func resolveEventFor(ctx context.Context, a *app.App, ref, recurrenceID string, acceptsCalendar bool) (event.Event, error) {
	return resolveRef(ctx, ref, recurrenceID, "event",
		a.Events.Get, a.Events.GetByUID, a.Events.GetByUIDAndRecurrenceID, acceptsCalendar)
}

// resolveTodo looks up a todo by numeric ID, string UID, or UID + recurrence-id.
func resolveTodo(ctx context.Context, a *app.App, ref, recurrenceID string) (todo.Todo, error) {
	return resolveRef(ctx, ref, recurrenceID, "todo",
		a.Todos.Get, a.Todos.GetByUID, a.Todos.GetByUIDAndRecurrenceID, false)
}

func resolveCalendarID(ctx context.Context, a *app.App, name string) (int64, error) {
	cal, err := resolveCalendar(ctx, a, name)
	if err != nil {
		return 0, err
	}
	return cal.ID, nil
}

// resolveCalendar returns the calendar that a --calendar value names. An
// empty value gives the default calendar. See resolveCalendarID for the
// ID-only form.
func resolveCalendar(ctx context.Context, a *app.App, name string) (calendarpkg.Calendar, error) {
	if name == "" {
		// No calendar specified: use the database default. Fall back to
		// the first calendar if the default row was deleted out of band.
		// Never pick "no calendar" in silence. Every write needs a parent
		// calendar.
		def, err := a.Calendars.GetDefault(ctx)
		if err == nil {
			return def, nil
		}
		cals, listErr := a.Calendars.List(ctx)
		if listErr != nil {
			return calendarpkg.Calendar{}, fmt.Errorf("list calendars: %w", listErr)
		}
		if len(cals) == 0 {
			return calendarpkg.Calendar{}, fmt.Errorf("no calendars exist")
		}
		return cals[0], nil
	}
	cals, err := a.Calendars.List(ctx)
	if err != nil {
		return calendarpkg.Calendar{}, fmt.Errorf("list calendars: %w", err)
	}
	return findCalendarByRef(cals, name)
}

// resolveJournal looks up a journal by numeric ID, string UID, or UID + recurrence-id.
func resolveJournal(ctx context.Context, a *app.App, ref, recurrenceID string) (journal.Journal, error) {
	return resolveRef(ctx, ref, recurrenceID, "journal",
		a.Journals.Get, a.Journals.GetByUID, a.Journals.GetByUIDAndRecurrenceID, false)
}

func parseDateRange(fromStr, toStr string) (time.Time, time.Time, error) {
	return parseDateRangeWithDefaultDays(fromStr, toStr, config.DefaultUIEventListDays)
}

func parseEventListDateRange(fromStr, toStr string) (time.Time, time.Time, error) {
	if toStr == "" {
		if err := config.ValidateEventListDays(cfg.UI.EventListDays); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	return parseDateRangeWithDefaultDays(fromStr, toStr, cfg.UI.EventListDays)
}

func parseDateRangeWithDefaultDays(fromStr, toStr string, defaultDays int) (time.Time, time.Time, error) {
	now := time.Now()
	from := startOfDay(now.In(time.Local), time.Local)

	if fromStr != "" {
		var err error
		from, err = parseCLIDate("from", fromStr, now, time.Local)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	// Default the window end after `from` (not after today). Then a `--from`
	// far in the future without `--to` still yields a forward range.
	year, month, day := from.Date()
	to := startOfDay(time.Date(year, month, day+defaultDays, 0, 0, 0, 0, time.UTC), time.Local)
	if toStr != "" {
		var err error
		to, err = parseCLIDate("to", toStr, now, time.Local)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		to = dayAfter(to) // half-open: include the entire end day
	}
	// An inverted window (--to before --from) silently matched nothing.
	// Reject it so a typo gives an error instead of an empty result.
	if !to.After(from) {
		return time.Time{}, time.Time{}, errInvalidInputf("--to must be after --from")
	}
	return from, to, nil
}

// parseExportDateBounds parses the optional --from/--to flags for export
// commands. It treats each bound independently. An omitted bound returns a
// zero time.Time (open/unbounded). Then only --from or only --to is honoured
// without a silent derived end from today or from+30 days.
//
// This corrects issue #358. The export command shared parseDateRange, which
// is for the "today..+30d" list default. That path clipped the window when
// exactly one flag was given.
func parseExportDateBounds(fromStr, toStr string) (time.Time, time.Time, error) {
	now := time.Now()
	var from, to time.Time
	if fromStr != "" {
		var err error
		from, err = parseCLIDate("from", fromStr, now, time.Local)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if toStr != "" {
		var err error
		to, err = parseCLIDate("to", toStr, now, time.Local)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
		to = dayAfter(to) // half-open: include the entire end day
	}
	// Both bounds set: an inverted window silently matched nothing.
	// One bound alone stays open, so the check only runs when both exist.
	if !from.IsZero() && !to.IsZero() && !to.After(from) {
		return time.Time{}, time.Time{}, errInvalidInputf("--to must be after --from")
	}
	return from, to, nil
}

// parseListDateRange parses the optional --from/--to window for the
// retrospective `todo list` / `journal list` views. With no flags it returns
// an open (zero) range. Overdue todos and past journal entries then stay
// visible by default (issue #304). Non-recurring rows are listed unfiltered.
// Recurring masters are returned as-is.
//
// When either flag is set it delegates to parseDateRange. That keeps the
// finite forward window those explicit queries expect. Recurrence expansion
// needs that window. A half-open zero bound would expand to nothing (issue #111).
func parseListDateRange(fromStr, toStr string) (time.Time, time.Time, error) {
	if fromStr == "" && toStr == "" {
		return time.Time{}, time.Time{}, nil
	}
	return parseDateRange(fromStr, toStr)
}

// parseCLITime parses an HH:MM flag value with the same clean-error
// contract as parseCLIDate. parseCLIDate lives in clidate.go.
func parseCLITime(flag, value string) (time.Time, error) {
	t, err := time.Parse("15:04", value)
	if err != nil {
		return time.Time{}, errInvalidInputf("--%s: invalid time %q (expected HH:MM)", flag, value)
	}
	return t, nil
}

// parseCLIDuration parses a Go duration string (e.g. 30m, 1h30m) with
// the same clean-error contract as parseCLIDate.
func parseCLIDuration(flag, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, errInvalidInputf("--%s: invalid duration %q (e.g. 30m, 1h30m)", flag, value)
	}
	return d, nil
}

// mustPositiveDuration rejects a zero or negative duration after a
// successful parseCLIDuration call. Pass the flag name without the leading
// dashes and the raw flag value. The error names the flag and repeats the
// value, tagged with code "invalid_input".
func mustPositiveDuration(flag, raw string, d time.Duration) error {
	if d <= 0 {
		return errInvalidInputf("--%s must be positive (e.g. 30m, 1h), got %q", flag, raw)
	}
	return nil
}
