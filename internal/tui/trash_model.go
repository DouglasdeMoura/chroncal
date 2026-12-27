package tui

import (
	"errors"
	"fmt"
	"image/color"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
	"github.com/douglasdemoura/chroncal/internal/trash"
)

// TrashViewRequestedMsg asks the host to open the trash overlay. Emitted by
// the command palette so its handle matches the shift+D key binding.
type TrashViewRequestedMsg struct{}

// TrashDialogClosedMsg is emitted when the dialog requests to close.
type TrashDialogClosedMsg struct{}

// TrashReloadMsg asks the host to re-query the trash aggregator and push
// the result back via SetEntries.
type TrashReloadMsg struct{}

// TrashRestoreRequestedMsg asks the host to call Service.Restore on each
// entry. Single-entry when nothing is marked (acts on the cursor row),
// multi-entry when the user has toggled marks with space.
type TrashRestoreRequestedMsg struct{ Entries []trash.Entry }

// TrashPurgeRequestedMsg asks the host to confirm and hard-remove every
// entry in the slice via Service.Purge.
type TrashPurgeRequestedMsg struct{ Entries []trash.Entry }

type trashKeyMap struct {
	Restore  key.Binding
	Purge    key.Binding
	PurgeAll key.Binding
	Mark     key.Binding
	MarkAll  key.Binding
}

func defaultTrashKeys() trashKeyMap {
	return trashKeyMap{
		Restore: key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "restore")),
		Purge:   key.NewBinding(key.WithKeys("x", "delete"), key.WithHelp("x", "purge")),
		// shift+X uses the same root letter as purge with shift =
		// "broader scope", matching the c/C and d/D pairs the app
		// already uses (new event vs manage calendars, undo delete
		// vs Recently Deleted).
		PurgeAll: key.NewBinding(key.WithKeys("X", "shift+x"), key.WithHelp("X", "purge all")),
		Mark:     key.NewBinding(key.WithKeys("space"), key.WithHelp("space", "select")),
		// A / shift+a is the TUI equivalent of macOS Cmd+A. Toggles so
		// a second press deselects, mirroring how Finder's Cmd+A then
		// Esc-equivalent works without needing a separate "clear" key.
		MarkAll: key.NewBinding(key.WithKeys("A", "shift+a"), key.WithHelp("A", "select all")),
	}
}

// TrashModel renders the "Recently deleted" two-column dialog. It's a
// thin wrapper around ListDialogModel that owns the trash-specific state
// (entries, calendar lookup) and translates shell events into trash-
// domain messages. Actions: Restore (primary), Purge (danger).
type TrashModel struct {
	shell     ListDialogModel
	entries   []trash.Entry
	calendars map[int64]CalendarInfo
	keys      trashKeyMap
	// marked is the set of entries the user has toggled with space. When
	// non-empty, Restore/Purge act on every entry in the set instead of
	// just the cursor row, and list rows render a checkbox prefix so the
	// selection state is visible at a glance. Keyed by entryKey so the
	// mapping survives kind-differentiated IDs.
	marked map[string]bool
}

// NewTrashModel builds an empty trash dialog. Call SetEntries to populate
// rows once the host has fetched them via trash.Service.List.
func NewTrashModel(calendars map[int64]CalendarInfo, h help.Model) TrashModel {
	m := TrashModel{
		shell: NewListDialogModel(h).
			SetTitle("Recently deleted"),
		calendars: calendars,
		keys:      defaultTrashKeys(),
		marked:    map[string]bool{},
	}
	return m.refresh()
}

// entryKey identifies a trash row across kinds so marks don't collide
// between rows from different domains that happen to share an ID.
func entryKey(e trash.Entry) string {
	return fmt.Sprintf("%d:%d", e.Kind, e.ID)
}

func (m TrashModel) SetSize(w, h int) TrashModel {
	m.shell = m.shell.SetSize(w, h)
	return m.refresh()
}

func (m TrashModel) SetSelectedColor(c color.Color) TrashModel {
	m.shell = m.shell.SetSelectedColor(c)
	return m
}

// SetEntries replaces the row list. It keeps selection by kind+ID. It
// drops marks for entries no longer in the list. Examples: rows that were
// just restored or purged by an earlier bulk action.
func (m TrashModel) SetEntries(entries []trash.Entry, calendars map[int64]CalendarInfo) TrashModel {
	prev, hadSel := m.selectedEntry()
	m.entries = entries
	m.calendars = calendars

	if len(m.marked) > 0 {
		present := make(map[string]bool, len(entries))
		for _, e := range entries {
			present[entryKey(e)] = true
		}
		for k := range m.marked {
			if !present[k] {
				delete(m.marked, k)
			}
		}
	}

	newSel := 0
	if hadSel {
		for i, e := range entries {
			if e.Kind == prev.Kind && e.ID == prev.ID {
				newSel = i
				break
			}
		}
	}
	m.shell = m.shell.SetSelected(newSel)
	return m.refresh()
}

