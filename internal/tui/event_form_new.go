package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// NewEventFormModel creates a new event form for the given day.
//
// preselect lists calendar IDs in priority order. The form selects the
// first ID that calendars holds. When no ID matches, the form selects the
// first calendar by name.
func NewEventFormModel(day time.Time, calendars map[int64]CalendarInfo, theme Theme, preselect ...int64) (EventFormModel, tea.Cmd) {
	calOpts := make([]calendarOption, 0, len(calendars))
	for id, info := range calendars {
		calOpts = append(calOpts, calendarOption{ID: id, Name: info.Name, Color: info.Color, OwnerEmail: info.OwnerEmail})
	}
	sort.Slice(calOpts, func(i, j int) bool { return calOpts[i].Name < calOpts[j].Name })

	// Default times: next half hour, 1 hour duration.
	now := time.Now()
	startHour, startMin := now.Hour(), 30
	if now.Minute() >= 30 {
		startHour++
		startMin = 0
	}
	if startHour >= 24 {
		startHour = 0
	}
	endHour := startHour + 1
	if endHour >= 24 {
		endHour -= 24
	}

	m := EventFormModel{
		day:       day,
		calendars: calOpts,
		endsDate:  timeutil.AddMonths(day, 1),
		theme:     theme,
		help:      newThemedHelp(theme),
		keys: eventFormKeyMap{
			Save:  key.NewBinding(key.WithKeys("ctrl+s"), key.WithHelp("ctrl+s", "save")),
			Close: key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "close")),
		},
	}

	// Build fields
	m.titleField = NewTextField("Event title")
	m.titleField.SetCharLimit(200)

	m.timeField = NewTimeRangeField(theme.TextDim)
	m.timeField.SetStartValue(fmt.Sprintf("%02d:%02d", startHour, startMin))
	m.timeField.SetEndValue(fmt.Sprintf("%02d:%02d", endHour, startMin))

	m.dateField = NewDatePickerField(m.day)

	m.allDayField = NewCheckboxField("All day", false)

	m.timezoneField = NewTimezoneField(LocalIANATimezone())

	m.typeField = NewSelectField([]SelectOption{
		{Label: "Event", Value: "EVENT"},
		{Label: "Focus", Value: "FOCUS"},
		{Label: "Out of office", Value: "OOO"},
		{Label: "Birthday", Value: "BIRTHDAY"},
	})

	m.transparencyField = NewSelectField([]SelectOption{
		{Label: "Busy", Value: "OPAQUE"},
		{Label: "Free", Value: "TRANSPARENT"},
	})

	m.visibilityField = NewSelectField([]SelectOption{
		{Label: "Public", Value: "PUBLIC"},
		{Label: "Private", Value: "PRIVATE"},
		{Label: "Confidential", Value: "CONFIDENTIAL"},
	})

	repeatOpts := make([]SelectOption, len(repeatPresets))
	for i, p := range repeatPresets {
		repeatOpts[i] = SelectOption{Label: p.Label, Value: p.Rule}
	}
	m.repeatField = NewSelectField(repeatOpts)

	endsOpts := []SelectOption{
		{Label: "Never", Value: "never"},
		{Label: "After", Value: "after"},
		{Label: "On date", Value: "ondate"},
	}
	m.endsField = NewSelectField(endsOpts)

	m.endsCountField = NewTextField("10")
	m.endsCountField.SetCharLimit(4)
	m.endsCountField.SetDigitsOnly()
	m.endsCountField.suffix = "times"
	m.endsCountField.SetValidate(validatePositiveInt)

	if len(calOpts) > 1 {
		calSelectOpts := make([]SelectOption, len(calOpts))
		calendarColors := make(map[string]string, len(calOpts))
		for i, c := range calOpts {
			label := c.Name
			if c.OwnerEmail != "" && strings.EqualFold(c.Name, c.OwnerEmail) {
				label = c.OwnerEmail
			} else if c.OwnerEmail != "" {
				label += " (" + c.OwnerEmail + ")"
			}
			calSelectOpts[i] = SelectOption{Label: label, Value: fmt.Sprintf("%d", c.ID)}
			calendarColors[calSelectOpts[i].Value] = c.Color
		}
		m.calendarField = NewSelectField(calSelectOpts)
		m.calendarField.SetRenderLabel(func(opt SelectOption, focused bool) string {
			dot := Glyphs["dot"]
			if color := calendarColors[opt.Value]; color != "" {
				dot = lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Render(Glyphs["dot"])
			}
			name := opt.Label
			if focused {
				name = lipgloss.NewStyle().Reverse(true).Render(name)
			}
			return dot + " " + name
		})
		m.preselectCalendar(preselect)
	}

	m.peopleField = NewTextField("Comma-separated emails")
	// Unlimited. A pasted list can hold hundreds of addresses, and the save
	// path parses each address into an attendee row (issue #818).
	m.peopleField.SetCharLimit(0)

	m.locationField = NewTextField("Add location")
	m.locationField.SetCharLimit(200)

	m.conferenceField = NewTextField("Add conference link")
	m.conferenceField.SetCharLimit(500)

	m.meetingNoteField = NewTextField("Add meeting note link")
	// No limit: a cut on load would overwrite a longer stored link on
	// the next save, even when the user never edits the field.
	m.meetingNoteField.SetCharLimit(0)

	m.urlField = NewTextField("Add link")
	m.urlField.SetCharLimit(0)

	m.attachmentsField = NewTextField("file path or URL, comma-separated")
	m.attachmentsField.SetCharLimit(0)

	m.descField = NewTextAreaField("Add description")
	m.descField.SetCharLimit(500)
	m.descField.SetHeight(3)

	m.tagsField = NewTextField("Comma-separated tags")
	m.tagsField.SetCharLimit(500)

	// Build dialog + form
	m.buildDialogAndForm()

	cmd := m.form.Init()
	return m, cmd
}

