package tui

import (
	"context"
	"errors"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/douglasdemoura/chroncal/internal/freebusy"
	"github.com/douglasdemoura/chroncal/internal/sharefreebusy"
)

// handleShareExport validates and exports share files.
func (m Model) handleShareExport(msg ShareExportRequestedMsg) (tea.Model, tea.Cmd) {
	if errText := ValidateShareExport(msg.From, msg.To, msg.Path); errText != "" {
		m.err = errors.New(errText)
		return m, nil
	}
	ids, owners, errText := shareCalendarIDsOwners(m, msg.Calendars)
	if errText != "" {
		m.err = errors.New(errText)
		return m, nil
	}
	if _, statErr := os.Stat(msg.Path); statErr == nil && !m.shareOverwrite {
		m.shareOverwrite = true
		m.err = errors.New("file exists, press Export again to overwrite")
		return m, nil
	}
	m.shareOverwrite = false
	m.shareOpen = false
	from, to, capped := sharefreebusy.CapRange(msg.From, msg.To)
	work := msg.WorkHours
	return m, func() tea.Msg {
		result, err := freebusy.Compute(context.Background(), m.app.Recurrences, from, to, ids, owners)
		if err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path, Capped: capped}
		}
		ics, err := sharefreebusy.ExportFreeWork(result.Periods, from, to, organizerForShare(m), work)
		if err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path, Capped: capped}
		}
		if err := os.WriteFile(msg.Path, ics, 0o600); err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path, Capped: capped}
		}
		free := sharefreebusy.Invert(result.Periods, from, to)
		if work {
			free = sharefreebusy.ClampWorkHours(free)
		}
		if err := os.WriteFile(msg.Path+".txt", []byte(sharefreebusy.FormatText(free)), 0o600); err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path, Capped: capped}
		}
		return ShareExportDoneMsg{Path: msg.Path, Capped: capped}
	}
}

// shareCalendarIDsOwners returns visible calendar IDs and owners.
// spec is All or a comma name list.
func shareCalendarIDsOwners(m Model, spec string) ([]int64, map[int64]string, string) {
	owners := map[int64]string{}
	ids := make([]int64, 0, len(m.calendars))
	spec = strings.TrimSpace(spec)
	wantAll := spec == "" || strings.EqualFold(spec, "All")
	var want map[string]bool
	if !wantAll {
		want = map[string]bool{}
		for _, name := range strings.Split(spec, ",") {
			name = strings.TrimSpace(name)
			if name != "" {
				want[strings.ToLower(name)] = true
			}
		}
		if len(want) == 0 {
			return nil, nil, "Enter calendar names or All"
		}
	}
	for id, cal := range m.calendars {
		if m.hiddenCalendars[id] {
			continue
		}
		if !wantAll && !want[strings.ToLower(cal.Name)] {
			continue
		}
		ids = append(ids, id)
		owners[id] = cal.OwnerEmail
	}
	if len(ids) == 0 {
		return nil, nil, "No matching calendar"
	}
	return ids, owners, ""
}

func organizerForShare(m Model) string {
	for _, cal := range m.calendars {
		if cal.OwnerEmail != "" {
			return cal.OwnerEmail
		}
	}
	return ""
}

// shareCappedNote is the toast text of an export that CapRange cut.
const shareCappedNote = "Range capped to 31 days"

// finishShareExport closes the share dialog and reports the result. The
// export runs in the background, so an overlay can be open when it ends.
// dispatchLifecycleMsg routes the message, so no overlay takes it. The cap
// note uses the toast, because a running sync owns the status line.
func (m Model) finishShareExport(msg ShareExportDoneMsg) (Model, tea.Cmd) {
	m.shareOpen = false
	if msg.Err != nil {
		m.err = msg.Err
		return m, nil
	}
	if msg.Capped {
		return m, m.toast.Notice(shareCappedNote)
	}
	return m, nil
}
