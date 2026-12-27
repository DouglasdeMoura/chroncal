package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/config"
)

func configCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Read and write TUI view preferences",
		Long: `Read and write TUI view preferences.

The TUI toggles sidebar, week numbers, week start, view mode, weekends,
and declined events. This command mirrors each toggle for scripts.
The values persist in the same state file the TUI writes.
`,
		Example: `  chroncal config get week-start
  chroncal config set sidebar off
  chroncal config set week-start monday
  chroncal config set weekends off
  chroncal config list`,
		Args: rejectUnknownSubcommand,
		RunE: groupRunE,
	}
	cmd.AddCommand(configListCmd(), configGetCmd(), configSetCmd())
	return cmd
}

func configListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List view preferences",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := config.LoadUIState()
			if outputFmt != "text" {
				return printOutput(cmd.OutOrStdout(), map[string]string{
					"sidebar":         boolString(s.ShowSidebar),
					"week-numbers":    boolString(s.ShowWeekNumbers),
					"week-start":      weekStartString(s.WeekStart),
					"view-mode":       viewModeString(s.ViewMode),
					"weekends":        boolString(s.ShowWeekends),
					"declined-events": boolString(s.ShowDeclinedEvents),
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "sidebar\t%s\n", boolString(s.ShowSidebar))
			fmt.Fprintf(cmd.OutOrStdout(), "week-numbers\t%s\n", boolString(s.ShowWeekNumbers))
			fmt.Fprintf(cmd.OutOrStdout(), "week-start\t%s\n", weekStartString(s.WeekStart))
			fmt.Fprintf(cmd.OutOrStdout(), "view-mode\t%s\n", viewModeString(s.ViewMode))
			fmt.Fprintf(cmd.OutOrStdout(), "weekends\t%s\n", boolString(s.ShowWeekends))
			fmt.Fprintf(cmd.OutOrStdout(), "declined-events\t%s\n", boolString(s.ShowDeclinedEvents))
			return nil
		},
	}
}

func configGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "get <key>",
		Short:   "Read one view preference",
		Long:    `Read one view preference. Keys are sidebar, week-numbers, week-start, view-mode, weekends, declined-events.`,
		Example: `  chroncal config get week-start`,
		Args:    exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			key := strings.ToLower(strings.TrimSpace(args[0]))
			s := config.LoadUIState()
			var val string
			switch key {
			case "sidebar":
				val = boolString(s.ShowSidebar)
			case "week-numbers", "week_numbers", "weeknumbers":
				val = boolString(s.ShowWeekNumbers)
			case "week-start", "week_start", "weekstart":
				val = weekStartString(s.WeekStart)
			case "view-mode", "view_mode", "viewmode":
				val = viewModeString(s.ViewMode)
			case "weekends", "weekend":
				val = boolString(s.ShowWeekends)
			case "declined-events", "declined_events", "declined", "declinedevents":
				val = boolString(s.ShowDeclinedEvents)
			default:
				return errInvalidInputf("invalid key %q (must be sidebar, week-numbers, week-start, view-mode, weekends, or declined-events)", key)
			}
			if outputFmt != "text" {
				return printOutput(cmd.OutOrStdout(), map[string]string{key: val})
			}
			fmt.Fprintln(cmd.OutOrStdout(), val)
			return nil
		},
	}
}

func configSetCmd() *cobra.Command {
	var key, value string
	cmd := &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Write one view preference",
		Long: `Write one view preference. Keys are sidebar, week-numbers, week-start, view-mode, weekends, declined-events.
Boolean values are on, off, true, or false. Week start is sunday or monday.
View mode is month, week, day, agenda, or year.

Close the TUI first. An open TUI saves its own values over this change.`,
		Example: `  chroncal config set sidebar off
  chroncal config set week-start monday
  chroncal config set weekends off
  chroncal config set --key view-mode --value agenda`,
		Args: func(cmd *cobra.Command, args []string) error {
			switch {
			case len(args) == 2 && !cmd.Flags().Changed("key") && !cmd.Flags().Changed("value"):
				return nil
			case len(args) == 0 && cmd.Flags().Changed("key") && cmd.Flags().Changed("value"):
				return nil
			}
			return errInvalidInputf("give a key and a value: chroncal config set <key> <value>")
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 {
				key, value = args[0], args[1]
			}
			s, err := config.ReadUIState()
			if err != nil {
				return fmt.Errorf("read state: %w", err)
			}
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.TrimSpace(value)
			switch key {
			case "sidebar":
				b, err := parseBoolPref(value)
				if err != nil {
					return err
				}
				s.ShowSidebar = b
			case "week-numbers", "week_numbers", "weeknumbers":
				b, err := parseBoolPref(value)
				if err != nil {
					return err
				}
				s.ShowWeekNumbers = b
			case "week-start", "week_start", "weekstart":
				lower := strings.ToLower(value)
				if lower != "sunday" && lower != "monday" {
					return errInvalidInputf("invalid value %q for %s (must be sunday or monday)", value, key)
				}
				s.WeekStart = lower
			case "view-mode", "view_mode", "viewmode":
				lower := strings.ToLower(value)
				switch lower {
				case "month", "week", "day", "agenda", "year":
					s.ViewMode = lower
				default:
					return errInvalidInputf("invalid value %q for %s (must be month, week, day, agenda, or year)", value, key)
				}
			case "weekends", "weekend":
				b, err := parseBoolPref(value)
				if err != nil {
					return err
				}
				s.ShowWeekends = b
			case "declined-events", "declined_events", "declined", "declinedevents":
				b, err := parseBoolPref(value)
				if err != nil {
					return err
				}
				s.ShowDeclinedEvents = b
			default:
				return errInvalidInputf("invalid key %q (must be sidebar, week-numbers, week-start, view-mode, weekends, or declined-events)", key)
			}
			if err := config.SaveUIState(s); err != nil {
				return fmt.Errorf("save state: %w", err)
			}
			if outputFmt != "text" {
				return printOutput(cmd.OutOrStdout(), map[string]string{key: value})
			}
			fmt.Fprintln(cmd.OutOrStdout(), value)
			return nil
		},
	}
	cmd.Flags().StringVar(&key, "key", "", "preference key (sidebar, week-numbers, week-start, view-mode, weekends, declined-events)")
	cmd.Flags().StringVar(&value, "value", "", "value (on/off, sunday/monday, or month/week/day/agenda/year)")
	return cmd
}

func parseBoolPref(value string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "on", "true", "1":
		return true, nil
	case "off", "false", "0":
		return false, nil
	default:
		return false, errInvalidInputf("invalid value %q (must be on, off, true, or false)", value)
	}
}

func boolString(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// weekStartString gives the first day of the week that the TUI uses. An
// empty state value means no TUI choice yet, so the ui.week_start value
// of config.toml applies, then Sunday, as in the TUI start.
func weekStartString(s string) string {
	if w, ok := config.ParseWeekStart(s); ok {
		return config.FormatWeekStart(w)
	}
	if w, ok := config.ParseWeekStart(cfg.UI.WeekStart); ok {
		return config.FormatWeekStart(w)
	}
	return "sunday"
}

func viewModeString(s string) string {
	if s == "" {
		return "month"
	}
	return strings.ToLower(s)
}
