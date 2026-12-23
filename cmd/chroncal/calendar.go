package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/douglasdemoura/chroncal/internal/app"
	calendarpkg "github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/config"
	"github.com/douglasdemoura/chroncal/internal/fsutil"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

func calendarCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "calendar",
		Aliases: []string{"cal"},
		Short:   "Manage local calendars",
		Long: `Create and organize local calendars.

Calendars can stay local-only, or they can be linked to a remote CalDAV
calendar for sync.`,
		Example: `  chroncal calendar list
  chroncal calendar create "Work"
  chroncal calendar hide Work
  chroncal calendar show Work
  chroncal calendar create "Work" --remote-url https://cal.example.com/dav/calendars/work/ --username alice --auth bearer
  chroncal calendar update Work --remote-url https://cal.example.com/dav/calendars/work/ --username alice --auth bearer`,
		Args: rejectUnknownSubcommand,
		RunE: groupRunE,
	}
	cmd.AddCommand(
		calendarListCmd(),
		calendarGetCmd(),
		calendarCreateCmd(),
		calendarUpdateCmd(),
		calendarDeleteCmd(),
		calendarSetDefaultCmd(),
		calendarHideCmd(),
		calendarShowCmd(),
	)
	return cmd
}

func calendarSetDefaultCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set-default <id|name>",
		Short: "Mark a calendar as the default",
		Long: `Promote a calendar to the default. New events, todos, and journals
without an explicit --calendar use the default.

Exactly one calendar is default at any time.`,
		Example: `  chroncal calendar set-default Work
  chroncal calendar set-default 2`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()

			cals, err := a.Calendars.List(ctx)
			if err != nil {
				return fmt.Errorf("list calendars: %w", err)
			}
			target, err := findCalendarByRef(cals, args[0])
			if err != nil {
				return err
			}

			if target.IsDefault {
				w := cmd.OutOrStdout()
				if outputFmt != "text" {
					item, err := jsonCalendarDecorated(ctx, a, target)
					if err != nil {
						return err
					}
					return printOutput(w, item)
				}
				fmt.Fprintf(w, "Calendar %q is already the default.\n", target.Name)
				return nil
			}

			if err := a.Calendars.SetDefault(ctx, target.ID); err != nil {
				return fmt.Errorf("set default: %w", err)
			}

			updated, err := a.Calendars.Get(ctx, target.ID)
			if err != nil {
				return fmt.Errorf("get calendar: %w", err)
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				item, err := jsonCalendarDecorated(ctx, a, updated)
				if err != nil {
					return err
				}
				return printOutput(w, item)
			}
			fmt.Fprintf(w, "Default calendar set to %q.\n", updated.Name)
			return nil
		},
	}
	return cmd
}

func calendarHideCmd() *cobra.Command {
	return calendarVisibilityCmd("hide", true)
}

func calendarShowCmd() *cobra.Command {
	return calendarVisibilityCmd("show", false)
}

func calendarVisibilityCmd(use string, hide bool) *cobra.Command {
	short := "Show a calendar in the TUI sidebar"
	long := `Show a calendar that was hidden from the TUI sidebar.

Hidden calendars stay in the database. Events still sync. Only the
sidebar (and consumers that honor hidden_calendars) omit them.`
	example := `  chroncal calendar show Work
  chroncal calendar show 2`
	textLine := "Showing calendar %q.\n"
	if hide {
		short = "Hide a calendar from the TUI sidebar"
		long = `Hide a calendar from the TUI sidebar without deleting it.

Events stay in the database and still sync. The bar and TUI treat
hidden calendars as opted out of the sidebar.`
		example = `  chroncal calendar hide Work
  chroncal calendar hide 2`
		textLine = "Hidden calendar %q.\n"
	}
	cmd := &cobra.Command{
		Use:     use + " <id|name>",
		Short:   short,
		Long:    long,
		Example: example,
		Args:    exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()

			cals, err := a.Calendars.List(ctx)
			if err != nil {
				return fmt.Errorf("list calendars: %w", err)
			}
			target, err := findCalendarByRef(cals, args[0])
			if err != nil {
				return err
			}
			if err := setCalendarHidden(target.ID, hide); err != nil {
				return err
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				item, err := jsonCalendarDecorated(ctx, a, target)
				if err != nil {
					return err
				}
				return printOutput(w, item)
			}
			fmt.Fprintf(w, textLine, target.Name)
			return nil
		},
	}
	return cmd
}

