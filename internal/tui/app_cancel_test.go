package tui

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/douglasdemoura/chroncal/internal/account"
	"github.com/douglasdemoura/chroncal/internal/auth"
)

// esc stops a running sync. The spinner gates the calendar list and the
// account manager, so without the key the user waits for the whole budget
// against a server that never answers.
func TestEscCancelsARunningSync(t *testing.T) {
	m := Model{syncing: true, syncSpinner: spinner.New()}
	m, ctx := m.beginCancellableOp()

	next, cmd, handled := m.interceptGlobalKeys(keyPressMsg("esc"))
	if !handled {
		t.Fatal("esc was not handled while a sync ran")
	}
	if cmd != nil {
		t.Errorf("esc returned a command %v, want none", cmd)
	}
	if err := ctx.Err(); err != context.Canceled {
		t.Errorf("context error = %v, want context.Canceled", err)
	}
	if !next.opCancelled {
		t.Error("opCancelled = false, want true")
	}
	if next.syncStatus != "Cancelling…" {
		t.Errorf("syncStatus = %q, want %q", next.syncStatus, "Cancelling…")
	}
}

// With no cancellable operation in flight, esc keeps its old meaning. The
// overlays then still close on it.
func TestEscIsNotCaughtWithNoRunningOperation(t *testing.T) {
	m := Model{syncSpinner: spinner.New()}
	if _, _, handled := m.interceptGlobalKeys(keyPressMsg("esc")); handled {
		t.Error("esc was caught with no operation in flight")
	}

	// A non-cancellable operation (an account rename) also leaves esc alone.
	m.syncing = true
	if _, _, handled := m.interceptGlobalKeys(keyPressMsg("esc")); handled {
		t.Error("esc was caught while a non-cancellable operation ran")
	}
}

// The cancelled run reports "Sync cancelled". The cancelled context names
// nothing the user must act on, so the error text stays off the footer.
func TestFinishSyncReportsACancelledRun(t *testing.T) {
	m := Model{syncing: true, syncSpinner: spinner.New()}
	m, _ = m.beginCancellableOp()
	m, _ = m.cancelRunningOp()

	next, _ := m.finishSync(syncFinishedMsg{err: context.Canceled})
	if next.syncStatus != "Sync cancelled" {
		t.Errorf("syncStatus = %q, want %q", next.syncStatus, "Sync cancelled")
	}
	if next.syncing {
		t.Error("syncing = true after a cancelled run, want false")
	}
	if next.opCancel != nil || next.opCancelled {
		t.Error("the cancel state survived the finished run")
	}
}

// A cancel drops the queued account too. Starting it would put the spinner
// back on the screen the user just escaped from.
func TestCancelDropsTheQueuedAccount(t *testing.T) {
	// One bubble for finishSync and the batch: the status-expiry tea.Tick
	// starts inside finishSync, so both must share the fake clock.
	synctest.Test(t, func(t *testing.T) {
		m := Model{syncing: true, syncSpinner: spinner.New()}
		m.pendingAccountSync = syncTarget{ID: 7, Name: "Work"}
		m, _ = m.beginCancellableOp()
		m, _ = m.cancelRunningOp()

		next, cmd := m.finishSync(syncFinishedMsg{err: context.Canceled})
		if next.pendingAccountSync.ID != 0 {
			t.Errorf("pendingAccountSync = %+v, want empty", next.pendingAccountSync)
		}
		if cmd == nil {
			t.Fatal("finishSync returned no command")
		}
		if emits(cmd, func(msg tea.Msg) bool {
			_, ok := msg.(queuedAccountSyncMsg)
			return ok
		}) {
			t.Error("the cancelled run still asked for the queued account")
		}
	})
}

// A sync of every calendar stops between two calendars as well as inside
// one. The finished calendars keep their results.
func TestCancelStopsTheSyncAllChain(t *testing.T) {
	m := Model{syncing: true, syncSpinner: spinner.New()}
	m.syncTargets = []syncTarget{{ID: 1, Name: "One"}, {ID: 2, Name: "Two"}}
	m, _ = m.beginCancellableOp()
	m, _ = m.cancelRunningOp()

	next, cmd := m.handleSyncCalendarFinished(syncCalendarFinishedMsg{index: 0, total: 2, name: "One"})
	if cmd == nil {
		t.Fatal("handleSyncCalendarFinished returned no command")
	}
	if !batchEmits(t, cmd, func(msg tea.Msg) bool {
		_, ok := msg.(syncFinishedMsg)
		return ok
	}) {
		t.Error("the cancelled chain started the next calendar")
	}
	model, ok := next.(Model)
	if !ok {
		t.Fatalf("handleSyncCalendarFinished returned %T, want Model", next)
	}
	if model.syncTargets != nil {
		t.Errorf("syncTargets = %+v, want nil", model.syncTargets)
	}
}

