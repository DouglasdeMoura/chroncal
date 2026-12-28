package tui

import (
	"fmt"
	"image/color"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
)

// AccountSettingsParams contains display-only account context. AccountID is
// the behavioral identity; DisplayName is never used to select or mutate an
// account.
type AccountSettingsParams struct {
	AccountID      int64
	DisplayName    string
	Provider       string
	ServerURL      string
	Username       string
	CalendarCount  int
	AttentionCount int
	AuthType       string
}

// AccountSettingsRequestedMsg opens the settings panel for one sidebar
// account heading.
type AccountSettingsRequestedMsg struct{ AccountID int64 }

type AccountSettingsManageRequestedMsg struct{ AccountID int64 }

type AccountSettingsSyncRequestedMsg struct{ AccountID int64 }

type AccountSettingsRenameRequestedMsg struct{ AccountID int64 }

type AccountSettingsReauthRequestedMsg struct{ AccountID int64 }

type AccountSettingsRemoveRequestedMsg struct{ AccountID int64 }
type AccountSettingsUpdateCredentialsRequestedMsg struct{ AccountID int64 }

type AccountSettingsClosedMsg struct{}

type accountSettingsAction struct {
	label   string
	variant ButtonVariant
	onPress func() tea.Msg
}

// AccountSettingsDialogModel is the one account-scoped maintenance surface.
// Calendar edit dialogs deliberately do not embed these actions.
type AccountSettingsDialogModel struct {
	dialog    Dialog
	help      help.Model
	params    AccountSettingsParams
	actions   []accountSettingsAction
	selected  int
	buttons   ButtonStyles
	muted     color.Color
	attention color.Color
}

// Params returns the read-only account context the dialog was built with.
// Hosts (and the calendar manager's account drill-down) use it to confirm
// which immutable AccountID the panel targets.
func (m AccountSettingsDialogModel) Params() AccountSettingsParams { return m.params }

const accountSettingsMaxWidth = 72

func NewAccountSettingsDialogModel(params AccountSettingsParams, theme Theme) AccountSettingsDialogModel {
	title := strings.TrimSpace(params.DisplayName)
	if title == "" {
		title = "Account"
	}
	actions := []accountSettingsAction{
		{
			label: "Manage Calendars…",
			onPress: func() tea.Msg {
				return AccountSettingsManageRequestedMsg{AccountID: params.AccountID}
			},
		},
		{
			label: "Sync Now",
			onPress: func() tea.Msg {
				return AccountSettingsSyncRequestedMsg{AccountID: params.AccountID}
			},
		},
		{
			label: "Rename Account…",
			onPress: func() tea.Msg {
				return AccountSettingsRenameRequestedMsg{AccountID: params.AccountID}
			},
		},
	}
	if calendarAuthIsOAuth(params.AuthType) {
		actions = append(actions, accountSettingsAction{
			label: "Sign In Again…",
			onPress: func() tea.Msg {
				return AccountSettingsReauthRequestedMsg{AccountID: params.AccountID}
			},
		})
	} else if accountAuthIsBasicOrBearer(params.AuthType) {
		actions = append(actions, accountSettingsAction{
			label: "Update Credentials…",
			onPress: func() tea.Msg {
				return AccountSettingsUpdateCredentialsRequestedMsg{AccountID: params.AccountID}
			},
		})
	}
	actions = append(actions,
		accountSettingsAction{
			label:   "Remove Account…",
			variant: ButtonDanger,
			onPress: func() tea.Msg {
				return AccountSettingsRemoveRequestedMsg{AccountID: params.AccountID}
			},
		},
		accountSettingsAction{
			label:   "Done",
			onPress: func() tea.Msg { return AccountSettingsClosedMsg{} },
		},
	)
	return AccountSettingsDialogModel{
		dialog:    NewDialog(title, DefaultDialogStyles()),
		help:      newThemedHelp(theme),
		params:    params,
		actions:   actions,
		buttons:   DefaultButtonStyles(),
		muted:     theme.TextDim,
		attention: theme.Error,
	}
}

func (m AccountSettingsDialogModel) SetSize(w, h int) AccountSettingsDialogModel {
	m.dialog = m.dialog.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.dialog.SetWidth(min(w, accountSettingsMaxWidth))
	return m
}

func (m AccountSettingsDialogModel) BoxSize() (int, int) {
	return lipgloss.Size(m.View())
}

func (m AccountSettingsDialogModel) activateSelected() tea.Cmd {
	if m.selected < 0 || m.selected >= len(m.actions) {
		return nil
	}
	msg := m.actions[m.selected].onPress()
	return func() tea.Msg { return msg }
}

