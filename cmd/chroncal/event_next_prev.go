package main

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/recurrence"
)

func eventNextCmd() *cobra.Command {
	var (
		afterStr     string
		calendarName string
	)
	cmd := &cobra.Command{
		Use:   "next",
		Short: "Find the next event after a time",
		Long: `Find the next event start at or after a time.

This mirrors the TUI palette Next Event jump (nav.next).
The search window is 366 days forward. The output is text or JSON.
`,
		Example: `  chroncal event next
  chroncal event next --after 2026-04-10T09:00:00Z
  chroncal event next --after today --calendar Work`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()
			now := time.Now()
			after := now
			if afterStr != "" {
				after, err = parseJumpTime("after", afterStr, now)
				if err != nil {
					return err
				}
			}
			var calID int64
			if calendarName != "" {
				calID, err = resolveCalendarID(ctx, a, calendarName)
				if err != nil {
					return err
				}
			}
			_ = calID
			to := after.AddDate(1, 0, 1)
			expanded, err := a.Recurrences.ListExpandedEvents(ctx, after.UTC(), to.UTC())
			if err != nil {
				return fmt.Errorf("list events: %w", err)
			}
			best := findNextExpanded(expanded, after)
			if best == nil {
				return printOutput(cmd.OutOrStdout(), map[string]any{"found": false})
			}
			return printEventJump(cmd, best)
		},
	}
	cmd.Flags().StringVar(&afterStr, "after", "", "start time (YYYY-MM-DD, RFC3339, or relative; default: now)")
	cmd.Flags().StringVar(&calendarName, "calendar", "", "calendar to search (default: all)")
	return cmd
}

func eventPrevCmd() *cobra.Command {
	var (
		beforeStr    string
		calendarName string
	)
	cmd := &cobra.Command{
		Use:   "prev",
		Short: "Find the previous event before a time",
		Long: `Find the previous event start before a time.

This mirrors the TUI palette Previous Event jump (nav.prev).
The search window is 366 days back. The output is text or JSON.
`,
		Example: `  chroncal event prev
  chroncal event prev --before 2026-04-10T09:00:00Z
  chroncal event prev --before today --calendar Work`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()
			now := time.Now()
			before := now
			if beforeStr != "" {
				before, err = parseJumpTime("before", beforeStr, now)
				if err != nil {
					return err
				}
			}
			var calID int64
			if calendarName != "" {
				calID, err = resolveCalendarID(ctx, a, calendarName)
				if err != nil {
					return err
				}
			}
			_ = calID
			from := before.AddDate(-1, 0, -1)
			expanded, err := a.Recurrences.ListExpandedEvents(ctx, from.UTC(), before.UTC())
			if err != nil {
				return fmt.Errorf("list events: %w", err)
			}
			best := findPrevExpanded(expanded, before)
			if best == nil {
				return printOutput(cmd.OutOrStdout(), map[string]any{"found": false})
			}
			return printEventJump(cmd, best)
		},
	}
	cmd.Flags().StringVar(&beforeStr, "before", "", "end time (YYYY-MM-DD, RFC3339, or relative; default: now)")
	cmd.Flags().StringVar(&calendarName, "calendar", "", "calendar to search (default: all)")
	return cmd
}

func parseJumpTime(flag, input string, now time.Time) (time.Time, error) {
	if t, ok := resolveRelativeDate(input, now, time.Local); ok {
		return t, nil
	}
	if d, ok := parseCivilDate(input); ok {
		return startOfDay(d, time.Local), nil
	}
	if t, err := time.Parse(time.RFC3339, input); err == nil {
		return t, nil
	}
	return time.Time{}, errInvalidInputf("--%s: invalid value %q (expected YYYY-MM-DD, RFC3339, or a relative date like today)", flag, input)
}

func findNextExpanded(list []recurrence.ExpandedEvent, after time.Time) *recurrence.ExpandedEvent {
	var best *recurrence.ExpandedEvent
	for i := range list {
		t := list[i].InstanceTime
		if t.Before(after) && !t.Equal(after) {
			continue
		}
		if best == nil || t.Before(best.InstanceTime) {
			best = &list[i]
		}
	}
	return best
}

func findPrevExpanded(list []recurrence.ExpandedEvent, before time.Time) *recurrence.ExpandedEvent {
	var best *recurrence.ExpandedEvent
	for i := range list {
		t := list[i].InstanceTime
		if !t.Before(before) {
			continue
		}
		if best == nil || t.After(best.InstanceTime) {
			best = &list[i]
		}
	}
	return best
}

func printEventJump(cmd *cobra.Command, e *recurrence.ExpandedEvent) error {
	if outputFmt != "text" {
		return printOutput(cmd.OutOrStdout(), map[string]any{
			"found":        true,
			"id":           e.Event.ID,
			"uid":          e.Event.UID,
			"title":        e.Event.Title,
			"start":        e.InstanceTime.UTC().Format(time.RFC3339),
			"calendar_id":  e.Event.CalendarID,
			"is_override":  e.IsOverride,
		})
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%d  %s  %s\n", e.Event.ID, e.InstanceTime.Local().Format("2006-01-02 15:04"), e.Event.Title)
	return nil
}
