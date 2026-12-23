package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/freebusy"
	"github.com/douglasdemoura/chroncal/internal/sharefreebusy"
)

func shareCmd() *cobra.Command {
	var (
		fromStr   string
		toStr     string
		calendar  string
		filePath  string
		force     bool
		workHours bool
		format    string
		organizer string
	)

	cmd := &cobra.Command{
		Use:   "share",
		Short: "Export availability as VFREEBUSY free times (local only)",
		Long: `Export availability as free times for a time range.

By default this computes busy periods from local data, inverts them
to free gaps, and writes a VFREEBUSY document with FB type FREE.
With --file it writes the .ics plus a .ics.txt text summary.
Without --file it writes the .ics bytes to stdout.

The range is at most 31 days.
Work-hours clamp keeps free times to 09:00 to 17:00 local each day.
Calendar filter is All or a comma name list, same rule as the TUI share dialog.
This command never uploads or hosts a link. It stays local.`,
		Example: `  chroncal share --from 2026-04-01T09:00:00Z --to 2026-04-01T17:00:00Z
  chroncal share --from 2026-04-01T09:00:00Z --to 2026-04-01T17:00:00Z --work-hours --file out.ics
  chroncal share --from 2026-04-01T09:00:00Z --to 2026-04-01T17:00:00Z --calendar "Work,Personal" --file out.ics`,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch format {
			case "ics", "text":
			default:
				return errInvalidInputf("invalid --format %q (must be ics or text)", format)
			}
			now := time.Now()
			from, err := parseFreeBusyTime("from", fromStr, now, false)
			if err != nil {
				return err
			}
			// A date-only or relative --to includes that day, as in freebusy.
			to, err := parseFreeBusyTime("to", toStr, now, true)
			if err != nil {
				return err
			}
			if !to.After(from) {
				return errInvalidInputf("--to must be after --from")
			}
			// A longer range would lose its end without a word. Refuse
			// it and name the last allowed end, so the user chooses.
			if _, capEnd, capped := sharefreebusy.CapRange(from, to); capped {
				return errInvalidInputf("the range is longer than %d days: use --to %s or earlier",
					sharefreebusy.MaxRangeDays, capEnd.Format(time.RFC3339))
			}
			if filePath != "" && format == "text" {
				return errInvalidInputf("--file writes the .ics and its .txt summary: omit --format text")
			}
			if filePath != "" {
				if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(filePath)), ".ics") {
					return errInvalidInputf("--file must end with .ics")
				}
				// The command writes the .ics and its .txt summary.
				// Refuse to replace either one without --force.
				for _, p := range []string{filePath, filePath + ".txt"} {
					if _, statErr := os.Stat(p); statErr == nil && !force {
						return errInvalidInputf("%s exists, use --force to overwrite", p)
					}
				}
			}
			a, err := initApp()
			if err != nil {
				return err
			}
			defer a.Close()
			ctx := context.Background()
			ids, owners, err := shareIDsOwners(ctx, a, calendar)
			if err != nil {
				return err
			}
			result, err := freebusy.Compute(ctx, a.Recurrences, from.UTC(), to.UTC(), ids, owners)
			if err != nil {
				return fmt.Errorf("compute freebusy: %w", err)
			}
			org := organizer
			if org == "" {
				org = shareOrganizer(owners)
			}
			ics, err := sharefreebusy.ExportFreeWork(result.Periods, from, to, org, workHours)
			if err != nil {
				return fmt.Errorf("export share: %w", err)
			}
			free := sharefreebusy.Invert(result.Periods, from, to)
			if workHours {
				free = sharefreebusy.ClampWorkHours(free)
			}
			if format == "text" {
				_, err = fmt.Fprint(cmd.OutOrStdout(), sharefreebusy.FormatText(free))
				return err
			}
			if filePath != "" {
				return writeShareFiles(filePath, ics, []byte(sharefreebusy.FormatText(free)), force)
			}
			_, err = cmd.OutOrStdout().Write(ics)
			return err
		},
	}

	cmd.Flags().StringVar(&fromStr, "from", "", "range start (YYYY-MM-DD, RFC3339, or a relative date like today)")
	cmd.Flags().StringVar(&toStr, "to", "", "range end (YYYY-MM-DD, RFC3339, or a relative date like tomorrow)")
	cmd.Flags().StringVar(&calendar, "calendar", "All", "calendars (All or name, name)")
	cmd.Flags().StringVar(&filePath, "file", "", "write .ics and .ics.txt to path (default: stdout)")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite existing --file")
	cmd.Flags().BoolVar(&workHours, "work-hours", false, "clamp free times to 09:00 to 17:00 local")
	cmd.Flags().StringVar(&format, "format", "ics", "output format: ics or text")
	cmd.Flags().StringVar(&organizer, "organizer", "", "organizer email for the VFREEBUSY document")
	_ = cmd.MarkFlagRequired("from")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

// writeShareFiles writes the .ics file and its .txt summary. It opens both
// files before it writes to one of them, so a file that it cannot open
// leaves the other path as it was. Without force it refuses a file that
// another process created after the first check.
func writeShareFiles(path string, ics, text []byte, force bool) error {
	icsFile, created, err := openShareFile(path, force)
	if err != nil {
		return fmt.Errorf("write share: %w", err)
	}
	textFile, _, err := openShareFile(path+".txt", force)
	if err != nil {
		icsFile.Close()
		if created {
			os.Remove(path)
		}
		return fmt.Errorf("write share text: %w", err)
	}
	return errors.Join(replaceContent(icsFile, ics), replaceContent(textFile, text))
}

// openShareFile opens an output file and keeps its content. It reports
// whether this call created the file. Only force opens an existing file.
func openShareFile(path string, force bool) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil || !force || !errors.Is(err, os.ErrExist) {
		return f, err == nil, err
	}
	f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	return f, false, err
}

// replaceContent writes data as the whole content of the file and closes
// it. A device or a pipe, for example a link to /dev/null, has no content
// to remove.
func replaceContent(f *os.File, data []byte) error {
	info, err := f.Stat()
	if err == nil && info.Mode().IsRegular() {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("write share: %w", err)
	}
	return nil
}

func shareIDsOwners(ctx context.Context, a *app.App, spec string) ([]int64, map[int64]string, error) {
	owners := map[int64]string{}
	spec = strings.TrimSpace(spec)
	wantAll := spec == "" || strings.EqualFold(spec, "All")
	var want map[string]bool
	if !wantAll {
		want = map[string]bool{}
		for _, name := range strings.Split(spec, ",") {
			name = strings.TrimSpace(name)
			if name != "" {
				want[strings.ToLower(name)] = true
			}
		}
		if len(want) == 0 {
			return nil, nil, errInvalidInputf("Enter calendar names or All")
		}
	}
	calendars, err := a.Calendars.List(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list calendars: %w", err)
	}
	ids := make([]int64, 0, len(calendars))
	for _, cal := range calendars {
		if !wantAll && !want[strings.ToLower(cal.Name)] {
			continue
		}
		ids = append(ids, cal.ID)
		if cal.OwnerEmail != "" {
			owners[cal.ID] = cal.OwnerEmail
		}
	}
	if len(ids) == 0 {
		return nil, nil, errInvalidInputf("No matching calendar")
	}
	return ids, owners, nil
}

// shareOrganizer gives the owner email of the calendar with the lowest
// ID, so each run names the same organizer.
func shareOrganizer(owners map[int64]string) string {
	ids := slices.Sorted(maps.Keys(owners))
	for _, id := range ids {
		if owners[id] != "" {
			return owners[id]
		}
	}
	return ""
}
