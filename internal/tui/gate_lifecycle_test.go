package tui

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/auth"
)

// gateMessage is one result message of an operation that holds the sync
// gate, with the state of that operation.
type gateMessage struct {
	setup func(*Model)
	msg   tea.Msg
	// advanced reports that the message moved the operation to its next step.
	// It is nil for a message that ends the operation.
	advanced func(Model) bool
	// ownsDialog is true when the operation needs m.pending or its own
	// overlay, so it cannot run under another confirm or choice.
	ownsDialog bool
}

// gateMessages has one entry for each message type of dispatchLifecycleMsg
// that ends or advances an operation of the sync gate.
// TestGateMessagesUseTheLifecyclePath refuses a type with no entry.
func gateMessages() map[string]gateMessage {
	failed := errors.New("server down")
	transfer := func(m *Model) {
		m.calendarManager = m.calendarManager.OpenImport(3)
		m.calendarTransferGeneration = 3
		m.transferRun = transferRun{running: true, generation: 3}
	}
	return map[string]gateMessage{
		"syncFinishedMsg": {msg: syncFinishedMsg{err: failed}},
		"queuedAccountSyncMsg": {
			setup:    func(m *Model) { m.syncing = false },
			msg:      queuedAccountSyncMsg{},
			advanced: func(m Model) bool { return m.syncing && m.pendingAccountSync.ID == 0 },
		},
		"syncAllPlannedMsg": {msg: syncAllPlannedMsg{}},
		"syncCalendarFinishedMsg": {
			setup:    func(m *Model) { m.syncTargets = []syncTarget{{ID: 1, Name: "One"}, {ID: 2, Name: "Two"}} },
			msg:      syncCalendarFinishedMsg{index: 0, total: 2},
			advanced: func(m Model) bool { return strings.HasPrefix(m.syncStatus, "Syncing Two (2/2)") },
		},
		"oauthFlowDoneMsg": {
			setup: func(m *Model) {
				m.syncing = false
				m.oauthFlow.state = OAuthFlowWaiting
				m.oauthPurpose = oauthFlowPurpose{calendarDiscovery: true}
			},
			msg:      oauthFlowDoneMsg{result: &auth.GoogleOAuthResult{}},
			advanced: func(m Model) bool { return m.syncing && m.opCancel != nil },
		},
		"oauthCredentialStoredMsg": {
			setup:    func(m *Model) { m.syncing, m.pendingAccountSync = false, syncTarget{} },
			msg:      oauthCredentialStoredMsg{accountID: 7, name: "Personal"},
			advanced: func(m Model) bool { return m.syncing },
		},
		"accountCredentialStoredMsg":    {msg: accountCredentialStoredMsg{accountID: 8, err: failed}},
		"accountDiscoveryReadyMsg":      {msg: accountDiscoveryReadyMsg{err: failed}},
		"calendarDiscoveryDiscardedMsg": {msg: calendarDiscoveryDiscardedMsg{}},
		"accountImportFinishedMsg":      {msg: accountImportFinishedMsg{err: failed}},
		"accountSelectionFinishedMsg":   {msg: accountSelectionFinishedMsg{accountManagement: true}},
		"accountManagementDiscoveryReadyMsg": {
			setup: func(m *Model) { m.accountManagementGeneration, m.pendingAccountManagementID = 4, 8 },
			msg:   accountManagementDiscoveryReadyMsg{accountID: 8, generation: 4, err: failed},
		},
		"calendarMoveDiscoveryReadyMsg": {
			setup: func(m *Model) {
				m.pending = pendingAction{kind: pendingActionCalendarMoveAccount, target: pendingTarget{move: &calendarMoveState{
					sourceID: 1, account: account.Account{ID: 8}, running: true,
				}}}
			},
			msg:        calendarMoveDiscoveryReadyMsg{state: calendarMoveState{sourceID: 1, account: account.Account{ID: 8}}, err: failed},
			ownsDialog: true,
		},
		"calendarMoveFinishedMsg": {
			setup: func(m *Model) { m.moveWrite = calendarMoveKey{sourceID: 1, accountID: 8} },
			msg:   calendarMoveFinishedMsg{sourceID: 1, account: account.Account{ID: 8}, err: failed},
		},
		"plaintextOptInSavedMsg": {
			setup:    func(m *Model) { m.plaintextSaving = true },
			msg:      plaintextOptInSavedMsg{err: failed},
			advanced: func(m Model) bool { return !m.plaintextSaving },
		},
		"accountRenameFinishedMsg":      {msg: accountRenameFinishedMsg{err: failed}},
		"accountRemovalFinishedMsg":     {msg: accountRemovalFinishedMsg{accountID: 8, err: failed}},
		"calendarImportPreviewReadyMsg": {setup: transfer, msg: calendarImportPreviewReadyMsg{Generation: 3, Err: failed}},
		"calendarImportFinishedMsg":     {setup: transfer, msg: calendarImportFinishedMsg{Generation: 3, Err: failed}},
		"calendarExportFinishedMsg":     {setup: transfer, msg: calendarExportFinishedMsg{Generation: 3}},
	}
}