func (m AccountSettingsDialogModel) Update(msg tea.Msg) (AccountSettingsDialogModel, tea.Cmd) {
	if msg, ok := msg.(tea.WindowSizeMsg); ok {
		return m.SetSize(msg.Width, msg.Height), nil
	}
	if mouse, ok := msg.(MouseEvent); ok && mouse.IsClick {
		for i := range m.actions {
			if mouse.Target == accountSettingsActionTarget(i) {
				m.selected = i
				return m, m.activateSelected()
			}
		}
		return m, nil
	}
	if click, ok := msg.(tea.MouseClickMsg); ok {
		if click.Button != tea.MouseLeft {
			return m, nil
		}
		bw, bh := m.BoxSize()
		ox := (m.dialog.width - bw) / 2
		oy := (m.dialog.height - bh) / 2
		target := mouseResolve(click.X-ox, click.Y-oy)
		for i := range m.actions {
			if target == accountSettingsActionTarget(i) {
				m.selected = i
				return m, m.activateSelected()
			}
		}
		return m, nil
	}
	if press, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(press, key.NewBinding(key.WithKeys("esc", "q"))):
			return m, func() tea.Msg { return AccountSettingsClosedMsg{} }
		case key.Matches(press, key.NewBinding(key.WithKeys("up", "k", "shift+tab"))):
			m.selected = (m.selected - 1 + len(m.actions)) % len(m.actions)
			return m, nil
		case key.Matches(press, key.NewBinding(key.WithKeys("down", "j", "tab"))):
			m.selected = (m.selected + 1) % len(m.actions)
			return m, nil
		case key.Matches(press, key.NewBinding(key.WithKeys("enter", "space"))):
			return m, m.activateSelected()
		}
	}
	return m, nil
}

func (m AccountSettingsDialogModel) identityLines() []string {
	lines := make([]string, 0, 5)
	if provider := strings.TrimSpace(m.params.Provider); provider != "" {
		lines = append(lines, "Provider: "+provider)
	}
	if serverURL := strings.TrimSpace(m.params.ServerURL); serverURL != "" {
		lines = append(lines, "Server: "+serverURL)
	}
	if username := strings.TrimSpace(m.params.Username); username != "" {
		lines = append(lines, "Identity: "+username)
	}
	lines = append(lines, fmt.Sprintf("Calendars: %d", m.params.CalendarCount))
	if m.params.AttentionCount > 0 {
		lines = append(lines, fmt.Sprintf("Needs attention · %d %s", m.params.AttentionCount, pluralize(m.params.AttentionCount, "calendar", "calendars")))
	}
	return lines
}

// bodyRows renders the shared dialog body — identity lines then the action
// list — at the given width. InspectorView and View differ only in width
// source and outer wrapper.
func (m AccountSettingsDialogModel) bodyRows(width int) []string {
	rows := make([]string, 0, len(m.actions)+7)
	for _, line := range m.identityLines() {
		style := lipgloss.NewStyle().Foreground(m.muted)
		if strings.HasPrefix(line, "Needs attention") {
			style = lipgloss.NewStyle().Foreground(m.attention)
		}
		rows = append(rows, style.Render(truncateTo(line, width)))
	}
	rows = append(rows, "")
	for i, action := range m.actions {
		if action.variant == ButtonDanger {
			rows = append(rows, lipgloss.NewStyle().Foreground(m.muted).Render(strings.Repeat("─", width)))
		}
		if action.label == "Done" {
			rows = append(rows, "")
		}
		style := m.buttons.Get(action.variant).Normal
		if i == m.selected {
			style = m.buttons.Get(action.variant).Focused
		}
		rows = append(rows, mouseMark(accountSettingsActionTarget(i), style.MarginRight(0).Width(width).Render(action.label)))
	}
	return rows
}

func (m AccountSettingsDialogModel) InspectorView(w, h int) string {
	w = max(w, 1)
	rows := make([]string, 0, len(m.actions)+9)
	rows = append(rows, lipgloss.NewStyle().Bold(true).Render(truncateTo(m.dialog.title, w)), "")
	rows = append(rows, m.bodyRows(w)...)
	return padLines(rows, w, h)
}

// HelpBindings returns the footer help this pushed detail owns while it is
// the manager's active screen. The manager footer defers here so a rebound
// key no longer drifts between the child and the footer. Display-only.
func (m AccountSettingsDialogModel) HelpBindings() []key.Binding {
	return []key.Binding{
		footerBinding("↑/↓", "select"),
		footerBinding("enter", "open"),
		footerBinding("esc", "back"),
	}
}

func (m AccountSettingsDialogModel) View() string {
	helpKeys := []key.Binding{
		key.NewBinding(key.WithKeys("↑/↓"), key.WithHelp("↑/↓", "select")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "done")),
	}
	m.dialog.SetHelpFooter(m.help, helpKeys)
	width := max(m.dialog.ContentWidth()-1, 1)
	return mouseSweep(m.dialog.Box(strings.Join(m.bodyRows(width), "\n")))
}

