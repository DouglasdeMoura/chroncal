package calendar

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// ErrLastCalendar is returned when a delete targets the only calendar that remains.
var ErrLastCalendar = errors.New("cannot delete the last calendar")

// ErrDuplicateName is returned when a calendar name already exists.
var ErrDuplicateName = errors.New("a calendar with this name already exists")

// ErrDefaultCalendarRequiresPromotion is returned when the current default
// calendar is among those being deleted but no replacement that survives was
// supplied. Delete surfaces it directly. The other delete/reconcile paths
// surface it through the shared PromoteDefault helper.
var ErrDefaultCalendarRequiresPromotion = errors.New("cannot delete the default calendar without promoting a replacement")

// ErrInvalidPromotionTarget is returned when a default-calendar promotion
// target does not survive the operation. It is the calendar being removed, or
// it is among the calendars being removed, or it does not exist.
// DeleteAndPromote, DeleteWithRemoteCleanup, and the account selection/removal
// paths surface it through the shared PromoteDefault helper.
var ErrInvalidPromotionTarget = errors.New("invalid promotion target for default calendar")

type Service struct {
	db *sql.DB
	q  *storage.Queries

	// declared holds the names of the [[calendars]] entries that Apply
	// received (issue #809). Update and the delete methods refuse to
	// rename or delete one of them, because Apply would create the
	// calendar again on the next launch.
	declared   map[string]bool
	declaredMu sync.RWMutex
}

func NewService(db *sql.DB, q *storage.Queries) *Service {
	return &Service{db: db, q: q}
}

func (s *Service) List(ctx context.Context) ([]Calendar, error) {
	return listWith(ctx, s.q)
}

// listWith reads every calendar through q, which is the service queries or
// a transaction (q.WithTx). List and the overlap check share it, so one
// row conversion exists.
func listWith(ctx context.Context, q *storage.Queries) ([]Calendar, error) {
	rows, err := q.ListCalendars(ctx)
	if err != nil {
		return nil, err
	}
	cals := make([]Calendar, len(rows))
	for i, r := range rows {
		cals[i] = fromStorage(r)
	}
	return cals, nil
}