// overlaySetups opens each overlay kind of the stack.
func overlaySetups() map[overlayKind]func(*Model) {
	return map[overlayKind]func(*Model){
		overlayQuitConfirm: func(m *Model) { *m = m.openQuitConfirm() },
		overlayHelp:        func(m *Model) { m.helpDialogOpen = true },
		overlayPalette:     func(m *Model) { m.paletteOpen = true },
		overlayConfirm: func(m *Model) {
			*m = m.armConfirm(pendingAction{kind: pendingActionEventDelete}, NewConfirmDialogModel("Delete?", "Delete", m.theme))
		},
		overlayChoice: func(m *Model) {
			*m = m.armChoice(pendingAction{kind: pendingActionEditScope}, NewChoiceDialogModel("Edit?", m.theme, "This event"))
		},
		overlayOAuth:           func(m *Model) { m.oauthFlowOpen = true },
		overlayCredentials:     func(m *Model) { m.accountCredentialsOpen = true },
		overlayOAuthConfig:     func(m *Model) { m.accountOAuthConfigOpen = true },
		overlayRename:          func(m *Model) { m.accountRenameOpen = true },
		overlayTrash:           func(m *Model) { m.trashOpen = true },
		overlayCalendarManager: func(m *Model) { m.calendarManagerOpen = true },
		overlayForm: func(m *Model) {
			m.form, _ = NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), m.theme)
			m.formOpen = true
		},
		overlayShare: func(m *Model) {
			m.shareDialog = NewShareDialogModel(m.theme)
			m.shareOpen = true
		},
		overlayViewDialog: func(m *Model) { m.viewDialogOpen = true },
		overlayDialog:     func(m *Model) { m.dialogOpen = true },
	}
}

// The user can open any overlay while an operation runs. The result of the
// operation must reach the host under each of them, or the gate stays closed
// for the session. The overlay on the screen stays on the screen.
func TestGateMessagesReachTheHostUnderEachOverlay(t *testing.T) {
	overlays := overlaySetups()
	if len(overlays) != int(overlayDialog)+1 {
		t.Fatalf("overlay setups = %d, want one for each overlay kind", len(overlays))
	}
	for name, tc := range gateMessages() {
		for kind, open := range overlays {
			if tc.ownsDialog && (kind == overlayQuitConfirm || kind == overlayConfirm || kind == overlayChoice) {
				continue
			}
			if name == "oauthFlowDoneMsg" && kind == overlayOAuth {
				continue // the end of the sign-in closes its own overlay
			}
			t.Run(name+"/"+kindName(kind), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					m := syncGateModel()
					m.syncing = true
					m.pendingAccountSync = syncTarget{ID: 7, Name: "Personal"}
					if tc.setup != nil {
						tc.setup(&m)
					}
					open(&m)
					if got := m.overlayStack(); len(got) == 0 || got[0].kind != kind {
						t.Fatalf("overlay stack = %v, want %v on top", kinds(got), kind)
					}
					next, cmd := m.Update(tc.msg)
					m = next.(Model)
					if tc.advanced != nil {
						if cmd == nil || !tc.advanced(m) {
							t.Fatalf("the operation did not advance: syncing=%v status=%q", m.syncing, m.syncStatus)
						}
					} else if m.syncing || !asksForQueuedSync(cmd) {
						t.Fatalf("syncing=%v, and the queued sync must start", m.syncing)
					}
					if got := m.overlayStack(); len(got) == 0 || got[0].kind != kind {
						t.Fatalf("overlay stack = %v after the message, want %v on top", kinds(got), kind)
					}
				})
			})
		}
	}
}

