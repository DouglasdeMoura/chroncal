package main

// The flag-parse and validation helpers in this file are shared by the
// event, todo, and journal commands. The name reflects where the code
// came from, not its only caller.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/douglasdemoura/chroncal/internal/app"
	"github.com/douglasdemoura/chroncal/internal/duration"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/recurrence"
)

// resolveEventOccurrence looks up an event by ID, UID, or UID plus
// recurrence-id. When no override row exists, it returns the generated
// occurrence from the series master. createOverride is true in that case
// so event update can call UpdateInstance. viaCalendar reports that the
// lookup found the occurrence through calendarID, so that calendar names
// the series and not a move target.
//
// Two calendars can hold the same UID (issue #842). calendarID names the
// calendar of the series for a UID reference: the override or the master of
// that calendar is the target. A calendar that holds no series of the UID
// names a move target instead. The lookup then runs without it, and the
// service refuses the move of one occurrence with its hint. When that lookup
// cannot choose the series, the error names calendarLabel as a calendar with
// no series of the UID.
func resolveEventOccurrence(ctx context.Context, a *app.App, ref, recurrenceID string, calendarID int64, calendarLabel string, acceptsCalendar bool) (e event.Event, createOverride, viaCalendar bool, err error) {
	if recurrenceID == "" {
		e, err := resolveEventFor(ctx, a, ref, "", false)
		return e, false, false, err
	}
	if _, parseErr := strconv.ParseInt(ref, 10, 64); parseErr == nil {
		e, err := resolveEventFor(ctx, a, ref, recurrenceID, acceptsCalendar)
		return e, false, false, err
	}
	// One lookup gives the master of the series and the stored override of the
	// occurrence. That override is the row beside the master, or a legacy
	// override in another calendar. A generated occurrence would overwrite that
	// row. The named calendar comes first; a calendar with no series of the UID
	// names a move target, so the lookup runs again with no calendar. With no
	// live master anywhere, the row is an orphan instance.
	scopes := []int64{0}
	if calendarID != 0 {
		scopes = []int64{calendarID, 0}
	}
	for _, scope := range scopes {
		master, override, err := a.Events.SeriesOccurrence(ctx, scope, ref, recurrenceID)
		switch {
		case err == nil && override != nil:
			return *override, false, scope != 0, nil
		case err == nil:
			occ, create, err := generatedOccurrence(master, ref, recurrenceID)
			return occ, create, scope != 0, err
		case !errors.Is(err, sql.ErrNoRows):
			return event.Event{}, false, false, ambiguousSeriesErrFor(err, ref, calendarID, calendarLabel, scope != 0, acceptsCalendar)
		}
		if scope != 0 {
			// The named calendar can hold its own master in the trash. Its
			// rows then belong to that series, so the lookup must not fall
			// back to the series of another calendar.
			inTrash, err := a.Events.MasterInTrash(ctx, scope, ref)
			if err != nil {
				return event.Event{}, false, false, err
			}
			if inTrash {
				return event.Event{}, false, false, errInvalidInputf("the series %s is in the trash in calendar %q; restore the series first (chroncal event restore)", ref, calendarLabel)
			}
		}
	}
	// An orphan row of the --calendar calendar comes first, and that
	// calendar names the row.
	if calendarID != 0 {
		e, err = a.Events.OrphanOccurrence(ctx, calendarID, ref, recurrenceID)
		if err == nil {
			return e, false, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return event.Event{}, false, false, notFoundErrFor(err, "event", ref, acceptsCalendar)
		}
	}
	e, err = a.Events.OrphanOccurrence(ctx, 0, ref, recurrenceID)
	if err != nil {
		return event.Event{}, false, false, notFoundErrFor(err, "event", ref, acceptsCalendar)
	}
	if calendarID != 0 {
		// The orphan row lives in another calendar. --calendar must not turn
		// the edit of one occurrence into a move, so the edit stops and
		// names the calendar of the row.
		return event.Event{}, false, false, errInvalidInputf("calendar %q holds no row of event %s at %s; the row is in calendar %q, so name that calendar with --calendar",
			calendarLabel, ref, recurrenceID, calendarName(ctx, a, e.CalendarID))
	}
	return e, false, false, nil
}