func calendarListCmd() *cobra.Command {
	var compact, detail bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all calendars",
		Long:  `Show the local calendars available in your chroncal database.`,
		Example: `  chroncal calendar list
  chroncal calendar list --output json
  chroncal calendar list --compact   # one line per calendar (script-friendly)`,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()

			cals, err := a.Calendars.List(context.Background())
			if err != nil {
				return fmt.Errorf("list calendars: %w", err)
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				items, err := jsonCalendars(context.Background(), a, cals)
				if err != nil {
					return err
				}
				return printOutput(w, items)
			}
			useCompact, err := listCompact(cmd, compact)
			if err != nil {
				return err
			}
			if useCompact {
				if len(cals) == 0 {
					fmt.Fprintln(w, "No calendars found.")
					return nil
				}
				for _, c := range cals {
					fmt.Fprintln(w, formatCompactCalendar(c))
				}
				return nil
			}
			printCalendars(w, cals)
			return nil
		},
	}
	cmd.Flags().BoolVar(&compact, "compact", false, "one line per calendar (NAME  COLOR)")
	cmd.Flags().BoolVar(&detail, "detail", false, "show the detailed text format")
	mutuallyExclusive(cmd, "compact", "detail")
	return cmd
}

// formatCompactCalendar renders one calendar as a single line:
// "Personal  #7C3AED". A "* " prefix marks the default. A glance at
// the list is then enough to see which calendar new events land in. Name is
// padded to a fixed column width so the color column lines up across rows.
func formatCompactCalendar(c calendarpkg.Calendar) string {
	const nameColWidth = 20
	prefix := "  "
	if c.IsDefault {
		prefix = "* "
	}
	return fmt.Sprintf("%s%-*s%s", prefix, nameColWidth, textsafe.Display(c.Name), c.Color)
}

// parseCalendarIDArg parses the <id> argument of "calendar verb". The
// command takes a numeric ID only, so the error of a name says that and
// names the command that lists the IDs.
func parseCalendarIDArg(verb, arg string) (int64, error) {
	id, err := strconv.ParseInt(arg, 10, 64)
	if err != nil {
		return 0, errInvalidInputf("calendar %s takes a numeric calendar ID, not %q; run chroncal calendar list to see the IDs", verb, safeText(arg))
	}
	return id, nil
}

func calendarGetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <id>",
		Short: "Get calendar details by ID",
		Long:  `Show one calendar, including its metadata and sync link details.`,
		Example: `  chroncal calendar get 1
  chroncal calendar get 1 --output json`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()

			id, err := parseCalendarIDArg("get", args[0])
			if err != nil {
				return err
			}

			c, err := a.Calendars.Get(context.Background(), id)
			if err != nil {
				return notFoundErr(err, "calendar", id)
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				item, err := jsonCalendarDecorated(context.Background(), a, c)
				if err != nil {
					return err
				}
				return printOutput(w, item)
			}
			printCalendar(w, c)
			return nil
		},
	}
	return cmd
}

