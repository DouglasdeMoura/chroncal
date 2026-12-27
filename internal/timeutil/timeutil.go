package timeutil

import (
	"strings"
	"time"
)

// dateOnlyLoc tags date-only (all-day) values parsed by ParseTimeList and
// ParseRecurrenceID. It has a zero offset. The result instant is then exactly
// midnight UTC. That is consistent with how all-day events are stored
// (issue #64). EXDATE/RDATE match is purely instant-based. Its distinct
// identity (it is not time.UTC) lets SerializeTimeList re-emit these values as
// date-only "YYYY-MM-DD" strings, and therefore as iCal VALUE=DATE. A timed
// occurrence that merely happens to fall on midnight UTC is not mis-classed.
// That occurrence must round-trip as a full RFC 3339 DATE-TIME.
var dateOnlyLoc = time.FixedZone("DATE", 0)

// AsDateOnly returns t's calendar date re-tagged with the all-day marker
// location (dateOnlyLoc). SerializeTimeList then emits it as a date-only
// "YYYY-MM-DD" value. That is an iCal VALUE=DATE that matches
// DTSTART;VALUE=DATE for all-day events (RFC 5545 §3.8.5.1). It uses t's UTC
// calendar day. That matches how all-day occurrences are stored (midnight UTC).
func AsDateOnly(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, dateOnlyLoc)
}

// StorageTimeFormat is the canonical layout for UTC timestamps written to the
// database (e.g. deleted_at cutoffs). It is RFC 3339 without the explicit
// numeric offset, since all stored times are UTC.
const StorageTimeFormat = "2006-01-02T15:04:05Z"

// MaxStorableYear is the largest year StorageTimeFormat can hold. The
// layout writes exactly four year digits.
const MaxStorableYear = 9999

// Storable reports whether the database can hold t. The check uses the
// UTC calendar year, because every stored time is UTC. A year outside
// the range breaks two contracts. time.Parse rejects the string on
// read. The value also misorders the lexicographic range queries.
func Storable(t time.Time) bool {
	y := t.UTC().Year()
	return y >= 1 && y <= MaxStorableYear
}

// IsDateOnlyTime reports whether t carries the all-day (date-only) marker
// location set by ParseTimeList and AsDateOnly, i.e. it round-trips as a
// VALUE=DATE rather than a DATE-TIME.
func IsDateOnlyTime(t time.Time) bool {
	return t.Location() == dateOnlyLoc
}

