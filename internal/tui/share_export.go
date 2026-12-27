package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/douglasdemoura/chroncal/internal/freebusy"
	"github.com/douglasdemoura/chroncal/internal/sharefreebusy"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

// handleShareExport checks a share request and starts the export. An input
// error shows in the dialog, under the field that causes it. A file that
// exists asks for a confirm first. The dialog stays open behind the confirm,
// so a cancel returns to it with its values.
func (m Model) handleShareExport(msg ShareExportRequestedMsg) (tea.Model, tea.Cmd) {
	ids, owners, errText := shareCalendarIDsOwners(m, msg.Calendars)
	if errText != "" {
		return m.shareFieldError(shareCalIdx, errText)
	}
	existing, errText := shareTargetFiles(msg.Path)
	if errText != "" {
		return m.shareFieldError(sharePathIdx, errText)
	}
	if len(existing) > 0 {
		return m.armConfirm(
			pendingAction{
				kind:   pendingActionShareOverwrite,
				target: pendingTarget{share: shareExport{req: msg, ids: ids, owners: owners}},
			},
			NewConfirmDialogModel(shareOverwriteMessage(existing), "Replace", m.theme).
				Destructive(),
		), nil
	}
	return m.startShareExport(shareExport{req: msg, ids: ids, owners: owners})
}

// shareExport is a checked share request with its calendars.
type shareExport struct {
	req    ShareExportRequestedMsg
	ids    []int64
	owners map[int64]string
}

func (m Model) shareFieldError(field int, text string) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	m.shareDialog, cmd = m.shareDialog.WithFieldError(field, text)
	return m, cmd
}

// shareTargetFiles returns the names of the files that an export to path
// replaces: the .ics file and the text file beside it. The error text names
// a path that no export can write.
func shareTargetFiles(path string) ([]string, string) {
	if _, err := os.Stat(filepath.Dir(path)); errors.Is(err, fs.ErrNotExist) {
		return nil, "The folder of this path does not exist"
	}
	var existing []string
	for _, target := range []string{path, path + shareTextSuffix} {
		info, err := os.Stat(target)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return nil, sharePathFailure(path, err)
		case info.IsDir():
			return nil, textsafe.Display(filepath.Base(target)) + " is a folder"
		}
		existing = append(existing, textsafe.Display(filepath.Base(target)))
	}
	return existing, ""
}

// shareTextSuffix is the suffix of the text file that an export writes
// beside the .ics file.
const shareTextSuffix = ".txt"

// sharePathFailure returns the text of a file error. path is the path in the
// field above the error row, so the text does not repeat it. The text names
// another file, because the export also writes a text file beside path.
func sharePathFailure(path string, err error) string {
	file := "this file"
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
		if pathErr.Path != path {
			file = "“" + textsafe.Display(filepath.Base(pathErr.Path)) + "”"
		}
	}
	return "Cannot write " + file + ": " + err.Error()
}

func shareOverwriteMessage(names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("“%s” already exists.\n\nThe export replaces it.", names[0])
	}
	return fmt.Sprintf("“%s” already exist.\n\nThe export replaces them.", strings.Join(names, "” and “"))
}

// startShareExport closes the dialog and writes the files.
func (m Model) startShareExport(export shareExport) (tea.Model, tea.Cmd) {
	msg, ids, owners := export.req, export.ids, export.owners
	// The input is now good, so an earlier error of the share dialog no
	// longer applies. Another error stays.
	var shareErr shareError
	if errors.As(m.err, &shareErr) {
		m.err = nil
	}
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
		if err := os.WriteFile(msg.Path+shareTextSuffix, []byte(sharefreebusy.FormatText(free)), 0o600); err != nil {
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
//
// The path causes a failed write, so the dialog opens again with its values
// and shows the error under the path. When another dialog is open, that
// dialog stays, and the main view shows the error. The main view shows it too
// when the share dialog now holds the path of a later export.
func (m Model) finishShareExport(msg ShareExportDoneMsg) (Model, tea.Cmd) {
	if msg.Err != nil {
		var pathErr *fs.PathError
		if errors.As(msg.Err, &pathErr) && !m.anyOverlayOpen() &&
			strings.TrimSpace(stringFieldAt(&m.shareDialog.form, sharePathIdx)) == msg.Path {
			var cmd tea.Cmd
			m.shareDialog, cmd = m.shareDialog.WithFieldError(sharePathIdx, sharePathFailure(msg.Path, msg.Err))
			m.shareOpen = true
			return m, cmd
		}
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

// shareError is a failed share export. A later export with good input clears
// it.
type shareError struct{ err error }

func (e shareError) Error() string { return e.err.Error() }
func (e shareError) Unwrap() error { return e.err }
