package tui

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/douglasdemoura/chroncal/internal/auth"
	"github.com/douglasdemoura/chroncal/internal/caldav"
	"github.com/douglasdemoura/chroncal/internal/calendar"
	"github.com/douglasdemoura/chroncal/internal/icaltransfer"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/douglasdemoura/chroncal/internal/textsafe"
)

func (m Model) handleCalendarsLoaded(msg calendarsLoadedMsg) (tea.Model, tea.Cmd) {
	if msg.err == nil {
		m.calendars = msg.calendars
		m.accounts = msg.accounts
		if msg.accountsErr == nil {
			m = m.dropRemovedTokenSaveFailures()
		}
		// Overlay any unconfirmed reorder so a reload that races an
		// in-flight SetOrder reflects the user's move instead of the stale
		// DB order. Applied to m.calendars itself so the sidebar items and
		// the manage dialog (both built below from m.calendars) agree.
		for id, pos := range m.pendingOrder {
			if c, ok := m.calendars[id]; ok {
				c.DisplayOrder = pos
				m.calendars[id] = c
			} else {
				// Gone from a full reload (deleted) — drop the stale pending
				// entry so the map can't grow without bound across
				// reorder+delete cycles.
				delete(m.pendingOrder, id)
			}
		}
		for id, p := range m.pendingMute {
			if c, ok := m.calendars[id]; ok {
				c.AlarmsMuted = p.muted
				m.calendars[id] = c
			}
		}
		for accountID, pos := range m.pendingAccountOrder {
			found := false
			for id, c := range m.calendars {
				if c.AccountID != accountID {
					continue
				}
				found = true
				c.AccountOrder = pos
				m.calendars[id] = c
			}
			if !found {
				delete(m.pendingAccountOrder, accountID)
			}
		}
		m.sidebar = m.sidebar.SetList(m.sidebar.List().SetItems(sortedCalendarListItems(m.calendars)))
		// Prune stale hidden IDs after CalendarListModel has done its pruning.
		m.hiddenCalendars = m.sidebar.List().HiddenSet()
		m.saveUIState()
		// Rebuild the per-view CalendarEvent slices so rename/color edits
		// reflect immediately — eventsToCalendar reads colors from
		// m.calendars at conversion time.
		m = m.refreshCalendarViews()
		if m.calendarManagerOpen {
			m.calendarManager = m.calendarManager.SetData(m.calendars, m.hiddenCalendars)
			if m.calendarManager.Screen() == CalendarManagerScreenAccount {
				if params, ok := m.accountSettingsParams(m.calendarManager.ActiveAccountID()); ok {
					m.calendarManager = m.calendarManager.OpenAccount(params).SetSize(m.width, m.height)
				}
			}
		}
	}
	return m, nil
}

func (m Model) handleCalendarVisibilityToggled(msg CalendarVisibilityToggledMsg) (tea.Model, tea.Cmd) {
	// Mirror the toggle into the open calendar manager. Its root list
	// and reopened detail params then never go stale. The manager's own
	// updateCalendar mirror is only reachable through this forward.
	if m.calendarManagerOpen {
		m.calendarManager, _ = m.calendarManager.Update(msg)
	}
	if m.hiddenCalendars == nil {
		m.hiddenCalendars = map[int64]bool{}
	}
	if msg.Hidden {
		m.hiddenCalendars[msg.ID] = true
	} else {
		delete(m.hiddenCalendars, msg.ID)
	}
	list := m.sidebar.List().SetHidden(msg.ID, msg.Hidden)
	m.sidebar = m.sidebar.SetList(list)
	m.saveUIState()
	m = m.refreshCalendarViews()
	if m.dialogOpen {
		dayEvents := eventsOn(filterVisibleEvents(m.events, m.hiddenCalendars), m.dialog.day)
		m.dialog = m.dialog.SetEvents(dayEvents)
	}
	return m, nil
}