// The user can leave the screen of an operation and type in another form of
// the manager. The result then goes to the status line, and the form stays.
func TestGateResultKeepsAnotherFormOfTheManager(t *testing.T) {
	failed := errors.New("server down")
	discovery := account.Discovery{Account: account.Account{ID: 8}}
	cases := map[string]tea.Msg{
		"discovery":         accountDiscoveryReadyMsg{discovery: discovery, createdAccount: true},
		"discovery, picker": accountDiscoveryReadyMsg{discovery: discovery},
		"discovery failed":  accountDiscoveryReadyMsg{err: failed},
		"import failed":     accountImportFinishedMsg{err: failed},
		"import":            accountImportFinishedMsg{created: 1, synced: 1},
		"selection failed":  accountSelectionFinishedMsg{err: failed},
		"account removed":   accountSelectionFinishedMsg{accountRemoved: true},
	}
	for name, msg := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := syncGateModel()
				openCalendarManagerForTest(&m, CalendarDialogParams{ID: 1, Name: "Local"})
				m.calendarManager.calendarForm.form.FormTextField(cdIdxName).SetValue("Typed name")
				m.syncing = true

				next, _ := m.Update(msg)
				m = next.(Model)
				form, ok := m.calendarManager.CalendarForm()
				if !m.calendarManagerOpen || !ok || form.discoveryPicker != nil ||
					form.form.FormTextField(cdIdxName).Value() != "Typed name" {
					t.Fatalf("open=%v form=%v, want the form with its typed name", m.calendarManagerOpen, ok)
				}
				if m.syncStatus == "" {
					t.Fatal("the status line does not show the result")
				}
			})
		})
	}
}

func kindName(k overlayKind) string {
	return [...]string{
		"quit confirm", "help", "palette", "confirm", "choice", "oauth", "credentials",
		"oauth config", "rename", "trash", "manager", "form", "share", "view", "day",
	}[k]
}

// gateRequests are the messages of dispatchAppMsg that start, end, or cancel
// an operation of the sync gate because the user asked for it. The overlay on
// the screen sends them, so no other overlay can take them. A result message
// never belongs here.
var gateRequests = []string{
	"CalendarManagerClosedMsg",
	"CalendarTransferClosedMsg",
	"ConfirmDialogResultMsg",
	"ChoiceDialogResultMsg",
	"SyncAllRequestedMsg",
	"AccountSettingsManageRequestedMsg",
	"AccountSettingsSyncRequestedMsg",
	"AccountRenameRequestedMsg",
	"AccountCredentialsUpdateSubmittedMsg",
	"CalendarDiscoveryRequestedMsg",
	"PlaintextOptInRequestedMsg",
	"AccountCalendarPickerClosedMsg",
	"AccountCalendarsImportRequestedMsg",
	"AccountCalendarsReconcileRequestedMsg",
	"CalendarImportPreviewRequestedMsg",
	"CalendarImportRequestedMsg",
	"CalendarExportWriteRequestedMsg",
}