// multiDayEndDate reports whether the event spans more than one calendar
// day. If so, it returns the last included day (inclusive). For all-day
// events the stored end is exclusive midnight of the day after the last
// included day. For timed events the actual end instant is used.
//
// Timed events are evaluated in the event's display timezone. That is the
// same loc NewEventFormModelForEditInstance uses to anchor m.day and render
// the Time field, not machine-local. Machine-local here would disagree with
// the start day on the last calendar day when ev.Timezone != local and the
// end instant is near midnight. The saved end would then shift forward a
// day on a no-op edit (issue #499).
func multiDayEndDate(ev event.Event) (time.Time, bool) {
	if ev.AllDay {
		s := ev.StartTime.UTC()
		e := ev.EndTime.UTC()
		startDay := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, time.UTC)
		// End is exclusive: subtract a minute to get the last included day.
		last := e.Add(-time.Minute)
		lastDay := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, time.UTC)
		if lastDay.After(startDay) {
			return lastDay, true
		}
		return time.Time{}, false
	}
	displayLoc := time.Local
	if ev.Timezone != "" {
		if loc, err := time.LoadLocation(ev.Timezone); err == nil {
			displayLoc = loc
		}
	}
	s := ev.StartTime.In(displayLoc)
	e := ev.EndTime.In(displayLoc)
	startDay := timeutil.StartOfDay(s, s.Location())
	endDay := timeutil.StartOfDay(e, e.Location())
	// If the end is 00:00 on the clock, the event does not touch that day
	// (exclusive semantics). The save path adds the day back for 00:00 only,
	// so a day that starts at 01:00 (issue #1043) stays the end day.
	if e.Hour() == 0 && e.Equal(endDay) && !endDay.Equal(startDay) {
		endDay = timeutil.AddDays(endDay, -1)
	}
	if endDay.After(startDay) {
		return endDay, true
	}
	return time.Time{}, false
}

