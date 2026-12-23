package tui

import (
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/model"
)

// attachmentLabel is the form value of one attachment: its URI, or the
// file name of an inline file.
func attachmentLabel(a model.Attachment) string {
	if a.URI != "" {
		return a.URI
	}
	return a.Filename
}

// attachmentsFieldValue joins URI and file-name references back into the
// comma-separated form value.
func attachmentsFieldValue(atts []model.Attachment) string {
	parts := make([]string, 0, len(atts))
	for _, a := range atts {
		if label := attachmentLabel(a); label != "" {
			parts = append(parts, label)
		}
	}
	return strings.Join(parts, ", ")
}

// parseAttachmentsField turns the comma-separated attachments value into
// models. An entry that names a stored attachment keeps that attachment,
// so an inline file stays without a new read. Each other entry is a URL
// (contains "://") or a file path read as an inline file. The error names
// the entry that the form cannot read.
func parseAttachmentsField(value string, stored []model.Attachment) ([]model.Attachment, string, error) {
	kept := make(map[string][]model.Attachment, len(stored))
	for _, a := range stored {
		label := attachmentLabel(a)
		kept[label] = append(kept[label], a)
	}
	var out []model.Attachment
	for _, target := range splitAttachmentEntries(value) {
		if list := kept[target]; len(list) > 0 {
			out = append(out, list[0])
			kept[target] = list[1:]
			continue
		}
		var fmttype string
		if idx := strings.Index(target, ":"); idx > 0 {
			prefix := target[:idx]
			if strings.Contains(prefix, "/") && !strings.Contains(prefix, "://") {
				fmttype = prefix
				target = strings.TrimSpace(target[idx+1:])
			}
		}
		if hasURIScheme(target) {
			out = append(out, model.Attachment{URI: target, FmtType: fmttype})
			continue
		}
		data, err := os.ReadFile(target)
		if err != nil {
			return nil, target, err
		}
		if fmttype == "" {
			fmttype = mime.TypeByExtension(filepath.Ext(target))
		}
		out = append(out, model.Attachment{Data: data, Filename: filepath.Base(target), FmtType: fmttype})
	}
	return out, "", nil
}

// splitAttachmentEntries splits the field value at each comma. A comma
// right after a URI stays part of that URI when the next part has no
// space before it and does not start a new entry, so "https://x/a,b" is
// one entry and "https://a/x,https://b/y" is two. A new entry starts with
// a URI scheme, a MIME prefix, or a path ("/", "~", ".").
func splitAttachmentEntries(value string) []string {
	var out []string
	for part := range strings.SplitSeq(value, ",") {
		if n := len(out); n > 0 && hasURIScheme(out[n-1]) && !startsAttachmentEntry(part) {
			out[n-1] += "," + strings.TrimRight(part, " \t")
			continue
		}
		out = append(out, strings.TrimSpace(part))
	}
	kept := out[:0]
	for _, e := range out {
		if e != "" {
			kept = append(kept, e)
		}
	}
	return kept
}

// startsAttachmentEntry reports that a part after a comma begins a new
// entry, not the rest of a URI.
func startsAttachmentEntry(part string) bool {
	if part == "" || part[0] == ' ' || part[0] == '\t' {
		return true
	}
	if hasURIScheme(part) || strings.ContainsAny(part[:1], "/~.") {
		return true
	}
	if i := strings.IndexByte(part, ':'); i > 0 && strings.Contains(part[:i], "/") {
		return true
	}
	return false
}

// hasURIScheme reports that the value starts with a URI scheme of two or
// more characters (RFC 3986 section 3.1), such as "https:", "mailto:", or
// "cid:". One letter is a Windows drive, such as "C:", so it is a path.
func hasURIScheme(v string) bool {
	i := strings.IndexByte(v, ':')
	if i < 2 {
		return false
	}
	for j, c := range v[:i] {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case j > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}
	return true
}

