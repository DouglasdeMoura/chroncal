package ical

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/emersion/go-ical"
)

// UnreadPart tells why the import of cal does not hold the whole object, or
// "" when it does (issue #1022). It does not change cal.
func UnreadPart(cal *ical.Calendar) string {
	res, err := ImportCalendarRemote(cloneCalendar(cal))
	if err != nil {
		return err.Error()
	}
	return res.UnreadPart
}

// ImportServerText imports the stored text of one server object. A text that
// is no iCalendar data gives an empty result with an UnreadPart. An empty text
// gives an error: an older build stored it for a body that it could not
// encode, so it tells nothing about the object.
func ImportServerText(text string) (ImportResult, error) {
	if text == "" {
		return ImportResult{}, errors.New("the server version has no text")
	}
	res, err := ImportFileRemote(strings.NewReader(text))
	if err == nil && strings.TrimSpace(text) == "" {
		err = io.ErrUnexpectedEOF // An empty object (caldav.UndecodableError).
	}
	if err == nil {
		return res, nil
	}
	var unread ImportResult
	unread.noteUnread("the object is no valid iCalendar data: " + err.Error())
	return unread, nil
}

// UnreadPartOfText is UnreadPart for the stored text of one object. An empty
// text gives "" (see ImportServerText).
func UnreadPartOfText(text string) string {
	res, err := ImportServerText(text)
	if err != nil {
		return ""
	}
	return res.UnreadPart
}

// ServerText returns the text of a server object. The encoder of go-ical
// refuses an object that breaks a rule, for example a component with no
// DTSTAMP. The import accepts such an object, and a conflict must store it, so
// the fallback writes the properties with no check.
func ServerText(cal *ical.Calendar) string {
	var buf bytes.Buffer
	if err := ical.NewEncoder(&buf).Encode(cal); err == nil {
		return buf.String()
	}
	var b strings.Builder
	writeUnchecked(&b, cal.Component)
	return b.String()
}

func writeUnchecked(b *strings.Builder, c *ical.Component) {
	b.WriteString("BEGIN:" + c.Name + "\r\n")
	for _, name := range sortedKeys(c.Props) {
		for _, p := range c.Props[name] {
			b.WriteString(name)
			for _, param := range sortedKeys(p.Params) {
				values := slices.Clone(p.Params[param])
				for i, v := range values {
					if strings.ContainsAny(v, ";:,") {
						values[i] = `"` + v + `"`
					}
				}
				b.WriteString(";" + param + "=" + strings.Join(values, ","))
			}
			b.WriteString(":" + p.Value + "\r\n")
		}
	}
	for _, child := range c.Children {
		writeUnchecked(b, child)
	}
	b.WriteString("END:" + c.Name + "\r\n")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