// NewEventFormModelWithStart creates a form with a slot start time.
// Start is zero for day only create. A non-zero Start seeds the date
// and the time range. The end is Start plus 30 min.
func NewEventFormModelWithStart(day time.Time, start time.Time, calendars map[int64]CalendarInfo, theme Theme, preselect ...int64) (EventFormModel, tea.Cmd) {
	m, cmd := NewEventFormModel(day, calendars, theme, preselect...)
	if start.IsZero() {
		return m, cmd
	}
	m.day = start
	m.dateField = NewDatePickerField(start)
	m.timeField.SetStartValue(start.Format("15:04"))
	m.timeField.SetEndValue(start.Add(30 * time.Minute).Format("15:04"))
	return m, cmd
}

// NewEventFormModelForEdit creates a form pre-filled with an event's stored data.
// fallback lists the calendar IDs that the form selects, in priority
// order, when calendars does not hold the calendar of the event.
func NewEventFormModelForEdit(ev event.Event, calendars map[int64]CalendarInfo, theme Theme, fallback ...int64) (EventFormModel, tea.Cmd) {
	return NewEventFormModelForEditInstance(ev, time.Time{}, calendars, theme, fallback...)
}

// NewEventFormModelForEditInstance is like NewEventFormModelForEdit but also
// records the instance time the user clicked on for a recurring event. The
// instance time travels with the form so the parent can prompt for scope
// (this event / this and following / all events) on save.
func NewEventFormModelForEditInstance(ev event.Event, instanceTime time.Time, calendars map[int64]CalendarInfo, theme Theme, fallback ...int64) (EventFormModel, tea.Cmd) {
	m, cmd := NewEventFormModel(ev.StartTime, calendars, theme, append([]int64{ev.CalendarID}, fallback...)...)
	m.editID = ev.ID
	m.editCalendarID = ev.CalendarID
	m.editUID = ev.UID
	m.editUpdatedAt = ev.UpdatedAt
	m.instanceTime = instanceTime
	m.titleField.SetValue(ev.Title)
	m.locationField.SetValue(ev.Location)
	m.conferenceField.SetValue(ev.ConferenceURI)
	m.meetingNoteField.SetValue(ev.MeetingNote)
	m.meetingNoteStored = ev.MeetingNote
	m.urlField.SetValue(ev.URL)
	m.urlStored = ev.URL
	if !instanceTime.IsZero() {
		// The master and its overrides share one server object. A new
		// override of one occurrence takes no copy of the inline files of
		// the series (EventFormSaveMsg.occurrenceAttachments), and the
		// scope prompt says so.
		_, m.seriesFiles = splitSeriesFiles(ev.Attachments)
	}
	m.attachmentsField.SetValue(attachmentsFieldValue(ev.Attachments))
	m.attachmentsInitial = m.attachmentsField.Value()
	m.attachmentsStored = ev.Attachments
	m.descField.SetValue(ev.Description)

	// Restore timezone.
	if ev.Timezone != "" {
		m.timezoneField.SetValue(ev.Timezone)
		m.timeField.SetTimezoneLabel(m.timezoneField.Value())
	}
	if ev.Transp != "" {
		for i, opt := range m.transparencyField.options {
			if strings.EqualFold(opt.Value, ev.Transp) {
				m.transparencyField.SetSelected(i)
				break
			}
		}
	}
	if ev.Class != "" {
		for i, opt := range m.visibilityField.options {
			if strings.EqualFold(opt.Value, ev.Class) {
				m.visibilityField.SetSelected(i)
				break
			}
		}
	}
	if ev.EventType != "" {
		for i, opt := range m.typeField.options {
			if strings.EqualFold(opt.Value, ev.EventType) {
				m.typeField.SetSelected(i)
				break
			}
		}
	}

	// Resolve the display timezone for formatting start/end times.
	displayLoc := time.Local
	if ev.Timezone != "" {
		if loc, err := time.LoadLocation(ev.Timezone); err == nil {
			displayLoc = loc
		}
	}

	if ev.AllDay {
		m.allDayField.SetChecked(true)
		m.allDay = true
	}
	if !ev.AllDay {
		// Anchor the Date field to the same wall-clock day as the Time
		// field. NewEventFormModel seeded m.day from the raw (UTC)
		// StartTime, but the Time field renders in displayLoc; if the
		// event's UTC date differs from its display-tz date, save() would
		// recombine a mismatched date and time and shift the event by a
		// day. Re-anchoring m.day to displayLoc keeps both columns on the
		// same day (see issue #91).
		start := ev.StartTime.In(displayLoc)
		m.day = start
		m.timeField.SetStartValue(start.Format("15:04"))
		m.timeField.SetEndValue(ev.EndTime.In(displayLoc).Format("15:04"))
	}

	// Detect multi-day events and pre-fill the range. For all-day events
	// the stored end is exclusive midnight of the day after the last
	// included day; for timed events it's the actual end instant.
	if endDate, ok := multiDayEndDate(ev); ok {
		m.rangeHasEnd = true
		m.rangeEndDate = endDate
		m.dateField.SetRangeEnd(endDate)
	}

	// Pre-fill attendees.
	if len(ev.Attendees) > 0 {
		m.origAttendees = append([]model.Attendee(nil), ev.Attendees...)
		emails := make([]string, 0, len(ev.Attendees))
		for _, a := range ev.Attendees {
			emails = append(emails, a.Email)
		}
		m.peopleField.SetValue(strings.Join(emails, ", "))
	}

	if ev.Categories != "" {
		m.tagsField.SetValue(ev.Categories)
	}

	// Pre-fill alarms.
	if len(ev.Alarms) > 0 {
		m.alarms = append([]model.Alarm(nil), ev.Alarms...)
	}

	// Parse recurrence rule.
	if ev.RecurrenceRule != "" {
		m.repeatIdx, m.customRule, m.ends, m.endsDate = parseRecurrenceRule(ev.RecurrenceRule, m.day)
		m.repeatField.SetSelected(m.repeatIdx)
		m.endsField.SetSelected(int(m.ends))
		if m.ends == endsAfter {
			if count := rruleParam(ev.RecurrenceRule, "COUNT"); count != "" {
				m.endsCountField.SetValue(count)
			}
		}
	}

	m.rebuildDialog()
	return m, cmd
}