// ClearMarks discards the current multi-select set. Call after a bulk
// action resolves so the next round starts clean.
func (m TrashModel) ClearMarks() TrashModel {
	if len(m.marked) == 0 {
		return m
	}
	m.marked = map[string]bool{}
	return m.refresh()
}

// markedEntries returns the entries targeted by the next action: the
// marked set when non-empty, otherwise a single-element slice for the
// cursor row. Empty slice when the list is empty.
func (m TrashModel) markedEntries() []trash.Entry {
	if len(m.marked) > 0 {
		out := make([]trash.Entry, 0, len(m.marked))
		for _, e := range m.entries {
			if m.marked[entryKey(e)] {
				out = append(out, e)
			}
		}
		return out
	}
	if e, ok := m.selectedEntry(); ok {
		return []trash.Entry{e}
	}
	return nil
}

// toggleMarkAll selects every entry when at least one is unmarked,
// otherwise clears the mark set. Mirrors Cmd+A → Cmd+A in Finder: a
// second press of the same key gives you back the empty state.
func (m TrashModel) toggleMarkAll() TrashModel {
	if len(m.entries) == 0 {
		return m
	}
	if len(m.marked) == len(m.entries) {
		m.marked = map[string]bool{}
		return m.refresh()
	}
	m.marked = make(map[string]bool, len(m.entries))
	for _, e := range m.entries {
		m.marked[entryKey(e)] = true
	}
	return m.refresh()
}

// toggleMark flips the mark on the cursor row.
func (m TrashModel) toggleMark() TrashModel {
	e, ok := m.selectedEntry()
	if !ok {
		return m
	}
	k := entryKey(e)
	if m.marked[k] {
		delete(m.marked, k)
	} else {
		m.marked[k] = true
	}
	return m.refresh()
}

func (m TrashModel) BoxSize() (int, int) { return m.shell.BoxSize() }
func (m TrashModel) View() string        { return m.shell.View() }
func (m TrashModel) Len() int            { return len(m.entries) }

func (m TrashModel) selectedEntry() (trash.Entry, bool) {
	idx := m.shell.Selected()
	if idx < 0 || idx >= len(m.entries) {
		return trash.Entry{}, false
	}
	return m.entries[idx], true
}

func (m TrashModel) labelWidth() int {
	if m.shell.isNarrow() {
		return 9
	}
	return 11
}

func (m TrashModel) detailWidth() int {
	boxW, _ := m.shell.BoxSize()
	if boxW == 0 {
		return 40
	}
	innerW := max(boxW-5, 10)
	if m.shell.isNarrow() {
		return innerW
	}
	return detailColumnWidth(innerW)
}

func (m TrashModel) listRowWidth() int {
	boxW, _ := m.shell.BoxSize()
	if boxW == 0 {
		return 0
	}
	innerW := max(boxW-5, 10)
	if m.shell.isNarrow() {
		return innerW
	}
	return listColumnWidth(innerW)
}

// refresh rebuilds rows, detail lines, actions, and help from the current
// entry list and selection.
func (m TrashModel) refresh() TrashModel {
	rows := make([]string, len(m.entries))
	sel := m.shell.Selected()
	listFocused := m.shell.FocusZone() == ListZoneList
	rowW := m.listRowWidth()
	selBG := m.shell.SelectedColor()
	for i, e := range m.entries {
		// Checkboxes are always visible — the empty box teaches users
		// that batch-select exists without forcing them to discover
		// Space first. Mirrors Finder's list-view checkbox mode and
		// Mail's edit-mode circles, which stay drawn whether anything
		// is selected or not.
		prefix := Glyphs["checkbox.off"] + " "
		if m.marked[entryKey(e)] {
			prefix = Glyphs["checkbox.on"] + " "
		}
		label := prefix + formatTrashRowLabel(e)
		if i == sel {
			if rowW > 0 {
				label = truncateTo(label, rowW)
			}
			style := lipgloss.NewStyle()
			switch {
			case listFocused:
				style = style.Reverse(true).Bold(true)
			case selBG != nil:
				style = style.Background(selBG).Foreground(activeTheme.SelectedText)
			}
			if rowW > 0 {
				style = style.Width(rowW)
			}
			label = style.Render(label)
		}
		rows[i] = label
	}
	m.shell = m.shell.SetRows(rows)

	if e, ok := m.selectedEntry(); ok {
		cal := m.calendars[e.CalendarID]
		rw := eventMetaURLRewriter(cal)
		title := textsafe.Display(e.Title)
		if title == "" {
			title = "(untitled)"
		}
		lines := trashDetailLines(e, cal, m.detailWidth(), m.labelWidth(), rw)
		m.shell = m.shell.SetDetailTitle(title).SetDetailLines(lines)
	} else {
		m.shell = m.shell.SetDetailTitle("").SetDetailLines(nil)
	}

	if len(m.entries) == 0 {
		faint := lipgloss.NewStyle().Faint(true)
		m.shell = m.shell.SetEmptyList("", []string{faint.Render("Nothing in the trash.")})
		m.shell = m.shell.SetActions(nil)
	} else {
		m.shell = m.shell.SetActions(m.buildActions())
	}

	m.shell = m.shell.SetTitleAction(m.purgeAllTitleAction())
	m.shell = m.shell.SetShortHelp(m.shortHelp()).SyncLayout()
	return m
}