// ambiguousSeriesErr maps a lookup error of a UID reference. inCalendar
// reports that the lookup in the --calendar calendar found the ambiguity.
// That calendar holds legacy rows of a UID with two live masters, and the
// rows belong to no series. Else the --calendar calendar holds no series
// of the UID, and the lookup with no calendar found two live masters. The
// generic hint ("pass --calendar NAME") would repeat what the user did.
func ambiguousSeriesErr(err error, ref string, calendarID int64, calendarName string, inCalendar bool) error {
	if calendarID != 0 && errors.Is(err, event.ErrAmbiguousUID) {
		if inCalendar {
			return errInvalidInputf("the rows of event %s in calendar %q belong to no series, because two calendars hold a live master of the UID; use the ID of the row", ref, calendarName)
		}
		return errInvalidInputf("calendar %q holds no series of event %s, and the UID is in more than one calendar; use the ID of the row, or name the calendar of the series with --calendar", calendarName, ref)
	}
	return notFoundErr(err, "event", ref)
}

// ambiguousSeriesErrFor is ambiguousSeriesErr for a command that may accept
// --calendar (see notFoundErrFor).
func ambiguousSeriesErrFor(err error, ref string, calendarID int64, calendarName string, inCalendar, acceptsCalendar bool) error {
	if calendarID != 0 {
		return ambiguousSeriesErr(err, ref, calendarID, calendarName, inCalendar)
	}
	return notFoundErrFor(err, "event", ref, acceptsCalendar)
}

// generatedOccurrence builds the occurrence of master at recurrenceID
// for an edit that creates the override.
func generatedOccurrence(master event.Event, ref, recurrenceID string) (event.Event, bool, error) {
	at, err := parseRFC3339Flag("recurrence-id", recurrenceID)
	if err != nil {
		return event.Event{}, false, err
	}
	occ, ok := generatedEventOccurrence(master, at)
	if !ok {
		return event.Event{}, false, errInvalidInputf("--recurrence-id %s is not an occurrence of event %s", at.Format(time.RFC3339), ref)
	}
	return occ, true, nil
}

func generatedEventOccurrence(master event.Event, at time.Time) (event.Event, bool) {
	want := at.UTC().Format(time.RFC3339)
	from := at.UTC()
	to := from.Add(time.Second)
	for _, inst := range recurrence.ExpandEvent(master, from, to) {
		if inst.InstanceTime.UTC().Format(time.RFC3339) != want {
			continue
		}
		e := inst.Event
		if !e.EndTime.IsZero() {
			e.EndTime = inst.InstanceTime.Add(e.EndTime.Sub(e.StartTime))
		}
		e.StartTime = inst.InstanceTime
		e.RecurrenceID = want
		return e, true
	}
	return event.Event{}, false
}

func parseRFC3339Flag(flag, value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}, errInvalidInputf("--%s: invalid RFC 3339 timestamp %q", flag, value)
	}
	return t.UTC(), nil
}

// startTime is the event's start time. When a date-only value (YYYY-MM-DD) is
// provided for a timed event, the start time's hour and minute are overlaid onto
// the parsed date. EXDATE/RDATE values then match the recurrence instance time
// per RFC 5545 Section 3.8.5.1.
func parseDateFlags(flags []string, tz string, startTime time.Time) (string, error) {
	loc := time.Local
	if tz != "" {
		var err error
		loc, err = time.LoadLocation(tz)
		if err != nil {
			return "", fmt.Errorf("load timezone %q: %w", tz, err)
		}
	}
	var out []string
	for _, val := range flags {
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		var t time.Time
		var err error
		dateOnly := false
		for _, layout := range []string{
			time.RFC3339,
			"2006-01-02T15:04",
			"2006-01-02",
		} {
			if layout == time.RFC3339 {
				t, err = time.Parse(layout, val)
			} else {
				t, err = time.ParseInLocation(layout, val, loc)
			}
			if err == nil {
				if layout == "2006-01-02" {
					dateOnly = true
				}
				break
			}
		}
		if err != nil {
			return "", errInvalidInputf("parse date %q: expected YYYY-MM-DD or YYYY-MM-DDTHH:MM", val)
		}
		// For date-only values on timed events, overlay the event's start
		// time so that the EXDATE/RDATE matches the recurrence instance.
		if dateOnly && !startTime.IsZero() {
			stIn := startTime.In(loc)
			t = time.Date(t.Year(), t.Month(), t.Day(), stIn.Hour(), stIn.Minute(), stIn.Second(), 0, loc)
		}
		// For date-only values with no start time (todos), preserve
		// the date-only format so export emits VALUE=DATE correctly.
		if dateOnly && startTime.IsZero() {
			out = append(out, t.Format("2006-01-02"))
		} else {
			out = append(out, t.UTC().Format(time.RFC3339))
		}
	}
	return strings.Join(out, ","), nil
}