func calendarCreateCmd() *cobra.Command {
	var (
		color           string
		description     string
		email           string
		remoteURL       string
		username        string
		authType        string
		passwordCommand string
		oauthClientID   string
		allowInsecure   bool
		defaultAlarms   []string
		localPath       string
	)
	cmd := &cobra.Command{
		Use:   `create "<name>"`,
		Short: "Create a new calendar",
		Long: `Create a local calendar for events, todos, and journal entries.

The default color is only a presentation hint; it does not affect sync
behavior.

--default-alarm sets the per-calendar default alarms (issue #815). The
flag is repeatable, and each value is a trigger duration ("-PT15M") or an
action-prefixed trigger ("AUDIO:-PT5M"). The special value "none" turns
default alarms off for this calendar. Without the flag, the calendar
inherits the global [alarms] default from config.toml.

--path names a directory of .ics files that feeds the calendar (issue
#809). A sync tool such as vdirsyncer or pimsync writes one .ics file for
each event there. "chroncal ical import" without a path argument then
imports every calendar that has a directory. The [[calendars]] table in
config.toml sets the same fields declaratively.`,
		Example: `  chroncal calendar create "Work"
  chroncal calendar create "Family" --color "#0F766E" --description "Shared family schedule"
  chroncal calendar create "Fastmail" --path ~/calendars/fastmail
  chroncal calendar create "Holidays" --default-alarm none
  chroncal calendar create "Work" --default-alarm -PT15M --default-alarm AUDIO:-PT5M
  chroncal calendar create "Work" --remote-url https://cal.example.com/dav/calendars/work/ --username alice --auth bearer`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(args[0]) == "" {
				return errInvalidInputf("calendar name must not be empty")
			}
			if err := validateCalendarRemoteFlags(remoteURL, username, authType, oauthClientID, allowInsecure, false); err != nil {
				return err
			}
			// Validate the default-alarm specs before the calendar exists, so
			// an invalid spec leaves no half-created calendar behind.
			if cmd.Flags().Changed("default-alarm") {
				if _, err := parseDefaultAlarmFlags(defaultAlarms); err != nil {
					return err
				}
			}
			resolvedPath, err := resolveCalendarPathFlag(localPath)
			if err != nil {
				return err
			}
			if resolvedPath != "" && strings.TrimSpace(remoteURL) != "" {
				return errPathAndRemoteURL()
			}
			if cmd.Flags().Changed("color") {
				if color, err = resolveCalendarColorFlag(color); err != nil {
					return err
				}
			}

			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()

			ctx := context.Background()
			c, err := a.Calendars.CreateWithPath(ctx, args[0], color, description, resolvedPath)
			if err != nil {
				return fmt.Errorf("create calendar: %w", err)
			}

			if email != "" {
				if err := a.Calendars.SetOwnerEmail(ctx, c.ID, email); err != nil {
					return fmt.Errorf("set owner email: %w", err)
				}
			}

			if cmd.Flags().Changed("default-alarm") {
				if err := writeCalendarDefaultAlarms(ctx, a, c.ID, defaultAlarms, true, false); err != nil {
					return err
				}
				c, err = a.Calendars.Get(ctx, c.ID)
				if err != nil {
					return fmt.Errorf("get calendar: %w", err)
				}
			}

			if strings.TrimSpace(remoteURL) != "" {
				if err := connectCalendarRemote(cmd.Context(), a, c, calendarRemoteFlags{
					RemoteURL:       remoteURL,
					Username:        username,
					AuthType:        authType,
					PasswordCommand: passwordCommand,
					OAuthClientID:   oauthClientID,
					AllowInsecure:   allowInsecure,
				}); err != nil {
					return err
				}

				c, err = a.Calendars.Get(ctx, c.ID)
				if err != nil {
					return fmt.Errorf("get calendar: %w", err)
				}
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				item, err := jsonCalendarDecorated(ctx, a, c)
				if err != nil {
					return err
				}
				return printOutput(w, item)
			}
			fmt.Fprintf(w, "Created calendar %d: %s\n", c.ID, c.Name)
			if c.LocalPath != "" {
				fmt.Fprintf(w, "Path: %s\n", safeText(c.LocalPath))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&color, "color", calendarpkg.DefaultColor, "calendar color (hex)")
	cmd.Flags().StringVar(&description, "description", "", "calendar description")
	cmd.Flags().StringVar(&email, "email", "", "owner email address (used for RSVP matching)")
	cmd.Flags().StringVar(&remoteURL, "remote-url", "", "remote CalDAV calendar URL")
	cmd.Flags().StringVar(&username, "username", "", "Username for remote authentication")
	cmd.Flags().StringVar(&authType, "auth", "basic", "Auth type: basic, bearer, oauth2")
	cmd.Flags().StringVar(&passwordCommand, "password-cmd", "", "shell command that prints the basic-auth password on its first line")
	cmd.Flags().StringVar(&oauthClientID, "oauth-client-id", "", "OAuth 2.0 client ID")
	cmd.Flags().BoolVar(&allowInsecure, "allow-insecure", false, "Allow HTTP (non-HTTPS) remote URLs")
	cmd.Flags().StringSliceVar(&defaultAlarms, "default-alarm", nil, "default alarm for this calendar, repeatable (e.g. -PT15M, AUDIO:-PT5M); 'none' turns default alarms off")
	cmd.Flags().StringVar(&localPath, "path", "", "directory of .ics files that feeds this calendar (used by 'ical import' without a path)")
	return cmd
}

// errPathAndRemoteURL is the refusal of --path next to --remote-url, the
// same for create and update.
func errPathAndRemoteURL() error {
	return errInvalidInputf("--path and --remote-url are mutually exclusive: a calendar is local or a server collection")
}

// resolveCalendarColorFlag validates the --color value and returns it in
// the stored form. The create and update commands share it.
func resolveCalendarColorFlag(raw string) (string, error) {
	if err := model.ValidateHexColor(raw); err != nil {
		return "", errInvalidInputf("--color: %v", err)
	}
	return model.NormalizeHexColor(raw), nil
}

// resolveCalendarPathFlag turns the --path value into the stored form: an
// absolute, clean path with "~" resolved. An empty flag stays empty, which
// on update means "remove the directory".
func resolveCalendarPathFlag(raw string) (string, error) {
	resolved, err := fsutil.ExpandHome(raw)
	if err != nil {
		return "", errInvalidInputf("--path: %v", err)
	}
	return resolved, nil
}

func calendarUpdateCmd() *cobra.Command {
	var (
		name               string
		color              string
		description        string
		email              string
		remoteURL          string
		username           string
		authType           string
		passwordCommand    string
		oauthClientID      string
		allowInsecure      bool
		disconnectRemote   bool
		defaultAlarms      []string
		clearDefaultAlarms bool
		muteAlarms         bool
		clearMuteAlarms    bool
		localPath          string
	)
	cmd := &cobra.Command{
		Use:   "update <id|name>",
		Short: "Update an existing calendar",
		Long: `Update a local calendar's name, color, or description.

Only the flags you pass are changed.

--default-alarm sets the per-calendar default alarms (issue #815). The
flag is repeatable, and each value is a trigger duration ("-PT15M") or an
action-prefixed trigger ("AUDIO:-PT5M"). The special value "none" turns
default alarms off for this calendar (useful for a holidays calendar).
--clear-default-alarms removes the per-calendar setting, so the calendar
inherits the global [alarms] default from config.toml again.

--mute-alarms suppresses all alarm notifications for this calendar on this
device. --clear-mute-alarms or --mute-alarms=false turns notifications on
again. The unmute delivers each alarm of the mute quietly: it records the
alarm as fired with no notification, and "alarm list" shows the newest
occurrence of each alarm until you dismiss it. Alarm definitions stay
intact.

--path names a directory of .ics files that feeds the calendar (issue
#809). Pass --path "" to remove the directory.`,
		Example: `  chroncal calendar update 1 --name "Deep Work"
  chroncal calendar update Fastmail --path ~/calendars/fastmail
  chroncal calendar update Work --color "#2563EB" --description "Focus blocks and deadlines"
  chroncal calendar update Work --default-alarm -PT15M --default-alarm AUDIO:-PT5M
  chroncal calendar update Holidays --default-alarm none
  chroncal calendar update Work --clear-default-alarms
  chroncal calendar update Work --mute-alarms
  chroncal calendar update Work --clear-mute-alarms
  chroncal calendar update Work --remote-url https://cal.example.com/dav/calendars/work/ --username alice --auth bearer`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()

			cals, err := a.Calendars.List(ctx)
			if err != nil {
				return fmt.Errorf("list calendars: %w", err)
			}
			existing, err := findCalendarByRef(cals, args[0])
			if err != nil {
				return err
			}

			// Preserve the existing remote auth type when re-pointing
			// --remote-url at an already linked calendar without --auth.
			// Defaulting to "basic" here would prompt for a password and
			// overwrite a stored bearer/OAuth token (issue #430).
			if !disconnectRemote && strings.TrimSpace(remoteURL) != "" &&
				!cmd.Flags().Changed("auth") && existing.AccountID != 0 {
				account, err := a.Queries.GetAccount(ctx, existing.AccountID)
				// A missing account row means the link is orphaned; let
				// Connect recreate it from the flag default rather than
				// failing the update. Any other read error is propagated.
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("get account: %w", err)
				}
				if err == nil {
					authType = account.AuthType
				}
			}

			if err := validateCalendarRemoteFlags(remoteURL, username, authType, oauthClientID, allowInsecure, disconnectRemote); err != nil {
				return err
			}
			// Resolve --path first. Every check below reads the state the
			// command will leave behind, so a refusal costs no write.
			var resolvedPath string
			if cmd.Flags().Changed("path") {
				resolvedPath, err = resolveCalendarPathFlag(localPath)
				if err != nil {
					return err
				}
			}
			if resolvedPath != "" && strings.TrimSpace(remoteURL) != "" {
				return errPathAndRemoteURL()
			}
			if resolvedPath != "" && existing.AccountID != 0 && !disconnectRemote {
				return errInvalidInputf("calendar %q: %v", existing.Name, calendarpkg.ErrRemoteLocalPath)
			}
			// The path lands first when no remote flag is set (see below),
			// and SetLocalPath runs the overlap check itself. The pre-check
			// serves the orders where other writes come before the path.
			remoteFlags := disconnectRemote || strings.TrimSpace(remoteURL) != ""
			pathFirst := cmd.Flags().Changed("path") && (!remoteFlags || resolvedPath == "")
			if !pathFirst {
				if err := a.Calendars.CheckPathFree(ctx, existing.ID, resolvedPath); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("name") {
				if err := a.Calendars.CheckRename(cals, existing.Name, name); err != nil {
					return err
				}
			}
			// The alarm specs parse before any write too, as create does.
			if cmd.Flags().Changed("default-alarm") {
				if _, err := parseDefaultAlarmFlags(defaultAlarms); err != nil {
					return err
				}
			}
			// Refuse a link that the service would refuse before any other
			// field changes, so the command never prompts for a secret or
			// leaves a partial update behind a refusal. The check sees the
			// path as this command leaves it, so --path "" in the same
			// command clears the way for the link.
			if !disconnectRemote && strings.TrimSpace(remoteURL) != "" {
				after := existing
				if cmd.Flags().Changed("path") {
					after.LocalPath = resolvedPath
				}
				if err := a.Calendars.CheckLinkable(after); err != nil {
					return err
				}
			}

			n, co, d := existing.Name, existing.Color, existing.Description
			if cmd.Flags().Changed("name") {
				n = name
			}
			if cmd.Flags().Changed("color") {
				if co, err = resolveCalendarColorFlag(color); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("description") {
				d = description
			}

			// The path lands first when no remote flag is set, so a refused
			// path (a tree that a concurrent write took) costs no other
			// write. With a remote flag the order follows the flag: a
			// cleared path lands before a link, so --path "" next to
			// --remote-url frees the calendar for the link; a new path
			// lands after a disconnect (see below).
			if pathFirst {
				if err := a.Calendars.SetLocalPath(ctx, existing.ID, resolvedPath); err != nil {
					return fmt.Errorf("set calendar path: %w", err)
				}
			}

			c, err := a.Calendars.Update(ctx, existing.ID, n, co, d)
			if err != nil {
				return fmt.Errorf("update calendar: %w", err)
			}

			if cmd.Flags().Changed("email") {
				if err := a.Calendars.SetOwnerEmail(ctx, c.ID, email); err != nil {
					return fmt.Errorf("set owner email: %w", err)
				}
			}

			if cmd.Flags().Changed("default-alarm") || cmd.Flags().Changed("clear-default-alarms") {
				if err := writeCalendarDefaultAlarms(ctx, a, c.ID, defaultAlarms,
					cmd.Flags().Changed("default-alarm"), clearDefaultAlarms); err != nil {
					return err
				}
				c, err = a.Calendars.Get(ctx, existing.ID)
				if err != nil {
					return fmt.Errorf("get calendar: %w", err)
				}
			}

			// An explicit --mute-alarms=false clears the mute, as the user
			// typed. --clear-mute-alarms=false asks for no change.
			if cmd.Flags().Changed("mute-alarms") || clearMuteAlarms {
				muted := muteAlarms // the two flags are mutually exclusive
				if err := a.Alarms.SetCalendarMuted(ctx, c.ID, muted); err != nil {
					return fmt.Errorf("set calendar alarm mute: %w", err)
				}
				c.AlarmsMuted = muted
			}

			if disconnectRemote {
				if err := disconnectCalendarRemote(ctx, a, c); err != nil {
					return err
				}
				c, err = a.Calendars.Get(ctx, existing.ID)
				if err != nil {
					return fmt.Errorf("get calendar: %w", err)
				}
			} else if strings.TrimSpace(remoteURL) != "" {
				if err := connectCalendarRemote(ctx, a, c, calendarRemoteFlags{
					RemoteURL:       remoteURL,
					Username:        username,
					AuthType:        authType,
					PasswordCommand: passwordCommand,
					OAuthClientID:   oauthClientID,
					AllowInsecure:   allowInsecure,
				}); err != nil {
					return err
				}
				c, err = a.Calendars.Get(ctx, existing.ID)
				if err != nil {
					return fmt.Errorf("get calendar: %w", err)
				}
			}

			// A new path lands after a disconnect, so "--disconnect-remote
			// --path DIR" turns a server collection into a directory-fed
			// calendar in one command. The checks above refused a new path
			// next to a link.
			if cmd.Flags().Changed("path") && !pathFirst {
				if err := a.Calendars.SetLocalPath(ctx, c.ID, resolvedPath); err != nil {
					return fmt.Errorf("set calendar path: %w", err)
				}
				c.LocalPath = resolvedPath
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				item, err := jsonCalendarDecorated(ctx, a, c)
				if err != nil {
					return err
				}
				return printOutput(w, item)
			}
			fmt.Fprintf(w, "Updated calendar %d: %s\n", c.ID, c.Name)
			if cmd.Flags().Changed("path") && c.LocalPath != "" {
				fmt.Fprintf(w, "Path: %s\n", safeText(c.LocalPath))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "new name")
	cmd.Flags().StringVar(&color, "color", "", "new color (hex)")
	cmd.Flags().StringVar(&description, "description", "", "new description")
	cmd.Flags().StringVar(&email, "email", "", "owner email address (used for RSVP matching)")
	cmd.Flags().StringVar(&remoteURL, "remote-url", "", "remote CalDAV calendar URL")
	cmd.Flags().StringVar(&username, "username", "", "Username for remote authentication")
	cmd.Flags().StringVar(&authType, "auth", "basic", "Auth type: basic, bearer, oauth2")
	cmd.Flags().StringVar(&passwordCommand, "password-cmd", "", "shell command that prints the basic-auth password on its first line")
	cmd.Flags().StringVar(&oauthClientID, "oauth-client-id", "", "OAuth 2.0 client ID")
	cmd.Flags().BoolVar(&allowInsecure, "allow-insecure", false, "Allow HTTP (non-HTTPS) remote URLs")
	cmd.Flags().BoolVar(&disconnectRemote, "disconnect-remote", false, "Remove the remote CalDAV link from this calendar")
	cmd.Flags().StringSliceVar(&defaultAlarms, "default-alarm", nil, "default alarm for this calendar, repeatable (e.g. -PT15M, AUDIO:-PT5M); 'none' turns default alarms off")
	cmd.Flags().BoolVar(&clearDefaultAlarms, "clear-default-alarms", false, "remove the per-calendar default alarms, so the calendar inherits the global [alarms] default")
	cmd.Flags().BoolVar(&muteAlarms, "mute-alarms", false, "suppress all alarms for this calendar on this device; --mute-alarms=false turns them on again")
	cmd.Flags().BoolVar(&clearMuteAlarms, "clear-mute-alarms", false, "remove the calendar alarm mute and enable notifications again")
	cmd.Flags().StringVar(&localPath, "path", "", "directory of .ics files that feeds this calendar; pass \"\" to remove it")
	mutuallyExclusive(cmd, "default-alarm", "clear-default-alarms")
	mutuallyExclusive(cmd, "mute-alarms", "clear-mute-alarms")
	return cmd
}

// writeCalendarDefaultAlarms stores the per-calendar default-alarm setting
// (issue #815). It does nothing when the caller passed neither flag. The
// inherit flag removes the setting, so the calendar uses the global
// [alarms] default again. An empty spec list writes "", which turns default
// alarms off.
func writeCalendarDefaultAlarms(
	ctx context.Context,
	a *app.App,
	calendarID int64,
	values []string,
	changed, inherit bool,
) error {
	if !changed && !inherit {
		return nil
	}
	var raw *string
	if inherit {
		raw = nil
	} else {
		specs, err := parseDefaultAlarmFlags(values)
		if err != nil {
			return err
		}
		joined := model.FormatDefaultAlarmList(specs)
		raw = &joined
	}
	if err := a.Calendars.SetDefaultAlarms(ctx, calendarID, raw); err != nil {
		return fmt.Errorf("set default alarms: %w", err)
	}
	return nil
}

// parseDefaultAlarmFlags validates the --default-alarm values. Each value is
// a spec ("-PT15M" or "AUDIO:-PT5M"); the single value "none" turns default
// alarms off for the calendar. The result round-trips through
// model.FormatDefaultAlarmList.
func parseDefaultAlarmFlags(values []string) ([]model.DefaultAlarm, error) {
	specs := make([]model.DefaultAlarm, 0, len(values))
	off := false
	for _, value := range values {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if strings.EqualFold(part, "none") {
				off = true
				continue
			}
			spec, err := model.ParseDefaultAlarmSpec(part)
			if err != nil {
				return nil, errInvalidInputf("--default-alarm: %v", err)
			}
			specs = append(specs, spec)
		}
	}
	if off && len(specs) > 0 {
		return nil, errInvalidInputf("--default-alarm: 'none' cannot be combined with alarm specs")
	}
	if off {
		return nil, nil // an empty list writes "" and turns defaults off
	}
	return specs, nil
}

func calendarDeleteCmd() *cobra.Command {
	var promote string
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a calendar",
		Long: `Delete a local calendar by numeric ID.

Use "chroncal calendar list" first if you need to confirm the ID.

If the target is the current default, pass --promote <id|name> to choose
its replacement. With --yes (no --promote), the alphabetically-first
remaining calendar is promoted automatically and the choice is logged
to stderr.`,
		Example: `  chroncal calendar delete 3
  chroncal calendar delete 3 --output json
  chroncal calendar delete 3 --promote Work`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()

			id, err := parseCalendarIDArg("delete", args[0])
			if err != nil {
				return err
			}

			// Load the calendar before prompting so the user sees what's
			// actually at risk (name + event count). Calendar delete
			// cascades through events, todos, and journals, so a generic
			// "Delete calendar 3?" is far too opaque for a one-keystroke
			// destructive confirm.
			cal, getErr := a.Calendars.Get(ctx, id)
			if getErr != nil {
				return notFoundErr(getErr, "calendar", id)
			}
			// A declared calendar is refused before any prompt, so the
			// user never confirms a delete that the service then refuses.
			if a.Calendars.IsDeclared(cal.Name) {
				return fmt.Errorf("calendar %q: %w", cal.Name, calendarpkg.ErrDeclaredCalendar)
			}
			eventCount, err := a.Queries.CountEventsByCalendar(ctx, id)
			if err != nil {
				// The confirm prompt quotes this count. Abort when it is
				// unknown: a prompt that says "0 event(s)" in error would
				// understate a destructive action.
				return fmt.Errorf("count events: %w", err)
			}

			var (
				newDefaultID   int64
				newDefaultName string
			)
			if cal.IsDefault {
				newDefault, err := resolveNewDefault(cmd, a, ctx, cal, promote)
				if err != nil {
					return err
				}
				newDefaultID = newDefault.ID
				newDefaultName = newDefault.Name
			}

			question := fmt.Sprintf("Delete calendar %q? Its %d event(s) and any todos/journals will be removed.",
				safeText(cal.Name), eventCount)
			if newDefaultID != 0 {
				question += fmt.Sprintf(" %q will become the default.", safeText(newDefaultName))
			}
			if err := confirmDestructive(cmd, question); err != nil {
				return err
			}

			if err := deleteCalendarWithCleanup(ctx, a, id, newDefaultID); err != nil {
				return notFoundErr(err, "calendar", id)
			}

			w := cmd.OutOrStdout()
			if outputFmt != "text" {
				out := map[string]any{"deleted": true, "id": id}
				if newDefaultID != 0 {
					out["promoted_default_id"] = newDefaultID
					out["promoted_default_name"] = newDefaultName
				}
				return printOutput(w, out)
			}
			fmt.Fprintf(w, "Deleted calendar %d.\n", id)
			if newDefaultID != 0 {
				fmt.Fprintf(w, "Promoted %q to default.\n", newDefaultName)
			}
			return nil
		},
	}
	addConfirmFlag(cmd)
	cmd.Flags().StringVar(&promote, "promote", "", "calendar (id or name) to promote to default when deleting the current default")
	return cmd
}

