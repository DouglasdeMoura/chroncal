package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The recurrence editor and the alarm editor center their mouse hit-test
// on the terminal size that they keep. The event form handles a
// tea.WindowSizeMsg before it routes a message to an open editor. Thus the
// form must resize each open editor, or a click after a resize resolves
// against the old center and misses its target.

const (
	resizeOpenW, resizeOpenH = 120, 40
	resizeNewW, resizeNewH   = 80, 30
)

func TestEventForm_ResizeKeepsRecurrenceEditorClicksAligned(t *testing.T) {
	isolateMouseTracker(t)

	m, _ := NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), Theme{})
	m = m.SetSize(resizeOpenW, resizeOpenH)
	idx := fieldIndexByLabel(m, "Repeat")
	require.NotEqual(t, -1, idx)
	m.form.focused = idx
	m.repeatField.SetSelected(repeatCustomIdx)
	require.NotNil(t, m.tryOpenOverlay())
	require.True(t, m.rruleEditorOpen)

	m, _ = m.Update(tea.WindowSizeMsg{Width: resizeNewW, Height: resizeNewH})
	require.True(t, m.rruleEditorOpen)

	// Click a field of the editor that has no focus.
	target := m.rruleEditor.form.Focused() + 1
	bw, bh := m.rruleEditor.BoxSize()
	_ = m.rruleEditor.View() // records the mouse zones of the editor
	zone, ok := mouseZoneByName(defaultMouseTracker, fieldTarget(target))
	require.True(t, ok, "the editor field %d must register a clickable zone", target)

	ox := (resizeNewW - bw) / 2
	oy := (resizeNewH - bh) / 2
	m, _ = m.Update(tea.MouseClickMsg(tea.Mouse{
		X:      ox + (zone.startX+zone.endX)/2,
		Y:      oy + zone.startY,
		Button: tea.MouseLeft,
	}))

	assert.Equal(t, target, m.rruleEditor.form.Focused(),
		"a click after a resize must focus the field under the pointer")
}

func TestEventForm_ResizeKeepsAlarmEditorClicksAligned(t *testing.T) {
	isolateMouseTracker(t)

	m, _ := NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), Theme{})
	m = m.SetSize(resizeOpenW, resizeOpenH)
	idx := fieldIndexByLabel(m, "Alarms")
	require.NotEqual(t, -1, idx)
	m.form.focused = idx
	require.NotNil(t, m.tryOpenOverlay())
	require.True(t, m.alarmEditorOpen)

	m, _ = m.Update(tea.WindowSizeMsg{Width: resizeNewW, Height: resizeNewH})
	require.True(t, m.alarmEditorOpen)

	bw, bh := m.alarmEditor.BoxSize()
	_ = m.alarmEditor.View() // records the mouse zones of the editor
	zone, ok := mouseZoneByName(defaultMouseTracker, "alarm:list:new")
	require.True(t, ok, "the New button must register a clickable zone")

	ox := (resizeNewW - bw) / 2
	oy := (resizeNewH - bh) / 2
	m, _ = m.Update(tea.MouseClickMsg(tea.Mouse{
		X:      ox + (zone.startX+zone.endX)/2,
		Y:      oy + zone.startY,
		Button: tea.MouseLeft,
	}))

	assert.Equal(t, alarmModeEdit, m.alarmEditor.mode,
		"a click on New after a resize must open the alarm edit form")
}