// parseOrganizerFlag parses the --organizer flag into an Attendee with Organizer=true.
// Accepts email or "Name <email>".
func parseOrganizerFlag(val string) model.Attendee {
	var name, email string
	if idx := strings.Index(val, "<"); idx >= 0 {
		name = strings.TrimSpace(val[:idx])
		email = strings.TrimRight(val[idx+1:], ">")
	} else {
		email = val
	}
	return model.Attendee{
		Email:      email,
		Name:       name,
		Role:       "CHAIR",
		RSVPStatus: "ACCEPTED",
		Organizer:  true,
	}
}

// relationXTokenPattern matches an RFC 5545 x-name, for example
// "X-APPLE-SOMETHING". A server may send a RELTYPE outside the three named
// values, and the database stores the token as it arrives. The flag parser
// accepts an x-name so a user can write that relation back. Without it, a
// --related-to edit drops a stored x-name relation and the next push sends
// the shortened body to the server.
var relationXTokenPattern = regexp.MustCompile(`^X-[A-Z0-9-]+$`)

// parseRelationFlags parses --related-to flag values into Relation models.
// Each value can be:
//   - A UID: "some-event-uid" (defaults to RELTYPE=PARENT)
//   - "RELTYPE:uid": "PARENT:uid", "CHILD:uid", "SIBLING:uid"
//   - "X-NAME:uid": an x-name RELTYPE, for example "X-APPLE-THING:uid"
//
// A prefix outside those values stays part of the UID. A URN UID such as
// "urn:uuid:1234" therefore keeps its scheme.
func parseRelationFlags(flags []string) ([]model.Relation, error) {
	validTypes := map[string]bool{"PARENT": true, "CHILD": true, "SIBLING": true}
	var out []model.Relation
	for _, val := range flags {
		relType := "PARENT"
		uid := val
		if idx := strings.Index(val, ":"); idx > 0 {
			prefix := strings.ToUpper(val[:idx])
			if validTypes[prefix] || relationXTokenPattern.MatchString(prefix) {
				relType = prefix
				uid = val[idx+1:]
			}
		}
		if uid == "" {
			return nil, errInvalidInputf("--related-to %q: UID must not be empty", val)
		}
		out = append(out, model.Relation{RelType: relType, RelUID: uid})
	}
	return out, nil
}

// parseAttendeeFlags parses --attendee flag values into Attendee models.
// Each value can be:
//   - An email address: "user@example.com"
//   - "Name <email>": "Alice <alice@example.com>"
func parseAttendeeFlags(flags []string) []model.Attendee {
	out := make([]model.Attendee, 0, len(flags))
	for _, val := range flags {
		var name, email string
		if idx := strings.Index(val, "<"); idx >= 0 {
			name = strings.TrimSpace(val[:idx])
			email = strings.TrimRight(val[idx+1:], ">")
		} else {
			email = val
		}
		out = append(out, model.Attendee{
			Email:      email,
			Name:       name,
			Role:       "REQ-PARTICIPANT",
			RSVPStatus: "NEEDS-ACTION",
		})
	}
	return out
}