func accountSettingsActionTarget(index int) string {
	return fmt.Sprintf("account-settings-action-%d", index)
}

type AccountOAuthConfigSubmittedMsg struct {
	AccountID    int64
	ClientID     string
	ClientSecret string
}

type AccountOAuthConfigClosedMsg struct{ AccountID int64 }

type AccountOAuthConfigDialogModel struct {
	accountID   int64
	accountName string
	dialog      Dialog
	form        Form
	help        help.Model
	muted       color.Color
}

func NewAccountOAuthConfigDialogModel(
	accountID int64,
	accountName, clientIDPrefill string,
	theme Theme,
) AccountOAuthConfigDialogModel {
	clientID := newOAuthClientIDField(clientIDPrefill)
	clientSecret := newOAuthClientSecretField()
	styles := DefaultFormStyles()
	styles.LabelLayout = LabelTop
	form := NewForm(
		"Continue",
		styles,
		FormItem{Label: "Client ID", Field: clientID, Required: true},
		FormItem{Label: "Client secret", Field: clientSecret, Required: true},
	)
	form.OnSubmit(func(f *Form) tea.Cmd {
		msg := AccountOAuthConfigSubmittedMsg{
			AccountID:    accountID,
			ClientID:     strings.TrimSpace(f.Field(0).(*TextField).Value()),
			ClientSecret: strings.TrimSpace(f.Field(1).(*TextField).Value()),
		}
		return func() tea.Msg { return msg }
	})
	form.OnCancel(func(*Form) tea.Cmd {
		return func() tea.Msg { return AccountOAuthConfigClosedMsg{AccountID: accountID} }
	})
	return AccountOAuthConfigDialogModel{
		accountID:   accountID,
		accountName: accountName,
		dialog:      NewDialog("Sign In Again", DefaultDialogStyles()),
		form:        form,
		help:        newThemedHelp(theme),
		muted:       theme.TextDim,
	}
}

func (m AccountOAuthConfigDialogModel) SetSize(w, h int) AccountOAuthConfigDialogModel {
	const maxWidth = 56
	m.dialog = m.dialog.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.dialog.SetWidth(min(w, maxWidth))
	m.form.SetWidth(m.dialog.ContentWidth())
	return m
}

func (m AccountOAuthConfigDialogModel) BoxSize() (int, int) {
	return lipgloss.Size(m.View())
}

func (m AccountOAuthConfigDialogModel) Update(
	msg tea.Msg,
) (AccountOAuthConfigDialogModel, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		return m.SetSize(size.Width, size.Height), nil
	}
	if press, ok := msg.(tea.KeyPressMsg); ok &&
		key.Matches(press, key.NewBinding(key.WithKeys("esc"))) {
		return m, func() tea.Msg { return AccountOAuthConfigClosedMsg{AccountID: m.accountID} }
	}
	var cmd tea.Cmd
	m.form, cmd = m.form.Update(msg)
	return m, cmd
}

func (m AccountOAuthConfigDialogModel) View() string {
	m.dialog.SetHelpFooter(m.help, []key.Binding{
		key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "select")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	})
	contextLine := lipgloss.NewStyle().Foreground(m.muted).
		Render("OAuth client configuration for " + m.accountName)
	return m.dialog.Box(contextLine + "\n\n" + m.form.View())
}

// AccountCredentialsUpdateSubmittedMsg carries the freshly entered secret for
// an in-place basic/bearer credential rotation. AuthType selects which field
// StoreCredential writes; the account identity (server URL, username) is
// preserved untouched.
type AccountCredentialsUpdateSubmittedMsg struct {
	AccountID int64
	Secret    string
	// SecretCommand holds a shell command that prints the basic-auth
	// password. Secret and SecretCommand are mutually exclusive. Bearer auth
	// ignores this field.
	SecretCommand string
}

// AccountCredentialsUpdateClosedMsg reports a cancel from the credential
// update dialog; no credential was changed.
type AccountCredentialsUpdateClosedMsg struct{ AccountID int64 }

// Form field indices for the credential-rotation form. Bearer auth shows the
// Token row only. Basic auth adds the Password cmd row after it.
const (
	credentialsIdxSecret = iota
	credentialsIdxSecretCommand
)

// AccountCredentialsDialogModel collects the single secret needed to rotate a
// basic (password) or bearer (token) account credential in place. It is the
// non-OAuth counterpart of AccountOAuthConfigDialogModel: the account and its
// calendars stay linked, only the stored secret is replaced.
type AccountCredentialsDialogModel struct {
	accountID   int64
	accountName string
	authType    string
	username    string
	dialog      Dialog
	form        Form
	help        help.Model
	muted       color.Color
}