// NewEventFormModelForDuplicate creates a form pre-filled with a stored
// event's data but in create mode (editID = 0).
func NewEventFormModelForDuplicate(ev event.Event, calendars map[int64]CalendarInfo, theme Theme, fallback ...int64) (EventFormModel, tea.Cmd) {
	m, cmd := NewEventFormModelForEdit(ev, calendars, theme, fallback...)
	// A duplicate is not a move of the source event, so it keeps no
	// edit identity.
	m.editID, m.editCalendarID, m.editUID = 0, 0, ""
	// A duplicate is a new local event. Keep only the fireable alarms:
	// a preserved sync-only VALARM belongs to another client, and a copy
	// would publish that sentinel under a fresh UID (issue #579).
	kept := m.alarms[:0:0]
	for _, a := range m.alarms {
		if model.FireableAlarmAction(a.Action) {
			kept = append(kept, a)
		}
	}
	m.alarms = kept
	m.rebuildDialog()
	return m, cmd
}

// preselectCalendar selects the first calendar in ids that the form lists.
// It keeps the current selection when the form lists no calendar in ids.
func (m *EventFormModel) preselectCalendar(ids []int64) {
	for _, id := range ids {
		for i, c := range m.calendars {
			if c.ID == id {
				m.calendarField.SetSelected(i)
				m.calendarIdx = i
				return
			}
		}
	}
}