// The test reads the source of the package, so a new message type cannot be
// forgotten. Each message whose handler touches the sync gate is a request of
// the user (gateRequests) or a lifecycle message with an entry in
// gateMessages.
func TestGateMessagesUseTheLifecyclePath(t *testing.T) {
	funcs := packageFuncs(t)
	covered := gateMessages()

	lifecycle := gateCases(t, funcs, "dispatchLifecycleMsg")
	if len(lifecycle) < 10 {
		t.Fatalf("found %d gate messages in dispatchLifecycleMsg, so the source scan is broken", len(lifecycle))
	}
	for _, name := range lifecycle {
		if _, ok := covered[name]; !ok {
			t.Errorf("%s ends or advances an operation of the sync gate. Add it to gateMessages.", name)
		}
	}
	for name := range covered {
		if !slices.Contains(lifecycle, name) {
			t.Errorf("%s is in gateMessages, but dispatchLifecycleMsg does not handle it.", name)
		}
	}
	for _, name := range gateCases(t, funcs, "dispatchAppMsg") {
		if !slices.Contains(gateRequests, name) {
			t.Errorf("dispatchAppMsg handles %s, so an overlay can take it, and the gate stays closed. "+
				"Move a result message to dispatchLifecycleMsg. Add a user request to gateRequests.", name)
		}
	}
}

// packageFuncs returns each function of the package that is not a test.
func packageFuncs(t *testing.T) map[string][]*ast.FuncDecl {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string][]*ast.FuncDecl{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			// Only the host holds the gate, so a method of another type with
			// the same name does not count.
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil && isHostFunc(fn) {
				funcs[fn.Name.Name] = append(funcs[fn.Name.Name], fn)
			}
		}
	}
	return funcs
}

func isHostFunc(fn *ast.FuncDecl) bool {
	if fn.Recv == nil {
		return true
	}
	typ := fn.Recv.List[0].Type
	if star, ok := typ.(*ast.StarExpr); ok {
		typ = star.X
	}
	ident, ok := typ.(*ast.Ident)
	return ok && ident.Name == "Model"
}

// gateCases returns the message types of the type switch in dispatch whose
// case writes m.syncing or changes the running operation.
func gateCases(t *testing.T, funcs map[string][]*ast.FuncDecl, dispatch string) []string {
	t.Helper()
	return dispatchCases(t, funcs, dispatch, writesGate)
}

func writesGate(field string, _ ast.Expr) bool { return field == "syncing" || field == "opCancel" }

// opensDialog matches m.somethingOpen = value, except for the value false.
func opensDialog(field string, value ast.Expr) bool {
	ident, ok := value.(*ast.Ident)
	return strings.HasSuffix(field, "Open") && (!ok || ident.Name != "false")
}

// dispatchCases returns the message types of the type switch in dispatch
// whose case reaches an assignment to a field that match accepts.
func dispatchCases(t *testing.T, funcs map[string][]*ast.FuncDecl, dispatch string, match func(string, ast.Expr) bool) []string {
	t.Helper()
	if len(funcs[dispatch]) != 1 {
		t.Fatalf("found %d functions with the name %s", len(funcs[dispatch]), dispatch)
	}
	var names []string
	ast.Inspect(funcs[dispatch][0].Body, func(n ast.Node) bool {
		clause, ok := n.(*ast.CaseClause)
		if !ok {
			return true
		}
		body := &ast.BlockStmt{List: clause.Body}
		if !assigns(body, funcs, match, map[string]bool{}) {
			return true
		}
		for _, expr := range clause.List {
			if ident, ok := expr.(*ast.Ident); ok {
				names = append(names, ident.Name)
			}
		}
		return true
	})
	return names
}

func assigns(node ast.Node, funcs map[string][]*ast.FuncDecl, match func(string, ast.Expr) bool, seen map[string]bool) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			for i, left := range n.Lhs {
				// A call with several results has one value for all fields.
				value := n.Rhs[min(i, len(n.Rhs)-1)]
				if sel, ok := left.(*ast.SelectorExpr); ok && match(sel.Sel.Name, value) {
					found = true
				}
			}
		case *ast.CallExpr:
			name := ""
			switch fun := n.Fun.(type) {
			case *ast.Ident:
				name = fun.Name
			case *ast.SelectorExpr:
				// m.method() of the host. A call on a field is a call on
				// another model.
				if recv, ok := fun.X.(*ast.Ident); ok && recv.Name == "m" {
					name = fun.Sel.Name
				}
			}
			if name == "" || seen[name] {
				return true
			}
			seen[name] = true
			for _, fn := range funcs[name] {
				if assigns(fn.Body, funcs, match, seen) {
					found = true
				}
			}
		}
		return !found
	})
	return found
}
