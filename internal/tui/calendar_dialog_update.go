package tui

import (
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
)

func (m CalendarDialogModel) Update(msg tea.Msg) (CalendarDialogModel, tea.Cmd) {
	if msg, ok := msg.(tea.WindowSizeMsg); ok {
		return m.SetSize(msg.Width, msg.Height), nil
	}

	if m.discoveryPicker != nil {
		picker, cmd := m.discoveryPicker.Update(msg)
		m.discoveryPicker = &picker
		return m, cmd
	}

	if _, ok := msg.(testConnectionPressedMsg); ok {
		m, cmd := m.handleTestPressed()
		m.syncBodyViewport(true)
		return m, cmd
	}

	if _, ok := msg.(plaintextPressedMsg); ok {
		var cmd tea.Cmd
		m.form, cmd = m.form.Submit()
		m.syncBodyViewport(true)
		return m, requestPlaintextOptIn(cmd)
	}

	if _, ok := msg.(calendarSavePromotePressedMsg); ok {
		if m.saveMakeDefault != nil {
			*m.saveMakeDefault = true
		}
		var cmd tea.Cmd
		m.form, cmd = m.form.Submit()
		return m, cmd
	}

	if tr, ok := msg.(CalendarTestResultMsg); ok {
		if tr.OK {
			m.testStatus = lipgloss.NewStyle().Foreground(m.theme.Accent).
				Render("✓ " + tr.Message)
		} else {
			m.testStatus = lipgloss.NewStyle().Foreground(m.theme.Error).
				Render("✗ " + tr.Message)
		}
		m.syncBodyViewport(true)
		return m, nil
	}

	if msg, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(msg, key.NewBinding(key.WithKeys("esc"))):
			return m, func() tea.Msg { return CalendarDialogClosedMsg{} }
		case key.Matches(msg, key.NewBinding(key.WithKeys("ctrl+s"))):
			var cmd tea.Cmd
			m.form, cmd = m.form.Submit()
			return m, cmd
		}
	}

	if mc, ok := msg.(tea.MouseClickMsg); ok {
		if mc.Button == tea.MouseLeft {
			bw, bh := m.BoxSize()
			ox := (m.dialog.width - bw) / 2
			oy := (m.dialog.height - bh) / 2
			target := mouseResolve(mc.X-ox, mc.Y-oy)
			// A click on the Display Calendar or the Mute all alarms
			// checkbox toggles it inside the form. Compare pre/post state.
			// The mouse path then emits the same messages as the keyboard
			// path.
			preVisible, preMuted := m.visibilityChecked(), m.muteChecked()
			var cmd tea.Cmd
			m.form, cmd = m.form.Update(MouseEvent{IsClick: true, Target: target})
			m.syncBodyViewport(true)
			return m.applyImmediateToggles(preVisible, preMuted, cmd)
		}
		return m, nil
	}
	if mw, ok := msg.(tea.MouseWheelMsg); ok {
		var cmd tea.Cmd
		m.syncBodyViewport(false)
		m.body, cmd = m.body.Update(mw)
		return m, cmd
	}

	preVisible, preMuted := m.visibilityChecked(), m.muteChecked()
	var cmd tea.Cmd
	m.form, cmd = m.form.Update(msg)
	m.syncBodyViewport(true)
	return m.applyImmediateToggles(preVisible, preMuted, cmd)
}

// applyImmediateToggles applies the edit-mode checkboxes that take effect at
// once: Display calendar and Mute all alarms. Neither waits for Save.
func (m CalendarDialogModel) applyImmediateToggles(preVisible, preMuted bool, cmd tea.Cmd) (CalendarDialogModel, tea.Cmd) {
	m, cmd = m.applyVisibilityToggle(preVisible, cmd)
	return m.applyMuteToggle(preMuted, cmd)
}

// muteChecked reports the Mute all alarms checkbox state, or false when the
// dialog has no checkbox.
func (m CalendarDialogModel) muteChecked() bool {
	return m.muteAlarmsCb != nil && m.muteAlarmsCb.Checked()
}

// applyMuteToggle compares the Mute all alarms checkbox before and after a
// form update. In edit mode a change emits CalendarAlarmsMuteToggledMsg,
// and the host writes the mute at once, as Display calendar does. The draft
// takes the new state, so the toggle never makes the form dirty. In create
// mode no calendar exists yet, so the create applies the checkbox.
func (m CalendarDialogModel) applyMuteToggle(preMuted bool, cmd tea.Cmd) (CalendarDialogModel, tea.Cmd) {
	if m.id == 0 || m.muteAlarmsCb == nil || m.localDraft == nil {
		return m, cmd
	}
	postMuted := m.muteAlarmsCb.Checked()
	if postMuted == preMuted {
		return m, cmd
	}
	m.localDraft.AlarmsMuted = postMuted
	id := m.id
	toggle := func() tea.Msg { return CalendarAlarmsMuteToggledMsg{ID: id, Muted: postMuted} }
	if cmd == nil {
		return m, toggle
	}
	return m, tea.Batch(cmd, toggle)
}