// mergeAttendeeUpdate computes the attendee set to persist on a partial update.
//
// Organizer and attendees share one storage table, but ReplaceAttendees is a
// full replace. A slice from only the flags that were passed wipes the other
// kind of row (issue #461). So each --flag replaces only its own kind of row.
// When --attendee is absent, the stored non-organizer attendees are kept.
// When --organizer is absent, the stored organizer is kept.
// Both flags together are a full replace. --organizer "" clears it.
func mergeAttendeeUpdate(existing []model.Attendee, attendeeChanged bool, newAttendees []model.Attendee, organizerChanged bool, organizer string) []model.Attendee {
	out := make([]model.Attendee, 0, len(existing)+len(newAttendees)+1)
	if attendeeChanged {
		out = append(out, newAttendees...)
	} else {
		for _, a := range existing {
			if !a.Organizer {
				out = append(out, a)
			}
		}
	}
	if organizerChanged {
		if organizer != "" {
			out = append(out, parseOrganizerFlag(organizer))
		}
	} else {
		for _, a := range existing {
			if a.Organizer {
				out = append(out, a)
			}
		}
	}
	return out
}

// parseAlarmFlags parses --alarm flag values into Alarm models.
//
// Simple format (backward compatible):
//
//	"-PT15M"              → DISPLAY, 15min before start
//	"EMAIL:-PT1H"         → EMAIL, 1h before start
//
// Extended format (duration triggers only):
//
//	"ACTION:TRIGGER:DESC:REPEAT:DURATION:RELATED:ATTENDEES"
//	"DISPLAY:-PT30M::3:PT5M:END"                          → repeat 3x every 5min, relative to END
//	"EMAIL:-PT1H:::::alice@example.com,bob@example.com"    → EMAIL with attendees
//
// Extended format is only available for duration triggers (prefix -, +, or P).
// Absolute RFC 3339 triggers do not support additional fields.
func parseAlarmFlags(flags []string) ([]model.Alarm, error) {
	var out []model.Alarm
	warnedMissingSMTP := false
	for _, val := range flags {
		a, err := parseOneAlarm(val)
		if err != nil {
			return nil, err
		}
		if a.Action == "EMAIL" && !warnedMissingSMTP && !smtpConfiguredForEmailAlarms() {
			fmt.Fprintf(os.Stderr, "chroncal: warning: EMAIL alarm added without SMTP configuration (set CHRONCAL_SMTP_HOST or [smtp].host); alarm will behave as DISPLAY until SMTP is configured\n")
			warnedMissingSMTP = true
		}
		if a.Action == "EMAIL" && len(a.Attendees) == 0 {
			fmt.Fprintf(os.Stderr, "chroncal: warning: EMAIL alarm has no attendees (RFC 5545 requires at least one; alarm will behave as DISPLAY)\n")
		}
		out = append(out, a)
	}
	return out, nil
}

func smtpConfiguredForEmailAlarms() bool {
	return strings.TrimSpace(cfg.SMTP.Host) != ""
}

// The help renders once at package load, from the joined lists the
// model exports, so it stays in lockstep with the model sets.
var alarmFlagHelp = `alarm in format [ACTION:]TRIGGER[:DESC:REPEAT:DURATION:RELATED:ATTENDEES]; ACTION is one of ` +
	model.AlarmActionsList() + ` (default ` + model.DefaultAlarmAction + `); extended fields are optional, e.g. "DISPLAY:-PT30M::3:PT5M:END" or "EMAIL:-PT1H:::::user@example.com"; repeatable`

// clearForeignAlarmsHelp documents the escape from the carry-over rule.
// The --alarm flag cannot state an action this app does not fire, so an
// update keeps those rows by default.
const clearForeignAlarmsHelp = `delete the stored alarms this app cannot fire, such as a server "no reminder" sentinel or the alarm of another client; the default keeps them, because an --alarm edit cannot state them`

