package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/douglasdemoura/chroncal/internal/freebusy"
	"github.com/douglasdemoura/chroncal/internal/sharefreebusy"
)

// handleShareExport validates and exports share files.
func (m Model) handleShareExport(msg ShareExportRequestedMsg) (tea.Model, tea.Cmd) {
	if errText := ValidateShareExport(msg.From, msg.To, msg.Path); errText != "" {
		m.err = shareError{errors.New(errText)}
		return m, nil
	}
	ids, owners, errText := shareCalendarIDsOwners(m, msg.Calendars)
	if errText != "" {
		m.err = shareError{errors.New(errText)}
		return m, nil
	}
	if _, statErr := os.Stat(msg.Path); statErr == nil && !m.shareOverwrite {
		m.shareOverwrite = true
		m.err = shareError{errors.New("file exists, press Export again to overwrite")}
		return m, nil
	}
	// The input is now good, so an earlier error of the share dialog no
	// longer applies. Another error stays.
	var shareErr shareError
	if errors.As(m.err, &shareErr) {
		m.err = nil
	}
	m.shareOverwrite = false
	m.shareOpen = false
	from, to, _ := sharefreebusy.CapRange(msg.From, msg.To)
	work := msg.WorkHours
	return m, func() tea.Msg {
		result, err := freebusy.Compute(context.Background(), m.app.Recurrences, from, to, ids, owners)
		if err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path}
		}
		ics, err := sharefreebusy.ExportFreeWork(result.Periods, from, to, organizerForShare(m), work)
		if err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path}
		}
		if err := os.WriteFile(msg.Path, ics, 0o600); err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path}
		}
		free := sharefreebusy.Invert(result.Periods, from, to)
		if work {
			free = sharefreebusy.ClampWorkHours(free)
		}
		if err := os.WriteFile(msg.Path+".txt", []byte(sharefreebusy.FormatText(free)), 0o600); err != nil {
			return ShareExportDoneMsg{Err: err, Path: msg.Path}
		}
		return ShareExportDoneMsg{Path: msg.Path}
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

// finishShareExport reports the result of a share export. The export runs
// in the background, so an overlay can be open when it ends.
// dispatchLifecycleMsg routes the message, so no overlay takes it and an
// export error is not lost. The success line uses the status line, not the
// toast, so it never replaces an undo toast. A running sync owns the status
// line, so the success line stays off during a sync.
func (m Model) finishShareExport(msg ShareExportDoneMsg) (Model, tea.Cmd) {
	m.shareOpen = false
	if msg.Err != nil {
		m.err = shareError{msg.Err}
		return m, nil
	}
	if m.syncing {
		return m, nil
	}
	// The line names the file only. A long path in the status line pushes
	// the toast out of the footer.
	m.syncStatus = "Exported availability to " + filepath.Base(msg.Path)
	m.statusToken++
	return m, m.expireStatusAfter(shareStatusDelay, m.statusToken)
}

// shareStatusDelay is the time that the success line of a share export
// stays in the status line. The calendar export uses the same time.
const shareStatusDelay = 10 * time.Second

// shareError is an error of the share dialog: an input error or a failed
// export. A later export with good input clears it.
type shareError struct{ err error }

func (e shareError) Error() string { return e.err.Error() }
func (e shareError) Unwrap() error { return e.err }