// memoryCredentialStore keeps credentials in memory. The cleanup test needs
// a store that Accounts.Delete can read and write, and it must not reach the
// OS keyring: a real keyring call opens a session bus connection that the
// secretless tests cannot take back, and it would write to the keyring of
// the user who runs the tests.
type memoryCredentialStore struct {
	creds map[int64]auth.Credential
}

func newMemoryCredentialStore() *memoryCredentialStore {
	return &memoryCredentialStore{creds: map[int64]auth.Credential{}}
}

func (s *memoryCredentialStore) Get(accountID int64, _ string) (auth.Credential, error) {
	cred, ok := s.creds[accountID]
	if !ok {
		return auth.Credential{}, auth.ErrCredentialNotFound
	}
	return cred, nil
}

func (s *memoryCredentialStore) Set(cred auth.Credential) error {
	s.creds[cred.AccountID] = cred
	return nil
}

func (s *memoryCredentialStore) Delete(accountID int64) error {
	delete(s.creds, accountID)
	return nil
}

// TestDiscoveryCleanupRemovesTheAccountAfterACancel pins the reason
// newDiscoveryCleanupContext exists. connectAndDiscoverCalendar writes the
// account row before it discovers, so a failed discovery removes the row
// again. esc cancels the discovery context, and Accounts.Delete uses the
// context for the account lock, for the queries, and for the transaction.
// The removal on the cancelled context therefore fails and leaves the
// incomplete account behind. The cleanup context must remove it.
func TestDiscoveryCleanupRemovesTheAccountAfterACancel(t *testing.T) {
	_, a := newDBBackedModel(t)
	ctx := context.Background()
	store := newMemoryCredentialStore()

	created, err := a.Accounts.Create(ctx, account.CreateParams{
		Name:      "Nextcloud",
		ServerURL: "https://cloud.example.com/remote.php/dav/",
		Username:  "scott",
		AuthType:  "basic",
	}, auth.Credential{Username: "scott", Password: "hunter2"}, store)
	if err != nil {
		t.Fatalf("create the account: %v", err)
	}

	discoveryCtx, cancelDiscovery := context.WithCancel(ctx)
	cancelDiscovery() // the user presses esc while discovery waits

	// The cancelled discovery context cannot remove the row. This is the
	// finding that the cleanup context answers.
	if err := a.Accounts.Delete(discoveryCtx, created.ID, store); err == nil {
		t.Fatal("Delete on the cancelled discovery context removed the account")
	}

	cleanupCtx, endCleanup := newDiscoveryCleanupContext(discoveryCtx)
	defer endCleanup()
	if err := cleanupCtx.Err(); err != nil {
		t.Fatalf("cleanup context err = %v, want nil", err)
	}
	if err := a.Accounts.Delete(cleanupCtx, created.ID, store); err != nil {
		t.Fatalf("remove the incomplete account: %v", err)
	}

	accounts, err := a.Accounts.List(ctx)
	if err != nil {
		t.Fatalf("list accounts: %v", err)
	}
	if len(accounts) != 0 {
		t.Fatalf("accounts after the cleanup = %d, want 0", len(accounts))
	}
	if _, err := store.Get(created.ID, created.CredentialFingerprint()); err == nil {
		t.Fatal("the credential of the incomplete account stayed in the store")
	}
}

// The plan of a Sync All run can finish before the cancel arrives. The
// cancelled context then stops nothing, so the first calendar must not
// start. Without the guard, beginCancellableOp clears the cancelled flag
// and the run continues on the screen the user just escaped from.
func TestCancelStopsTheSyncAllPlanBeforeTheFirstCalendar(t *testing.T) {
	m := Model{syncing: true, syncSpinner: spinner.New()}
	m, _ = m.beginCancellableOp()
	m, _ = m.cancelRunningOp()

	next, _ := m.handleSyncAllPlanned(syncAllPlannedMsg{
		targets: []syncTarget{{ID: 1, Name: "One"}, {ID: 2, Name: "Two"}},
	})
	model, ok := next.(Model)
	if !ok {
		t.Fatalf("handleSyncAllPlanned returned %T, want Model", next)
	}
	if model.syncStatus != "Sync cancelled" {
		t.Errorf("syncStatus = %q, want %q", model.syncStatus, "Sync cancelled")
	}
	if model.syncing {
		t.Error("syncing = true after a cancelled plan, want false")
	}
	if model.opCancel != nil || model.opCancelled {
		t.Error("the cancelled plan armed a new cancellable operation")
	}
}