func parseOneAlarm(val string) (model.Alarm, error) {
	action := model.DefaultAlarmAction
	rest := val

	// Check for ACTION: prefix
	if idx := strings.Index(val, ":"); idx > 0 {
		prefix := strings.ToUpper(val[:idx])
		// Only a fireable action is a valid prefix. The CLI creates local
		// alarms, and a local alarm must be one the engine can fire. A
		// sync-only action (issue #579) enters the database from import
		// alone.
		if model.FireableAlarmAction(prefix) {
			action = prefix
			rest = val[idx+1:]
		}
	}

	if rest == "" {
		return model.Alarm{}, fmt.Errorf("alarm %q: missing trigger value", val)
	}

	// Determine if the trigger is a duration (can have extended fields) or
	// an absolute datetime (no extended fields, since RFC 3339 contains colons).
	isDuration := rest[0] == '-' || rest[0] == '+' || rest[0] == 'P'

	a := model.Alarm{
		Action:      action,
		Description: "Reminder",
		Related:     model.DefaultAlarmRelated,
	}

	if !isDuration {
		// Absolute trigger — no splitting on colons.
		if err := validateAlarmTrigger(rest); err != nil {
			return model.Alarm{}, fmt.Errorf("alarm %q: %w", val, err)
		}
		// Normalize RFC 3339 to iCal UTC format for consistent storage.
		if t, err := time.Parse(time.RFC3339, rest); err == nil {
			a.TriggerValue = t.UTC().Format("20060102T150405Z")
		} else {
			a.TriggerValue = rest // Already iCal format or other valid form.
		}
		return a, nil
	}

	// Duration trigger — split into positional fields.
	// Fields: trigger, description, repeat, duration, related, attendees
	parts := strings.SplitN(rest, ":", 6)
	a.TriggerValue = parts[0]

	if err := validateAlarmTrigger(a.TriggerValue); err != nil {
		return model.Alarm{}, fmt.Errorf("alarm %q: %w", val, err)
	}

	// Parse optional fields from the extended format.
	if len(parts) > 1 && parts[1] != "" {
		a.Description = parts[1]
	}
	if len(parts) > 2 && parts[2] != "" {
		r, err := strconv.Atoi(parts[2])
		if err != nil || r < 0 || r > model.MaxAlarmRepeat {
			return model.Alarm{}, fmt.Errorf("alarm %q: invalid repeat count %q (0-%d)", val, parts[2], model.MaxAlarmRepeat)
		}
		a.Repeat = r
	}
	if len(parts) > 3 && parts[3] != "" {
		if !model.ValidAlarmDuration(parts[3]) {
			return model.Alarm{}, fmt.Errorf("alarm %q: repeat duration %q must be a positive RFC 5545 duration within the supported range", val, parts[3])
		}
		a.Duration = parts[3]
	}
	if len(parts) > 4 && parts[4] != "" {
		rel := strings.ToUpper(parts[4])
		if !model.ValidAlarmRelated(rel) {
			return model.Alarm{}, fmt.Errorf("alarm %q: related must be one of %s, got %q", val, model.AlarmRelatedValuesList(), parts[4])
		}
		a.Related = rel
	}
	if len(parts) > 5 && parts[5] != "" {
		for _, email := range strings.Split(parts[5], ",") {
			email = strings.TrimSpace(email)
			if email == "" {
				continue
			}
			if !strings.Contains(email, "@") {
				return model.Alarm{}, fmt.Errorf("alarm %q: invalid attendee email %q", val, email)
			}
			a.Attendees = append(a.Attendees, model.AlarmAttendee{Email: email})
		}
	}

	// Cross-field validation per RFC 5545.
	if !a.RepeatPaired() {
		return model.Alarm{}, fmt.Errorf("alarm %q: REPEAT and DURATION must be specified together", val)
	}

	return a, nil
}

