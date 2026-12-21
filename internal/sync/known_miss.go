package sync

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/douglasdemoura/chroncal/internal/storage"
)

// knownMissLimit is the number of pulls in a row that may fail to import
// the server body of a known href. Inside the budget the engine withholds
// the sync-token. After the budget the engine advances the token and keeps
// the local row. sync status then names the href. See issue #816.
const knownMissLimit = 3

// knownMissMinSpan is the minimum time from the first miss of an href to
// the give-up. A frequent background sync can spend knownMissLimit pulls in
// a few minutes, and a transient server miss (a Google 404) can last that
// long. The give-up needs both the miss count and the time span.
const knownMissMinSpan = time.Hour

const (
	knownMissReasonMissing     = "missing"
	knownMissReasonUnparseable = "unparseable"
)

// knownMisses is the retry budget for known multiget misses. A known miss
// is an href with a local row whose server body the pull cannot import.
// Without a budget, a server that keeps a bad body blocks the sync-token
// on each run. Load once per pull (applySyncCollection or pullFullSnapshot).
// Speak three verbs:
//
//	noteMiss: bump the miss count and mark the row given up after the budget
//	recordNewVersion: the server lists a given-up href with a new ETag
//	forget: the body landed, or the href is gone
type knownMisses struct {
	hrefSet[knownMissState]
	q   *storage.Queries
	now time.Time
}

// knownMissState is the state of one known miss row. etag is the ETag that
// the change list gave at the last miss.
type knownMissState struct {
	gaveUp bool
	etag   string
}

// loadKnownMisses reads the rows of one calendar. It deletes each row whose
// href no longer maps to a local row. Such a row names no data to keep, and
// sync status must not show it.
// now is the time of the pull. noteMiss compares it with the first miss.
func loadKnownMisses(ctx context.Context, q *storage.Queries, logger *slog.Logger, calendarID int64, localByPath map[string]storage.SyncResource, now time.Time) (*knownMisses, error) {
	rows, err := q.ListSyncKnownMissesByCalendar(ctx, calendarID)
	if err != nil {
		return nil, fmt.Errorf("list known misses: %w", err)
	}
	set := loadHrefSet(logger, calendarID, "known miss", rows,
		func(row storage.SyncKnownMiss) (string, knownMissState) {
			return row.Href, knownMissState{gaveUp: row.GaveUpAt != nil, etag: row.Etag}
		},
		func(ctx context.Context, href string) error {
			return q.DeleteSyncKnownMiss(ctx, storage.DeleteSyncKnownMissParams{CalendarID: calendarID, Href: href})
		})
	k := &knownMisses{hrefSet: set, q: q, now: now.UTC()}
	for _, row := range rows {
		if _, ok := localByPath[row.Href]; !ok {
			k.forget(ctx, row.Href)
		}
	}
	return k, nil
}

// recordNewVersion records the ETag that the change list gives for a
// given-up href. After the give-up the sync-token advances, so the server
// lists the href again only for a change of the object. The pull then
// fetches the href once more. A good fetch deletes the row (forget). A
// miss finds the row given up, so it does not withhold the token and does
// not warn again. A broken object that gets a new ETag on each request
// then costs one attempt per change, not a new budget.
//
// A row inside the budget keeps its count on a new ETag for the same
// reason. An empty ETag tells nothing, so nothing changes.
func (k *knownMisses) recordNewVersion(ctx context.Context, href, etag string) {
	state, ok := k.byHref[href]
	if !ok || !state.gaveUp || etag == "" || state.etag == etag {
		return
	}
	if err := k.q.SetSyncKnownMissEtag(ctx, storage.SetSyncKnownMissEtagParams{
		Etag: etag, CalendarID: k.calendarID, Href: href,
	}); err != nil {
		k.logger.Warn("record known miss etag", "calendar_id", k.calendarID, "href", href, "error", err)
		return
	}
	state.etag = etag
	k.byHref[href] = state
}

// noteMiss bumps the miss count for the href. etag is the ETag that the
// change list gave for the href, or "". The budget is spent when the miss
// count reaches knownMissLimit and the first miss is at least
// knownMissMinSpan old. exhausted reports that the budget is spent, so the
// miss must not withhold the sync-token. gaveUp reports
// that this call spent the budget. The caller must then tell the user
// once. An href that gave up before needs no write.
func (k *knownMisses) noteMiss(ctx context.Context, href, uid, reason, etag string) (exhausted, gaveUp bool, err error) {
	if k.byHref[href].gaveUp {
		return true, false, nil
	}
	row, err := k.q.BumpSyncKnownMiss(ctx, storage.BumpSyncKnownMissParams{
		CalendarID:  k.calendarID,
		Href:        href,
		Uid:         uid,
		Reason:      reason,
		Etag:        etag,
		FirstMissAt: k.now.Format(time.RFC3339),
	})
	if err != nil {
		return false, false, err
	}
	k.byHref[href] = knownMissState{gaveUp: row.GaveUpAt != nil, etag: row.Etag}
	if row.GaveUpAt != nil {
		return true, false, nil
	}
	elapsed, err := k.spanElapsed(ctx, href, row.FirstMissAt)
	if err != nil {
		return false, false, err
	}
	if row.MissCount < knownMissLimit || !elapsed {
		return false, false, nil
	}
	now := k.now.Format(time.RFC3339)
	if err := k.q.MarkSyncKnownMissGaveUp(ctx, storage.MarkSyncKnownMissGaveUpParams{
		GaveUpAt:   &now,
		CalendarID: k.calendarID,
		Href:       href,
	}); err != nil {
		return false, false, err
	}
	k.byHref[href] = knownMissState{gaveUp: true, etag: row.Etag}
	return true, true, nil
}

// spanElapsed reports whether knownMissMinSpan passed since firstMissAt.
// A value that does not parse cannot prove the span. The insert of the
// upsert writes the time, but the update keeps the old value, so a bad
// value stays until a write repairs it. spanElapsed then writes the time
// of this pull as the new start, so the span starts now. Without the
// repair, the miss count alone gives up too early. A plain "not elapsed"
// keeps the row inside the budget forever and withholds the sync-token on
// each pull.
func (k *knownMisses) spanElapsed(ctx context.Context, href, firstMissAt string) (bool, error) {
	first, err := time.Parse(time.RFC3339, firstMissAt)
	if err == nil {
		return !k.now.Before(first.Add(knownMissMinSpan)), nil
	}
	if err := k.q.SetSyncKnownMissFirstMissAt(ctx, storage.SetSyncKnownMissFirstMissAtParams{
		FirstMissAt: k.now.Format(time.RFC3339),
		CalendarID:  k.calendarID,
		Href:        href,
	}); err != nil {
		return false, fmt.Errorf("repair known miss first_miss_at: %w", err)
	}
	return false, nil
}