// A cancelled Add Account discovery must leave no account behind. Two
// outcomes leave one on disk: the discovery finished before the cancel and
// created the account, and the removal of a created account failed. A cancel
// drops the error text of the operation, so a silent leftover is the one
// outcome the handler must not produce.
func TestCancelDiscardsAnAccountThatDiscoveryLeftBehind(t *testing.T) {
	cases := []struct {
		name string
		// ready builds the message for the account that the test created.
		ready func(accountID int64) accountDiscoveryReadyMsg
	}{
		{
			"the discovery finished before the cancel",
			func(id int64) accountDiscoveryReadyMsg {
				return accountDiscoveryReadyMsg{
					discovery:      account.Discovery{Account: account.Account{ID: id}},
					createdAccount: true,
				}
			},
		},
		{
			"the removal of the created account failed",
			func(id int64) accountDiscoveryReadyMsg {
				return accountDiscoveryReadyMsg{err: context.Canceled, orphanAccountID: id}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			secretlessEnv(t)
			m, a := newDBBackedModel(t)
			ctx := context.Background()

			store, err := m.openCredentialStore()
			if err != nil {
				t.Fatalf("open the credential store: %v", err)
			}
			// A password command carries no secret, so the account writes
			// on a host with no keyring.
			created, err := a.Accounts.Create(ctx, account.CreateParams{
				Name:      "Nextcloud",
				ServerURL: "https://cloud.example.com/remote.php/dav/",
				Username:  "scott",
				AuthType:  "basic",
			}, auth.Credential{Username: "scott", PasswordCommand: "pass show caldav/nextcloud"}, store)
			if err != nil {
				t.Fatalf("create the account: %v", err)
			}

			m.syncing = true
			m, _ = m.beginCancellableOp()
			m, _ = m.cancelRunningOp()

			next, cmd := m.handleAccountDiscoveryReady(c.ready(created.ID))
			model, ok := next.(Model)
			if !ok {
				t.Fatalf("handleAccountDiscoveryReady returned %T, want Model", next)
			}
			if model.pendingDiscoveryAccountID != 0 {
				t.Errorf("pendingDiscoveryAccountID = %d, want 0", model.pendingDiscoveryAccountID)
			}
			// The removal holds the sync gate. A new sync must not read
			// the account that the removal takes away.
			if !model.syncing {
				t.Error("syncing = false while the removal ran, want true")
			}
			if cmd == nil {
				t.Fatal("the cancelled discovery returned no command")
			}
			discarded, ok := batchMsg[calendarDiscoveryDiscardedMsg](t, cmd)
			if !ok {
				t.Fatal("the cancelled discovery kept the account it left behind")
			}
			if discarded.err != nil {
				t.Fatalf("discard the account: %v", discarded.err)
			}

			// The cancel reads the same whether or not it took an account
			// away, and the gate opens again.
			done, _ := model.handleCalendarDiscoveryDiscarded(discarded)
			finished, ok := done.(Model)
			if !ok {
				t.Fatalf("handleCalendarDiscoveryDiscarded returned %T, want Model", done)
			}
			if finished.syncStatus != "Discovery cancelled" {
				t.Errorf("syncStatus = %q, want %q", finished.syncStatus, "Discovery cancelled")
			}
			if finished.syncing {
				t.Error("syncing = true after the removal, want false")
			}

			accounts, err := a.Accounts.List(ctx)
			if err != nil {
				t.Fatalf("list accounts: %v", err)
			}
			if len(accounts) != 0 {
				t.Fatalf("accounts after the cancel = %d, want 0", len(accounts))
			}
			if _, err := store.Get(created.ID, created.CredentialFingerprint()); err == nil {
				t.Fatal("the credential of the discarded account stayed in the store")
			}
		})
	}
}

