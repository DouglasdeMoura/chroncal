package sync

import (
	"context"
	"errors"
	"fmt"

	"github.com/emersion/go-ical"

	"github.com/douglasdemoura/chroncal/internal/caldav"
	icalPkg "github.com/douglasdemoura/chroncal/internal/ical"
	"github.com/douglasdemoura/chroncal/internal/storage"
)

// serverObject is the current object at one href.
type serverObject struct {
	// data is nil when the body is no iCalendar data.
	data *ical.Calendar
	text string
	etag string
	// unread tells what chroncal cannot read in the object, or "" when it
	// reads all of it (issue #1022).
	unread string
}

// readServerObject reads the object at path. An object that chroncal cannot
// read in full is no error: serverObject.unread tells the reason, also when
// the body does not decode. An error is a failed request.
func readServerObject(ctx context.Context, client *caldav.Client, path string) (*serverObject, error) {
	res, err := client.GetResource(ctx, path)
	var undecodable *caldav.UndecodableError
	if errors.As(err, &undecodable) {
		return &serverObject{text: undecodable.Body, etag: undecodable.ETag, unread: icalPkg.UnreadPartOfText(undecodable.Body)}, nil
	}
	if err != nil {
		return nil, err
	}
	return &serverObject{
		data: res.Data, text: icalPkg.ServerText(res.Data), etag: res.ETag, unread: icalPkg.UnreadPart(res.Data),
	}, nil
}

// unreadObjectError reports a server object that chroncal cannot read in
// full, found before a write that would delete a part of it. The write did
// not go out. Nobody changed the server object, so this is no 412: each
// caller records a conflict that only the user can settle.
type unreadObjectError struct{ object *serverObject }

func (e *unreadObjectError) Error() string {
	return "the server version has a part that chroncal cannot read (" + e.object.unread + ")"
}

func (e *unreadObjectError) Is(target error) bool { return target == storage.ErrPartialItem }

// checkUnread reads the server object of res before a write that would
// delete a part of it (issue #1022). It does nothing for a row whose last
// import was complete. A partial object gives an *unreadObjectError. A
// complete object marks the row, so the next write needs no read.
func (e *Engine) checkUnread(ctx context.Context, client *caldav.Client, path string, res storage.SyncResource) error {
	if res.ImportState == storage.ImportComplete {
		return nil
	}
	server, err := caldav.Retry(ctx, syncRetryOptions, func(ctx context.Context) (*serverObject, error) {
		return readServerObject(ctx, client, path)
	})
	if caldav.IsAbsent(err) {
		return nil // The write itself meets the gone object.
	}
	if err != nil {
		return fmt.Errorf("check the server object: %w", err)
	}
	if server.unread != "" {
		return &unreadObjectError{object: server}
	}
	if server.etag != res.Etag {
		// The write gets 412, and the import of this body sets the state.
		return nil
	}
	return setImportState(ctx, e.q, res.CalendarID, res.Uid, "")
}

// recordUnreadConflict records the edit conflict of res with a server object
// that chroncal cannot read in full. No strategy settles it: a server-wins
// pass would drop the edit for a version that this device cannot show. The
// push and the doctor push share it. The warning names the reason, because a
// pick of the local side deletes the unread part.
func (e *Engine) recordUnreadConflict(ctx context.Context, client *caldav.Client, calendarID int64, res storage.SyncResource, putPath string, icalData []byte, object *serverObject) ([]ImportWarning, error) {
	if _, err := e.recordConflictRow(ctx, client, calendarID, res, icalData, putPath, nil, object, false); err != nil {
		return nil, err
	}
	return e.unreadConflictWarning(res.Uid, putPath, object), nil
}

// unreadConflictWarning is the warning of an edit conflict that stays open,
// because chroncal cannot read object in full.
func (e *Engine) unreadConflictWarning(uid, path string, object *serverObject) []ImportWarning {
	warnings := []ImportWarning{{
		Path: path, UID: uid,
		Message: "the local edit is not sent: " + (&unreadObjectError{object: object}).Error() + "; pick a side with chroncal sync resolve",
	}}
	logImportWarnings(e.logger, warnings)
	return warnings
}