// NewAccountCredentialsDialogModel builds the credential-rotation form for one
// account. Bearer auth collects a token. Every other basic-or-bearer type
// collects a password. That matches the field the calendar connect flow uses.
func NewAccountCredentialsDialogModel(
	accountID int64,
	accountName, authType, username string,
	theme Theme,
) AccountCredentialsDialogModel {
	bearer := accountAuthIsBearer(authType)
	secret := newPasswordField()
	styles := DefaultFormStyles()
	styles.LabelLayout = LabelTop
	var form Form
	if bearer {
		// Bearer auth has no password command. Command retrieval covers the
		// basic-auth password only.
		secret.SetPlaceholder("paste your API token")
		form = NewForm(
			"Update",
			styles,
			FormItem{Label: "Token", Field: secret, Required: true},
		)
	} else {
		// Basic auth accepts a password or a password command. Neither row
		// is required on its own, so OnSubmit checks the pair instead.
		form = NewForm(
			"Update",
			styles,
			FormItem{Label: "Password", Field: secret},
			FormItem{Label: "Password cmd", Field: newPasswordCommandField("")},
		)
	}
	form.OnSubmit(func(f *Form) tea.Cmd {
		msg := AccountCredentialsUpdateSubmittedMsg{
			AccountID: accountID,
			Secret:    strings.TrimSpace(f.Field(credentialsIdxSecret).(*TextField).Value()),
		}
		if !bearer {
			msg.SecretCommand = strings.TrimSpace(
				f.Field(credentialsIdxSecretCommand).(*TextField).Value())
			if msg.Secret != "" && msg.SecretCommand != "" {
				f.SetError(credentialsIdxSecretCommand,
					"Enter a password or a password command, not both")
				return nil
			}
			if msg.Secret == "" && msg.SecretCommand == "" {
				f.SetError(credentialsIdxSecret, "Enter a password or a password command")
				return nil
			}
		}
		return func() tea.Msg { return msg }
	})
	form.OnCancel(func(*Form) tea.Cmd {
		return func() tea.Msg { return AccountCredentialsUpdateClosedMsg{AccountID: accountID} }
	})
	return AccountCredentialsDialogModel{
		accountID:   accountID,
		accountName: accountName,
		authType:    authType,
		username:    username,
		dialog:      NewDialog("Update Credentials", DefaultDialogStyles()),
		form:        form,
		help:        newThemedHelp(theme),
		muted:       theme.TextDim,
	}
}

// WithPlaintextRefusal shows text as the error of the password or token row.
// The typed values stay in the form. See Form.offerPlaintext for offer.
func (m AccountCredentialsDialogModel) WithPlaintextRefusal(text string, offer bool) AccountCredentialsDialogModel {
	m.form.SetError(credentialsIdxSecret, text)
	if offer {
		m.form.offerPlaintext()
	}
	return m
}

func (m AccountCredentialsDialogModel) SetSize(w, h int) AccountCredentialsDialogModel {
	const maxWidth = 56
	m.dialog = m.dialog.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.dialog.SetWidth(min(w, maxWidth))
	m.form.SetWidth(m.dialog.ContentWidth())
	return m
}

func (m AccountCredentialsDialogModel) BoxSize() (int, int) {
	return lipgloss.Size(m.View())
}

func (m AccountCredentialsDialogModel) Update(
	msg tea.Msg,
) (AccountCredentialsDialogModel, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		return m.SetSize(size.Width, size.Height), nil
	}
	if press, ok := msg.(tea.KeyPressMsg); ok &&
		key.Matches(press, key.NewBinding(key.WithKeys("esc"))) {
		return m, func() tea.Msg { return AccountCredentialsUpdateClosedMsg{AccountID: m.accountID} }
	}
	var cmd tea.Cmd
	if _, ok := msg.(plaintextPressedMsg); ok {
		m.form, cmd = m.form.Submit()
		return m, requestPlaintextOptIn(cmd)
	}
	m.form, cmd = m.form.Update(msg)
	return m, cmd
}

func (m AccountCredentialsDialogModel) View() string {
	m.dialog.SetHelpFooter(m.help, []key.Binding{
		key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "switch")),
		key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "update")),
		key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
	})
	noun := "password or password command"
	if accountAuthIsBearer(m.authType) {
		noun = "token"
	}
	muted := lipgloss.NewStyle().Foreground(m.muted)
	context := []string{"New " + noun + " for " + m.accountName}
	if identity := strings.TrimSpace(m.username); identity != "" {
		context = append(context, "Identity: "+identity)
	}
	return m.dialog.Box(muted.Render(strings.Join(context, "\n")) + "\n\n" + m.form.View())
}