func (m TrashModel) buildActions() []ListDialogAction {
	targets := m.markedEntries()
	if len(targets) == 0 {
		return nil
	}
	restoreLabel := "Restore"
	purgeLabel := "Purge"
	if len(targets) > 1 {
		restoreLabel = fmt.Sprintf("Restore (%d)", len(targets))
		purgeLabel = fmt.Sprintf("Purge (%d)", len(targets))
	}
	return []ListDialogAction{
		{Label: restoreLabel, Primary: true, Msg: func() tea.Msg { return TrashRestoreRequestedMsg{Entries: targets} }},
		{Label: purgeLabel, Danger: true, Msg: func() tea.Msg { return TrashPurgeRequestedMsg{Entries: targets} }},
	}
}

// purgeAllTitleAction returns the "Purge All (N)" button installed in
// the title bar. It is visually separate from per-row Restore / Purge at
// the bottom. That matches Photos.app / Notes.app placement of "Delete All"
// in the trash window header. Returns nil when the trash is empty. The
// slot then disappears entirely.
func (m TrashModel) purgeAllTitleAction() *ListDialogAction {
	if len(m.entries) == 0 {
		return nil
	}
	all := make([]trash.Entry, len(m.entries))
	copy(all, m.entries)
	label := fmt.Sprintf("Purge All (%d)", len(m.entries))
	return &ListDialogAction{
		Label: label, Danger: true,
		Msg: func() tea.Msg { return TrashPurgeRequestedMsg{Entries: all} },
	}
}

func (m TrashModel) shortHelp() []key.Binding {
	sk := m.shell.Keys()
	nav := key.NewBinding(
		key.WithKeys("up", "down", "k", "j"),
		key.WithHelp("↑↓", "navigate"),
	)
	if len(m.entries) == 0 {
		return []key.Binding{sk.Close}
	}
	return []key.Binding{nav, sk.Tab, m.keys.Mark, m.keys.MarkAll, m.keys.Restore, m.keys.Purge, m.keys.PurgeAll, sk.Close}
}

func (m TrashModel) Update(msg tea.Msg) (TrashModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m.handleKey(msg)
	case tea.MouseClickMsg:
		return m.handleMouse(msg)
	case tea.MouseWheelMsg:
		shell, cmd := m.shell.HandleMouseWheel(msg)
		m.shell = shell
		return m, cmd
	}
	return m, nil
}

func (m TrashModel) handleKey(msg tea.KeyPressMsg) (TrashModel, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Mark) && m.shell.FocusZone() == ListZoneList:
		return m.toggleMark(), nil
	case key.Matches(msg, m.keys.Mark) && m.shell.FocusedDanger():
		// Space never fires a danger button (Purge, Purge All). It puts
		// the focus on the list and marks the selected row there. On the
		// Restore button, Space goes to the shell and presses it.
		m.shell = m.shell.SetFocusZone(ListZoneList)
		return m.toggleMark(), nil
	case key.Matches(msg, m.keys.MarkAll):
		return m.toggleMarkAll(), nil
	}
	// Each action fires through the shell (FireAction, FireTitleAction), so
	// the focus goes to the list. The reload after a refused restore or a
	// canceled purge does not change the focus. A focus left on a button
	// would stop the list keys (issue #880).
	switch {
	case key.Matches(msg, m.keys.Restore):
		shell, cmd := m.shell.FireAction(0)
		if cmd == nil {
			return m, nil
		}
		m.shell = shell
		return m.refresh(), cmd
	case key.Matches(msg, m.keys.Purge):
		shell, cmd := m.shell.FireAction(1)
		if cmd == nil {
			return m, nil
		}
		m.shell = shell
		return m.refresh(), cmd
	case key.Matches(msg, m.keys.PurgeAll):
		// Purge All lives in the title bar, not the action row. The shell
		// has no title button for an empty trash, so it fires nothing.
		shell, cmd := m.shell.FireTitleAction()
		if cmd == nil {
			return m, nil
		}
		m.shell = shell
		return m.refresh(), cmd
	}

	shell, cmd, _ := m.shell.HandleKey(msg, func() tea.Msg { return TrashDialogClosedMsg{} })
	m.shell = shell
	return m.refresh(), cmd
}

