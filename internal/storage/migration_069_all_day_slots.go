package storage

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/douglasdemoura/chroncal/internal/recurset"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// migration069Version matches the file name a SQL migration would carry.
// The repair needs the recurrence rule, so it is a Go migration instead of
// a file in db/migrations.
const migration069Version = 69

// newAllDaySlotMigration moves the edits and the deletes of an all-day
// series to the occurrences that they belong to.
//
// A build before this one expanded an all-day series in the zone of the
// event. An occurrence was then not at midnight UTC after a DST change, and
// BYDAY gave the wrong date west of UTC. An edit and a delete stored that
// wrong time. No occurrence has it now, so the edit would not show, and the
// deleted occurrence would show again.
func newAllDaySlotMigration() *goose.Migration {
	return goose.NewGoMigration(
		migration069Version,
		&goose.GoFunc{RunTx: moveAllDaySlotsTx},
		// The Down direction restores nothing. The old values were wrong.
		&goose.GoFunc{RunTx: func(context.Context, *sql.Tx) error { return nil }},
	)
}

// allDayMove is one override row or one delete log that gets a new slot.
type allDayMove struct {
	id, masterID, calendarID int64
	uid, old, slot           string
	ownsExdate               bool
}

func moveAllDaySlotsTx(ctx context.Context, tx *sql.Tx) error {
	// The view event_series_rows names the series that owns an override. The
	// override can be in a different calendar.
	overrides, err := allDayMoves(ctx, tx, `
		SELECT o.id, o.recurrence_id, 0, m.id, m.calendar_id, m.uid, m.recurrence_rule, m.timezone, m.start_time
		FROM event_series_rows o
		JOIN events m ON m.calendar_id = o.owner_calendar_id AND m.uid = o.uid AND m.recurrence_id = ''
		WHERE o.recurrence_id != '' AND `+allDaySeriesWithZone)
	if err != nil {
		return fmt.Errorf("scan all-day overrides: %w", err)
	}
	logs, err := allDayMoves(ctx, tx, `
		SELECT l.id, l.recurrence_id, l.owns_exdate, m.id, m.calendar_id, m.uid, m.recurrence_rule, m.timezone, m.start_time
		FROM event_exdate_deletes l
		JOIN events m ON m.calendar_id = l.calendar_id AND m.uid = l.uid AND m.recurrence_id = ''
		WHERE `+allDaySeriesWithZone)
	if err != nil {
		return fmt.Errorf("scan all-day delete logs: %w", err)
	}
	for _, m := range overrides {
		if _, err := m.apply(ctx, tx, "events"); err != nil {
			return fmt.Errorf("move all-day override %d: %w", m.id, err)
		}
	}
	for _, m := range logs {
		moved, err := m.apply(ctx, tx, "event_exdate_deletes")
		if err != nil {
			return fmt.Errorf("move all-day delete log %d: %w", m.id, err)
		}
		if moved && m.ownsExdate {
			if err := m.moveExdate(ctx, tx); err != nil {
				return fmt.Errorf("move the EXDATE of log %d: %w", m.id, err)
			}
		}
	}
	return nil
}

const allDaySeriesWithZone = `m.all_day = 1 AND COALESCE(m.recurrence_rule, '') != '' AND COALESCE(m.timezone, '') != '' ORDER BY 2, 1`

// allDayMoves reads the rows of query and returns the ones that must move.
func allDayMoves(ctx context.Context, tx *sql.Tx, query string) ([]allDayMove, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var moves []allDayMove
	for rows.Next() {
		var m allDayMove
		var rule, tz, start string
		if err := rows.Scan(&m.id, &m.old, &m.ownsExdate, &m.masterID, &m.calendarID, &m.uid, &rule, &tz, &start); err != nil {
			return nil, err
		}
		if m.slot = allDaySlot(m.old, rule, tz, timeutil.ParseDateTime(start)); m.slot != "" {
			moves = append(moves, m)
		}
	}
	return moves, rows.Err()
}

// apply writes the new slot to the row of table and marks the sync resource
// of the series dirty, so the next push corrects the server. A row stays as
// it is when the slot already has a row. moved is then false.
func (m allDayMove) apply(ctx context.Context, tx *sql.Tx, table string) (moved bool, err error) {
	res, err := tx.ExecContext(ctx, `UPDATE OR IGNORE `+table+` SET recurrence_id = ? WHERE id = ?`, m.slot, m.id)
	if err != nil {
		return false, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE sync_resources SET dirty = 1, rev = rev + 1 WHERE calendar_id = ? AND uid = ?`, m.calendarID, m.uid)
	return err == nil, err
}

// moveExdate replaces the EXDATE that the delete added to the master. An
// all-day master keeps the date of the old slot only.
func (m allDayMove) moveExdate(ctx context.Context, tx *sql.Tx) error {
	old, err := timeutil.ParseRecurrenceID(m.old)
	if err != nil {
		return err
	}
	slot, err := timeutil.ParseRecurrenceID(m.slot)
	if err != nil {
		return err
	}
	var exdates string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(exdates, '') FROM events WHERE id = ?`, m.masterID).Scan(&exdates); err != nil {
		return err
	}
	list := timeutil.RemoveTimeFromList(timeutil.ParseTimeList(exdates), timeutil.AsDateOnly(old))
	list = append(list, timeutil.AsDateOnly(slot))
	_, err = tx.ExecContext(ctx, `UPDATE events SET exdates = ? WHERE id = ?`, timeutil.SerializeTimeList(list), m.masterID)
	return err
}

// allDaySlot returns the occurrence that an edit or a delete at recurrenceID
// belongs to, or "" when it must stay. Only an occurrence of the old
// expansion moves. A time outside the series, for example after a new UNTIL,
// stays outside.
//
// The occurrence is at the nearest midnight UTC, or one day before it when
// BYDAY gave the local date west of UTC.
func allDaySlot(recurrenceID, rule, tz string, start time.Time) string {
	now := recurset.NewChecker(rule, "", start, nil)
	if now.OccursAt(recurrenceID) || !recurset.NewChecker(rule, tz, start, nil).OccursAt(recurrenceID) {
		return ""
	}
	t, err := timeutil.ParseRecurrenceID(recurrenceID)
	if err != nil {
		return ""
	}
	midnight := t.UTC().Add(12 * time.Hour).Truncate(24 * time.Hour)
	for _, slot := range []time.Time{midnight, midnight.AddDate(0, 0, -1)} {
		if s := slot.Format(time.RFC3339); now.OccursAt(s) {
			return s
		}
	}
	return ""
}