// SetAlarmsMuted mirrors a mute state into the detail and its Mute all
// alarms checkbox. It does not emit a toggle message. The host calls it to
// restore the checkbox when the write of a toggle fails.
func (m CalendarDialogModel) SetAlarmsMuted(muted bool) CalendarDialogModel {
	if m.muteAlarmsCb != nil {
		m.muteAlarmsCb.SetChecked(muted)
	}
	if m.localDraft != nil {
		m.localDraft.AlarmsMuted = muted
	}
	return m
}

// visibilityChecked reports the Display Calendar checkbox's current state, or
// true when there is no checkbox (create mode). A no-op comparison then never
// reports a spurious change.
func (m CalendarDialogModel) visibilityChecked() bool {
	if m.visibilityCb == nil {
		return true
	}
	return m.visibilityCb.Checked()
}

// applyVisibilityToggle compares the checkbox state before and after a form
// update. A change emits CalendarVisibilityToggledMsg with the DESIRED hidden
// state. It mirrors it into the local model so the dot flips with no reload.
// It batches with any cmd the form update produced. Metadata Save/Cancel
// never persists visibility.
func (m CalendarDialogModel) applyVisibilityToggle(preVisible bool, cmd tea.Cmd) (CalendarDialogModel, tea.Cmd) {
	if m.visibilityCb == nil {
		return m, cmd
	}
	postVisible := m.visibilityCb.Checked()
	if postVisible == preVisible {
		return m, cmd
	}
	m.hidden = !postVisible
	id := m.id
	toggle := func() tea.Msg { return CalendarVisibilityToggledMsg{ID: id, Hidden: !postVisible} }
	if cmd == nil {
		return m, toggle
	}
	return m, tea.Batch(cmd, toggle)
}

// handleTestPressed validates the remote fields. When they have values,
// it emits a CalendarTestRequestedMsg so the parent can run the
// authenticated ping. Errors show inline. The server is not contacted.
func (m CalendarDialogModel) handleTestPressed() (CalendarDialogModel, tea.Cmd) {
	if !m.accountConnection {
		return m, nil
	}
	// The oauth2 layout has no password to ping with — there is no token
	// until the browser flow runs, which happens on sign-in.
	if calendarAuthIsOAuth(m.form.Field(calDAVIdxAuth).(*SelectField).Value()) {
		m.testStatus = lipgloss.NewStyle().Foreground(m.theme.TextDim).Italic(true).
			Render("Connection test runs after Google authorization — sign in to continue")
		return m, nil
	}
	url := strings.TrimSpace(m.form.Field(calDAVIdxServer).(*TextField).Value())
	user := strings.TrimSpace(m.form.Field(calDAVIdxUsername).(*TextField).Value())
	auth := m.form.Field(calDAVIdxAuth).(*SelectField).Value()
	pass := m.form.Field(calDAVIdxSecret).(*TextField).Value()

	layout := calDAVTailFor(auth)
	var passCommand string
	if layout == calDAVTailBasic {
		passCommand = strings.TrimSpace(m.form.Field(calDAVIdxSecretCommand).(*TextField).Value())
	}
	ins := m.form.Field(calDAVInsecureIdx(layout)).(*CheckboxField).Checked()

	if pass != "" && passCommand != "" {
		m.testStatus = lipgloss.NewStyle().Foreground(m.theme.Error).
			Render("✗ Enter a password or a password command, not both")
		return m, nil
	}
	if url == "" || user == "" || (pass == "" && passCommand == "") {
		m.testStatus = lipgloss.NewStyle().Foreground(m.theme.Error).
			Render("✗ Fill URL, Username, and Password first")
		return m, nil
	}

	m.testStatus = lipgloss.NewStyle().Foreground(m.theme.TextDim).Italic(true).
		Render("Testing…")
	return m, func() tea.Msg {
		return CalendarTestRequestedMsg{
			URL:             url,
			Username:        user,
			AuthType:        auth,
			Password:        pass,
			PasswordCommand: passCommand,
			AllowInsecure:   ins,
		}
	}
}
