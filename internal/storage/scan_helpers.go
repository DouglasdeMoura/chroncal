package storage

import (
	"database/sql"
	"fmt"
	"slices"
)

// eventColumns lists the events table columns in migration order. The
// dynamic queries read the table with SELECT *, and SQLite returns the
// columns in the order the migrations defined them. scanEvents scans by
// position, so this list pins that order.
var eventColumns = []string{
	"id", "uid", "calendar_id", "title", "description",
	"location", "start_time", "end_time", "all_day",
	"recurrence_rule", "timezone", "status", "transp",
	"sequence", "priority", "class", "url", "exdates",
	"rdates", "recurrence_id", "geo", "created_at",
	"updated_at", "duration", "dtstamp", "conference_uri",
	"deleted_at", "delete_token", "edit_unowned", "meeting_note", "event_type",
}

// todoColumns lists the todos table columns in migration order. See
// eventColumns for why the order matters.
var todoColumns = []string{
	"id", "uid", "calendar_id", "summary", "description",
	"location", "due_date", "start_date", "duration",
	"completed_at", "percent_complete", "status", "priority",
	"class", "url", "recurrence_rule", "timezone",
	"sequence", "exdates", "rdates", "recurrence_id",
	"geo", "created_at", "updated_at", "dtstamp",
	"deleted_at", "delete_token",
}

// journalColumns lists the journals table columns in migration order. See
// eventColumns for why the order matters.
var journalColumns = []string{
	"id", "uid", "calendar_id", "summary", "description",
	"start_date", "status", "class", "url",
	"recurrence_rule", "timezone", "sequence",
	"exdates", "rdates", "recurrence_id", "dtstamp",
	"created_at", "updated_at",
	"deleted_at", "delete_token",
}

// checkScanColumns verifies that rows carry the expected columns in the
// expected order. A schema change that moves a same-type column then fails
// the first read with a descriptive error. Without the check, the scan
// swaps such values in silence.
func checkScanColumns(rows *sql.Rows, table string, want []string) error {
	got, err := rows.Columns()
	if err != nil {
		return fmt.Errorf("read %s columns: %w", table, err)
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%s query returned columns %v; scan expects %v", table, got, want)
	}
	return nil
}

// scanEvents reads rows into []Event. Column order must match the events table.
// Columns:
// id, uid, calendar_id, title, description, location, start_time, end_time,
// all_day, recurrence_rule, timezone, status, transp, sequence, priority,
// class, url, exdates, rdates, recurrence_id, geo, created_at, updated_at,
// duration, dtstamp, conference_uri, deleted_at, delete_token, edit_unowned,
// meeting_note, event_type.
func scanEvents(rows *sql.Rows) ([]Event, error) {
	defer rows.Close()
	items := make([]Event, 0, 64)
	for rows.Next() {
		var i Event
		if err := rows.Scan(
			&i.ID, &i.Uid, &i.CalendarID, &i.Title, &i.Description,
			&i.Location, &i.StartTime, &i.EndTime, &i.AllDay,
			&i.RecurrenceRule, &i.Timezone, &i.Status, &i.Transp,
			&i.Sequence, &i.Priority, &i.Class, &i.Url, &i.Exdates,
			&i.Rdates, &i.RecurrenceID, &i.Geo, &i.CreatedAt,
			&i.UpdatedAt, &i.Duration, &i.Dtstamp, &i.ConferenceUri,
			&i.DeletedAt, &i.DeleteToken, &i.EditUnowned, &i.MeetingNote, &i.EventType,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

// scanTodos reads rows into []Todo. Column order must match the todos table.
// Columns:
// id, uid, calendar_id, summary, description, location, due_date, start_date,
// duration, completed_at, percent_complete, status, priority, class, url,
// recurrence_rule, timezone, sequence, exdates, rdates, recurrence_id, geo,
// created_at, updated_at, dtstamp, deleted_at, delete_token.
func scanTodos(rows *sql.Rows) ([]Todo, error) {
	defer rows.Close()
	items := make([]Todo, 0, 64)
	for rows.Next() {
		var i Todo
		if err := rows.Scan(
			&i.ID, &i.Uid, &i.CalendarID, &i.Summary, &i.Description,
			&i.Location, &i.DueDate, &i.StartDate, &i.Duration,
			&i.CompletedAt, &i.PercentComplete, &i.Status, &i.Priority,
			&i.Class, &i.Url, &i.RecurrenceRule, &i.Timezone,
			&i.Sequence, &i.Exdates, &i.Rdates, &i.RecurrenceID,
			&i.Geo, &i.CreatedAt, &i.UpdatedAt, &i.Dtstamp,
			&i.DeletedAt, &i.DeleteToken,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}

// scanJournals reads rows into []Journal. Column order must match the journals table.
// Columns:
// id, uid, calendar_id, summary, description, start_date, status, class, url,
// recurrence_rule, timezone, sequence, exdates, rdates, recurrence_id, dtstamp,
// created_at, updated_at, deleted_at, delete_token.
func scanJournals(rows *sql.Rows) ([]Journal, error) {
	defer rows.Close()
	items := make([]Journal, 0, 64)
	for rows.Next() {
		var i Journal
		if err := rows.Scan(
			&i.ID, &i.Uid, &i.CalendarID, &i.Summary, &i.Description,
			&i.StartDate, &i.Status, &i.Class, &i.Url,
			&i.RecurrenceRule, &i.Timezone, &i.Sequence,
			&i.Exdates, &i.Rdates, &i.RecurrenceID, &i.Dtstamp,
			&i.CreatedAt, &i.UpdatedAt,
			&i.DeletedAt, &i.DeleteToken,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	return items, rows.Err()
}
