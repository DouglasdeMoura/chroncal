package event

import (
	"time"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

type Event struct {
	ID             int64
	UID            string
	CalendarID     int64
	Title          string
	Description    string
	Location       string
	StartTime      time.Time
	EndTime        time.Time
	AllDay         bool
	RecurrenceRule string
	Timezone       string
	Status         string // TENTATIVE, CONFIRMED, CANCELLED
	Transp         string // OPAQUE, TRANSPARENT
	Sequence       int64
	Priority       int64  // 0-9
	Class          string // PUBLIC, PRIVATE, CONFIDENTIAL
	URL            string
	ConferenceURI  string // RFC 7986 CONFERENCE property URI
	MeetingNote    string // Notion Calendar meeting note link (X-CHRONCAL-MEETING-NOTE)
	EventType      string // EVENT, FOCUS, OOO, BIRTHDAY
	Categories     string // comma-separated
	ExDates        string // comma-separated RFC 3339
	RDates         string // comma-separated RFC 3339
	RecurrenceID   string // RFC 3339 of overridden instance
	Geo            string // "lat;lon" (RFC 5545 GEO format)
	DurationValue  string // RFC 5545 DURATION string (e.g. "PT1H"); empty = use DTEND
	DtStamp        string // RFC 5545 DTSTAMP; empty = use UpdatedAt
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      *time.Time // nil = not soft-deleted; set = soft-deleted at this time
	// RecurrenceTime is the RECURRENCE-ID of the occurrence that a list
	// expansion gives: a generated occurrence or an override. It is zero
	// for another row. The database does not store it.
	RecurrenceTime time.Time

	// Transient fields — populated for import/export, not stored in events table
	Alarms      []model.Alarm
	Attendees   []model.Attendee
	Attachments []model.Attachment
	Comments    []string
	Contacts    []string
	Resources   []string
	Relations   []model.Relation
	XProperties []model.XProperty
}

// Span returns the computed time.Duration between StartTime and EndTime.
func (e Event) Span() time.Duration {
	return e.EndTime.Sub(e.StartTime)
}

// LocalStart returns the start of the event as a local moment. An all-day
// event starts at local midnight of its date (timeutil.FloatingLocal), in
// every time zone.
func (e Event) LocalStart() time.Time {
	return timeutil.Moment(e.StartTime, e.AllDay)
}

// LocalEnd returns the end of the event as a local moment. It follows the
// rule of LocalStart.
func (e Event) LocalEnd() time.Time {
	return timeutil.Moment(e.EndTime, e.AllDay)
}

// Overlaps reports whether the event overlaps the half-open window
// [from, to). The test is the same as the SQL range filter: end_time > from
// and start_time < to. An all-day event uses the date-only window of
// timeutil.WindowFor. A zero bound is open.
func (e Event) Overlaps(from, to time.Time) bool {
	from, to = timeutil.WindowFor(e.AllDay, from, to)
	return (from.IsZero() || e.EndTime.After(from)) && (to.IsZero() || e.StartTime.Before(to))
}

// SeriesTimezone returns the time zone of the series expansion. An all-day
// event is a floating date, so it has no zone. A zone moves midnight UTC to
// a different local date, and each occurrence then gets the wrong day.
func (e Event) SeriesTimezone() string {
	if e.AllDay {
		return ""
	}
	return e.Timezone
}

func (e Event) IsRecurrenceOverride() bool {
	return e.RecurrenceID != ""
}

func (e Event) ParseExDates() []time.Time {
	return ParseTimeList(e.ExDates)
}

func (e Event) ParseRDates() []time.Time {
	return ParseTimeList(e.RDates)
}

func (e Event) ParseCategories() []string {
	return ParseCategoryList(e.Categories)
}

// ParseTimeList delegates to timeutil.ParseTimeList.
func ParseTimeList(s string) []time.Time { return timeutil.ParseTimeList(s) }

// SerializeTimeList delegates to timeutil.SerializeTimeList.
func SerializeTimeList(times []time.Time) string { return timeutil.SerializeTimeList(times) }

// ParseCategoryList delegates to timeutil.ParseCategoryList.
func ParseCategoryList(s string) []string { return timeutil.ParseCategoryList(s) }