// IsDateOnly returns true if s is a date-only string in YYYY-MM-DD format.
func IsDateOnly(s string) bool {
	if len(s) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// LocalDay returns the start of t's local calendar day, in the local
// location (see StartOfDay). t.Truncate(24*time.Hour) floors the absolute instant to a
// multiple of 24h. That always aligns to UTC midnight, regardless of any
// .Local() before it. This computes the day boundary from the local
// Year/Month/Day. Two instants on the same local calendar day then map to
// the same value even when they straddle UTC midnight.
func LocalDay(t time.Time) time.Time {
	return StartOfDay(t.Local(), time.Local)
}

// A date-only value (an all-day event, a date-only DUE or DTSTART) is a
// floating date (RFC 5545 section 3.3.4). It names a calendar day, not an
// instant. The database stores it at midnight UTC. The calendar day starts
// at local midnight, in every time zone. The three functions below hold
// that rule (issue #875). A reader that compares a date-only value with a
// moment, or shows it in local time, uses them. A conversion with .Local()
// puts the value on the day before, west of UTC.

// FloatingLocal returns the local moment of a date-only value or of a
// floating time. t holds the wall clock in UTC, as the database stores it.
// The result has the same wall clock in the local location. For example,
// 2026-10-28T00:00:00Z gives local midnight at the start of October 28.
// A daylight saving change can skip that wall clock. If the result then
// falls on another date, it is the zone transition (see InZone).
// The zero time stays zero, so an IsZero test of the caller still works.
func FloatingLocal(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return InZone(t.UTC(), time.Local)
}

// StartOfDay returns the first instant of the calendar date of civil in
// loc. Only the year, month, and day of civil apply. Usually the result is
// midnight in loc. In a zone that skips midnight for a daylight saving
// change, the result is the zone transition.
func StartOfDay(civil time.Time, loc *time.Location) time.Time {
	year, month, day := civil.Date()
	return InZone(time.Date(year, month, day, 0, 0, 0, 0, time.UTC), loc)
}

// StartOfMonth returns the first instant of the calendar month of civil in
// loc (see StartOfDay).
func StartOfMonth(civil time.Time, loc *time.Location) time.Time {
	year, month, _ := civil.Date()
	return StartOfDay(time.Date(year, month, 1, 0, 0, 0, 0, time.UTC), loc)
}

// AddDays returns t moved by n calendar days in its own location. The start
// of a day gives the start of the target day. Any other time keeps its wall
// clock. t.AddDate(0, 0, n) gives the day before the target day when a
// daylight saving change skips midnight, so a loop over days or a day
// cursor uses AddDays.
func AddDays(t time.Time, n int) time.Time { return addDate(t, 0, n) }

// AddMonths returns t moved by n calendar months in its own location, with
// the rule of AddDays for the clock time. A day that the target month does
// not have moves into the next month, as time.AddDate does.
func AddMonths(t time.Time, n int) time.Time { return addDate(t, n, 0) }

// addDate does the calendar arithmetic of AddDays and AddMonths in UTC,
// where each midnight exists.
func addDate(t time.Time, months, days int) time.Time {
	loc := t.Location()
	year, month, day := t.Date()
	target := time.Date(year, month+time.Month(months), day+days, 0, 0, 0, 0, time.UTC)
	if t.Equal(StartOfDay(t, loc)) {
		return StartOfDay(target, loc)
	}
	return InZone(time.Date(target.Year(), target.Month(), target.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC), loc)
}

// InZone returns the wall clock of u in loc. u must be in UTC. A daylight
// saving change can skip that wall clock. time.Date can then move it to the
// day before. In that case the result is the zone transition, which keeps
// the date of u. A result on a later date stays: its zone ends months
// later, so that transition is not the skipped hour.
func InZone(u time.Time, loc *time.Location) time.Time {
	year, month, day := u.Date()
	t := time.Date(year, month, day, u.Hour(), u.Minute(), u.Second(), u.Nanosecond(), loc)
	y, m, d := t.Date()
	if time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Before(time.Date(year, month, day, 0, 0, 0, 0, time.UTC)) {
		if _, end := t.ZoneBounds(); !end.IsZero() {
			t = end
		}
	}
	return t
}

// FloatingBound is the inverse of FloatingLocal. It returns the UTC
// instant that has the local wall clock of t. A range filter compares a
// date-only value with the result, not with t. The start of a day gives
// midnight UTC of its date, also when a daylight saving change skips local
// midnight. The zero time stays zero, because a zero bound means "no bound".
func FloatingBound(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	l := t.Local()
	if l.Equal(StartOfDay(l, time.Local)) {
		return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
	}
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
}

// Moment returns t as a local moment. A date-only value gives local
// midnight of its date (FloatingLocal). Any other value gives t.Local().
// Every local accessor of a model calls it, so the rule has one form.
func Moment(t time.Time, dateOnly bool) time.Time {
	if dateOnly {
		return FloatingLocal(t)
	}
	return t.Local()
}

// WindowFor returns the window that applies to a value. A moment uses
// [from, to). A date-only value uses the bounds of FloatingBound.
func WindowFor(dateOnly bool, from, to time.Time) (time.Time, time.Time) {
	if !dateOnly {
		return from, to
	}
	return FloatingBound(from), FloatingBound(to)
}

// CoverWindow returns the smallest window that holds [from, to) and the
// date-only window of WindowFor. A query uses it to read the rows of both
// kinds. The caller then keeps each row with the window of its own kind.
// A zero bound stays zero.
func CoverWindow(from, to time.Time) (time.Time, time.Time) {
	ff, ft := FloatingBound(from), FloatingBound(to)
	if !from.IsZero() && ff.Before(from) {
		from = ff
	}
	if !to.IsZero() && ft.After(to) {
		to = ft
	}
	return from, to
}

// InWindow reports whether the value t is in [from, to). It uses the
// window of WindowFor for the kind of t. A zero bound is open.
func InWindow(t time.Time, dateOnly bool, from, to time.Time) bool {
	wf, wt := WindowFor(dateOnly, from, to)
	if !wf.IsZero() && t.Before(wf) {
		return false
	}
	return wt.IsZero() || t.Before(wt)
}

// CoverDateBounds returns the date text bounds of a query on a column
// that holds date-only text ("2006-01-02") and RFC 3339 UTC text. The
// bounds hold CoverWindow(from, to) for both forms of text. A zero bound
// gives "" (no bound), as RangeBound does. The caller then keeps each row
// with InWindow.
//
// A date text bound does not cut the RFC 3339 text of its own date:
// "2026-04-22T01:00:00Z" sorts after "2026-04-22". The lower bound is
// therefore the UTC date of the cover start. The upper bound is the UTC
// date of the cover end, or the next date when the cover end is after
// midnight UTC.
func CoverDateBounds(from, to time.Time) (string, string) {
	cf, ct := CoverWindow(from, to)
	var lo, hi string
	if !cf.IsZero() {
		lo = cf.UTC().Format(time.DateOnly)
	}
	if !ct.IsZero() {
		u := ct.UTC()
		day := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
		if u.After(day) {
			day = day.AddDate(0, 0, 1)
		}
		hi = day.Format(time.DateOnly)
	}
	return lo, hi
}

// Open bounds of a date text query that needs a value for each bound.
// Each stored date sorts after OpenDateFrom and before OpenDateTo. The
// fifth character of OpenDateTo is a digit, and the fifth character of a
// stored date is "-". OpenDateTo therefore sorts after the dates of the
// year 9999 too.
const (
	OpenDateFrom = "0000-01-01"
	OpenDateTo   = "99999"
)

// CoverDateRange is CoverDateBounds with OpenDateFrom and OpenDateTo for
// a zero bound. A query with a fixed "column >= ? AND column < ?" uses it.
func CoverDateRange(from, to time.Time) (string, string) {
	lo, hi := CoverDateBounds(from, to)
	if lo == "" {
		lo = OpenDateFrom
	}
	if hi == "" {
		hi = OpenDateTo
	}
	return lo, hi
}

// LocalMoment parses a stored date string (ParseDate) and returns it as a
// local moment. A date-only string gives local midnight of its date
// (FloatingLocal). An empty or a bad string gives the zero time.
func LocalMoment(s string) time.Time {
	t := ParseDate(s)
	if t.IsZero() {
		return t
	}
	return Moment(t, IsDateOnly(s))
}

// RangeBound formats a range bound as an RFC 3339 string in UTC, or "" for
// the zero time (no bound). The database compares the bound lexically
// with the UTC-stored strings, so the bound must be in UTC (issue #305).
func RangeBound(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ParseDate parses s as either a date-only string (YYYY-MM-DD) or an RFC 3339 datetime.
// Returns zero time if s is empty.
func ParseDate(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if p, err := time.Parse("2006-01-02", s); err == nil {
		return p
	}
	p, _ := time.Parse(time.RFC3339, s)
	return p
}

// ParseRecurrenceID parses a recurrence ID string in RFC 3339 or date-only
// (2006-01-02) format for all-day events. Date-only IDs resolve to midnight
// UTC (via dateOnlyLoc). That matches how all-day occurrences are stored
// (import records VALUE=DATE as midnight UTC). The ID then compares equal to
// the occurrence it identifies. In practice sync and import always normalise
// recurrence IDs to full UTC RFC 3339. The date-only branch is a defensive
// fallback.
func ParseRecurrenceID(id string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, id); err == nil {
		return t, nil
	}
	t, err := time.Parse("2006-01-02", id)
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, dateOnlyLoc), nil
}