func (m EventFormModel) buildRecurrenceRule() string {
	// Read straight from the pointer-backed fields so we don't depend on
	// the cached m.repeatIdx / m.ends, which are populated by syncFromForm
	// on the form's captured receiver — not on every value copy of the
	// model that reaches save().
	repeatIdx := m.repeatField.Selected()
	if repeatIdx == 0 {
		return ""
	}
	if repeatIdx == repeatCustomIdx {
		return m.customRule
	}
	rule := repeatPresets[repeatIdx].Rule
	switch endsMode(m.endsField.Selected()) {
	case endsAfter:
		count := strings.TrimSpace(m.endsCountField.Value())
		if count != "" {
			rule += ";COUNT=" + count
		}
	case endsOnDate:
		rule += ";UNTIL=" + formatRRuleUntil(m.endsDate)
	default:
		// endsNever
	}
	return rule
}

func (m EventFormModel) save(f *Form) tea.Cmd {
	calIdx := 0
	if m.calendarField != nil {
		calIdx = m.calendarField.Selected()
	}
	if calIdx >= len(m.calendars) || len(m.calendars) == 0 {
		f.SetError(0, "No calendars available")
		return nil
	}
	calID := m.calendars[calIdx].ID
	day := m.day
	rrule := m.buildRecurrenceRule()
	title := strings.TrimSpace(m.titleField.Value())
	tzName := m.timezoneField.Value()

	// The attachments change only when the field value changes. An
	// untouched field reads no file and keeps the stored rows.
	attachmentsChanged := strings.TrimSpace(m.attachmentsField.Value()) != strings.TrimSpace(m.attachmentsInitial)
	var attachments []model.Attachment
	if attachmentsChanged {
		parsed, bad, err := parseAttachmentsField(m.attachmentsField.Value(), m.attachmentsStored)
		if err != nil {
			for i, k := range m.fieldKeys {
				if k == efKeyAttachments {
					f.SetError(i, "Could not read "+bad)
					break
				}
			}
			return nil
		}
		attachments = parsed
	}
	url := strings.TrimSpace(m.urlField.Value())

	// Parse comma-separated emails into attendees. The People field only
	// exposes email addresses, so re-attach each email's original participation
	// metadata (Role/RSVPStatus/CUType/CN, etc.) instead of overwriting it with
	// defaults. New emails get the standard defaults (issue #109).
	orig := make(map[string]model.Attendee, len(m.origAttendees))
	for _, a := range m.origAttendees {
		orig[strings.ToLower(a.Email)] = a
	}
	var attendees []model.Attendee
	if raw := strings.TrimSpace(m.peopleField.Value()); raw != "" {
		seen := make(map[string]bool)
		for _, part := range strings.Split(raw, ",") {
			email := strings.TrimSpace(part)
			if email == "" {
				continue
			}
			key := strings.ToLower(email)
			if seen[key] {
				continue
			}
			seen[key] = true
			if prev, ok := orig[key]; ok {
				attendees = append(attendees, prev)
				continue
			}
			attendees = append(attendees, model.Attendee{
				Email:      email,
				Role:       "REQ-PARTICIPANT",
				RSVPStatus: "NEEDS-ACTION",
				CUType:     "INDIVIDUAL",
			})
		}
	}

	// Resolve the time.Location for the selected timezone.
	loc := time.UTC
	if tzName != "" && tzName != "UTC" {
		if parsed, err := time.LoadLocation(tzName); err == nil {
			loc = parsed
		}
	}

	if m.allDayField.Checked() {
		start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
		end := start.AddDate(0, 0, 1)
		if m.rangeHasEnd {
			endDay := time.Date(m.rangeEndDate.Year(), m.rangeEndDate.Month(), m.rangeEndDate.Day(), 0, 0, 0, 0, time.UTC)
			end = endDay.AddDate(0, 0, 1)
		}
		return func() tea.Msg {
			return EventFormSaveMsg{
				CalendarID:         calID,
				Title:              title,
				Description:        strings.TrimSpace(m.descField.Value()),
				Location:           strings.TrimSpace(m.locationField.Value()),
				ConferenceURI:      strings.TrimSpace(m.conferenceField.Value()),
				MeetingNote:        strings.TrimSpace(m.meetingNoteField.Value()),
				URL:                url,
				Attachments:        attachments,
				AttachmentsChanged: attachmentsChanged,
				StartTime:          start,
				EndTime:            end,
				AllDay:             true,
				RecurrenceRule:     rrule,
				Timezone:           tzName,
				Transp:             m.transparencyField.Value(),
				Class:              m.visibilityField.Value(),
				EventType:          m.typeField.Value(),
				Categories:         strings.TrimSpace(m.tagsField.Value()),
				Attendees:          attendees,
				Alarms:             m.alarms,
				InstanceTime:       m.instanceTime,
			}
		}
	}

	startVal := strings.TrimSpace(m.timeField.StartValue())
	endVal := strings.TrimSpace(m.timeField.EndValue())

	st, err := time.Parse("15:04", startVal)
	if err != nil {
		for i, k := range m.fieldKeys {
			if k == efKeyTime {
				f.SetError(i, "Invalid start time (use HH:MM)")
				return nil
			}
		}
		return nil
	}
	et, err := time.Parse("15:04", endVal)
	if err != nil {
		for i, k := range m.fieldKeys {
			if k == efKeyTime {
				f.SetError(i, "Invalid end time (use HH:MM)")
				return nil
			}
		}
		return nil
	}

	// Interpret entered times in the selected timezone, then convert to UTC.
	start := time.Date(day.Year(), day.Month(), day.Day(),
		st.Hour(), st.Minute(), 0, 0, loc).UTC()
	endDay := day
	if m.rangeHasEnd {
		endDay = m.rangeEndDate
		// rangeEndDate holds the last *included* day (multiDayEndDate
		// subtracts the exclusive midnight day for display). A midnight
		// end time means the event runs through the end of that day, i.e.
		// to exclusive midnight of the following day, so re-add the day
		// here to keep the save path symmetric with the display path and
		// avoid silently shifting the end back 24h (issue #208). Mirrors
		// the all-day branch's endDay.AddDate(0, 0, 1).
		if et.Hour() == 0 && et.Minute() == 0 {
			endDay = endDay.AddDate(0, 0, 1)
		}
	}
	end := time.Date(endDay.Year(), endDay.Month(), endDay.Day(),
		et.Hour(), et.Minute(), 0, 0, loc).UTC()
	// Same-day cross-midnight fallback (HH:MM→HH:MM where end ≤ start).
	if !m.rangeHasEnd && !end.After(start) {
		end = end.AddDate(0, 0, 1)
	}

	desc := strings.TrimSpace(m.descField.Value())
	location := strings.TrimSpace(m.locationField.Value())
	conference := strings.TrimSpace(m.conferenceField.Value())
	meetingNote := strings.TrimSpace(m.meetingNoteField.Value())

	return func() tea.Msg {
		return EventFormSaveMsg{
			CalendarID:         calID,
			Title:              title,
			Description:        desc,
			Location:           location,
			ConferenceURI:      conference,
			MeetingNote:        meetingNote,
			URL:                url,
			Attachments:        attachments,
			AttachmentsChanged: attachmentsChanged,
			StartTime:          start,
			EndTime:            end,
			RecurrenceRule:     rrule,
			Timezone:           tzName,
			Transp:             m.transparencyField.Value(),
			Class:              m.visibilityField.Value(),
			EventType:          m.typeField.Value(),
			Categories:         strings.TrimSpace(m.tagsField.Value()),
			Attendees:          attendees,
			Alarms:             m.alarms,
			InstanceTime:       m.instanceTime,
		}
	}
}