// resolveNewDefault picks the calendar that will take over as default after
// a delete of cal. It honors --promote when given. It falls back to an
// interactive prompt on a TTY. With --yes / CHRONCAL_ASSUME_YES it uses
// the alphabetically-first calendar that remains. It writes the choice to
// stderr so scripted callers always see what changed.
func resolveNewDefault(cmd *cobra.Command, a *app.App, ctx context.Context, cal calendarpkg.Calendar, promote string) (calendarpkg.Calendar, error) {
	cals, err := a.Calendars.List(ctx)
	if err != nil {
		return calendarpkg.Calendar{}, fmt.Errorf("list calendars: %w", err)
	}
	candidates := make([]calendarpkg.Calendar, 0, len(cals))
	for _, c := range cals {
		if c.ID != cal.ID {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return calendarpkg.Calendar{}, calendarpkg.ErrLastCalendar
	}

	if promote != "" {
		chosen, err := findCalendarByRef(candidates, promote)
		if err != nil {
			return calendarpkg.Calendar{}, fmt.Errorf("promote: %w", err)
		}
		return chosen, nil
	}

	// Alphabetical preselect — List() already orders by name.
	preselect := candidates[0]

	if assumeYes(cmd) {
		fmt.Fprintf(cmd.ErrOrStderr(), "Promoting %q to default.\n", preselect.Name)
		return preselect, nil
	}

	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return calendarpkg.Calendar{}, &cliError{
			Code: "aborted",
			Msg:  "refusing to auto-promote default from a non-interactive shell; pass --promote <id|name>",
		}
	}

	return promptForNewDefault(cmd, cal, candidates, preselect)
}