// ParseDateTime parses s as an RFC 3339 datetime.
// Returns zero time if s is empty.
func ParseDateTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	p, _ := time.Parse(time.RFC3339, s)
	return p
}

// ParseTimeList parses a comma-separated string of RFC 3339 or date-only
// ("2006-01-02") timestamps into a slice of time.Time.
func ParseTimeList(s string) []time.Time {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]time.Time, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if t, err := time.Parse(time.RFC3339, p); err == nil {
			out = append(out, t)
		} else if t, err := time.Parse("2006-01-02", p); err == nil {
			// Parse date-only into midnight UTC (via dateOnlyLoc) to match how
			// all-day events are stored (import.go records VALUE=DATE as
			// midnight UTC). Using time.Local here would shift the instant by
			// the host offset, so an all-day EXDATE/RDATE would land on the
			// wrong UTC day and fail to match (or mis-add) the occurrence on
			// non-UTC hosts. dateOnlyLoc keeps the all-day signal for
			// SerializeTimeList without affecting the (instant-based) matching.
			out = append(out, time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, dateOnlyLoc))
		}
	}
	return out
}

// SerializeTimeList is the inverse of ParseTimeList. It formats a value as
// date-only ("2006-01-02") only when it carries the all-day marker
// (dateOnlyLoc, set by ParseTimeList for VALUE=DATE values). Every other value
// is formatted as full RFC 3339 so it round-trips as an iCal DATE-TIME. A
// timed occurrence that happens to fall on midnight UTC is included.
func SerializeTimeList(times []time.Time) string {
	if len(times) == 0 {
		return ""
	}
	parts := make([]string, len(times))
	for i, t := range times {
		if t.Location() == dateOnlyLoc {
			parts[i] = t.Format("2006-01-02")
		} else {
			parts[i] = t.UTC().Format(time.RFC3339)
		}
	}
	return strings.Join(parts, ",")
}