// parseAttachFlags parses --attach flag values into Attachment models.
// Each value can be:
//   - A file path (read as blob, MIME inferred from extension)
//   - "mime/type:path" (blob with explicit MIME)
//   - A URL that contains "://" (URI attachment)
//   - "mime/type:url" (URI with explicit MIME)
func parseAttachFlags(flags []string) ([]model.Attachment, error) {
	var out []model.Attachment
	for _, val := range flags {
		var fmttype, target string

		// Check for explicit MIME prefix like "application/pdf:/path/to/file"
		if idx := strings.Index(val, ":"); idx > 0 {
			prefix := val[:idx]
			if strings.Contains(prefix, "/") && !strings.Contains(prefix, "://") {
				fmttype = prefix
				target = val[idx+1:]
			} else {
				target = val
			}
		} else {
			target = val
		}

		if strings.Contains(target, "://") {
			// URI attachment
			out = append(out, model.Attachment{URI: target, FmtType: fmttype})
		} else {
			// File path: read as blob. Check the kind and the size before
			// the read. An open of a named pipe blocks, and the import
			// refuses an inline attachment over the limit.
			info, err := os.Stat(target)
			if err != nil {
				return nil, fmt.Errorf("read attachment %q: %w", target, err)
			}
			if !info.Mode().IsRegular() {
				return nil, errInvalidInputf("attachment %q is not a regular file", target)
			}
			if info.Size() > model.MaxInlineAttachmentBytes {
				return nil, errInvalidInputf("attachment %q is larger than 1 MB; attach a link to it instead", target)
			}
			data, err := os.ReadFile(target)
			if err != nil {
				return nil, fmt.Errorf("read attachment %q: %w", target, err)
			}
			if len(data) > model.MaxInlineAttachmentBytes {
				return nil, errInvalidInputf("attachment %q is larger than 1 MB; attach a link to it instead", target)
			}
			if fmttype == "" {
				fmttype = mime.TypeByExtension(filepath.Ext(target))
			}
			out = append(out, model.Attachment{
				Data:     data,
				Filename: filepath.Base(target),
				FmtType:  fmttype,
			})
		}
	}
	if model.InlineBytes(out) > model.MaxInlineAttachmentsTotalBytes {
		return nil, errInvalidInputf("the attached files are larger than 4 MB together; attach links instead")
	}
	return out, nil
}

// applyBusyFreeFlags maps the friendly --busy/--free aliases to --transparency.
// Busy is OPAQUE and Free is TRANSPARENT. Both at once is an error.
func applyBusyFreeFlags(cmd *cobra.Command, transp *string, busy, free bool) error {
	if busy && free {
		return errInvalidInputf("--busy and --free are mutually exclusive")
	}
	if busy {
		*transp = "OPAQUE"
		_ = cmd.Flags().Set("transparency", "OPAQUE")
	}
	if free {
		*transp = "TRANSPARENT"
		_ = cmd.Flags().Set("transparency", "TRANSPARENT")
	}
	return nil
}

// validateEventEnums checks that status, class, transparency, and priority
// values are valid per RFC 5545. Empty strings are allowed (defaults apply).
func validateEventEnums(status, class, transp string, priority int64) error {
	if status != "" {
		switch strings.ToUpper(status) {
		case "TENTATIVE", "CONFIRMED", "CANCELLED":
		default:
			return errInvalidInputf("invalid --status %q: must be TENTATIVE, CONFIRMED, or CANCELLED", status)
		}
	}
	if class != "" {
		switch strings.ToUpper(class) {
		case "PUBLIC", "PRIVATE", "CONFIDENTIAL":
		default:
			return errInvalidInputf("invalid --class %q: must be PUBLIC, PRIVATE, or CONFIDENTIAL", class)
		}
	}
	if transp != "" {
		switch strings.ToUpper(transp) {
		case "OPAQUE", "TRANSPARENT":
		default:
			return errInvalidInputf("invalid --transparency %q: must be OPAQUE or TRANSPARENT", transp)
		}
	}
	if priority < 0 || priority > 9 {
		return errInvalidInputf("invalid --priority %d: must be 0-9", priority)
	}
	return nil
}

// validateRRule checks that an RRULE value contains a valid FREQ per RFC 5545
// Section 3.3.10. Empty string is allowed (optional field).
func validateRRule(rrule string) error {
	if rrule == "" {
		return nil
	}
	validFreqs := map[string]bool{
		"SECONDLY": true, "MINUTELY": true, "HOURLY": true,
		"DAILY": true, "WEEKLY": true, "MONTHLY": true, "YEARLY": true,
	}
	for _, part := range strings.Split(strings.ToUpper(rrule), ";") {
		if strings.HasPrefix(part, "FREQ=") {
			freq := strings.TrimPrefix(part, "FREQ=")
			if !validFreqs[freq] {
				return errInvalidInputf("invalid --rrule FREQ=%s: must be one of SECONDLY, MINUTELY, HOURLY, DAILY, WEEKLY, MONTHLY, YEARLY", freq)
			}
			return nil
		}
	}
	return errInvalidInputf("invalid --rrule %q: must contain FREQ= (e.g. FREQ=WEEKLY;BYDAY=MO)", rrule)
}

