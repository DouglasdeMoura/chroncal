package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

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
		Args:  rejectUnknownSubcommand,
		RunE:  groupRunE,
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
`,
		Example: `  chroncal trash list`,
		Args: cobra.NoArgs,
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
			trashSvc := trash.NewService(a.Events, a.Todos, a.Journals)
			entries, err := trashSvc.List(ctx, calID)
			if err != nil {
				return fmt.Errorf("list trash: %w", err)
			}
			if outputFmt != "text" {
				rows := make([]map[string]any, 0, len(entries))
				for _, e := range entries {
					rows = append(rows, map[string]any{
						"kind":       kindString(e.Kind),
						"id":         e.ID,
						"uid":        e.UID,
						"title":      e.Title,
						"deleted_at": e.DeletedAt.UTC().Format(time.RFC3339),
					})
				}
				return printOutput(cmd.OutOrStdout(), rows)
			}
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No deleted items.")
				return nil
			}
			for _, e := range entries {
				fmt.Fprintf(cmd.OutOrStdout(), "%s  %d  %s  %s\n",
					kindString(e.Kind), e.ID, e.DeletedAt.Local().Format("2006-01-02 15:04"), e.Title)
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
