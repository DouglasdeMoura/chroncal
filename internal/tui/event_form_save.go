package tui

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// attachmentLabels gives the form value of each attachment: its URI, or
// the file name of an inline file. An inline file with no name gets
// "attachment-N", so the field lists it and a save keeps it.
func attachmentLabels(atts []model.Attachment) []string {
	labels := make([]string, len(atts))
	unnamed := 0
	for i, a := range atts {
		switch {
		case a.URI != "":
			labels[i] = fieldText(a.URI)
		case a.Filename != "":
			labels[i] = fieldText(a.Filename)
		default:
			unnamed++
			labels[i] = fmt.Sprintf("attachment-%d", unnamed)
		}
	}
	return labels
}

// fieldText gives s as a text field shows it. The field replaces a tab
// or a newline and drops a control rune, so a stored value must take the
// same form before the form compares it with the field.
func fieldText(s string) string {
	ti := textinput.New()
	ti.CharLimit = 0
	ti.SetValue(s)
	return ti.Value()
}

// keepStored gives the stored value when the field still shows it, so an
// untouched value is saved byte for byte. Else it gives the field value.
func keepStored(fieldValue, stored string) string {
	v := strings.TrimSpace(fieldValue)
	if v == strings.TrimSpace(fieldText(stored)) {
		return strings.TrimSpace(stored)
	}
	return v
}

// attachmentsFieldValue joins the attachment labels into the
// comma-separated form value.
func attachmentsFieldValue(atts []model.Attachment) string {
	return strings.Join(attachmentLabels(atts), ", ")
}

// parseAttachmentsField turns the comma-separated attachments value into
// models. An entry that names a stored attachment keeps that attachment,
// so an inline file stays without a new read. Each other entry is a URI
// or a file path read as an inline file. A path that starts with "~/" is
// in the home directory. The error names the entry that the form cannot
// read.
func parseAttachmentsField(value string, stored []model.Attachment) ([]model.Attachment, string, error) {
	labels := attachmentLabels(stored)
	kept := make(map[string][]model.Attachment, len(stored))
	for i, a := range stored {
		kept[labels[i]] = append(kept[labels[i]], a)
	}
	var out []model.Attachment
	read := 0
	for _, target := range splitAttachmentEntries(value, labels) {
		if list := kept[target]; len(list) > 0 {
			out = append(out, list[0])
			kept[target] = list[1:]
			continue
		}
		var fmttype string
		if idx := strings.Index(target, ":"); idx > 0 && isMediaType(target[:idx]) {
			fmttype = target[:idx]
			target = strings.TrimSpace(target[idx+1:])
		}
		if hasURIScheme(target) {
			out = append(out, model.Attachment{URI: target, FmtType: fmttype})
			continue
		}
		path := target
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, target, err
			}
			path = filepath.Join(home, rest)
		}
		data, err := readAttachmentFile(path)
		if err != nil {
			return nil, target, err
		}
		if fmttype == "" {
			fmttype = mime.TypeByExtension(filepath.Ext(path))
		}
		read += len(data)
		out = append(out, model.Attachment{Data: data, Filename: filepath.Base(path), FmtType: fmttype})
	}
	// A larger body fails the import of each pull. Only a field that reads
	// a new file and grows the stored total meets the limit: files that a
	// pull stored stay, and a removal, a link, or a smaller file passes.
	if total := model.InlineBytes(out); read > 0 && total > model.MaxInlineAttachmentsTotalBytes && total > model.InlineBytes(stored) {
		return nil, "", errAttachmentsTotal
	}
	return out, "", nil
}

// maxAttachmentBytes is the largest file that the form attaches. It is
// the import limit: a larger file would sync up, and then no pull could
// read the event back.
const maxAttachmentBytes = model.MaxInlineAttachmentBytes

// errAttachmentTooLarge refuses a file larger than maxAttachmentBytes.
var errAttachmentTooLarge = errors.New("file is larger than 1 MB")

// errAttachmentsTotal refuses inline files larger than
// model.MaxInlineAttachmentsTotalBytes together.
var errAttachmentsTotal = errors.New("files are larger than 4 MB together")

// errAttachmentNotFile refuses a path that is not a regular file, such
// as a directory, a pipe, or a device. A read of a pipe can block.
var errAttachmentNotFile = errors.New("not a regular file")

// readAttachmentFile reads a regular file of at most maxAttachmentBytes.
func readAttachmentFile(path string) ([]byte, error) {
	// Check the kind before the open. An open of a named pipe blocks
	// until a writer comes, and the read runs in the update loop.
	if info, err := os.Stat(path); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, errAttachmentNotFile
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errAttachmentNotFile
	}
	if info.Size() > maxAttachmentBytes {
		return nil, errAttachmentTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAttachmentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAttachmentBytes {
		return nil, errAttachmentTooLarge
	}
	return data, nil
}

// attachmentErrorText gives the inline message for an entry that the
// form cannot attach. It names the entry and, for a size or a file-kind
// refusal, the reason.
func attachmentErrorText(entry string, err error) string {
	switch {
	case errors.Is(err, errAttachmentTooLarge):
		return entry + " is larger than 1 MB; attach a link to it instead"
	case errors.Is(err, errAttachmentsTotal):
		return "The files are larger than 4 MB together; attach links instead"
	case errors.Is(err, errAttachmentNotFile):
		return entry + " is not a file"
	default:
		return "Could not read " + entry
	}
}

// isMediaType reports that the prefix of an entry is a media type such
// as "application/pdf" (RFC 6838 section 4.2): two names with one slash
// between them. A path such as "/home/u/notes" is not a media type.
func isMediaType(prefix string) bool {
	typ, sub, ok := strings.Cut(prefix, "/")
	return ok && isMediaName(typ) && isMediaName(sub)
}