// sameListInstant reports whether a and b name one instant of a time list,
// to the second. The EXDATE and RDATE lists store whole seconds.
func sameListInstant(a, b time.Time) bool {
	return a.Truncate(time.Second).Equal(b.Truncate(time.Second))
}

// RemoveTimeFromList returns list with the first element at the instant of
// target removed (sameListInstant). Used to reverse a single EXDATE
// insertion. Soft-delete appends exactly one EXDATE per delete, so undo must
// drop exactly one. A drop of every match would discard a stored
// exclusion for the same slot (for example an imported EXDATE beside a
// detached override). Shared by the event, todo, and journal restore paths.
func RemoveTimeFromList(list []time.Time, target time.Time) []time.Time {
	out := make([]time.Time, 0, len(list))
	removed := false
	for _, t := range list {
		if !removed && sameListInstant(t, target) {
			removed = true
			continue
		}
		out = append(out, t)
	}
	return out
}

// TimeListHas reports whether list holds the instant of target. It uses the
// compare of RemoveTimeFromList (sameListInstant), so a check before an
// append keeps one copy of an EXDATE. RemoveTimeFromList removes one copy
// only.
func TimeListHas(list []time.Time, target time.Time) bool {
	for _, t := range list {
		if sameListInstant(t, target) {
			return true
		}
	}
	return false
}

// JoinCategoryList joins category values into a single comma-separated string.
// It backslash-escapes any backslash or comma inside an individual value. The
// result is then an exact inverse of ParseCategoryList. This keeps a category
// that legitimately contains a comma (for example "Foo, Bar") as one value
// across the in-memory comma-joined representation. Empty/whitespace-only
// values are dropped.
func JoinCategoryList(cats []string) string {
	parts := make([]string, 0, len(cats))
	for _, c := range cats {
		if c = strings.TrimSpace(c); c != "" {
			parts = append(parts, escapeCategory(c))
		}
	}
	return strings.Join(parts, ",")
}

func escapeCategory(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, ",", `\,`)
	return s
}

// ParseCategoryList splits a comma-separated string produced by
// JoinCategoryList into trimmed non-empty values. Commas escaped as "\," are
// treated as part of a value rather than separators, and "\\" decodes to a
// single backslash.
func ParseCategoryList(s string) []string {
	if s == "" {
		return nil
	}
	var (
		out     []string
		b       strings.Builder
		escaped bool
	)
	flush := func() {
		if v := strings.TrimSpace(b.String()); v != "" {
			out = append(out, v)
		}
		b.Reset()
	}
	for _, r := range s {
		switch {
		case escaped:
			b.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == ',':
			flush()
		default:
			b.WriteRune(r)
		}
	}
	if escaped {
		// Trailing lone backslash: preserve it literally.
		b.WriteByte('\\')
	}
	flush()
	return out
}
