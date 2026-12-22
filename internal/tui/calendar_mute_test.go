package tui

import (
	"context"
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/require"
)

// focusMuteCheckbox moves the focus of the dialog to Mute all alarms.
func focusMuteCheckbox(t *testing.T, m CalendarDialogModel) CalendarDialogModel {
	t.Helper()
	for range m.form.ItemCount() + 4 {
		if m.form.Field(m.form.Focused()) == FormField(m.muteAlarmsCb) {
			return m
		}
		m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	}
	t.Fatal("Mute all alarms never took the focus")
	return m
}

// cmdMsgs runs cmd and returns its messages, with the messages of a batch.
func cmdMsgs(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, cmdMsgs(c)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

// In the editor of a calendar, Mute all alarms applies at once, as
// Display calendar does. The toggle never makes the form dirty.
func TestCalendarMuteDialogAppliesAtOnce(t *testing.T) {
	for _, muted := range []bool{false, true} {
		params := calendarDialogParamsFor(7, CalendarInfo{Name: "Work", Color: "#123456", AlarmsMuted: muted}, false)
		m := NewCalendarDialogModel(params, NewTheme(true))
		require.Equal(t, muted, m.muteAlarmsCb.Checked())
		m = focusMuteCheckbox(t, m)

		m, cmd := m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
		require.Equal(t, !muted, m.muteAlarmsCb.Checked())
		var toggled *CalendarAlarmsMuteToggledMsg
		for _, msg := range cmdMsgs(cmd) {
			if tm, ok := msg.(CalendarAlarmsMuteToggledMsg); ok {
				toggled = &tm
			}
		}
		require.NotNil(t, toggled, "the toggle must apply at once")
		require.Equal(t, CalendarAlarmsMuteToggledMsg{ID: 7, Muted: !muted}, *toggled)
		require.False(t, m.dirtyMetadata(), "an applied toggle is not an unsaved edit")
		require.Equal(t, !muted, m.Draft().AlarmsMuted)
	}
}

// In the new-calendar dialog no calendar exists yet, so the create applies
// the checkbox.
func TestCalendarMuteDialogCreateAppliesOnSave(t *testing.T) {
	m := NewCalendarDialogModel(CalendarDialogParams{Color: "#123456"}, NewTheme(true))
	m = focusMuteCheckbox(t, m)
	m, cmd := m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
	for _, msg := range cmdMsgs(cmd) {
		_, ok := msg.(CalendarAlarmsMuteToggledMsg)
		require.False(t, ok, "create mode has no calendar to mute yet")
	}
	require.True(t, m.muteAlarmsCb.Checked())
	m.form.Field(cdIdxName).(*TextField).SetValue("Holidays")
	_, cmd = m.form.Submit()
	require.NotNil(t, cmd)
	saved, ok := cmd().(CalendarSavedMsg)
	require.True(t, ok)
	require.True(t, saved.AlarmsMuted)
}

func TestCalendarMuteToggleWritesAtOnce(t *testing.T) {
	m, a := newDBBackedModel(t)
	ctx := context.Background()
	for _, muted := range []bool{true, false} {
		next, cmd := m.handleCalendarAlarmsMuteToggled(CalendarAlarmsMuteToggledMsg{ID: 1, Muted: muted})
		m = next.(Model)
		require.Equal(t, muted, m.calendars[1].AlarmsMuted, "the model takes the toggle at once")
		require.NotNil(t, cmd)
		saved := cmd().(calendarMuteSavedMsg)
		require.NoError(t, saved.err)
		cal, err := a.Calendars.Get(ctx, 1)
		require.NoError(t, err)
		require.Equal(t, muted, cal.AlarmsMuted)
		next, _ = m.handleCalendarMuteSaved(saved)
		m = next.(Model)
		require.Empty(t, m.pendingMute)
		m, _ = step(t, m, m.loadCalendars()())
		require.Equal(t, muted, m.calendars[1].AlarmsMuted)
	}
}

// Two quick toggles can reach the database in the wrong order. The older
// write must not overwrite the newer one, and a reload during the writes
// keeps the newest toggle.
func TestCalendarMuteToggleWritesInOrder(t *testing.T) {
	m, a := newDBBackedModel(t)
	ctx := context.Background()
	next, first := m.handleCalendarAlarmsMuteToggled(CalendarAlarmsMuteToggledMsg{ID: 1, Muted: true})
	m = next.(Model)
	next, second := m.handleCalendarAlarmsMuteToggled(CalendarAlarmsMuteToggledMsg{ID: 1, Muted: false})
	m = next.(Model)

	m, _ = step(t, m, m.loadCalendars()())
	require.False(t, m.calendars[1].AlarmsMuted, "a reload keeps the newest toggle")

	newer := second().(calendarMuteSavedMsg)
	older := first().(calendarMuteSavedMsg)
	require.NoError(t, newer.err)
	require.NoError(t, older.err)
	cal, err := a.Calendars.Get(ctx, 1)
	require.NoError(t, err)
	require.False(t, cal.AlarmsMuted, "the older write must not land after the newer one")

	next, _ = m.handleCalendarMuteSaved(older)
	m = next.(Model)
	require.NotEmpty(t, m.pendingMute, "the older result does not settle the newer toggle")
	next, _ = m.handleCalendarMuteSaved(newer)
	m = next.(Model)
	require.Empty(t, m.pendingMute)
}

// A failed write puts the toggle back.
func TestCalendarMuteToggleFailureReverts(t *testing.T) {
	m, _ := newDBBackedModel(t)
	next, _ := m.handleCalendarAlarmsMuteToggled(CalendarAlarmsMuteToggledMsg{ID: 1, Muted: true})
	m = next.(Model)
	require.True(t, m.calendars[1].AlarmsMuted)
	seq := m.pendingMute[1].seq
	next, cmd := m.handleCalendarMuteSaved(calendarMuteSavedMsg{id: 1, seq: seq, muted: true, err: errors.New("disk full")})
	m = next.(Model)
	require.False(t, m.calendars[1].AlarmsMuted)
	require.NotNil(t, cmd)
}

// A save of the editor does not write the mute. The toggle wrote it.
func TestCalendarSaveLeavesMuteToToggle(t *testing.T) {
	m, a := newDBBackedModel(t)
	ctx := context.Background()
	require.NoError(t, a.Alarms.SetCalendarMuted(ctx, 1, true))
	cal, err := a.Calendars.Get(ctx, 1)
	require.NoError(t, err)
	_, cmd := m.handleCalendarSaved(CalendarSavedMsg{ID: cal.ID, Name: "Renamed", Color: cal.Color})
	require.NotNil(t, cmd)
	require.NoError(t, cmd().(calendarMutationDoneMsg).err)
	cal, err = a.Calendars.Get(ctx, 1)
	require.NoError(t, err)
	require.True(t, cal.AlarmsMuted)
	require.Equal(t, "Renamed", cal.Name)

	_, cmd = m.handleCalendarSaved(CalendarSavedMsg{Name: "Muted new", Color: "#123456", AlarmsMuted: true})
	done := cmd().(calendarMutationDoneMsg)
	require.NoError(t, done.err)
	created, err := a.Calendars.Get(ctx, done.createdID)
	require.NoError(t, err)
	require.True(t, created.AlarmsMuted, "a create applies the checkbox")
}

// The result of a mute write must reach the host under every overlay. An
// overlay that keeps it leaves pendingMute set, and a failed write then
// shows no toast and no revert.
func TestCalendarMuteSavedPassesEveryOverlay(t *testing.T) {
	msg := calendarMuteSavedMsg{id: 1, seq: 1}
	for name, pass := range map[string]func(tea.Msg) bool{
		"palette":          passPaletteHost,
		"oauth config":     passOAuthConfigHost,
		"credentials":      passCredentialsHost,
		"rename":           passRenameHost,
		"calendar manager": passCalendarManagerHost,
		"form":             passFormHost,
	} {
		require.True(t, pass(msg), "the %s overlay keeps calendarMuteSavedMsg", name)
	}
}

// A create commits before the mute write. When the mute write fails, the
// host leaves the create form and selects the new calendar, so a second
// Save does not create the calendar again. A toast names the failure.
func TestCalendarCreateStepFailureLeavesCreateForm(t *testing.T) {
	m, _ := newDBBackedModel(t)
	m.calendarManager = NewCalendarManagerModel(m.calendars, m.hiddenCalendars, newThemedHelp(m.theme)).
		SetSize(m.width, m.height).OpenCalendar(CalendarDialogParams{Color: "#123456"})
	m.calendarManagerOpen = true
	require.NotNil(t, m.calendarManager.calendarForm)

	next, cmd := m.handleCalendarMutationDone(calendarMutationDoneMsg{err: errors.New("database is locked"), createdID: 1})
	m = next.(Model)
	require.NotNil(t, cmd, "the host reloads the calendars")
	require.Nil(t, m.calendarManager.calendarForm, "the create form closes")
	require.Equal(t, CalendarManagerScreenList, m.calendarManager.Screen())
	require.Equal(t, ToastFailed, m.toast.state)
}

// A create with Mute all alarms checked writes the calendar and the mute in
// one transaction. When the mute fails, no calendar exists, and the create
// form stays open for a second Save.
func TestCalendarCreateMutedFailureCreatesNothing(t *testing.T) {
	m, a := newDBBackedModel(t)
	ctx := context.Background()
	_, err := a.DB.ExecContext(ctx, `CREATE TRIGGER fail_mute BEFORE UPDATE OF alarms_muted ON calendars
BEGIN SELECT RAISE(ABORT, 'mute failed'); END`)
	require.NoError(t, err)
	before, err := a.Calendars.List(ctx)
	require.NoError(t, err)

	_, cmd := m.handleCalendarSaved(CalendarSavedMsg{Name: "Muted new", Color: "#123456", AlarmsMuted: true})
	done := cmd().(calendarMutationDoneMsg)
	require.ErrorContains(t, done.err, "mute failed")
	require.Zero(t, done.createdID)
	after, err := a.Calendars.List(ctx)
	require.NoError(t, err)
	require.Len(t, after, len(before), "a failed mute creates nothing")

	// The host keeps the create form open and shows the error there.
	m.calendarManager = NewCalendarManagerModel(m.calendars, m.hiddenCalendars, newThemedHelp(m.theme)).
		SetSize(m.width, m.height).OpenCalendar(CalendarDialogParams{Color: "#123456"})
	m.calendarManagerOpen = true
	next, _ := m.handleCalendarMutationDone(done)
	m = next.(Model)
	require.NotNil(t, m.calendarManager.calendarForm, "the create form stays open")
	require.NotEqual(t, ToastFailed, m.toast.state, "the error shows in the form, not in a toast")
}