// A cancel with no created account keeps its own status line. Only the
// discard path hands the status to handleCalendarDiscoveryDiscarded, which
// alone knows whether the removal worked.
func TestCancelledDiscoveryWithNoAccountKeepsItsStatus(t *testing.T) {
	// One bubble for handleAccountDiscoveryReady and the batch: the
	// status-expiry tea.Tick starts inside the handler, so both must share
	// the fake clock.
	synctest.Test(t, func(t *testing.T) {
		m := Model{syncing: true, syncSpinner: spinner.New()}
		openAddAccountForTest(&m)
		m, _ = m.beginCancellableOp()
		m, _ = m.cancelRunningOp()

		next, cmd := m.handleAccountDiscoveryReady(accountDiscoveryReadyMsg{err: context.Canceled})
		model, ok := next.(Model)
		if !ok {
			t.Fatalf("handleAccountDiscoveryReady returned %T, want Model", next)
		}
		if model.syncStatus != "Discovery cancelled" {
			t.Errorf("syncStatus = %q, want %q", model.syncStatus, "Discovery cancelled")
		}
		if !model.calendarManagerOpen {
			t.Error("the account manager closed on a cancelled discovery")
		}
		if cmd == nil {
			t.Fatal("handleAccountDiscoveryReady returned no command")
		}
		// No account exists, so nothing asks for a removal.
		if emits(cmd, func(msg tea.Msg) bool {
			_, ok := msg.(calendarDiscoveryDiscardedMsg)
			return ok
		}) {
			t.Error("a cancel with no created account still asked for a removal")
		}
	})
}

// cancelledDiscoveryLeftover names the account that a cancelled discovery
// left behind. Each field of the message means a different outcome, so the
// one place that reads them is worth pinning.
func TestCancelledDiscoveryLeftover(t *testing.T) {
	cases := []struct {
		name string
		msg  accountDiscoveryReadyMsg
		want int64
	}{
		{"nothing created", accountDiscoveryReadyMsg{err: context.Canceled}, 0},
		{"cleanup failed", accountDiscoveryReadyMsg{err: context.Canceled, orphanAccountID: 42}, 42},
		{
			"discovery finished first",
			accountDiscoveryReadyMsg{createdAccount: true, discovery: account.Discovery{Account: account.Account{ID: 7}}},
			7,
		},
		{
			"an existing account keeps its row",
			accountDiscoveryReadyMsg{discovery: account.Discovery{Account: account.Account{ID: 7}}},
			0,
		},
	}
	for _, c := range cases {
		if got := cancelledDiscoveryLeftover(c.msg); got != c.want {
			t.Errorf("%s: cancelledDiscoveryLeftover = %d, want %d", c.name, got, c.want)
		}
	}
}

// batchMsg runs cmd and returns the first message of type T that it emits.
// A batch holds several commands, and the discard of a leftover account
// travels beside a spinner tick.
func batchMsg[T tea.Msg](t *testing.T, cmd tea.Cmd) (T, bool) {
	t.Helper()
	var zero T
	if cmd == nil {
		return zero, false
	}
	var found T
	ok := batchEmits(t, cmd, func(msg tea.Msg) bool {
		typed, is := msg.(T)
		if is {
			found = typed
		}
		return is
	})
	return found, ok
}

// A picker cancel keeps its own wording. The Add Account cancel must not
// rename the status line of the flows that shared the removal before it.
func TestPickerDiscardKeepsItsCancelWording(t *testing.T) {
	m := Model{syncing: true, syncSpinner: spinner.New()}
	next, _ := m.handleCalendarDiscoveryDiscarded(calendarDiscoveryDiscardedMsg{
		cancelled: "Calendar discovery cancelled",
	})
	model, ok := next.(Model)
	if !ok {
		t.Fatalf("handleCalendarDiscoveryDiscarded returned %T, want Model", next)
	}
	if model.syncStatus != "Calendar discovery cancelled" {
		t.Errorf("syncStatus = %q, want %q", model.syncStatus, "Calendar discovery cancelled")
	}

	// A failed removal keeps the wording of the flow and names the failure.
	next, _ = m.handleCalendarDiscoveryDiscarded(calendarDiscoveryDiscardedMsg{
		cancelled: "Discovery cancelled",
		err:       context.Canceled,
	})
	model, _ = next.(Model)
	if !strings.HasPrefix(model.syncStatus, "Discovery cancelled; cleanup failed: ") {
		t.Errorf("syncStatus = %q, want the Add Account wording and the failure", model.syncStatus)
	}
}
