package tui

import (
	"context"
	"sync"

	tea "charm.land/bubbletea/v2"
)

// pendingMuteWrite is the newest Mute all alarms toggle of one calendar
// whose write has not landed yet.
type pendingMuteWrite struct {
	seq   uint64
	muted bool
}

// calendarMuteSavedMsg reports the write of one mute toggle.
type calendarMuteSavedMsg struct {
	id    int64
	seq   uint64
	muted bool
	err   error
}

// muteWriteGate puts the mute writes in the order of the toggles. Bubble Tea
// runs each command on its own goroutine, so two quick toggles can reach the
// database in the wrong order. The gate drops a write that is older than
// the write that landed last for the same calendar.
type muteWriteGate struct {
	mu      sync.Mutex
	written map[int64]uint64
}

// write runs fn unless a newer write of the calendar landed first.
func (g *muteWriteGate) write(id int64, seq uint64, fn func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.written[id] > seq {
		return nil // a newer toggle owns the stored state
	}
	if err := fn(); err != nil {
		return err
	}
	if g.written == nil {
		g.written = map[int64]uint64{}
	}
	g.written[id] = seq
	return nil
}

// handleCalendarAlarmsMuteToggled writes a Mute all alarms toggle of the
// calendar editor at once, as Display calendar applies at once (issue
// #970). The model takes the new state before the write lands, and a
// reload keeps it until then (pendingMute).
func (m Model) handleCalendarAlarmsMuteToggled(msg CalendarAlarmsMuteToggledMsg) (tea.Model, tea.Cmd) {
	if m.muteGate == nil {
		m.muteGate = &muteWriteGate{}
	}
	if m.pendingMute == nil {
		m.pendingMute = map[int64]pendingMuteWrite{}
	}
	m.muteSeq++
	seq := m.muteSeq
	m.pendingMute[msg.ID] = pendingMuteWrite{seq: seq, muted: msg.Muted}
	m = m.mirrorCalendarAlarmsMuted(msg.ID, msg.Muted)

	gate, calendars := m.muteGate, m.app.Calendars
	id, muted := msg.ID, msg.Muted
	return m, func() tea.Msg {
		err := gate.write(id, seq, func() error {
			return calendars.SetAlarmsMuted(context.Background(), id, muted)
		})
		return calendarMuteSavedMsg{id: id, seq: seq, muted: muted, err: err}
	}
}

// handleCalendarMuteSaved settles a mute write. A failed write of the newest
// toggle puts the checkbox back and reloads the stored state.
func (m Model) handleCalendarMuteSaved(msg calendarMuteSavedMsg) (tea.Model, tea.Cmd) {
	pending, ok := m.pendingMute[msg.id]
	if !ok || pending.seq != msg.seq {
		return m, nil // a newer toggle is in flight
	}
	delete(m.pendingMute, msg.id)
	if msg.err == nil {
		return m, nil
	}
	m = m.mirrorCalendarAlarmsMuted(msg.id, !msg.muted)
	if m.calendarManagerOpen {
		m.calendarManager = m.calendarManager.SetFormAlarmsMuted(msg.id, !msg.muted)
	}
	return m, tea.Batch(m.toast.Failed("Mute all alarms", msg.err.Error()), m.loadCalendars())
}

// mirrorCalendarAlarmsMuted puts a mute state into the calendar map and the
// open calendar manager, so a reopened detail shows it.
func (m Model) mirrorCalendarAlarmsMuted(id int64, muted bool) Model {
	info, ok := m.calendars[id]
	if !ok {
		return m
	}
	info.AlarmsMuted = muted
	m.calendars[id] = info
	if m.calendarManagerOpen {
		m.calendarManager = m.calendarManager.SetData(m.calendars, m.hiddenCalendars)
	}
	return m
}