// parseExdateRdateFlags parses the values of one recurrence-date flag. The
// flag argument is the long name without the leading dashes, for example
// "exception-date-times". The function tags a parse failure with code
// "invalid_input" and names the flag in the message. Pass the start time in
// startTime so date-only values inherit it, as parseDateFlags describes.
func parseExdateRdateFlags(flag string, values []string, tz string, startTime time.Time) (string, error) {
	parsed, err := parseDateFlags(values, tz, startTime)
	if err != nil {
		return "", errInvalidInputf("--%s: %v", flag, err)
	}
	return parsed, nil
}

// validateGeo checks that a GEO value is "lat;lon" with valid ranges per
// RFC 5545 Section 3.8.1.6. Empty string is allowed (optional field).
func validateGeo(geo string) error {
	if geo == "" {
		return nil
	}
	parts := strings.SplitN(geo, ";", 2)
	if len(parts) != 2 {
		return errInvalidInputf("invalid --geo %q: must be lat;lon (e.g. 37.386;-122.083)", geo)
	}
	lat, err := strconv.ParseFloat(parts[0], 64)
	if err != nil {
		return errInvalidInputf("invalid --geo latitude %q: must be a number", parts[0])
	}
	lon, err := strconv.ParseFloat(parts[1], 64)
	if err != nil {
		return errInvalidInputf("invalid --geo longitude %q: must be a number", parts[1])
	}
	if lat < -90 || lat > 90 {
		return errInvalidInputf("invalid --geo latitude %.6f: must be between -90 and 90", lat)
	}
	if lon < -180 || lon > 180 {
		return errInvalidInputf("invalid --geo longitude %.6f: must be between -180 and 180", lon)
	}
	return nil
}

// validateURL checks that a URL has a scheme per RFC 3986. Empty string is
// allowed (optional field).
func validateURL(u string) error {
	return validateURLFlag("--url", u)
}

// validateURLFlag checks a link that the flag named flag gives. The error
// names that flag.
func validateURLFlag(flag, u string) error {
	if u == "" {
		return nil
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return errInvalidInputf("invalid %s %q: %v", flag, u, err)
	}
	if parsed.Scheme == "" {
		return errInvalidInputf("invalid %s %q: must include a scheme (e.g. https://example.com)", flag, u)
	}
	return nil
}

// validateAlarmTrigger checks that a trigger value is a valid ISO 8601
// duration (e.g. -PT15M, P1D) or an absolute RFC 3339 datetime per
// RFC 5545 Section 3.8.6.3.
func validateAlarmTrigger(trigger string) error {
	if trigger == "" {
		return errInvalidInputf("alarm trigger must not be empty")
	}
	// The CLI accepts a strict subset of model.ParseableAlarmTrigger:
	// durations, compact UTC, and RFC 3339. The CLI does not accept a
	// compact floating time (no trailing Z). The flag has no TZID
	// context, the value would store raw, and export would emit
	// invalid iCal (issue #572 documents that failure). The duration
	// error carries the reason. A well-formed duration can fail the
	// range check, and a generic message would misdescribe that
	// rejection.
	if model.AlarmTriggerIsDuration(trigger) {
		if err := duration.Validate(trigger); err != nil {
			return errInvalidInputf("invalid alarm trigger: %v (use an ISO 8601 duration such as -PT15M, or an RFC 3339 datetime)", err)
		}
		return nil
	}
	if _, err := model.ParseAbsoluteTimeUTC(trigger); err == nil {
		return nil
	}
	// ParseAbsoluteTime accepts one more layout than the strict parser
	// above: the compact floating form. A value that reaches here and
	// parses is therefore floating.
	if _, err := model.ParseAbsoluteTime(trigger, ""); err == nil {
		return errInvalidInputf("invalid alarm trigger %q: a floating time has no timezone; add a Z suffix or use an RFC 3339 datetime with an offset", trigger)
	}
	return errInvalidInputf("invalid alarm trigger %q (use an ISO 8601 duration such as -PT15M, or an RFC 3339 datetime)", trigger)
}

// validateEventType checks the friendly --type value.
func validateEventType(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "event", "focus", "ooo", "out-of-office", "out_of_office", "out of office", "birthday":
		return nil
	default:
		return errInvalidInputf("invalid --type %q: must be event, focus, ooo, or birthday", v)
	}
}