func promptForNewDefault(cmd *cobra.Command, cal calendarpkg.Calendar, candidates []calendarpkg.Calendar, preselect calendarpkg.Calendar) (calendarpkg.Calendar, error) {
	fmt.Fprintf(cmd.ErrOrStderr(), "%q is the default calendar. Choose its replacement:\n", cal.Name)
	for _, c := range candidates {
		marker := "  "
		if c.ID == preselect.ID {
			marker = "> "
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "%s%d  %s\n", marker, c.ID, c.Name)
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Enter id or name (default %q): ", preselect.Name)

	r := bufio.NewReader(cmd.InOrStdin())
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return calendarpkg.Calendar{}, fmt.Errorf("read promotion target: %w", err)
	}
	answer := strings.TrimSpace(line)
	if answer == "" {
		return preselect, nil
	}
	chosen, err := findCalendarByRef(candidates, answer)
	if err != nil {
		return calendarpkg.Calendar{}, fmt.Errorf("promote: %w", err)
	}
	return chosen, nil
}

func assumeYes(cmd *cobra.Command) bool {
	if yes, _ := cmd.Flags().GetBool("yes"); yes {
		return true
	}
	return envYes(os.Getenv("CHRONCAL_ASSUME_YES"))
}

func findCalendarByRef(cals []calendarpkg.Calendar, ref string) (calendarpkg.Calendar, error) {
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for _, cal := range cals {
			if cal.ID == id {
				return cal, nil
			}
		}
		return calendarpkg.Calendar{}, &cliError{Code: "not_found", Msg: fmt.Sprintf("calendar %q not found", ref)}
	}

	// calendar.FindByName is the one name rule: an exact match wins, then
	// one match in another case. Apply uses the same rule, so a declared
	// calendar is always addressable by its name.
	cal, ok, err := calendarpkg.FindByName(cals, ref)
	if err != nil {
		return calendarpkg.Calendar{}, errInvalidInputf("calendar name %q is ambiguous; use its numeric ID instead", ref)
	}
	if !ok {
		return calendarpkg.Calendar{}, &cliError{Code: "not_found", Msg: fmt.Sprintf("calendar %q not found", ref)}
	}
	return cal, nil
}