func (m Model) handleCalendarReordered(msg CalendarReorderedMsg) (tea.Model, tea.Cmd) {
	// A reorder can originate from the sidebar list or the manage
	// dialog. Mirror it into m.calendars so both views (and any later
	// reload-from-cache) stay coherent. Record it as pending. A
	// reload that races the async SetOrder below then does not revert
	// to the stale DB order.
	ids := msg.IDs
	if m.pendingOrder == nil {
		m.pendingOrder = make(map[int64]int64, len(ids))
	}
	for i, id := range ids {
		m.pendingOrder[id] = int64(i)
		if info, ok := m.calendars[id]; ok {
			info.DisplayOrder = int64(i)
			m.calendars[id] = info
		}
	}
	// Re-sort the sidebar from the updated order. A dialog-originated
	// reorder then shows up behind the dialog. For a sidebar-originated
	// one it re-applies the order the list already swapped to. Keep
	// the cursor by calendar identity. A reorder from either surface
	// then never leaves the sidebar highlight on a different calendar.
	m.sidebar = m.sidebar.SetList(m.sidebar.List().SetItemsPreservingCursor(sortedCalendarListItems(m.calendars)))
	if m.calendarManagerOpen {
		m.calendarManager = m.calendarManager.SetData(m.calendars, m.hiddenCalendars)
	}
	return m, func() tea.Msg {
		return calendarOrderSavedMsg{ids: ids, err: m.app.Calendars.SetOrder(context.Background(), ids)}
	}
}

func (m Model) handleCalendarOrderSaved(msg calendarOrderSavedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		return m, m.toast.Failed("Reorder", msg.err.Error())
	}
	// Clear only the positions this save confirmed. A newer reorder may
	// have updated m.pendingOrder while this write was in flight. That
	// one stays pending until its own save lands.
	for i, id := range msg.ids {
		if m.pendingOrder[id] == int64(i) {
			delete(m.pendingOrder, id)
		}
	}
	return m, nil
}

// refuseTransfer shows in the transfer dialog that a running operation holds
// the sync gate. The dialog keeps its values, so the user can try again.
func (m Model) refuseTransfer(transfer CalendarTransferDialogModel) Model {
	m.calendarManager = m.calendarManager.SetTransfer(transfer.WithError(errors.New(syncBusyText)))
	return m
}

// transferRun names the running operation of the iCal transfer dialog. The
// dialog can close while the operation runs, so the host keeps the name.
type transferRun struct {
	running    bool
	generation uint64
	// writes is true for an import and an export. Nothing stops them, so
	// they keep the sync gate until the finished message arrives. A preview
	// only reads a file, so a close of the dialog ends it.
	writes bool
}

// is reports whether a result message belongs to the running operation.
func (r transferRun) is(generation uint64) bool {
	return r.running && r.generation == generation
}

// endTransfer ends the running operation of the transfer dialog. With no
// such operation it does nothing, so a close of the dialog never ends a sync
// that runs behind it.
func (m Model) endTransfer() (Model, tea.Cmd) {
	if !m.transferRun.running {
		return m, nil
	}
	m.transferRun = transferRun{}
	m.syncStatus = ""
	return m.endSync()
}

// openTransfer returns the transfer dialog when it still shows the operation
// with this generation.
func (m Model) openTransfer(generation uint64) (CalendarTransferDialogModel, bool) {
	transfer, ok := m.calendarManager.Transfer()
	if !ok || transfer.Generation() != generation {
		return CalendarTransferDialogModel{}, false
	}
	return *transfer, true
}