// SetOrder persists the given calendar IDs as display order 0..n-1 in a single
// transaction. The sidebar and manage-calendars dialog then show this order.
// The caller passes the full ordered ID list, typically the sidebar's current
// row order after a move. The operation is idempotent. It also heals drift.
// IDs not present in the slice are left untouched.
func (s *Service) SetOrder(ctx context.Context, ids []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)
	for i, id := range ids {
		if err := qtx.SetCalendarDisplayOrder(ctx, storage.SetCalendarDisplayOrderParams{
			DisplayOrder: int64(i),
			ID:           id,
		}); err != nil {
			return fmt.Errorf("set display order: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Service) Get(ctx context.Context, id int64) (Calendar, error) {
	r, err := s.q.GetCalendar(ctx, id)
	if err != nil {
		return Calendar{}, err
	}
	return fromStorage(r), nil
}

func (s *Service) Create(ctx context.Context, name, color, description string) (Calendar, error) {
	return s.CreateWithPath(ctx, name, color, description, "")
}

// CreateWithPath creates a local calendar with the directory of .ics files
// that feeds it (issue #809). The insert carries the path, so a failure
// leaves no half-made row behind. An empty path creates a calendar without
// a directory.
func (s *Service) CreateWithPath(ctx context.Context, name, color, description, localPath string) (Calendar, error) {
	cache, err := s.resolveBeforeTx(ctx, localPath)
	if err != nil {
		return Calendar{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Calendar{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)
	r, err := qtx.CreateCalendar(ctx, storage.CreateCalendarParams{
		Name:        name,
		Color:       color,
		Description: storage.StringToNullable(description),
		LocalPath:   localPath,
	})
	if err != nil {
		if isUniqueViolation(err, "calendars.name") {
			return Calendar{}, ErrDuplicateName
		}
		return Calendar{}, err
	}
	// The overlap check runs after the insert. The write takes the SQLite
	// write lock, so two writers cannot both read a list without the
	// other path and both commit. A conflict rolls the insert back.
	if localPath != "" {
		if err := s.checkPathFreeTx(ctx, qtx, r.ID, localPath, cache); err != nil {
			return Calendar{}, err
		}
	}

	// If no other calendar holds the default, promote this one. This is
	// the silent "first calendar wins" rule, matching how Mail.app marks
	// the first added account as default — it never leaves the user
	// without a default to write into.
	count, err := qtx.CountDefaultCalendars(ctx)
	if err != nil {
		return Calendar{}, fmt.Errorf("count default calendars: %w", err)
	}
	if count == 0 {
		if err := qtx.SetCalendarAsDefault(ctx, r.ID); err != nil {
			return Calendar{}, fmt.Errorf("set default: %w", err)
		}
		r.IsDefault = 1
	}

	if err := tx.Commit(); err != nil {
		return Calendar{}, err
	}
	return fromStorage(r), nil
}

func (s *Service) Update(ctx context.Context, id int64, name, color, description string) (Calendar, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Calendar{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)
	existing, err := qtx.GetCalendar(ctx, id)
	if err != nil {
		return Calendar{}, err
	}
	rebind := false
	if existing.Name != name {
		rebind, err = s.checkDeclaredRename(existing.Name, name)
		if err != nil {
			return Calendar{}, err
		}
	}

	if _, err := qtx.UpdateCalendar(ctx, storage.UpdateCalendarParams{
		ID:          id,
		Name:        name,
		Color:       color,
		Description: storage.StringToNullable(description),
	}); err != nil {
		if isUniqueViolation(err, "calendars.name") {
			return Calendar{}, ErrDuplicateName
		}
		return Calendar{}, err
	}

	if existing.AccountID != nil && existing.Color != color {
		if err := qtx.MarkCalendarColorDirty(ctx, id); err != nil {
			return Calendar{}, err
		}
	}

	updated, err := qtx.GetCalendar(ctx, id)
	if err != nil {
		return Calendar{}, err
	}
	if err := tx.Commit(); err != nil {
		return Calendar{}, err
	}
	if rebind {
		s.rebindDeclared(existing.Name, name)
	}
	return fromStorage(updated), nil
}

func (s *Service) SetOwnerEmail(ctx context.Context, id int64, email string) error {
	return s.q.UpdateCalendarOwnerEmail(ctx, storage.UpdateCalendarOwnerEmailParams{
		OwnerEmail: email,
		ID:         id,
	})
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	return s.deleteWithOptionalPromotion(ctx, id, 0)
}

// DeleteAndPromote deletes a calendar and, when it is the current default,
// promotes newDefaultID in the same transaction. The database is then never
// observed without a default. Pass newDefaultID = 0 when the target is not
// the default. The call then behaves exactly like Delete.
func (s *Service) DeleteAndPromote(ctx context.Context, id, newDefaultID int64) error {
	return s.deleteWithOptionalPromotion(ctx, id, newDefaultID)
}

func (s *Service) deleteWithOptionalPromotion(ctx context.Context, id, newDefaultID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)

	// Return not-found before the count guard so callers can distinguish
	// a missing ID from the last-calendar constraint.
	target, err := qtx.GetCalendar(ctx, id)
	if err != nil {
		return err
	}
	if err := s.refuseDeclared(target.Name); err != nil {
		return err
	}

	count, err := qtx.CountCalendars(ctx)
	if err != nil {
		return fmt.Errorf("count calendars: %w", err)
	}
	if count <= 1 {
		return ErrLastCalendar
	}

	if err := qtx.DeleteCalendar(ctx, id); err != nil {
		return fmt.Errorf("delete calendar: %w", err)
	}

	// When the target held the default, PromoteDefault validates that the
	// replacement survives the deletion (it is not id and still exists in this
	// transaction). It then clears and sets the default atomically. The
	// database is never observed without a default.
	if target.IsDefault == 1 {
		if err := PromoteDefault(ctx, qtx, map[int64]struct{}{id: {}}, newDefaultID); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete calendar: %w", err)
	}
	return nil
}

// SetDefault makes id the only default calendar. It is idempotent and
// transactional so the partial unique index never sees two defaults at once.
func (s *Service) SetDefault(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)
	if _, err := qtx.GetCalendar(ctx, id); err != nil {
		return err
	}
	if err := qtx.ClearDefaultCalendar(ctx); err != nil {
		return fmt.Errorf("clear default: %w", err)
	}
	if err := qtx.SetCalendarAsDefault(ctx, id); err != nil {
		return fmt.Errorf("set default: %w", err)
	}
	return tx.Commit()
}

// GetDefault returns the current default calendar, or sql.ErrNoRows if no
// default exists. A live database should always have exactly one default
// because Create promotes the first calendar automatically. Callers that
// hit ErrNoRows have a database in an inconsistent state.
func (s *Service) GetDefault(ctx context.Context) (Calendar, error) {
	r, err := s.q.GetDefaultCalendar(ctx)
	if err != nil {
		return Calendar{}, err
	}
	return fromStorage(r), nil
}

func (s *Service) ListByAccount(ctx context.Context, accountID int64) ([]Calendar, error) {
	rows, err := s.q.ListCalendarsByAccount(ctx, &accountID)
	if err != nil {
		return nil, err
	}
	cals := make([]Calendar, len(rows))
	for i, r := range rows {
		cals[i] = fromStorage(r)
	}
	return cals, nil
}

func (s *Service) UpdateSyncState(ctx context.Context, id int64, ctag, syncToken string) error {
	return s.q.UpdateCalendarSyncState(ctx, storage.UpdateCalendarSyncStateParams{
		ID:        id,
		Ctag:      storage.StringToNullable(ctag),
		SyncToken: storage.StringToNullable(syncToken),
	})
}

// LinkToAccount attaches a calendar to an account. It refuses a declared
// calendar and a calendar with a local directory (CheckLinkable), like
// Connect does. Tests use it as a fixture; the production link paths are
// Connect and the account discovery.
func (s *Service) LinkToAccount(ctx context.Context, id, accountID int64, remoteURL string) error {
	existing, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.CheckLinkable(existing); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)
	if err := qtx.LinkCalendarToAccount(ctx, storage.LinkCalendarToAccountParams{
		ID:             id,
		AccountID:      &accountID,
		RemoteUrl:      storage.StringToNullable(remoteURL),
		SameCollection: storage.BoolToInt(CollectionKey(existing.RemoteURL, "") == CollectionKey(remoteURL, "")),
	}); err != nil {
		return err
	}
	// As Connect does: each local item gets a dirty sync row, so the next
	// push uploads it (issue #866). A moved copy gets its sync row too
	// (issue #841). Both run in the transaction of the link.
	if err := qtx.MarkLocalItemsDirtyInCalendar(ctx, id); err != nil {
		return err
	}
	if err := qtx.MarkMovedCopiesDirtyInCalendar(ctx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) UnlinkFromAccount(ctx context.Context, id int64) error {
	return s.q.LinkCalendarToAccount(ctx, storage.LinkCalendarToAccountParams{
		ID: id,
	})
}

func (s *Service) UpdateColorFromSync(ctx context.Context, id int64, localColor, remoteColor string) error {
	return s.q.UpdateCalendarColorFromSync(ctx, storage.UpdateCalendarColorFromSyncParams{
		ID:          id,
		Color:       localColor,
		RemoteColor: storage.StringToNullable(remoteColor),
	})
}

func (s *Service) ClearColorDirty(ctx context.Context, id int64, remoteColor string) error {
	return s.q.ClearCalendarColorDirty(ctx, storage.ClearCalendarColorDirtyParams{
		ID:          id,
		RemoteColor: storage.StringToNullable(remoteColor),
	})
}

func fromStorage(r storage.Calendar) Calendar {
	var accountID int64
	if r.AccountID != nil {
		accountID = *r.AccountID
	}
	return Calendar{
		ID:                  r.ID,
		Name:                r.Name,
		Color:               r.Color,
		Description:         storage.NullableToString(r.Description),
		OwnerEmail:          r.OwnerEmail,
		DisplayOrder:        r.DisplayOrder,
		CreatedAt:           timeutil.ParseDateTime(r.CreatedAt),
		UpdatedAt:           timeutil.ParseDateTime(r.UpdatedAt),
		AccountID:           accountID,
		RemoteURL:           storage.NullableToString(r.RemoteUrl),
		CTag:                storage.NullableToString(r.Ctag),
		SyncToken:           storage.NullableToString(r.SyncToken),
		LastSyncAt:          storage.NullableToString(r.LastSyncAt),
		LastSyncAttemptedAt: storage.NullableToString(r.LastSyncAttemptedAt),
		LastSyncError:       storage.NullableToString(r.LastSyncError),
		RemoteColor:         storage.NullableToString(r.RemoteColor),
		ColorDirty:          r.ColorDirty != 0,
		RemoteName:          r.RemoteName,
		RemoteAccess:        r.RemoteAccess,
		RemoteComponents:    r.RemoteComponents,
		RemoteMissing:       r.RemoteMissing != 0,
		IsDefault:           r.IsDefault != 0,
		DefaultAlarms:       r.DefaultAlarms,
		AlarmsMuted:         r.AlarmsMuted != 0,
		LocalPath:           r.LocalPath,
	}
}

// checkPathFreeTx reads the calendar list inside the transaction and
// returns ErrOverlappingPath when another calendar than id already uses
// path or a directory above or below it.
func (s *Service) checkPathFreeTx(ctx context.Context, qtx *storage.Queries, id int64, path string, cache treeCache) error {
	cals, err := listWith(ctx, qtx)
	if err != nil {
		return fmt.Errorf("list calendars: %w", err)
	}
	return checkResolvedPathFree(cals, resolveTrees(cals, cache), id, path, cache.tree(path))
}

// setLocalPaths applies a set of path changes in one transaction. Every
// set lands first, then one list serves the overlap check of each change.
// No index constrains local_path, so a plain overwrite handles two
// calendars that exchange their paths. The writes take the SQLite write
// lock, so the list sees every committed path and two writers cannot both
// pass. A conflict rolls every change back, so no calendar loses its
// directory to a half-done pass.
func (s *Service) setLocalPaths(ctx context.Context, changes []pathChange, cache treeCache) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)
	for _, c := range changes {
		if err := qtx.UpdateCalendarLocalPath(ctx, storage.UpdateCalendarLocalPathParams{LocalPath: c.To, ID: c.ID}); err != nil {
			return fmt.Errorf("set path of calendar %q: %w", c.Name, err)
		}
	}
	cals, err := listWith(ctx, qtx)
	if err != nil {
		return fmt.Errorf("list calendars: %w", err)
	}
	resolved := resolveTrees(cals, cache)
	for _, c := range changes {
		if err := checkResolvedPathFree(cals, resolved, c.ID, c.To, cache.tree(c.To)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CheckPathFree reports ErrOverlappingPath when another calendar than id
// uses path or a directory above or below it. The CLI calls it before it
// writes any other field, so a refused path costs no write. SetLocalPath
// runs the same check inside its transaction.
func (s *Service) CheckPathFree(ctx context.Context, id int64, path string) error {
	if path == "" {
		return nil
	}
	return s.checkPathFreeTx(ctx, s.q, id, path, treeCache{})
}

// SetLocalPath stores the directory of .ics files that feeds the calendar
// (issue #809). An empty path removes the directory. The caller resolves
// the path first (see fsutil.ExpandHome), so the stored value is absolute.
//
// A calendar that a CalDAV account owns cannot take a directory
// (ErrRemoteLocalPath). An import from the directory would push the files
// to the server, which already owns the collection.
func (s *Service) SetLocalPath(ctx context.Context, id int64, path string) error {
	cache, err := s.resolveBeforeTx(ctx, path)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	qtx := s.q.WithTx(tx)
	// The write comes first. It takes the SQLite write lock, so the
	// checks below see every committed path and two writers cannot both
	// pass. A refusal rolls the write back.
	if err := qtx.UpdateCalendarLocalPath(ctx, storage.UpdateCalendarLocalPathParams{
		LocalPath: path,
		ID:        id,
	}); err != nil {
		return err
	}
	// The read reports a missing row for a clear too, so a stale ID never
	// commits a no-op as a success.
	existing, err := qtx.GetCalendar(ctx, id)
	if err != nil {
		return err
	}
	if path != "" {
		// fromStorage owns the "is remote" rule: a NULL or a 0 account
		// ID both mean a local calendar.
		if fromStorage(existing).AccountID != 0 {
			return fmt.Errorf("calendar %q: %w", existing.Name, ErrRemoteLocalPath)
		}
		if err := s.checkPathFreeTx(ctx, qtx, id, path, cache); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// resolveBeforeTx resolves the trees of every stored path and of the
// candidate before a transaction opens, so no file system walk runs under
// the database write lock. An empty candidate needs no resolution.
func (s *Service) resolveBeforeTx(ctx context.Context, candidate string) (treeCache, error) {
	cache := treeCache{}
	if candidate == "" {
		return cache, nil
	}
	cals, err := s.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("list calendars: %w", err)
	}
	resolveTrees(cals, cache)
	cache.tree(candidate)
	return cache, nil
}

// isUniqueViolation returns true when the error is a SQLite UNIQUE constraint
// violation on the given column (e.g. "calendars.name").
func isUniqueViolation(err error, column string) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") && strings.Contains(msg, column)
}

// SetDefaultAlarms stores the per-calendar default-alarm setting
// (issue #815). A nil raw value removes the setting, so the calendar
// inherits the global [alarms] default. An empty string turns default
// alarms off for the calendar. A non-empty value is the comma-separated
// spec list; the calendar CLI validates each spec before it calls this
// method.
func (s *Service) SetDefaultAlarms(ctx context.Context, id int64, raw *string) error {
	return s.q.UpdateCalendarDefaultAlarms(ctx, storage.UpdateCalendarDefaultAlarmsParams{
		DefaultAlarms: raw,
		ID:            id,
	})
}

// SetAlarmsMuted sets the local mute flag without changes to alarm
// definitions (issue #970). A mute opens a mute window, and the unmute
// closes it, in the same transaction as the flag. A trigger in a closed
// window never notifies, so an unmute does not fire the alarms that came
// due during the mute. The unmute also dismisses each snooze of the
// calendar that ended during the mute (settleMuteWindow). A write that
// keeps the flag changes nothing. The windows stay: alarm missed reads
// them with a lookback of any length.
func (s *Service) SetAlarmsMuted(ctx context.Context, id int64, muted bool) error {
	var value int64
	if muted {
		value = 1
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	qtx := s.q.WithTx(tx)
	// The first statement writes, so the transaction takes the write lock
	// at once and a concurrent toggle waits for it.
	changed, err := qtx.UpdateCalendarAlarmsMuted(ctx, storage.UpdateCalendarAlarmsMutedParams{
		ID:          id,
		AlarmsMuted: value,
	})
	if err != nil {
		return fmt.Errorf("update alarm mute: %w", err)
	}
	if changed == 0 {
		return nil // the flag already holds the value, or no such calendar
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if muted {
		if err := qtx.OpenCalendarAlarmMute(ctx, storage.OpenCalendarAlarmMuteParams{CalendarID: id, MutedAt: now}); err != nil {
			return fmt.Errorf("open alarm mute window: %w", err)
		}
		return tx.Commit()
	}
	starts, err := qtx.CloseCalendarAlarmMute(ctx, storage.CloseCalendarAlarmMuteParams{CalendarID: id, UnmutedAt: &now})
	if err != nil {
		return fmt.Errorf("close alarm mute window: %w", err)
	}
	for _, mutedAt := range starts {
		if err := settleMuteWindow(ctx, qtx, id, mutedAt, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// settleMuteWindow dismisses each snoozed alarm of the calendar whose
// snooze ended in [mutedAt, unmutedAt). The mute silenced the alarm for
// good. Without the dismissal the expired-snooze lists would skip the row
// forever, and alarm list would show a snooze that never fires.
func settleMuteWindow(ctx context.Context, qtx *storage.Queries, calendarID int64, mutedAt, unmutedAt string) error {
	from, to, acked := &mutedAt, &unmutedAt, &unmutedAt
	if err := qtx.DismissEventSnoozesInWindow(ctx, storage.DismissEventSnoozesInWindowParams{
		AckedAt: acked, MutedAt: from, UnmutedAt: to, CalendarID: calendarID,
	}); err != nil {
		return fmt.Errorf("dismiss event snoozes of the mute: %w", err)
	}
	if err := qtx.DismissDefaultSnoozesInWindow(ctx, storage.DismissDefaultSnoozesInWindowParams{
		AckedAt: acked, MutedAt: from, UnmutedAt: to, CalendarID: calendarID,
	}); err != nil {
		return fmt.Errorf("dismiss default snoozes of the mute: %w", err)
	}
	if err := qtx.DismissTodoSnoozesInWindow(ctx, storage.DismissTodoSnoozesInWindowParams{
		AckedAt: acked, MutedAt: from, UnmutedAt: to, CalendarID: calendarID,
	}); err != nil {
		return fmt.Errorf("dismiss todo snoozes of the mute: %w", err)
	}
	return nil
}
