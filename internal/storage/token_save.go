package storage

import (
	"context"
	"strings"
)

// tokenSaveWarningPrefix starts each last_sync_error value that warns about
// an unsaved sign-in. The queries MarkAccountTokenUnsaved and
// ClearAccountTokenUnsaved use the same text.
const tokenSaveWarningPrefix = "sign-in not saved: "

// TokenSaveWarning returns the last_sync_error value for a refreshed sign-in
// that the credential store did not save. The value is a warning: the sync
// itself can be clean.
func TokenSaveWarning(cause error) string {
	return tokenSaveWarningPrefix + cause.Error()
}

// CutTokenSaveWarning returns the cause in a last_sync_error value that
// TokenSaveWarning made. The second result is false for another value.
func CutTokenSaveWarning(lastSyncError string) (string, bool) {
	return strings.CutPrefix(lastSyncError, tokenSaveWarningPrefix)
}

// RecordTokenSave records the result of the save of a refreshed sign-in in
// the sync health of each calendar of the account. A failed save adds the
// warning, but it keeps a sync error. A good save removes the warning.
//
// Each caller that saves a refreshed token calls it. The warning then stays
// after the process ends, and it explains a later refused sign-in.
func RecordTokenSave(ctx context.Context, q *Queries, accountID int64, saveErr error) error {
	// The save already happened, so a canceled request must not lose the
	// record.
	ctx = context.WithoutCancel(ctx)
	if saveErr == nil {
		return q.ClearAccountTokenUnsaved(ctx, &accountID)
	}
	warning := TokenSaveWarning(saveErr)
	return q.MarkAccountTokenUnsaved(ctx, MarkAccountTokenUnsavedParams{Warning: &warning, AccountID: &accountID})
}