func (m Model) handleCalendarImportPreviewRequested(msg CalendarImportPreviewRequestedMsg) (tea.Model, tea.Cmd) {
	transfer, ok := m.calendarManager.Transfer()
	if !ok || transfer.Generation() != msg.Generation {
		return m, nil
	}
	if m.syncing {
		return m.refuseTransfer(*transfer), nil
	}
	m.syncing = true
	m.transferRun = transferRun{running: true, generation: msg.Generation}
	m.syncStatus = "Reading iCal file…"
	path := msg.Path
	return m, func() tea.Msg {
		preview, err := icaltransfer.ParsePath(path)
		return calendarImportPreviewReadyMsg{Generation: msg.Generation, Path: path, Preview: preview, Err: err}
	}
}

func (m Model) handleCalendarImportPreviewReady(msg calendarImportPreviewReadyMsg) (tea.Model, tea.Cmd) {
	if !m.transferRun.is(msg.Generation) {
		return m, nil
	}
	m, queued := m.endTransfer()
	transfer, open := m.openTransfer(msg.Generation)
	if !open {
		return m, queued
	}
	if msg.Err != nil {
		next := transfer.WithError(msg.Err)
		m.calendarManager = m.calendarManager.SetTransfer(next)
		m.syncStatus = "iCal preview failed: " + msg.Err.Error()
		return m, queued
	}
	if msg.Preview.Events+msg.Preview.Todos+msg.Preview.Journals == 0 {
		err := fmt.Errorf("no importable VEVENT, VTODO, or VJOURNAL components")
		if msg.Preview.FreeBusy > 0 {
			err = fmt.Errorf("%w; VFREEBUSY is preview-only", err)
		}
		m.calendarManager = m.calendarManager.SetTransfer(transfer.WithError(err))
		m.syncStatus = "iCal preview failed: " + err.Error()
		return m, queued
	}
	next := transfer.WithPreview(msg.Path, msg.Preview, calendarImportDestinations(m.calendars, msg.Preview)).
		SetSize(m.width, m.height)
	m.calendarManager = m.calendarManager.SetTransfer(next)
	m.syncStatus = ""
	return m, queued
}

func (m Model) handleCalendarImportRequested(msg CalendarImportRequestedMsg) (tea.Model, tea.Cmd) {
	transfer, ok := m.calendarManager.Transfer()
	if !ok || transfer.Generation() != msg.Generation {
		return m, nil
	}
	if m.syncing {
		return m.refuseTransfer(*transfer), nil
	}
	m.syncing = true
	m.transferRun = transferRun{running: true, generation: msg.Generation, writes: true}
	m.syncStatus = "Importing iCal file…"
	request := msg
	return m, func() tea.Msg {
		ctx := context.Background()
		calendarID := request.CalendarID
		created := false
		if calendarID == 0 {
			cal, err := m.app.Calendars.Create(ctx, request.NewName, model.NormalizeHexColor(request.NewColor), "")
			if err != nil {
				return calendarImportFinishedMsg{Generation: request.Generation, Err: fmt.Errorf("create destination calendar: %w", err)}
			}
			calendarID = cal.ID
			created = true
		}
		cleanup := func(cause error) calendarImportFinishedMsg {
			if !created {
				return calendarImportFinishedMsg{Generation: request.Generation, CalendarID: calendarID, Err: cause}
			}
			if err := m.app.Calendars.Delete(ctx, calendarID); err != nil {
				cause = errors.Join(cause, fmt.Errorf("remove incomplete calendar: %w", err))
			}
			return calendarImportFinishedMsg{Generation: request.Generation, Err: cause}
		}
		if err := icaltransfer.ValidateDestination(ctx, m.app, calendarID, request.Preview); err != nil {
			return cleanup(err)
		}
		summary := icaltransfer.Import(ctx, m.app, calendarID, &request.Preview.Result)
		// A run that landed nothing leaves no new calendar behind. A run
		// that landed items keeps them: one refused item, for example a
		// todo of a synced calendar (issue #882), must not take the
		// imported events with it. The status line then shows the
		// failed items and the first warning.
		// The warnings of the import come after the warnings of the parse.
		importWarnings := summary.Warnings[min(len(request.Preview.Warnings), len(summary.Warnings)):]
		landed := len(summary.Events) + len(summary.Todos) + len(summary.Journals)
		skipped := summary.SkippedTodos + summary.SkippedJournals
		if landed == 0 && (summary.Failed > 0 || skipped > 0) {
			cause := fmt.Errorf("no item landed: %d failed, %d skipped", summary.Failed, skipped)
			if len(importWarnings) > 0 {
				cause = fmt.Errorf("%w: %s", cause, statusText(importWarnings[0]))
			}
			return cleanup(cause)
		}
		return calendarImportFinishedMsg{Generation: request.Generation, CalendarID: calendarID, Summary: summary, ImportWarnings: importWarnings}
	}
}