func (m TrashModel) handleMouse(msg tea.MouseClickMsg) (TrashModel, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	if m.shell.TitleActionAtPosition(msg.X, msg.Y) {
		shell, cmd := m.shell.FireTitleAction()
		m.shell = shell
		return m.refresh(), cmd
	}
	if idx, ok := m.shell.RowAtPosition(msg.X, msg.Y); ok {
		m.shell = m.shell.ClickRow(idx)
		return m.refresh(), nil
	}
	if idx, ok := m.shell.ActionAtPosition(msg.X, msg.Y); ok {
		shell, cmd := m.shell.FireAction(idx)
		m.shell = shell
		return m.refresh(), cmd
	}
	return m, nil
}

// trashBulkTitle summarises the action target for toast + confirm prompts.
// Single-entry: the entry's title. Multi-entry: an "N items" count.
func trashBulkTitle(entries []trash.Entry) string {
	switch len(entries) {
	case 0:
		return ""
	case 1:
		return entries[0].Title
	default:
		return fmt.Sprintf("%d items", len(entries))
	}
}

// formatTrashRowLabel renders the list row as just the title. The detail
// pane on the right carries every timestamp the user might need. The
// left column stays compact. The selection highlight then paints a clean
// unbroken bar across the row.
func formatTrashRowLabel(e trash.Entry) string {
	if e.Title == "" {
		return "(untitled)"
	}
	return e.Title
}

// trashRestoreOrderNote tells the user which truncation of the series to
// restore first. It is empty when the entry restores now.
func trashRestoreOrderNote(e trash.Entry) string {
	if e.Kind != trash.KindEventSeriesTail || e.NewerTruncationID == 0 {
		return ""
	}
	same := !e.NewerTruncationCutoff.IsZero() && e.NewerTruncationCutoff.Equal(e.CutoffTime)
	return truncationOrderNote(e.NewerTruncationCutoff, same, e.AllDay)
}

// refusalReason renders the error of a restore or an undo for the toast. A
// refusal for a newer truncation gives the note of the detail pane
// (truncationOrderNote).
func refusalReason(err error) string {
	var newer *event.NewerTruncationError
	if !errors.As(err, &newer) {
		return storage.EditRefusalText(err)
	}
	return truncationOrderNote(newer.Cutoff, newer.SameCutoff, newer.AllDay)
}

// truncationOrderNote names the newer truncation to restore first. It shows
// the cutoff in local time, or as the UTC date for an all-day series. A zero
// cutoff gives the note with no cutoff.
func truncationOrderNote(cutoff time.Time, sameCutoff, allDay bool) string {
	switch {
	case cutoff.IsZero():
		return "restore the newer truncation of this series first"
	case sameCutoff:
		return "restore the newer truncation at the same cutoff first"
	}
	return "restore the truncation with cutoff " + trashOccurrenceTime(cutoff, allDay) + " first"
}

// trashOccurrenceTime renders the time of an occurrence of the series of a
// trash entry: an instance time or a cutoff. An all-day series stores its
// occurrences at midnight UTC, so it shows the date only. timeutil.Moment
// gives local midnight of that date (issue #875).
func trashOccurrenceTime(t time.Time, allDay bool) string {
	if allDay {
		return timeutil.Moment(t, true).Format("Mon, Jan 2")
	}
	return t.Local().Format("Mon, Jan 2 15:04")
}

