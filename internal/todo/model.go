package todo

import (
	"time"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

type Todo struct {
	ID              int64
	UID             string
	CalendarID      int64
	Summary         string
	Description     string
	Location        string
	DueDate         string // YYYY-MM-DD (date-only) or RFC 3339 or empty
	StartDate       string // YYYY-MM-DD (date-only) or RFC 3339 or empty
	Duration        string // RFC 5545 duration or empty
	CompletedAt     string // RFC 3339 or empty
	PercentComplete int64
	Status          string // NEEDS-ACTION, IN-PROCESS, COMPLETED, CANCELLED
	Priority        int64
	Class           string // PUBLIC, PRIVATE, CONFIDENTIAL
	URL             string
	Categories      string // comma-separated
	RecurrenceRule  string
	Timezone        string
	Sequence        int64
	ExDates         string
	RDates          string
	RecurrenceID    string
	Geo             string // "lat;lon" (RFC 5545 GEO format)
	DtStamp         string // RFC 5545 DTSTAMP; empty = use UpdatedAt
	CreatedAt       time.Time
	UpdatedAt       time.Time
	DeletedAt       *time.Time // nil = not soft-deleted; set = soft-deleted at this time
	// RecurrenceTime is the RECURRENCE-ID of the occurrence that a list
	// expansion gives: a generated occurrence or an override. It is zero
	// for another row. The database does not store it.
	RecurrenceTime time.Time

	Alarms      []model.Alarm
	Attendees   []model.Attendee
	Attachments []model.Attachment
	Comments    []string
	Contacts    []string
	Resources   []string
	Relations   []model.Relation
	XProperties []model.XProperty
}

func (t Todo) IsCompleted() bool {
	return t.Status == "COMPLETED"
}

func (t Todo) IsOverdue() bool {
	if t.IsCompleted() {
		return false
	}
	due := t.ParseDueDate()
	if due.IsZero() {
		return false
	}
	now := time.Now()
	// Date-only: overdue after end of that day in local time
	if timeutil.IsDateOnly(t.DueDate) {
		endOfDay := time.Date(due.Year(), due.Month(), due.Day(), 23, 59, 59, 0, time.Local)
		return now.After(endOfDay)
	}
	return now.After(due)
}

// AnchorIsDateOnly reports whether the recurrence anchor of the todo
// (DTSTART, else DUE) is a date-only value. A date-only value is a
// floating date (see timeutil.FloatingLocal).
func (t Todo) AnchorIsDateOnly() bool {
	if t.StartDate != "" {
		return timeutil.IsDateOnly(t.StartDate)
	}
	return timeutil.IsDateOnly(t.DueDate)
}

// LocalDue returns the DUE of the todo as a local moment, or the zero
// time. A date-only DUE is due at local midnight of its date
// (timeutil.FloatingLocal), in every time zone. A sort of todos uses it.
func (t Todo) LocalDue() time.Time {
	return timeutil.LocalMoment(t.DueDate)
}

func (t Todo) ParseDueDate() time.Time {
	return timeutil.ParseDate(t.DueDate)
}

// DueIn reports whether the DUE of the todo is in [from, to). A
// date-only DUE uses the local day of its date (timeutil.InWindow). A
// todo with no DUE passes, as the SQL due filter of a list does. A zero
// bound is open.
func (t Todo) DueIn(from, to time.Time) bool {
	due := t.ParseDueDate()
	if due.IsZero() {
		return true
	}
	return timeutil.InWindow(due, timeutil.IsDateOnly(t.DueDate), from, to)
}

func (t Todo) ParseStartDate() time.Time {
	return timeutil.ParseDate(t.StartDate)
}

func (t Todo) ParseCompletedAt() time.Time {
	return timeutil.ParseDateTime(t.CompletedAt)
}

func (t Todo) ParseExDates() []time.Time {
	return timeutil.ParseTimeList(t.ExDates)
}

func (t Todo) ParseRDates() []time.Time {
	return timeutil.ParseTimeList(t.RDates)
}

func (t Todo) ParseCategories() []string {
	return timeutil.ParseCategoryList(t.Categories)
}