func (m Model) handleCalendarImportFinished(msg calendarImportFinishedMsg) (tea.Model, tea.Cmd) {
	if !m.transferRun.is(msg.Generation) {
		return m, nil
	}
	m, queued := m.endTransfer()
	transfer, open := m.openTransfer(msg.Generation)
	m.statusToken++
	if msg.Err != nil {
		if open {
			m.calendarManager = m.calendarManager.SetTransfer(transfer.WithError(msg.Err))
		}
		m.syncStatus = "iCal import failed: " + msg.Err.Error()
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}
	if open {
		m.calendarManager = m.calendarManager.CompleteTransfer(msg.CalendarID)
	}
	imported := len(msg.Summary.Events) + len(msg.Summary.Todos) + len(msg.Summary.Journals)
	m.syncStatus = importStatus(imported, msg.Summary, msg.ImportWarnings)
	return m, tea.Batch(queued, m.loadCalendars(), m.loadEvents(), m.expireStatusAfter(10*time.Second, m.statusToken))
}

func (m Model) handleCalendarExportWriteRequested(msg CalendarExportWriteRequestedMsg) (tea.Model, tea.Cmd) {
	transfer, ok := m.calendarManager.Transfer()
	if !ok || transfer.Generation() != msg.Generation {
		return m, nil
	}
	if m.syncing {
		return m.refuseTransfer(*transfer), nil
	}
	m.syncing = true
	m.transferRun = transferRun{running: true, generation: msg.Generation, writes: true}
	m.syncStatus = "Exporting calendar…"
	request := msg
	return m, func() tea.Msg {
		summary, err := icaltransfer.ExportCalendarFile(
			context.Background(), m.app, request.CalendarID, request.Name, request.Path,
		)
		return calendarExportFinishedMsg{Generation: request.Generation, Path: request.Path, Summary: summary, Err: err}
	}
}

func (m Model) handleCalendarExportFinished(msg calendarExportFinishedMsg) (tea.Model, tea.Cmd) {
	if !m.transferRun.is(msg.Generation) {
		return m, nil
	}
	m, queued := m.endTransfer()
	transfer, open := m.openTransfer(msg.Generation)
	m.statusToken++
	if msg.Err != nil {
		if open {
			m.calendarManager = m.calendarManager.SetTransfer(transfer.WithError(msg.Err))
		}
		m.syncStatus = "Calendar export failed: " + msg.Err.Error()
		return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
	}
	if open {
		m.calendarManager = m.calendarManager.CloseTransfer()
	}
	m.syncStatus = fmt.Sprintf("Exported %d events, %d todos, %d journals to %s",
		msg.Summary.Events, msg.Summary.Todos, msg.Summary.Journals, msg.Path)
	return m, tea.Batch(queued, m.expireStatusAfter(10*time.Second, m.statusToken))
}

