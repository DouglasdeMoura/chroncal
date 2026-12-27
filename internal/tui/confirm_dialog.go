package tui

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
)

// ConfirmDialogResultMsg is emitted when the user confirms or cancels.
type ConfirmDialogResultMsg struct {
	Confirmed bool
}

// ConfirmDialogModel shows a centered confirmation prompt with Cancel and
// a caller-defined confirm button. Cancel is focused by default. Call
// Destructive() to opt the confirm button into the Danger (red) variant
// for delete / discard / purge prompts. Non-destructive confirms (e.g.
// Quit) keep the default neutral style.
type ConfirmDialogModel struct {
	dialog       Dialog
	form         Form
	help         help.Model
	contentWidth *int // shared with styleFn closure for centering
	noConfirmKey bool // see WithoutConfirmKey
}

func NewConfirmDialogModel(message, confirmLabel string, theme Theme) ConfirmDialogModel {
	styles := DefaultDialogStyles()
	dialog := NewDialog("", styles)

	formStyles := DefaultFormStyles()
	formStyles.ButtonAlign = ButtonAlignCenter
	formStyles.LabelLayout = LabelTop

	cw := new(int)
	form := NewForm(confirmLabel, formStyles,
		FormItem{
			Field: NewStaticField(message, func(s string) string {
				if *cw > 0 {
					return lipgloss.NewStyle().Width(*cw).Align(lipgloss.Center).Render(s)
				}
				return s
			}),
		},
	)
	form.OnSubmit(func(f *Form) tea.Cmd {
		return func() tea.Msg { return ConfirmDialogResultMsg{Confirmed: true} }
	})
	form.OnCancel(func(f *Form) tea.Cmd {
		return func() tea.Msg { return ConfirmDialogResultMsg{Confirmed: false} }
	})
	form = form.FocusCancel()

	return ConfirmDialogModel{
		dialog:       dialog,
		form:         form,
		help:         newThemedHelp(theme),
		contentWidth: cw,
	}
}

// Destructive styles the confirm button with the Danger variant. Use for
// delete / discard / purge prompts so the action reads as destructive.
func (m ConfirmDialogModel) Destructive() ConfirmDialogModel {
	m.form.SetSubmitVariant(ButtonDanger)
	return m
}

// WithoutConfirmKey turns off the "y" key. Use it for a prompt that the
// result of a background operation opens over a form. A letter that the user
// types for the form then never confirms the prompt.
func (m ConfirmDialogModel) WithoutConfirmKey() ConfirmDialogModel {
	m.noConfirmKey = true
	return m
}

func (m ConfirmDialogModel) SetSize(w, h int) ConfirmDialogModel {
	const maxWidth = 50
	dw := w
	if dw > maxWidth {
		dw = maxWidth
	}
	m.dialog = m.dialog.Update(tea.WindowSizeMsg{Width: dw, Height: h})
	m.dialog.SetWidth(dw)
	cw := m.dialog.ContentWidth()
	if m.contentWidth != nil {
		*m.contentWidth = cw
	}
	m.form.SetWidth(cw)
	return m
}

func (m ConfirmDialogModel) BoxSize() (int, int) {
	return lipgloss.Size(m.View())
}

func (m ConfirmDialogModel) Update(msg tea.Msg) (ConfirmDialogModel, tea.Cmd) {
	if msg, ok := msg.(tea.WindowSizeMsg); ok {
		return m.SetSize(msg.Width, msg.Height), nil
	}

	// Esc / q → cancel. Confirm dialogs have no text fields, so the
	// vim-style `q` close is unambiguous here (unlike form dialogs,
	// where it would swallow the letter being typed).
	if msg, ok := msg.(tea.KeyPressMsg); ok {
		if key.Matches(msg, key.NewBinding(key.WithKeys("esc", "q"))) {
			return m, func() tea.Msg { return ConfirmDialogResultMsg{Confirmed: false} }
		}
		// Y/N keyboard shortcuts.
		switch msg.String() {
		case "y", "Y":
			if m.noConfirmKey {
				return m, nil
			}
			return m, func() tea.Msg { return ConfirmDialogResultMsg{Confirmed: true} }
		case "n", "N":
			return m, func() tea.Msg { return ConfirmDialogResultMsg{Confirmed: false} }
		}
	}

	var cmd tea.Cmd
	m.form, cmd = m.form.Update(msg)
	return m, cmd
}

func (m ConfirmDialogModel) View() string {
	helpKeys := []key.Binding{
		key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "select")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	}
	m.dialog.SetHelpFooter(m.help, helpKeys)
	return m.dialog.Box(m.form.View())
}