func isMediaName(v string) bool {
	if v == "" || len(v) > 127 {
		return false
	}
	for i, c := range v {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case i > 0 && strings.ContainsRune("!#$&-^_.+", c):
		default:
			return false
		}
	}
	return true
}

// splitAttachmentEntries splits the field value into entries.
//
//   - A known label (the label of a stored attachment) at the start of an
//     entry is one entry, also when it holds a comma.
//   - Else a comma ends the entry. A comma right after a URI stays part
//     of that URI when the next part starts no new entry, so
//     "https://x/a,b" is one entry and "https://a/x,https://b/y" is two.
//     A new entry starts after a space, or with a URI scheme, a MIME
//     prefix, or a path ("/", "~", ".").
func splitAttachmentEntries(value string, known []string) []string {
	labels := slices.Clone(known)
	slices.SortFunc(labels, func(a, b string) int { return len(b) - len(a) })
	var out []string
	rest := value
	for {
		rest = strings.TrimLeft(rest, " \t,")
		if rest == "" {
			return out
		}
		if l := knownLabelAt(rest, labels); l != "" {
			out = append(out, l)
			rest = rest[len(l):]
			continue
		}
		entry, after := nextCommaPart(rest)
		entry = strings.TrimSpace(entry)
		for hasURIScheme(entry) && after != nil {
			part, more := nextCommaPart(*after)
			if startsAttachmentEntry(part) {
				break
			}
			entry += "," + strings.TrimRight(part, " \t")
			after = more
		}
		out = append(out, entry)
		if after == nil {
			return out
		}
		rest = *after
	}
}

// knownLabelAt returns the longest label that starts s and ends at the
// end of s or at a comma. It returns "" when no label matches.
func knownLabelAt(s string, labels []string) string {
	for _, l := range labels {
		if l == "" || !strings.HasPrefix(s, l) {
			continue
		}
		tail := strings.TrimLeft(s[len(l):], " \t")
		if tail == "" || tail[0] == ',' {
			return l
		}
	}
	return ""
}

// nextCommaPart returns the text before the first comma and a pointer to
// the text after it. The pointer is nil when s has no comma.
func nextCommaPart(s string) (string, *string) {
	i := strings.IndexByte(s, ',')
	if i < 0 {
		return s, nil
	}
	after := s[i+1:]
	return s[:i], &after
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
	if i := strings.IndexByte(part, ':'); i > 0 && isMediaType(part[:i]) {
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
	// An untouched field keeps the stored list. A new row (a copy, an
	// override, or a split) then takes the attachments that the form
	// shows.
	attachments := slices.Clone(m.attachmentsStored)
	if attachmentsChanged {
		parsed, bad, err := parseAttachmentsField(m.attachmentsField.Value(), m.attachmentsStored)
		if err != nil {
			for i, k := range m.fieldKeys {
				if k == efKeyAttachments {
					f.SetError(i, attachmentErrorText(bad, err))
					break
				}
			}
			return nil
		}
		attachments = parsed
	}
	url := keepStored(m.urlField.Value(), m.urlStored)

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
		end := timeutil.AddDays(start, 1)
		if m.rangeHasEnd {
			endDay := time.Date(m.rangeEndDate.Year(), m.rangeEndDate.Month(), m.rangeEndDate.Day(), 0, 0, 0, 0, time.UTC)
			end = timeutil.AddDays(endDay, 1)
		}
		return func() tea.Msg {
			return EventFormSaveMsg{
				CalendarID:         calID,
				Title:              title,
				Description:        strings.TrimSpace(m.descField.Value()),
				Location:           strings.TrimSpace(m.locationField.Value()),
				ConferenceURI:      strings.TrimSpace(m.conferenceField.Value()),
				MeetingNote:        keepStored(m.meetingNoteField.Value(), m.meetingNoteStored),
				URL:                url,
				Attachments:        attachments,
				AttachmentsChanged: attachmentsChanged,
				SeriesFiles:        m.seriesFiles,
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
	// A time that a clock change skips moves to the end of the skipped hour.
	at := func(d time.Time, addDays int, clock time.Time) time.Time {
		return timeutil.InZone(time.Date(d.Year(), d.Month(), d.Day()+addDays,
			clock.Hour(), clock.Minute(), 0, 0, time.UTC), loc).UTC()
	}
	start := at(day, 0, st)
	endDay := day
	if m.rangeHasEnd {
		endDay = m.rangeEndDate
		// rangeEndDate holds the last *included* day (multiDayEndDate
		// subtracts the exclusive midnight day for display). A midnight
		// end time means the event runs through the end of that day, i.e.
		// to exclusive midnight of the following day, so re-add the day
		// here to keep the save path symmetric with the display path and
		// avoid silently shifting the end back 24h (issue #208). Mirrors
		// the all-day branch's timeutil.AddDays(endDay, 1).
		if et.Hour() == 0 && et.Minute() == 0 {
			endDay = timeutil.AddDays(endDay, 1)
		}
	}
	end := at(endDay, 0, et)
	// Same-day cross-midnight fallback (HH:MM→HH:MM where end ≤ start).
	if !m.rangeHasEnd && !et.After(st) {
		end = at(endDay, 1, et)
	} else if !m.rangeHasEnd && !end.After(start) {
		// A clock change skips both times. Keep the typed duration.
		end = start.Add(et.Sub(st))
	}

	desc := strings.TrimSpace(m.descField.Value())
	location := strings.TrimSpace(m.locationField.Value())
	conference := strings.TrimSpace(m.conferenceField.Value())
	meetingNote := keepStored(m.meetingNoteField.Value(), m.meetingNoteStored)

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
			SeriesFiles:        m.seriesFiles,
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