func (m Model) handleCalendarManagerRequested(msg CalendarManagerRequestedMsg) (tea.Model, tea.Cmd) {
	m.calendarManager = m.calendarManager.SetData(m.calendars, m.hiddenCalendars)
	m.calendarManagerOpen = true
	switch msg.Target {
	case CalendarManagerTargetRoot:
		m.calendarManager = m.calendarManager.CloseDetail()
	case CalendarManagerTargetCalendar:
		m.calendarManager = m.calendarManager.CloseDetail()
		m.calendarManager = m.calendarManager.SelectCalendar(msg.CalendarID)
		if info, ok := m.calendars[msg.CalendarID]; ok {
			params := CalendarDialogParams{
				AlarmsMuted:   info.AlarmsMuted,
				ID:            msg.CalendarID,
				AccountID:     info.AccountID,
				AccountName:   info.AccountName,
				Name:          info.Name,
				Color:         info.Color,
				Description:   info.Description,
				OwnerEmail:    info.OwnerEmail,
				RemoteLinked:  info.AccountID != 0,
				LocalPath:     info.LocalPath,
				LastSyncAt:    info.LastSyncAt,
				LastSyncError: info.LastSyncError,
				IsDefault:     info.IsDefault,
				Hidden:        m.hiddenCalendars[msg.CalendarID],
			}
			if params.AccountName == "" {
				if configured, exists := m.accounts[info.AccountID]; exists {
					params.AccountName = configured.DisplayName
				}
			}
			m.calendarManager = m.calendarManager.OpenCalendar(params).SetSize(m.width, m.height)
		}
	case CalendarManagerTargetAccount:
		m.calendarManager = m.calendarManager.CloseDetail()
		if params, ok := m.accountSettingsParams(msg.AccountID); ok {
			m.calendarManager = m.calendarManager.OpenAccount(params).SetSize(m.width, m.height)
		}
	case CalendarManagerTargetLocalCreate:
		m.calendarManager = m.calendarManager.CloseDetail()
		params := CalendarDialogParams{Color: "#a6e3a1", OfferDefault: len(m.calendars) > 0}
		m.calendarManager = m.calendarManager.OpenCalendar(params).SetSize(m.width, m.height)
	case CalendarManagerTargetAccountConnect:
		m.calendarManager = m.calendarManager.CloseDetail()
		m.calendarManager = m.calendarManager.OpenAccountConnection().SetSize(m.width, m.height)
	case CalendarManagerTargetImport:
		m.calendarManager = m.calendarManager.CloseDetail()
		m.calendarTransferGeneration++
		m.calendarManager = m.calendarManager.OpenImport(m.calendarTransferGeneration)
	}
	return m, nil
}

func (m Model) handleCalendarSaved(msg CalendarSavedMsg) (tea.Model, tea.Cmd) {
	// Metadata saves stay blocked while a sync or OAuth completion is
	// writing to the calendars table. Never do this in silence. Surface
	// the block as a form error. The editor and draft then stay intact
	// and the user knows to retry.
	if m.syncing || m.oauthPending {
		return m, func() tea.Msg {
			return calendarMutationDoneMsg{err: errors.New(syncBusyText)}
		}
	}
	// Keep the dialog open until the mutation succeeds so we can
	// show validation errors (e.g. duplicate name) on the form.
	saved := msg
	// Store the color in the form of the CLI: uppercase hex (issue #889).
	// A color that differs only in case from the stored color keeps the
	// stored form, so an edit does not mark the color of a synced
	// calendar dirty.
	color := model.NormalizeHexColor(saved.Color)
	if stored, ok := m.calendars[saved.ID]; ok && saved.ID != 0 && strings.EqualFold(stored.Color, color) {
		color = stored.Color
	}
	movedTo, moved := m.movedCalendars[saved.ID]
	return m, func() tea.Msg {
		ctx := context.Background()
		var (
			cal calendar.Calendar
			err error
		)
		switch {
		case saved.ID == 0 && saved.AlarmsMuted:
			// The create and the mute share one transaction, so a failed
			// mute creates nothing.
			cal, err = m.app.Calendars.CreateMuted(ctx, saved.Name, color, saved.Description)
		case saved.ID == 0:
			cal, err = m.app.Calendars.Create(ctx, saved.Name, color, saved.Description)
		default:
			cal, err = m.app.Calendars.Update(ctx, saved.ID, saved.Name, color, saved.Description)
			if moved && errors.Is(err, sql.ErrNoRows) {
				err = errors.New(movedCalendarText(movedTo))
			}
		}
		if err != nil {
			return calendarMutationDoneMsg{err: err}
		}

		// An edit applies the mute at once (CalendarAlarmsMuteToggledMsg),
		// so only a create writes the checkbox, above.
		// A create commits before the steps below. When a step fails, the
		// host still selects the new calendar, so a second Save does not
		// create the calendar again.
		var createdID int64
		if saved.ID == 0 {
			createdID = cal.ID
		}

		if err := m.app.Calendars.SetOwnerEmail(ctx, cal.ID, saved.OwnerEmail); err != nil {
			return calendarMutationDoneMsg{err: err, createdID: createdID}
		}

		// MakeDefault only matters on create; edit-mode default moves
		// through the dedicated CalendarSetDefaultRequestedMsg path so
		// the rule stays in one place.
		if saved.ID == 0 && saved.MakeDefault {
			if derr := m.app.Calendars.SetDefault(ctx, cal.ID); derr != nil {
				return calendarMutationDoneMsg{err: derr, createdID: createdID}
			}
		}

		return calendarMutationDoneMsg{err: nil, createdID: createdID}
	}
}