// trashDetailLines renders the right-pane fields for a trash entry. The
// dialog is the ONLY place this data shows. Do not offer a secondary
// "open view" action. Everything the user needs to restore or purge lives
// here. Detail content branches on Kind. Todos show due-date, status, and
// progress. Journals show a start date where events would show a time
// range. The shell pins the entry title via SetDetailTitle. Do not
// prepend it here.
func trashDetailLines(e trash.Entry, cal CalendarInfo, w, labelWidth int, rw urlRewriter) []string {
	faint := lipgloss.NewStyle().Faint(true)

	var lines []string
	lines = append(lines, detailLine(faint, "Kind", e.Kind.Label(), labelWidth, w))
	if !e.DeletedAt.IsZero() {
		lines = append(lines, detailLine(faint, "Deleted", e.DeletedAt.Local().Format("Mon, Jan 2 15:04"), labelWidth, w))
	}

	switch e.Kind {
	case trash.KindEventInstance:
		if !e.InstanceTime.IsZero() {
			lines = append(lines, detailLine(faint, "Instance", trashOccurrenceTime(e.InstanceTime, e.AllDay), labelWidth, w))
		}
	case trash.KindEventSeriesTail:
		if !e.CutoffTime.IsZero() {
			lines = append(lines, detailLine(faint, "Cutoff", trashOccurrenceTime(e.CutoffTime, e.AllDay), labelWidth, w))
		}
		// A newer truncation of the series blocks the restore of this
		// one. The note names the entry to restore first. The note wraps,
		// because the cutoff at its end is the part that the user needs.
		if note := trashRestoreOrderNote(e); note != "" {
			lines = append(lines, detailWrappedLines(faint, "Restore", note, labelWidth, w)...)
		}
	case trash.KindTodo:
		if !e.DueDate.IsZero() {
			layout := "Mon, Jan 2 15:04"
			if e.DateOnly {
				layout = "Mon, Jan 2"
			}
			lines = append(lines, detailLine(faint, "Due", e.DueDate.Format(layout), labelWidth, w))
		}
		if e.PercentComplete > 0 {
			lines = append(lines, detailLine(faint, "Progress", fmt.Sprintf("%d%%", e.PercentComplete), labelWidth, w))
		}
	case trash.KindJournal:
		if !e.StartTime.IsZero() {
			lines = append(lines, detailLine(faint, "Entry date", e.StartTime.Format("Mon, Jan 2"), labelWidth, w))
		}
	default:
		// KindEvent has no kind-specific detail line; the shared event
		// fields render below via IsEvent().
	}

	// The purge keeps a master whose series still has live overrides. The
	// note names the rows, so the user can act on them. The note wraps,
	// because the row IDs are at its end.
	if note := e.KeptNote(); note != "" {
		lines = append(lines, detailWrappedLines(faint, "Purge", note, labelWidth, w)...)
	}

	if e.Kind.IsEvent() {
		if when := trashWhen(e); when != "" {
			lines = append(lines, detailLine(faint, "When", when, labelWidth, w))
		}
		if dur := trashDuration(e); dur != "" {
			lines = append(lines, detailLine(faint, "Duration", dur, labelWidth, w))
		}
		if e.AllDay {
			lines = append(lines, detailLine(faint, "All day", Glyphs["checkbox.on"], labelWidth, w))
		}
	}

	repeat := ""
	if e.Kind == trash.KindEventSeriesTail {
		repeat = e.PreviousRRule
	}
	lines = append(lines, eventMetaDetailLines(eventMetaDetailLinesOptions{
		labelStyle:  faint,
		width:       w,
		labelWidth:  labelWidth,
		urlRewriter: rw,
		calendar:    cal,
		location:    e.Location,
		status:      e.Status,
		tags:        e.Categories,
		repeat:      repeat,
	})...)

	if e.Description != "" {
		lines = append(lines, "")
		lines = append(lines, descriptionLines(e.Description, w, nil, false)...)
	}

	return lines
}

// trashWhen renders a "Fri, Apr 3 09:00 – 09:30" style range for event-
// kind entries. Returns empty for non-event kinds (todos/journals use
// their own Due / Entry-date rows).
func trashWhen(e trash.Entry) string {
	if e.AllDay {
		return "all day"
	}
	if e.StartTime.IsZero() {
		return ""
	}
	start := e.StartTime.Local()
	end := e.EndTime.Local()
	if end.IsZero() {
		return start.Format("Mon, Jan 2 15:04")
	}
	if start.Format("2006-01-02") == end.Format("2006-01-02") {
		return fmt.Sprintf("%s – %s", start.Format("Mon, Jan 2 15:04"), end.Format("15:04"))
	}
	return fmt.Sprintf("%s – %s", start.Format("Mon, Jan 2 15:04"), end.Format("Mon, Jan 2 15:04"))
}

func trashDuration(e trash.Entry) string {
	if e.AllDay || e.StartTime.IsZero() || e.EndTime.IsZero() {
		return ""
	}
	d := e.EndTime.Sub(e.StartTime)
	if d <= 0 {
		return ""
	}
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	switch {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		if h == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", h)
	default:
		return fmt.Sprintf("%dh %dm", h, m)
	}
}
