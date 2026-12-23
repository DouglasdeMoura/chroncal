package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/recurrence"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

func eventJumpCmd() *cobra.Command {
	var calendarName string
	cmd := &cobra.Command{
		Use:   "jump <date>",
		Short: "Jump to a date and list its events",
		Long: `Jump to a date and list its events.

This mirrors the TUI palette Go to Date (nav.goto) and chroncal --at.
The date accepts YYYY-MM-DD, RFC3339, or a relative word like today.
`,
		Example: `  chroncal event jump 2026-04-10
  chroncal event jump today
  chroncal event jump 2026-04-10 --calendar Work`,
		Args: exactOneArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()
			now := time.Now()
			day, err := parseJumpTime("date", args[0], now)
			if err != nil {
				return err
			}
			var calID int64
			if calendarName != "" {
				calID, err = resolveCalendarID(ctx, a, calendarName)
				if err != nil {
					return err
				}
			}
			from := startOfDay(day.In(time.Local), time.Local)
			to := dayAfter(from)
			events, err := a.Recurrences.ListFilteredEvents(ctx, recurrence.EventListParams{
				CalendarID: calID,
				From:       from,
				To:         to,
			})
			if err != nil {
				return fmt.Errorf("list events: %w", err)
			}
			if outputFmt != "text" {
				return printOutput(cmd.OutOrStdout(), map[string]any{
					"date":   from.Format("2006-01-02"),
					"events": toJSONEvents(events),
				})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Jump to %s\n", from.Format("2006-01-02"))
			for _, e := range events {
				// A date-only start is a floating date. LocalStart
				// gives local midnight of that date, not the evening
				// before west of UTC.
				shown := e.LocalStart().Format("2006-01-02 15:04")
				if e.AllDay {
					shown = e.LocalStart().Format(time.DateOnly)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%d  %s  %s\n", e.ID, shown, textsafe.Display(e.Title))
			}
			if len(events) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No events.")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&calendarName, "calendar", "", "calendar to search (default: all)")
	return cmd
}