func (m Model) handleCalendarKeepLocalRequested(msg CalendarKeepLocalRequestedMsg) (tea.Model, tea.Cmd) {
	if m.moveRunning() {
		// A new prompt replaces the armed move, and the move then never
		// ends its operation.
		return m, m.toast.Failed("Keep as local", syncBusyText)
	}
	// Keep the edit dialog open behind the confirm, mirroring the delete
	// flow: cancelling returns to the editor with the draft intact.
	message := fmt.Sprintf(
		"Keep %q as a local calendar?\n\nSyncing with its account stops; every downloaded event stays on this device.\nRe-adding it later from Manage Calendars creates a separate copy.",
		msg.Name,
	)
	return m.armConfirm(
		pendingAction{
			kind:   pendingActionCalendarKeepLocal,
			target: pendingTarget{calendarID: msg.ID},
		},
		NewConfirmDialogModel(message, "Keep as Local", m.theme),
	), nil
}

func (m Model) handleCalendarSetDefaultRequested(msg CalendarSetDefaultRequestedMsg) (tea.Model, tea.Cmd) {
	id := msg.ID
	return m, func() tea.Msg {
		// keepEditor: the Set as Default button lives on the edit form;
		// success must not pop the form and discard an unsaved draft.
		return calendarMutationDoneMsg{err: m.app.Calendars.SetDefault(context.Background(), id), keepEditor: true}
	}
}

func (m Model) handleCalendarTestRequested(msg CalendarTestRequestedMsg) (tea.Model, tea.Cmd) {
	req := msg
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), caldav.InteractiveProbeBudget())
		defer cancel()

		password := req.Password
		if strings.TrimSpace(req.PasswordCommand) != "" {
			// Run the command here so the ping uses the same secret a later
			// sync uses. The resolved secret never leaves this function.
			resolved, err := auth.Credential{PasswordCommand: req.PasswordCommand}.
				ResolvePassword(ctx)
			if err != nil {
				return CalendarTestResultMsg{Message: err.Error()}
			}
			password = resolved
		}

		meta, err := caldav.VerifyCalendarURL(ctx, req.URL, req.Username, password, req.AuthType, req.AllowInsecure)
		if err != nil {
			return CalendarTestResultMsg{Message: err.Error()}
		}
		message := "Connected"
		if meta.DisplayName != "" {
			message = fmt.Sprintf("Connected · %s", meta.DisplayName)
		}
		return CalendarTestResultMsg{OK: true, Message: message}
	}
}

