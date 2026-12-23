package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/recurrence"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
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
The search covers one year forward. The output is text or JSON.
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
			// The window starts one day early, so an all-day event of
			// the day of --after is in it west of UTC.
			expanded, err := a.Recurrences.ListExpandedEvents(ctx, after.AddDate(0, 0, -1).UTC(), after.AddDate(1, 0, 1).UTC())
			if err != nil {
				return fmt.Errorf("list events: %w", err)
			}
			return printEventJump(cmd, findNextExpanded(inCalendar(expanded, calID), after))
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
The search covers one year back. The output is text or JSON.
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
			expanded, err := a.Recurrences.ListExpandedEvents(ctx, before.AddDate(-1, 0, -1).UTC(), before.AddDate(0, 0, 1).UTC())
			if err != nil {
				return fmt.Errorf("list events: %w", err)
			}
			return printEventJump(cmd, findPrevExpanded(inCalendar(expanded, calID), before))
		},
	}
	cmd.Flags().StringVar(&beforeStr, "before", "", "end time (YYYY-MM-DD, RFC3339, or relative; default: now)")
	cmd.Flags().StringVar(&calendarName, "calendar", "", "calendar to search (default: all)")
	return cmd
}

func parseJumpTime(flag, input string, now time.Time) (time.Time, error) {
	// "now" is the current time. resolveRelativeDate gives the start of
	// the day for it, as for "today".
	if strings.EqualFold(strings.TrimSpace(input), "now") {
		return now, nil
	}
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

// inCalendar keeps the instances of one calendar. A calID of 0 keeps all.
func inCalendar(list []recurrence.ExpandedEvent, calID int64) []recurrence.ExpandedEvent {
	if calID == 0 {
		return list
	}
	kept := make([]recurrence.ExpandedEvent, 0, len(list))
	for _, e := range list {
		if e.CalendarID == calID {
			kept = append(kept, e)
		}
	}
	return kept
}

// findNextExpanded returns the instance with the first local start at or
// after the time. A date-only instance starts at local midnight of its date.
func findNextExpanded(list []recurrence.ExpandedEvent, after time.Time) *recurrence.ExpandedEvent {
	var best *recurrence.ExpandedEvent
	for i := range list {
		t := list[i].LocalInstanceTime()
		if t.Before(after) {
			continue
		}
		if best == nil || t.Before(best.LocalInstanceTime()) {
			best = &list[i]
		}
	}
	return best
}

// findPrevExpanded returns the instance with the last local start before
// the time.
func findPrevExpanded(list []recurrence.ExpandedEvent, before time.Time) *recurrence.ExpandedEvent {
	var best *recurrence.ExpandedEvent
	for i := range list {
		t := list[i].LocalInstanceTime()
		if !t.Before(before) {
			continue
		}
		if best == nil || t.After(best.LocalInstanceTime()) {
			best = &list[i]
		}
	}
	return best
}

func printEventJump(cmd *cobra.Command, e *recurrence.ExpandedEvent) error {
	w := cmd.OutOrStdout()
	if e == nil {
		if outputFmt != "text" {
			return printOutput(w, map[string]any{"found": false})
		}
		_, err := fmt.Fprintln(w, "No event found.")
		return err
	}
	start := e.LocalInstanceTime()
	startText := start.UTC().Format(time.RFC3339)
	shown := start.Format("2006-01-02 15:04")
	if e.AllDay {
		startText = start.Format(time.DateOnly)
		shown = startText
	}
	if outputFmt != "text" {
		return printOutput(w, map[string]any{
			"found":       true,
			"id":          e.ID,
			"uid":         e.UID,
			"title":       e.Title,
			"start":       startText,
			"all_day":     e.AllDay,
			"calendar_id": e.CalendarID,
			"is_override": e.IsOverride || e.IsRecurrenceOverride(),
		})
	}
	_, err := fmt.Fprintf(w, "%d  %s  %s\n", e.ID, shown, textsafe.Display(e.Title))
	return err
}
