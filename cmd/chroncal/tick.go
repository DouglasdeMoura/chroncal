package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/auth"
	syncPkg "github.com/douglasdemoura/chroncal/internal/sync"
)

func tickCmd() *cobra.Command {
	var flagPolicy alarmExecutionPolicy
	cmd := &cobra.Command{
		Use:     "run",
		Aliases: []string{"tick"},
		Short:   "Run one background-service cycle: alarms always, sync when due",
		Long: `Run one background-service cycle.

Each run always checks alarms. It also runs sync for connected calendars
when the configured sync interval says a sync is due.`,
		Example: `  chroncal service run
  CHRONCAL_SYNC_INTERVAL=15m chroncal service run`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTick(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), time.Now(), effectiveAlarmExecutionPolicy(cmd, flagPolicy))
		},
	}
	bindAlarmExecutionPolicyFlags(cmd, &flagPolicy)
	return cmd
}

func runTick(ctx context.Context, w, errW io.Writer, now time.Time, policy alarmExecutionPolicy) error {
	a, err := initApp()
	if err != nil {
		return err
	}
	defer a.Close()

	if err := runAlarmCheck(ctx, a, w, now, policy); err != nil {
		return err
	}

	interval, err := syncInterval()
	if err != nil {
		return err
	}
	if interval <= 0 {
		return nil
	}

	credStore, err := auth.NewCredentialStore(a.CredentialNamespace, a.PreviousCredentialNamespaces, a.MigrateLegacyCredentials, a.AllowPlaintext)
	if err != nil {
		return fmt.Errorf("credential store: %w", err)
	}
	// service run is a foreground process under systemd/launchd, so its
	// stderr goes to the journal — give the engine a real stderr logger like
	// `sync run` does, instead of the silent nil-logger default. This is the
	// primary background sync path: without it, import warnings
	// (logImportWarnings) and engine diagnostics vanish entirely.
	svc := syncPkg.NewService(a.DB, a.Queries, credStore, a.Calendars, a.Events, a.Todos, a.Journals, stderrSyncLogger(errW))

	return runSyncPass(ctx, errW, svc, now, interval, syncStrategy())
}

// tickSyncer is the slice of the sync service runSyncPass drives; an
// interface so tests can exercise the loop without a CalDAV server.
type tickSyncer interface {
	Status(ctx context.Context) ([]syncPkg.SyncStatus, error)
	SyncCalendar(ctx context.Context, calendarID int64, strategy syncPkg.ConflictStrategy) (*syncPkg.SyncResult, error)
}

// runSyncPass syncs every due calendar once. The tick fails only on a hard
// SyncCalendar error. That is when the whole calendar failed to sync (auth,
// network, DB). Per-item errors recorded on SyncResult.Errors do NOT fail
// the tick. The engine already logs each one to the stderr logger. That
// logger reaches the journal on `service run`. They stay visible. A fail
// of the exit code on a single permanently-stuck remote item would leave
// every scheduled cycle as a failure forever. The operator could do nothing
// about it.
//
// The engine clears the mark of an edit that it does not send, so no later
// pass names it. The tick prints each one to errW (SyncResult.NotSent).
func runSyncPass(ctx context.Context, errW io.Writer, svc tickSyncer, now time.Time, interval time.Duration, strategy syncPkg.ConflictStrategy) error {
	statuses, err := svc.Status(ctx)
	if err != nil {
		return fmt.Errorf("sync status: %w", err)
	}

	var syncErrs []error
	for _, status := range statuses {
		if !syncDue(now, status.LastSyncAttemptedAt, interval) {
			continue
		}
		result, err := svc.SyncCalendar(ctx, status.CalendarID, strategy)
		if result != nil {
			fprintNotSent(errW, result.NotSent)
		}
		if err != nil {
			syncErrs = append(syncErrs, fmt.Errorf("%s: %w", status.CalendarName, err))
		}
	}
	if len(syncErrs) > 0 {
		return fmt.Errorf("service run sync failed: %w", errors.Join(syncErrs...))
	}
	return nil
}

func syncInterval() (time.Duration, error) {
	if cfg.Sync.Interval == "" {
		return 0, nil
	}
	dur, err := time.ParseDuration(cfg.Sync.Interval)
	if err != nil {
		return 0, fmt.Errorf("parse sync interval %q: %w", cfg.Sync.Interval, err)
	}
	return dur, nil
}

// syncStrategy reads the configured conflict strategy for the background
// tick. An unset name parses to prompt. An invalid name also falls back to
// prompt: a hand-edited config file must not silently enable the destructive
// server-wins mode.
func syncStrategy() syncPkg.ConflictStrategy {
	strategy, err := syncPkg.ParseConflictStrategy(cfg.Sync.ConflictStrategy)
	if err != nil {
		return syncPkg.ConflictPrompt
	}
	return strategy
}

func syncDue(now time.Time, lastAttempt string, interval time.Duration) bool {
	if interval <= 0 {
		return false
	}
	if lastAttempt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, lastAttempt)
	if err != nil {
		return true
	}
	return !t.Add(interval).After(now)
}