// armCalendarDeleteCount records that a calendar-delete confirm is in
// flight while CountByCalendar runs. handleCalendarDeleteCount then
// ignores a count that arrives after clearPending (ctrl+c, cancel,
// manager close), so a stale result cannot re-arm a destructive confirm
// over quit or after the user has left the manager.
func (m Model) armCalendarDeleteCount(id, promoteID int64, name string) Model {
	m.pending = pendingAction{
		kind:   pendingActionCalendarDelete,
		target: pendingTarget{calendarID: id, promoteID: promoteID},
		label:  name,
	}
	return m
}

func (m Model) handleCalendarDeleteRequested(msg CalendarDeleteRequestedMsg) (tea.Model, tea.Cmd) {
	if m.moveRunning() {
		// A new prompt replaces the armed move, and the move then never
		// ends its operation.
		return m, m.toast.Failed("Delete", syncBusyText)
	}
	// Fetch the event count before the confirm dialog. The user then
	// knows how many events will be deleted alongside the calendar.
	// When the target is the current default, slot in a picker dialog
	// before the destructive confirm. The user then chooses the
	// replacement default. Never promote in silence.
	id, name := msg.ID, msg.Name
	// A declared calendar is refused before the confirm dialog, so the
	// user never confirms a delete that the service then refuses.
	if m.app != nil && m.app.Calendars.IsDeclared(name) {
		return m, func() tea.Msg {
			return calendarMutationDoneMsg{err: fmt.Errorf("calendar %q: %w", name, calendar.ErrDeclaredCalendar)}
		}
	}
	info, known := m.calendars[id]
	if known && info.IsDefault {
		candidates := defaultPromotionCandidates(m.calendars, id)
		if len(candidates) == 0 {
			// Last calendar: service will return ErrLastCalendar; let
			// the normal confirm flow surface the error verbatim.
			m = m.armCalendarDeleteCount(id, 0, name)
			return m, func() tea.Msg {
				count, _ := m.app.Events.CountByCalendar(context.Background(), id)
				return calendarDeleteCountMsg{id: id, name: name, eventCount: count}
			}
		}
		promoteCands := make([]int64, len(candidates))
		labels := make([]string, len(candidates))
		for i, c := range candidates {
			promoteCands[i] = c.id
			labels[i] = c.name
		}
		message := fmt.Sprintf("%q is the default calendar.\n\nChoose a new default before deleting it:", name)
		return m.armChoice(
			pendingAction{
				kind:   pendingActionCalendarPromote,
				target: pendingTarget{calendarID: id, promoteCands: promoteCands},
				label:  name,
			},
			NewChoiceDialogModel(message, m.theme, labels...),
		), nil
	}
	m = m.armCalendarDeleteCount(id, 0, name)
	return m, func() tea.Msg {
		count, _ := m.app.Events.CountByCalendar(context.Background(), id)
		return calendarDeleteCountMsg{id: id, name: name, eventCount: count}
	}
}

func (m Model) handleCalendarDeleteCount(msg calendarDeleteCountMsg) (tea.Model, tea.Cmd) {
	if m.pending.kind != pendingActionCalendarDelete || m.pending.target.calendarID != msg.id {
		return m, nil
	}
	if m.confirmOpen {
		// A second press of Delete gives a second count. The prompt of the
		// first one is on the screen.
		return m, nil
	}
	if !m.resultMayPromptForCalendar(msg.id) {
		m = m.clearPending()
		m.statusToken++
		m.syncStatus = "Calendar not deleted · open it and press Delete again"
		return m, m.expireStatusAfter(8*time.Second, m.statusToken)
	}
	// Keep the edit dialog open behind the confirm. If the user
	// cancels the confirm, they return to the edit dialog. They do
	// not lose their in-progress changes. The confirm dialog takes
	// input priority, so the edit dialog is visible but inert.
	message := fmt.Sprintf("Delete calendar %q?", msg.name)
	if msg.eventCount > 0 {
		if msg.eventCount == 1 {
			message = fmt.Sprintf("Delete calendar %q?\n\n%d event will be deleted", msg.name, msg.eventCount)
		} else {
			message = fmt.Sprintf("Delete calendar %q?\n\n%d events will be deleted", msg.name, msg.eventCount)
		}
	}
	if msg.promoteName != "" {
		message += fmt.Sprintf("\n\n%q will become the default.", msg.promoteName)
	}
	return m.armConfirm(
		pendingAction{
			kind:   pendingActionCalendarDelete,
			target: pendingTarget{calendarID: msg.id, promoteID: msg.promoteID},
		},
		NewConfirmDialogModel(message, "Delete", m.theme).
			Destructive(),
	), nil
}

