package storage

import (
	"context"
	"errors"
)

// The values of sync_resources.import_state (migration 069, issue #1022).
const (
	// ImportComplete: the import read the whole server object.
	ImportComplete int64 = 0
	// ImportUnchecked: the row is from before migration 069. The first write
	// to the server reads the object first.
	ImportUnchecked int64 = 1
	// ImportPartial: the import skipped a component of the server object. A
	// PUT of the local rows would delete that component, so the item is
	// locked. A delete of the whole item stays possible.
	ImportPartial int64 = 2
)

// ErrPartialItem matches each PartialItemError.
var ErrPartialItem = errors.New("the item has a part that chroncal cannot read")

// PartialItemError refuses a local edit of a partial item (ImportPartial).
type PartialItemError struct {
	// Reason tells what the import could not read. It can be empty.
	Reason string
}

func (e *PartialItemError) Error() string {
	msg := "This item has a part that chroncal cannot read, so it can only be changed in another app."
	if e.Reason != "" {
		msg += " (" + e.Reason + ")"
	}
	return msg
}

func (e *PartialItemError) Is(target error) bool { return target == ErrPartialItem }

// EditRefusalText returns the text of err for the user. The refusal of a
// partial item comes through several layers, and their prefixes tell the
// user nothing, so it shows with no prefix.
func EditRefusalText(err error) string {
	var partial *PartialItemError
	if errors.As(err, &partial) {
		return partial.Error()
	}
	return err.Error()
}

// EnsureItemEditable returns a PartialItemError when an edit of uid in
// calendarID would be refused. A form calls it before it opens. The write
// itself has its own check in the dirty mark.
func EnsureItemEditable(ctx context.Context, q *Queries, calendarID int64, uid, ownerType string) error {
	target, err := dirtyCalendar(ctx, q.db, calendarID, uid, ownerType)
	if err != nil || target <= 0 {
		return err
	}
	state, err := q.GetSyncMarkState(ctx, GetSyncMarkStateParams{CalendarID: target, Uid: uid})
	if found, err := Found(err); !found {
		return err
	}
	if state.ImportState == ImportPartial && CalendarLinked(Calendar{AccountID: state.AccountID}) {
		return &PartialItemError{Reason: state.ImportProblem}
	}
	return nil
}

type serverWriteKey struct{}

// WithServerWrite marks the writes of ctx as writes of the sync engine: an
// import of a server body, or the pick of a conflict. The lock of a partial
// item does not apply to them.
func WithServerWrite(ctx context.Context) context.Context {
	return context.WithValue(ctx, serverWriteKey{}, true)
}

func isServerWrite(ctx context.Context) bool {
	on, _ := ctx.Value(serverWriteKey{}).(bool)
	return on
}