func jsonCalendars(ctx context.Context, a *app.App, cals []calendarpkg.Calendar) ([]jsonCalendar, error) {
	hidden := hiddenCalendarSet()
	names, err := accountDisplayNames(ctx, a)
	if err != nil {
		return nil, err
	}
	items := make([]jsonCalendar, len(cals))
	for i, c := range cals {
		items[i] = decorateJSONCalendar(c, names, hidden)
	}
	return items, nil
}

func jsonCalendarDecorated(ctx context.Context, a *app.App, c calendarpkg.Calendar) (jsonCalendar, error) {
	items, err := jsonCalendars(ctx, a, []calendarpkg.Calendar{c})
	if err != nil {
		return jsonCalendar{}, err
	}
	return items[0], nil
}

func decorateJSONCalendar(c calendarpkg.Calendar, names map[int64]string, hidden map[int64]struct{}) jsonCalendar {
	item := toJSONCalendar(c)
	if c.AccountID != 0 {
		item.AccountName = names[c.AccountID]
	}
	_, item.Hidden = hidden[c.ID]
	return item
}

func hiddenCalendarSet() map[int64]struct{} {
	ids := config.LoadUIState().HiddenCalendars
	out := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func accountDisplayNames(ctx context.Context, a *app.App) (map[int64]string, error) {
	accounts, err := a.Accounts.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	names := make(map[int64]string, len(accounts))
	for _, item := range accounts {
		names[item.ID] = item.DisplayName
	}
	return names, nil
}

func setCalendarHidden(id int64, hide bool) error {
	state, err := config.ReadUIState()
	if err != nil {
		return fmt.Errorf("read state: %w", err)
	}
	next := make([]int64, 0, len(state.HiddenCalendars)+1)
	found := false
	for _, existing := range state.HiddenCalendars {
		if existing == id {
			found = true
			if !hide {
				continue
			}
		}
		next = append(next, existing)
	}
	if hide && !found {
		next = append(next, id)
	}
	slices.Sort(next)
	if len(next) == 0 {
		state.HiddenCalendars = nil
	} else {
		state.HiddenCalendars = next
	}
	return config.SaveUIState(state)
}