func (m Model) handleCalendarManagerClosed(msg CalendarManagerClosedMsg) (tea.Model, tea.Cmd) {
	m.calendarManagerOpen = false
	var queued tea.Cmd
	if m.pendingAccountManagementID != 0 {
		m.accountManagementGeneration++
		m.pendingAccountManagementID = 0
		m, queued = m.endSync()
		m.syncStatus = ""
	}
	m, moveQueued := m.abandonPending()
	return m, tea.Batch(queued, moveQueued)
}

func (m Model) handleCalendarMutationDone(msg calendarMutationDoneMsg) (tea.Model, tea.Cmd) {
	if m.calendarManagerOpen {
		m.calendarManager, _ = m.calendarManager.Update(msg)
	}
	if msg.err != nil && msg.createdID != 0 {
		// The create committed and a later step failed. Show the new
		// calendar, so the user can fix the step in its edit form.
		failed := m.toast.Failed("Create calendar", msg.err.Error())
		if m.calendarManagerOpen {
			m.calendarManager = m.calendarManager.SelectAfterReload(msg.createdID)
		}
		return m, tea.Batch(failed, m.loadCalendars(), m.loadEvents())
	}
	if msg.err != nil {
		if m.calendarManagerOpen {
			m.calendarManager = m.calendarManager.FormSetError(cdIdxName, msg.err.Error())
			return m, nil
		}
		m.err = msg.err
		return m, nil
	}
	// m.calendarManagerOpen = false (Removed to keep it open)
	if m.calendarManagerOpen && msg.createdID != 0 {
		// The inspector shows the new calendar after the reload (issue #889).
		m.calendarManager = m.calendarManager.SelectAfterReload(msg.createdID)
	}
	return m, tea.Batch(m.loadCalendars(), m.loadEvents())
}

// importStatus is the status line of a finished import. It counts the
// items, the skipped and the failed items, and the warnings. It shows the
// first warning of the import, for example the calendar of a skipped todo
// (issue #882). The warnings of the parse come first in the summary, so
// importWarnings holds only the warnings of the import.
func importStatus(imported int, summary icaltransfer.Summary, importWarnings []string) string {
	status := fmt.Sprintf("Imported %d item(s)", imported)
	if skipped := summary.SkippedTodos + summary.SkippedJournals; skipped > 0 {
		status += fmt.Sprintf(", %d skipped", skipped)
	}
	if summary.Failed > 0 {
		status += fmt.Sprintf(", %d failed", summary.Failed)
	}
	status += fmt.Sprintf(", with %d warning(s)", len(summary.Warnings))
	if len(importWarnings) > 0 {
		status += ": " + statusText(importWarnings[0])
	}
	return status
}

// statusMaxRunes bounds a warning on the status line.
const statusMaxRunes = 160

// statusText returns w for the status line: safe to show, and cut to
// statusMaxRunes.
func statusText(w string) string {
	w = textsafe.Display(w)
	if r := []rune(w); len(r) > statusMaxRunes {
		w = string(r[:statusMaxRunes-1]) + "…"
	}
	return w
}
