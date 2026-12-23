package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/textsafe"
	"github.com/douglasdemoura/chroncal/internal/trash"
)

func trashCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trash",
		Short: "View recently deleted items",
		Long: `List soft-deleted events, todos, and journals.

This mirrors the TUI Recently Deleted view (trash.view).
The list is newest-first across all three domains.
`,
		Example: `  chroncal trash list`,
		Args:    rejectUnknownSubcommand,
		RunE:    groupRunE,
	}
	cmd.AddCommand(trashListCmd())
	return cmd
}

func trashListCmd() *cobra.Command {
	var calendarName string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List recently deleted items",
		Long: `List soft-deleted events, todos, and journals newest-first.

Restore a row with event restore, todo restore, or journal restore.
Purge a row with event purge, todo purge, or journal purge.
A deleted occurrence (event-instance) and a deleted tail of a series
(event-series-tail) have no row ID. Restore them in the TUI trash.
`,
		Example: `  chroncal trash list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()
			var calID int64
			if calendarName != "" {
				calID, err = resolveCalendarID(ctx, a, calendarName)
				if err != nil {
					return err
				}
			}
			// trash.List reads one calendar. With no --calendar, read
			// each calendar and merge the entries, as the TUI does.
			ids := []int64{calID}
			if calID == 0 {
				cals, err := a.Calendars.List(ctx)
				if err != nil {
					return fmt.Errorf("list calendars: %w", err)
				}
				ids = ids[:0]
				for _, c := range cals {
					ids = append(ids, c.ID)
				}
			}
			trashSvc := trash.NewService(a.Events, a.Todos, a.Journals)
			var entries []trash.Entry
			for _, id := range ids {
				part, err := trashSvc.List(ctx, id)
				if err != nil {
					return fmt.Errorf("list trash: %w", err)
				}
				entries = append(entries, part...)
			}
			trash.SortNewestFirst(entries)
			if outputFmt != "text" {
				rows := make([]map[string]any, 0, len(entries))
				for _, e := range entries {
					rows = append(rows, trashRow(e))
				}
				return printOutput(cmd.OutOrStdout(), rows)
			}
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No deleted items.")
				return nil
			}
			for _, e := range entries {
				id := "-"
				if hasRowID(e.Kind) {
					id = strconv.FormatInt(e.ID, 10)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %s  %s  %s\n",
					kindString(e.Kind), id, e.DeletedAt.Local().Format("2006-01-02 15:04"), textsafe.Display(e.Title))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&calendarName, "calendar", "", "calendar to filter (default: all)")
	return cmd
}

func kindString(k trash.Kind) string {
	switch k {
	case trash.KindEvent:
		return "event"
	case trash.KindEventInstance:
		return "event-instance"
	case trash.KindEventSeriesTail:
		return "event-series-tail"
	case trash.KindTodo:
		return "todo"
	case trash.KindJournal:
		return "journal"
	default:
		return strings.ToLower(fmt.Sprintf("%d", int(k)))
	}
}

// hasRowID reports that Entry.ID of the kind is the ID of a row, so the
// restore and the purge commands of the domain take it. The ID of an
// occurrence delete or a truncation names a delete log, not a row.
func hasRowID(k trash.Kind) bool {
	return k != trash.KindEventInstance && k != trash.KindEventSeriesTail
}

func trashRow(e trash.Entry) map[string]any {
	row := map[string]any{
		"kind":        kindString(e.Kind),
		"uid":         e.UID,
		"title":       e.Title,
		"calendar_id": e.CalendarID,
		"deleted_at":  e.DeletedAt.UTC().Format(time.RFC3339),
	}
	if hasRowID(e.Kind) {
		row["id"] = e.ID
	}
	switch e.Kind {
	case trash.KindEventInstance:
		row["instance_time"] = e.InstanceTime.UTC().Format(time.RFC3339)
	case trash.KindEventSeriesTail:
		row["cutoff_time"] = e.CutoffTime.UTC().Format(time.RFC3339)
	case trash.KindEvent, trash.KindTodo, trash.KindJournal:
		// A row kind has no extra field.
	}
	return row
}
