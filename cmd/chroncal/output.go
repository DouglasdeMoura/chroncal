package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/mattn/go-runewidth"

	"github.com/douglasdemoura/chroncal/internal/alarm"
	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/termcolor"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
	"github.com/douglasdemoura/chroncal/internal/todo"
)

func compactTableColorEnabled(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

type jsonEvent struct {
	ID             int64            `json:"id"`
	UID            string           `json:"uid"`
	CalendarID     int64            `json:"calendar_id"`
	Title          string           `json:"title"`
	Description    string           `json:"description,omitempty"`
	Location       string           `json:"location,omitempty"`
	StartTime      string           `json:"start_time"`
	EndTime        string           `json:"end_time"`
	AllDay         bool             `json:"all_day"`
	RecurrenceRule string           `json:"recurrence_rule,omitempty"`
	Timezone       string           `json:"timezone,omitempty"`
	Status         string           `json:"status"`
	Transp         string           `json:"transp"`
	Sequence       int64            `json:"sequence"`
	Priority       int64            `json:"priority,omitempty"`
	Class          string           `json:"class"`
	URL            string           `json:"url,omitempty"`
	ConferenceURI  string           `json:"conference_uri,omitempty"`
	MeetingNote    string           `json:"meeting_note,omitempty"`
	EventType      string           `json:"event_type,omitempty"`
	Categories     string           `json:"categories,omitempty"`
	ExDates        string           `json:"exdates,omitempty"`
	RDates         string           `json:"rdates,omitempty"`
	RecurrenceID   string           `json:"recurrence_id,omitempty"`
	InstanceTime   string           `json:"instance_time,omitempty"`
	Geo            string           `json:"geo,omitempty"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      string           `json:"updated_at"`
	DeletedAt      string           `json:"deleted_at,omitempty"`
	Alarms         []jsonAlarm      `json:"alarms,omitempty"`
	Attendees      []jsonAttendee   `json:"attendees,omitempty"`
	Attachments    []jsonAttachment `json:"attachments,omitempty"`
	Comments       []string         `json:"comments,omitempty"`
	Contacts       []string         `json:"contacts,omitempty"`
	Resources      []string         `json:"resources,omitempty"`
	Relations      []jsonRelation   `json:"relations,omitempty"`
	// DefaultAlarms explains the default alarms for this event and whether
	// the check loop applies them (issue #815). Only "event get" fills it,
	// because it needs extra queries per event.
	DefaultAlarms *jsonDefaultAlarms `json:"default_alarms,omitempty"`
}

// jsonDefaultAlarms is the default-alarm status of one event. Specs is the
// effective spec list. Source is "calendar" when the calendar sets its own
// list and "global" when it inherits the configuration. Applied tells whether
// the check loop fires the specs. Suppressed names the reason when it does
// not.
type jsonDefaultAlarms struct {
	Specs      []string `json:"specs"`
	Source     string   `json:"source"`
	Applied    bool     `json:"applied"`
	Suppressed string   `json:"suppressed,omitempty"`
}

type jsonAlarm struct {
	ID           int64               `json:"id"`
	Action       string              `json:"action"`
	TriggerValue string              `json:"trigger_value"`
	Description  string              `json:"description"`
	Summary      string              `json:"summary,omitempty"`
	Repeat       int                 `json:"repeat,omitempty"`
	Duration     string              `json:"duration,omitempty"`
	Related      string              `json:"related,omitempty"`
	Attendees    []jsonAlarmAttendee `json:"attendees,omitempty"`
}

type jsonAlarmAttendee struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type jsonAttendee struct {
	ID         int64  `json:"id"`
	Email      string `json:"email"`
	Name       string `json:"name,omitempty"`
	RSVPStatus string `json:"rsvp_status"`
	Role       string `json:"role"`
	Organizer  bool   `json:"organizer,omitempty"`
}

type jsonAttachment struct {
	URI     string `json:"uri"`
	FmtType string `json:"fmttype,omitempty"`
}

type jsonRelation struct {
	RelType string `json:"rel_type"`
	RelUID  string `json:"rel_uid"`
}

func toJSONAlarmAttendees(attendees []model.AlarmAttendee) []jsonAlarmAttendee {
	if len(attendees) == 0 {
		return nil
	}
	out := make([]jsonAlarmAttendee, len(attendees))
	for i, a := range attendees {
		out[i] = jsonAlarmAttendee{Email: a.Email, Name: a.Name}
	}
	return out
}

type jsonCalendar struct {
	AlarmsMuted   bool   `json:"alarms_muted"`
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Color         string `json:"color"`
	Description   string `json:"description,omitempty"`
	OwnerEmail    string `json:"owner_email,omitempty"`
	IsDefault     bool   `json:"is_default,omitempty"`
	AccountID     int64  `json:"account_id,omitempty"`
	AccountName   string `json:"account_name,omitempty"`
	RemoteURL     string `json:"remote_url,omitempty"`
	RemoteAccess  string `json:"remote_access,omitempty"`
	LastSyncAt    string `json:"last_sync_at,omitempty"`
	LastSyncError string `json:"last_sync_error,omitempty"`
	// LastSyncOK reports whether the last sync of a linked calendar was
	// clean. A failed sync keeps last_sync_at (issue #886), so a time alone
	// does not tell. A local calendar has no value.
	LastSyncOK *bool `json:"last_sync_ok,omitempty"`
	Hidden     bool  `json:"hidden,omitempty"`
	// LocalPath is the directory of .ics files that feeds the calendar
	// (issue #809). Empty when the calendar has no directory.
	LocalPath string `json:"local_path,omitempty"`
	// DefaultAlarms is the raw per-calendar default-alarm setting
	// (issue #815). A nil value inherits the global [alarms] default. An
	// empty string means default alarms are off for the calendar.
	// Otherwise it is the comma-separated spec list.
	DefaultAlarms *string `json:"default_alarms"`
	CreatedAt     string  `json:"created_at"`
	UpdatedAt     string  `json:"updated_at"`
}

// trashMark prefixes the title of a row in the trash in the text output of
// a list with --include-deleted. The JSON output has deleted_at instead.
const trashMark = "[trash] "

// trashMarked returns title with trashMark when deletedAt is set.
func trashMarked(title string, deletedAt *time.Time) string {
	if deletedAt == nil {
		return title
	}
	return trashMark + title
}

// jsonInstanceTime names the occurrence of an item in a list: the
// RECURRENCE-ID of an occurrence or an override that the expansion gives,
// in UTC RFC 3339. It returns "" for another item. An event takes the value
// as --recurrence-id. A stored override keeps its own form in
// recurrence_id, and a lookup of a todo or a journal override needs that
// form.
func jsonInstanceTime(recurrenceTime time.Time) string {
	if recurrenceTime.IsZero() {
		return ""
	}
	return recurrenceTime.UTC().Format(time.RFC3339)
}

// jsonDeletedAt formats the soft-delete time of a row in the trash. It
// returns "" for a live row.
func jsonDeletedAt(deletedAt *time.Time) string {
	if deletedAt == nil {
		return ""
	}
	return deletedAt.UTC().Format(time.RFC3339)
}

func toJSONEvent(e event.Event) jsonEvent {
	je := jsonEvent{
		ID:             e.ID,
		UID:            e.UID,
		CalendarID:     e.CalendarID,
		Title:          e.Title,
		Description:    e.Description,
		Location:       e.Location,
		StartTime:      e.StartTime.UTC().Format(time.RFC3339),
		EndTime:        e.EndTime.UTC().Format(time.RFC3339),
		AllDay:         e.AllDay,
		RecurrenceRule: e.RecurrenceRule,
		Timezone:       e.Timezone,
		Status:         e.Status,
		Transp:         e.Transp,
		Sequence:       e.Sequence,
		Priority:       e.Priority,
		Class:          e.Class,
		URL:            e.URL,
		ConferenceURI:  e.ConferenceURI,
		MeetingNote:    e.MeetingNote,
		EventType:      e.EventType,
		Categories:     e.Categories,
		ExDates:        e.ExDates,
		RDates:         e.RDates,
		RecurrenceID:   e.RecurrenceID,
		Geo:            e.Geo,
		InstanceTime:   jsonInstanceTime(e.RecurrenceTime),
		CreatedAt:      e.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:      e.UpdatedAt.UTC().Format(time.RFC3339),
		DeletedAt:      jsonDeletedAt(e.DeletedAt),
	}
	for _, a := range e.Alarms {
		je.Alarms = append(je.Alarms, jsonAlarm{
			ID: a.ID, Action: a.Action,
			TriggerValue: a.TriggerValue, Description: a.Description,
			Summary: a.Summary,
			Repeat:  a.Repeat, Duration: a.Duration, Related: a.Related,
			Attendees: toJSONAlarmAttendees(a.Attendees),
		})
	}
	for _, a := range e.Attendees {
		je.Attendees = append(je.Attendees, jsonAttendee{
			ID: a.ID, Email: a.Email, Name: a.Name,
			RSVPStatus: a.RSVPStatus, Role: a.Role, Organizer: a.Organizer,
		})
	}
	for _, a := range e.Attachments {
		je.Attachments = append(je.Attachments, jsonAttachment{URI: a.URI, FmtType: a.FmtType})
	}
	je.Comments = e.Comments
	je.Contacts = e.Contacts
	je.Resources = e.Resources
	for _, r := range e.Relations {
		je.Relations = append(je.Relations, jsonRelation{RelType: r.RelType, RelUID: r.RelUID})
	}
	return je
}

func toJSONCalendar(c calendar.Calendar) jsonCalendar {
	return jsonCalendar{
		ID:            c.ID,
		Name:          c.Name,
		Color:         c.Color,
		Description:   c.Description,
		OwnerEmail:    c.OwnerEmail,
		IsDefault:     c.IsDefault,
		AccountID:     c.AccountID,
		RemoteURL:     c.RemoteURL,
		RemoteAccess:  c.RemoteAccess,
		LastSyncAt:    c.LastSyncAt,
		LastSyncError: c.LastSyncError,
		LastSyncOK:    lastSyncOK(c),
		DefaultAlarms: c.DefaultAlarms,
		AlarmsMuted:   c.AlarmsMuted,
		LocalPath:     c.LocalPath,
		CreatedAt:     c.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:     c.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printOutput emits v as the active machine-readable format. Callers
// should already have checked outputFmt != "text"; this only covers the
// non-text branch.
func printOutput(w io.Writer, v any) error {
	return printJSON(w, v)
}

func fmtStrings(ss []string) string {
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = textsafe.Display(s)
	}
	return strings.Join(parts, ", ")
}

func printDetailTitle(w io.Writer, title string) {
	fmt.Fprintf(w, "  %s\n", textsafe.Display(title))
}

func printDetailField(w io.Writer, width int, label, value string) {
	if value == "" {
		return
	}
	fmt.Fprintf(w, "    %-*s %s\n", width, label+":", textsafe.Display(value))
}

func printDetailInt(w io.Writer, width int, label string, value int64) {
	printDetailField(w, width, label, fmt.Sprintf("%d", value))
}

func printDetailCount(w io.Writer, label string, count int) {
	if count <= 0 {
		return
	}
	printDetailField(w, 10, label, fmt.Sprintf("%d", count))
}

func formatEventDetailWhen(start, end time.Time, allDay bool) string {
	if allDay {
		last := timeutil.AddDays(end, -1)
		if start.Year() == last.Year() && start.YearDay() == last.YearDay() {
			return start.Format("Mon, Jan 2 2006") + " (all day)"
		}
		return start.Format("Mon, Jan 2 2006") + " to " + last.Format("Mon, Jan 2 2006") + " (all day)"
	}
	if start.Year() == end.Year() && start.YearDay() == end.YearDay() {
		return start.Format("Mon, Jan 2 2006 15:04") + " - " + end.Format("15:04")
	}
	return start.Format("Mon, Jan 2 2006 15:04") + " - " + end.Format("Mon, Jan 2 2006 15:04")
}

func formatEventListTime(start, end time.Time, allDay bool) string {
	if allDay {
		last := timeutil.AddDays(end, -1)
		if start.Year() == last.Year() && start.YearDay() == last.YearDay() {
			return "all day"
		}
		return "all day (" + start.Format("Mon, Jan 2 2006") + " to " + last.Format("Mon, Jan 2 2006") + ")"
	}
	if start.Year() == end.Year() && start.YearDay() == end.YearDay() {
		return start.Format("15:04") + " - " + end.Format("15:04")
	}
	return start.Format("15:04") + " - " + end.Format("Mon, Jan 2 15:04")
}

func fmtModelRelations(relations []model.Relation) string {
	if len(relations) == 0 {
		return ""
	}
	parts := make([]string, len(relations))
	for i, r := range relations {
		parts[i] = textsafe.Display(r.RelType + ":" + r.RelUID)
	}
	return strings.Join(parts, ", ")
}

// parseListDate normalizes a stored date string (YYYY-MM-DD or RFC 3339)
// to YYYY-MM-DD for list-style output. It returns "" when stored is empty
// or unparseable. Compact callers wrap the empty case with a "-"
// placeholder so the column still aligns under fixed-width padding.
func parseListDate(stored string) string {
	if stored == "" {
		return ""
	}
	if timeutil.IsDateOnly(stored) {
		return stored
	}
	if t, err := time.Parse(time.RFC3339, stored); err == nil {
		return t.Local().Format("2006-01-02")
	}
	return ""
}

// compactDateColumn is parseListDate with a "-" placeholder so the
// column has a printable cell even when the stored value is empty.
func compactDateColumn(stored string) string {
	if d := parseListDate(stored); d != "" {
		return d
	}
	return "-"
}

func formatTodoDate(date string) string {
	if date == "" {
		return ""
	}
	if timeutil.IsDateOnly(date) {
		d, _ := time.Parse("2006-01-02", date)
		return d.Format("Mon, Jan 2 2006")
	}
	if d, err := time.Parse(time.RFC3339, date); err == nil {
		return d.Local().Format("Mon, Jan 2 2006 15:04")
	}
	return textsafe.Display(date)
}

func formatDateTime(value string) string {
	if value == "" {
		return ""
	}
	if d, err := time.Parse(time.RFC3339, value); err == nil {
		return d.Local().Format("Mon, Jan 2 2006 15:04")
	}
	return textsafe.Display(value)
}

func todoCheckbox(t todo.Todo) string {
	if t.CompletedAt != "" || strings.EqualFold(t.Status, "COMPLETED") {
		return "[x]"
	}
	return "[ ]"
}

// printEvent renders a single event detail. When showDate is false the date
// is omitted from the time line (the caller already printed a date header).
func printEvent(w io.Writer, e event.Event) {
	printEventDetail(w, e, true)
}

func printEventDetail(w io.Writer, e event.Event, showDate bool) {
	const labelWidth = 10

	printDetailTitle(w, e.Title)

	if showDate {
		printDetailField(w, labelWidth, "when", formatEventDetailWhen(e.LocalStart(), e.LocalEnd(), e.AllDay))
	} else {
		printDetailField(w, labelWidth, "time", formatEventListTime(e.LocalStart(), e.LocalEnd(), e.AllDay))
	}
	printDetailField(w, labelWidth, "location", e.Location)
	printDetailField(w, labelWidth, "notes", e.Description)
	if e.Status != "" && e.Status != "CONFIRMED" {
		printDetailField(w, labelWidth, "status", e.Status)
	}
	printDetailField(w, labelWidth, "url", e.URL)
	printDetailField(w, labelWidth, "tags", e.Categories)
	printDetailField(w, labelWidth, "timezone", e.Timezone)
	printDetailField(w, labelWidth, "rrule", e.RecurrenceRule)
	printDetailInt(w, labelWidth, "calendar", e.CalendarID)
	printDetailInt(w, labelWidth, "id", e.ID)
	printDetailField(w, labelWidth, "uid", e.UID)
	printDetailCount(w, "reminders", len(e.Alarms))
	printDetailCount(w, "participants", len(e.Attendees))
	printDetailCount(w, "attachments", len(e.Attachments))
	printDetailField(w, labelWidth, "comments", fmtStrings(e.Comments))
	printDetailField(w, labelWidth, "contacts", fmtStrings(e.Contacts))
	printDetailField(w, labelWidth, "resources", fmtStrings(e.Resources))
	printDetailField(w, labelWidth, "relations", fmtModelRelations(e.Relations))
}

func printCalendar(w io.Writer, c calendar.Calendar) {
	const labelWidth = 13

	title := c.Name
	if c.IsDefault {
		title += " (Default)"
	}
	printDetailTitle(w, title)
	printDetailField(w, labelWidth, "color", c.Color)
	printDetailField(w, labelWidth, "description", c.Description)
	printDetailInt(w, labelWidth, "id", c.ID)
	// The directory of .ics files that feeds the calendar (issue #809).
	// The row appears only when the calendar has one.
	if c.LocalPath != "" {
		printDetailField(w, labelWidth, "path", c.LocalPath)
	}
	if c.AlarmsMuted {
		printDetailField(w, labelWidth, "alarms", "muted")
	}
	// The tri-state default-alarm setting (issue #815): an explicit list,
	// "off", or the inherited global default.
	switch {
	case c.DefaultAlarms == nil:
		printDetailField(w, labelWidth, "default alarms", "(global default)")
	case *c.DefaultAlarms == "":
		printDetailField(w, labelWidth, "default alarms", "off")
	default:
		printDetailField(w, labelWidth, "default alarms", *c.DefaultAlarms)
	}
}

// printEventDefaultAlarms prints the default-alarm status of one event, so a
// user can see why a configured default alarm does or does not apply
// (issue #815).
func printEventDefaultAlarms(w io.Writer, status alarm.DefaultAlarmStatus) {
	const labelWidth = 10
	if len(status.Specs) == 0 && status.Source == "global" {
		return // no default alarm is configured anywhere
	}
	if status.Applied {
		printDetailField(w, labelWidth, "defaults", fmtModelDefaultAlarms(status.Specs))
		return
	}
	printDetailField(w, labelWidth, "defaults",
		fmt.Sprintf("%s (not applied: %s)", fmtModelDefaultAlarms(status.Specs), status.Suppressed))
}

// fmtModelDefaultAlarms renders specs in the same form the config file and
// the calendar column use, for example "-PT30M,AUDIO:-PT5M".
func fmtModelDefaultAlarms(specs []model.DefaultAlarm) string {
	parts := make([]string, 0, len(specs))
	for _, spec := range specs {
		parts = append(parts, model.FormatDefaultAlarmSpec(spec))
	}
	return strings.Join(parts, ",")
}

// toJSONDefaultAlarms renders the default-alarm status for JSON output.
func toJSONDefaultAlarms(status alarm.DefaultAlarmStatus) *jsonDefaultAlarms {
	specs := make([]string, 0, len(status.Specs))
	for _, spec := range status.Specs {
		specs = append(specs, model.FormatDefaultAlarmSpec(spec))
	}
	return &jsonDefaultAlarms{
		Specs:      specs,
		Source:     status.Source,
		Applied:    status.Applied,
		Suppressed: status.Suppressed,
	}
}

func printCalendars(w io.Writer, cals []calendar.Calendar) {
	if len(cals) == 0 {
		fmt.Fprintln(w, "No calendars found.")
		return
	}
	for idx, c := range cals {
		if idx > 0 {
			fmt.Fprintln(w)
		}
		printCalendar(w, c)
	}
}

// Todo output

type jsonTodo struct {
	ID              int64            `json:"id"`
	UID             string           `json:"uid"`
	CalendarID      int64            `json:"calendar_id"`
	Summary         string           `json:"summary"`
	Description     string           `json:"description,omitempty"`
	Location        string           `json:"location,omitempty"`
	DueDate         string           `json:"due_date,omitempty"`
	StartDate       string           `json:"start_date,omitempty"`
	Duration        string           `json:"duration,omitempty"`
	CompletedAt     string           `json:"completed_at,omitempty"`
	PercentComplete int64            `json:"percent_complete,omitempty"`
	Status          string           `json:"status"`
	Priority        int64            `json:"priority,omitempty"`
	Class           string           `json:"class"`
	URL             string           `json:"url,omitempty"`
	Categories      string           `json:"categories,omitempty"`
	RecurrenceRule  string           `json:"recurrence_rule,omitempty"`
	ExDates         string           `json:"exdates,omitempty"`
	RDates          string           `json:"rdates,omitempty"`
	RecurrenceID    string           `json:"recurrence_id,omitempty"`
	InstanceTime    string           `json:"instance_time,omitempty"`
	Timezone        string           `json:"timezone,omitempty"`
	Geo             string           `json:"geo,omitempty"`
	Sequence        int64            `json:"sequence"`
	CreatedAt       string           `json:"created_at"`
	UpdatedAt       string           `json:"updated_at"`
	DeletedAt       string           `json:"deleted_at,omitempty"`
	Alarms          []jsonAlarm      `json:"alarms,omitempty"`
	Attendees       []jsonAttendee   `json:"attendees,omitempty"`
	Attachments     []jsonAttachment `json:"attachments,omitempty"`
	Comments        []string         `json:"comments,omitempty"`
	Contacts        []string         `json:"contacts,omitempty"`
	Resources       []string         `json:"resources,omitempty"`
	Relations       []jsonRelation   `json:"relations,omitempty"`
}

func toJSONTodo(t todo.Todo) jsonTodo {
	jt := jsonTodo{
		ID: t.ID, UID: t.UID, CalendarID: t.CalendarID,
		Summary: t.Summary, Description: t.Description, Location: t.Location,
		DueDate: t.DueDate, StartDate: t.StartDate, Duration: t.Duration,
		CompletedAt: t.CompletedAt, PercentComplete: t.PercentComplete,
		Status: t.Status, Priority: t.Priority, Class: t.Class,
		URL: t.URL, Categories: t.Categories,
		RecurrenceRule: t.RecurrenceRule, ExDates: t.ExDates, RDates: t.RDates,
		RecurrenceID: t.RecurrenceID, Timezone: t.Timezone, Geo: t.Geo,
		InstanceTime: jsonInstanceTime(t.RecurrenceTime),
		Sequence:     t.Sequence,
		CreatedAt:    t.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    t.UpdatedAt.UTC().Format(time.RFC3339),
		DeletedAt:    jsonDeletedAt(t.DeletedAt),
	}
	for _, a := range t.Alarms {
		jt.Alarms = append(jt.Alarms, jsonAlarm{
			ID: a.ID, Action: a.Action,
			TriggerValue: a.TriggerValue, Description: a.Description,
			Summary: a.Summary,
			Repeat:  a.Repeat, Duration: a.Duration, Related: a.Related,
			Attendees: toJSONAlarmAttendees(a.Attendees),
		})
	}
	for _, a := range t.Attendees {
		jt.Attendees = append(jt.Attendees, jsonAttendee{
			ID: a.ID, Email: a.Email, Name: a.Name,
			RSVPStatus: a.RSVPStatus, Role: a.Role, Organizer: a.Organizer,
		})
	}
	for _, a := range t.Attachments {
		jt.Attachments = append(jt.Attachments, jsonAttachment{URI: a.URI, FmtType: a.FmtType})
	}
	jt.Comments = t.Comments
	jt.Contacts = t.Contacts
	jt.Resources = t.Resources
	for _, r := range t.Relations {
		jt.Relations = append(jt.Relations, jsonRelation{RelType: r.RelType, RelUID: r.RelUID})
	}
	return jt
}

func toJSONEvents(events []event.Event) []jsonEvent {
	items := make([]jsonEvent, len(events))
	for i, e := range events {
		items[i] = toJSONEvent(e)
	}
	return items
}

func toJSONTodos(todos []todo.Todo) []jsonTodo {
	items := make([]jsonTodo, len(todos))
	for i, t := range todos {
		items[i] = toJSONTodo(t)
	}
	return items
}

func printTodo(w io.Writer, t todo.Todo) {
	const labelWidth = 10

	fmt.Fprintf(w, "  %s %s\n", todoCheckbox(t), textsafe.Display(t.Summary))
	printDetailField(w, labelWidth, "status", t.Status)
	printDetailField(w, labelWidth, "start", formatTodoDate(t.StartDate))
	printDetailField(w, labelWidth, "due", formatTodoDate(t.DueDate))
	printDetailField(w, labelWidth, "duration", t.Duration)
	printDetailField(w, labelWidth, "completed", formatDateTime(t.CompletedAt))
	if t.PercentComplete > 0 {
		printDetailField(w, labelWidth, "progress", fmt.Sprintf("%d%%", t.PercentComplete))
	}
	printDetailField(w, labelWidth, "location", t.Location)
	printDetailField(w, labelWidth, "notes", t.Description)
	printDetailField(w, labelWidth, "url", t.URL)
	printDetailField(w, labelWidth, "tags", t.Categories)
	if t.Class != "" && t.Class != "PUBLIC" {
		printDetailField(w, labelWidth, "class", t.Class)
	}
	if t.Priority > 0 {
		printDetailField(w, labelWidth, "priority", fmt.Sprintf("%d", t.Priority))
	}
	printDetailField(w, labelWidth, "rrule", t.RecurrenceRule)
	printDetailInt(w, labelWidth, "calendar", t.CalendarID)
	printDetailInt(w, labelWidth, "id", t.ID)
	printDetailField(w, labelWidth, "uid", t.UID)
	printDetailCount(w, "reminders", len(t.Alarms))
	printDetailCount(w, "participants", len(t.Attendees))
	printDetailCount(w, "attachments", len(t.Attachments))
	printDetailField(w, labelWidth, "comments", fmtStrings(t.Comments))
	printDetailField(w, labelWidth, "contacts", fmtStrings(t.Contacts))
	printDetailField(w, labelWidth, "resources", fmtStrings(t.Resources))
	printDetailField(w, labelWidth, "relations", fmtModelRelations(t.Relations))
}

func printTodos(w io.Writer, todos []todo.Todo) {
	if len(todos) == 0 {
		fmt.Fprintln(w, "No todos found.")
		return
	}
	for idx, t := range todos {
		if idx > 0 {
			fmt.Fprintln(w)
		}
		printTodo(w, t)
	}
}

// Journal output

type jsonJournal struct {
	ID             int64            `json:"id"`
	UID            string           `json:"uid"`
	CalendarID     int64            `json:"calendar_id"`
	Summary        string           `json:"summary"`
	Description    string           `json:"description,omitempty"`
	StartDate      string           `json:"start_date,omitempty"`
	Status         string           `json:"status"`
	Class          string           `json:"class"`
	URL            string           `json:"url,omitempty"`
	Categories     string           `json:"categories,omitempty"`
	RecurrenceRule string           `json:"recurrence_rule,omitempty"`
	ExDates        string           `json:"exdates,omitempty"`
	RDates         string           `json:"rdates,omitempty"`
	RecurrenceID   string           `json:"recurrence_id,omitempty"`
	InstanceTime   string           `json:"instance_time,omitempty"`
	Timezone       string           `json:"timezone,omitempty"`
	Sequence       int64            `json:"sequence"`
	CreatedAt      string           `json:"created_at"`
	UpdatedAt      string           `json:"updated_at"`
	DeletedAt      string           `json:"deleted_at,omitempty"`
	Attendees      []jsonAttendee   `json:"attendees,omitempty"`
	Attachments    []jsonAttachment `json:"attachments,omitempty"`
	Comments       []string         `json:"comments,omitempty"`
	Contacts       []string         `json:"contacts,omitempty"`
	Relations      []jsonRelation   `json:"relations,omitempty"`
}

func toJSONJournal(j journal.Journal) jsonJournal {
	jj := jsonJournal{
		ID: j.ID, UID: j.UID, CalendarID: j.CalendarID,
		Summary: j.Summary, Description: j.Description,
		StartDate: j.StartDate, Status: j.Status, Class: j.Class,
		URL: j.URL, Categories: j.Categories,
		RecurrenceRule: j.RecurrenceRule, ExDates: j.ExDates, RDates: j.RDates,
		RecurrenceID: j.RecurrenceID, InstanceTime: jsonInstanceTime(j.RecurrenceTime), Timezone: j.Timezone,
		Sequence:  j.Sequence,
		CreatedAt: j.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: j.UpdatedAt.UTC().Format(time.RFC3339),
		DeletedAt: jsonDeletedAt(j.DeletedAt),
	}
	for _, a := range j.Attendees {
		jj.Attendees = append(jj.Attendees, jsonAttendee{
			ID: a.ID, Email: a.Email, Name: a.Name,
			RSVPStatus: a.RSVPStatus, Role: a.Role, Organizer: a.Organizer,
		})
	}
	for _, a := range j.Attachments {
		jj.Attachments = append(jj.Attachments, jsonAttachment{URI: a.URI, FmtType: a.FmtType})
	}
	jj.Comments = j.Comments
	jj.Contacts = j.Contacts
	for _, r := range j.Relations {
		jj.Relations = append(jj.Relations, jsonRelation{RelType: r.RelType, RelUID: r.RelUID})
	}
	return jj
}

func toJSONJournals(journals []journal.Journal) []jsonJournal {
	items := make([]jsonJournal, len(journals))
	for i, j := range journals {
		items[i] = toJSONJournal(j)
	}
	return items
}

func printJournal(w io.Writer, j journal.Journal) {
	const labelWidth = 10

	printDetailTitle(w, j.Summary)
	printDetailField(w, labelWidth, "date", formatTodoDate(j.StartDate))
	printDetailField(w, labelWidth, "status", j.Status)
	printDetailField(w, labelWidth, "notes", j.Description)
	printDetailField(w, labelWidth, "url", j.URL)
	printDetailField(w, labelWidth, "tags", j.Categories)
	if j.Class != "" && j.Class != "PUBLIC" {
		printDetailField(w, labelWidth, "class", j.Class)
	}
	printDetailField(w, labelWidth, "rrule", j.RecurrenceRule)
	printDetailInt(w, labelWidth, "calendar", j.CalendarID)
	printDetailInt(w, labelWidth, "id", j.ID)
	printDetailField(w, labelWidth, "uid", j.UID)
	printDetailCount(w, "participants", len(j.Attendees))
	printDetailCount(w, "attachments", len(j.Attachments))
	printDetailField(w, labelWidth, "comments", fmtStrings(j.Comments))
	printDetailField(w, labelWidth, "contacts", fmtStrings(j.Contacts))
	printDetailField(w, labelWidth, "relations", fmtModelRelations(j.Relations))
}

func printJournals(w io.Writer, journals []journal.Journal) {
	if len(journals) == 0 {
		fmt.Fprintln(w, "No journal entries found.")
		return
	}
	for idx, j := range journals {
		if idx > 0 {
			fmt.Fprintln(w)
		}
		printJournal(w, j)
	}
}

// compactCell is one table cell: the sanitized text and its ANSI color code.
// An empty code means unstyled.
type compactCell struct {
	text string
	code string
}

// compactTable renders a fixed-column table. Columns pad to the widest cell;
// two spaces separate columns, and the last column (the summary) is never
// padded. Columns whose index appears in flex truncate with an ellipsis when
// the total width exceeds termWidth (0 = unlimited); the summary absorbs any
// remaining overflow first. Padding measures display width, so wide glyphs
// (CJK) keep the columns aligned.
func writeCompactTable(w io.Writer, headers []string, rows [][]compactCell, flex map[int]bool, useColor, header bool, termWidth int) {
	last := len(headers) - 1
	widths := make([]int, len(headers))
	for i, h := range headers {
		widths[i] = displayWidth(h)
	}
	for _, row := range rows {
		for i, c := range row {
			if w := displayWidth(c.text); w > widths[i] {
				widths[i] = w
			}
		}
	}
	trimFlex := func(budget int) {
		for i := last; i >= 0 && budget < 0; i-- {
			if !flex[i] {
				continue
			}
			shrink := -budget
			if shrink > widths[i] {
				shrink = widths[i]
			}
			widths[i] -= shrink
			budget += shrink
		}
	}
	if termWidth > 0 {
		fixed := 0
		for i := range headers {
			if i < last {
				fixed += widths[i] + 2
			}
		}
		if over := fixed + widths[last] - termWidth; over > 0 {
			before := append([]int(nil), widths...)
			trimFlex(over)
			summary := termWidth - (fixed - (before[last] - widths[last]) + widths[last] + 2*last)
			if summary < 8 {
				summary = 8
			}
			widths[last] = summary
		}
	}
	writeCell := func(text, code string, width int, pad bool) {
		text = runewidth.Truncate(text, width, "…")
		fmt.Fprint(w, termcolor.Colorize(text, code, useColor))
		if !pad {
			return
		}
		if pad := width - displayWidth(text); pad > 0 {
			fmt.Fprint(w, strings.Repeat(" ", pad))
		}
	}
	if header {
		for i, h := range headers {
			if i < last {
				writeCell(h, termcolor.BoldCyan, widths[i], true)
				fmt.Fprint(w, "  ")
			}
		}
		writeCell(headers[last], termcolor.BoldCyan, widths[last], false)
		fmt.Fprintln(w)
	}
	for _, row := range rows {
		for i := range headers {
			cell := row[i]
			if i < last {
				writeCell(cell.text, cell.code, widths[i], true)
				fmt.Fprint(w, "  ")
			}
		}
		writeCell(row[last].text, row[last].code, widths[last], false)
		fmt.Fprintln(w)
	}
}

func displayWidth(s string) int { return runewidth.StringWidth(s) }

// terminalWidth returns the terminal width of w, or 0 when w is not a
// terminal or the size is unavailable. 0 means "no limit" for tables.
func terminalWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil || width <= 0 {
		return 0
	}
	return width
}

func dropCompactColumn(s []string, i int) []string {
	return append(s[:i:i], s[i+1:]...)
}

func dropCompactCell(s []compactCell, i int) []compactCell {
	return append(s[:i:i], s[i+1:]...)
}

// remapFlex shifts the flexible-column indexes after a column removal.
func remapFlex(flex map[int]bool, removed int) map[int]bool {
	out := make(map[int]bool, len(flex))
	for i, v := range flex {
		switch {
		case i < removed:
			out[i] = v
		case i > removed:
			out[i-1] = v
		}
	}
	return out
}

// lastSyncOK is the last_sync_ok value of c: nil for a calendar with no
// account, else whether a clean sync happened and no error followed it.
func lastSyncOK(c calendar.Calendar) *bool {
	if c.AccountID == 0 {
		return nil
	}
	ok := calendar.SyncWasClean(c.LastSyncAt, c.LastSyncError)
	return &ok
}
