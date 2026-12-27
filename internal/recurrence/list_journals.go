package recurrence

import (
	"context"
	"sort"
	"time"

	"github.com/douglasdemoura/chroncal/internal/journal"
	"github.com/douglasdemoura/chroncal/internal/recurset"
	"github.com/douglasdemoura/chroncal/internal/storage"
	"github.com/douglasdemoura/chroncal/internal/timeutil"
)

// journalOverridesByUID is the journal analogue of eventOverridesByUID.
func (s *Service) journalOverridesByUID(ctx context.Context, masters []storage.Journal) (map[string][]storage.Journal, error) {
	if len(masters) == 0 {
		return nil, nil
	}
	uids := make([]string, len(masters))
	for i, m := range masters {
		uids[i] = m.Uid
	}
	rows, err := s.q.ListJournalOverridesByUIDs(ctx, uids)
	if err != nil {
		return nil, err
	}
	byUID := make(map[string][]storage.Journal, len(rows))
	for _, r := range rows {
		key := seriesKey(r.CalendarID, r.Uid)
		byUID[key] = append(byUID[key], r)
	}
	return byUID, nil
}

// ── Journal recurrence ────────────────────────────────────────────────

// ExpandedJournal represents a single occurrence of a (possibly recurring) journal.
type ExpandedJournal struct {
	journal.Journal
	InstanceTime time.Time
	IsOverride   bool
	// lone is true for the one instance of a row that the expansion does
	// not expand: a row with no recurrence, or a master with an RRULE that
	// does not parse. Such an instance is no occurrence of a series, so a
	// list gives it no RecurrenceTime.
	lone bool
}

// JournalListParams holds composable filters for journal lists.
type JournalListParams struct {
	CalendarID int64
	Status     string
	// HideCancelled, when true, omits CANCELLED journals. Default (false)
	// returns every status, matching the iCal model where a cancelled
	// journal is still a real row the caller may want to see.
	HideCancelled bool
	From          time.Time
	To            time.Time
	// IncludeDeleted, when true, returns soft-deleted journals alongside
	// live rows. Default (false) hides them.
	IncludeDeleted bool
}

func (s *Service) populateJournalCategories(ctx context.Context, journals []journal.Journal) {
	populateCategories(ctx, journals,
		func(j journal.Journal) int64 { return j.ID },
		s.q.ListCategoriesByJournalIDs,
		func(r storage.JournalCategory) (int64, string) { return r.JournalID, r.Category },
		func(j *journal.Journal, joined string) { j.Categories = joined },
	)
}

// newJournalRRuleSet parses j's RRULE into a reusable recurset.Set for
// expansion, with the EXDATEs applied. ok is false when the journal has no
// start date (so it cannot be expanded). Journals are points in time, so
// the set carries no duration.
func newJournalRRuleSet(j journal.Journal) (recurset.Set, bool) {
	anchor := j.ParseStartDate()
	if anchor.IsZero() {
		return recurset.Set{}, false
	}
	return recurset.New(j.RecurrenceRule, j.Timezone, anchor, 0,
		j.ParseExDates(), j.ParseRDates())
}

// newJournalOccChecker builds a reusable orphan-detection checker for a
// recurring journal master. A cancelled series matches nothing (see
// newEventOccChecker).
func newJournalOccChecker(j journal.Journal) recurset.Checker {
	anchor := j.ParseStartDate()
	if anchor.IsZero() || cancelledRecurringMaster(j.RecurrenceRule, j.Status) {
		return recurset.Checker{}
	}
	return recurset.NewChecker(j.RecurrenceRule, j.Timezone, anchor, j.ParseRDates())
}

// singleJournalInstance returns j as a lone occurrence (non-recurring or
// unparseable RRULE) if its start date falls within [from, to).
func singleJournalInstance(j journal.Journal, from, to time.Time) []ExpandedJournal {
	anchor := j.ParseStartDate()
	if anchor.IsZero() || anchor.Before(from) || !anchor.Before(to) {
		return nil
	}
	return []ExpandedJournal{{Journal: j, InstanceTime: anchor, lone: true}}
}

// ExpandJournal generates all occurrences of a journal within a date range.
func ExpandJournal(j journal.Journal, from, to time.Time) []ExpandedJournal {
	// A cancelled recurring master has no occurrences (see cancelledRecurringMaster).
	if cancelledRecurringMaster(j.RecurrenceRule, j.Status) {
		return nil
	}
	rs, ok := newJournalRRuleSet(j)
	if !ok {
		return singleJournalInstance(j, from, to)
	}

	var instances []ExpandedJournal
	for _, occ := range rs.Between(from, to) {
		_, isRDate := rs.RDates[recurset.RDateKey(occ)]
		instances = append(instances, ExpandedJournal{Journal: j, InstanceTime: occ.UTC(), IsOverride: isRDate})
	}
	return instances
}

// JournalAtInstance returns the journal of the occurrence i: the master
// with DTSTART moved to the instance time.
func JournalAtInstance(i ExpandedJournal) journal.Journal {
	j := i.Journal
	if anchor := j.ParseStartDate(); !anchor.IsZero() {
		j.StartDate = shiftDateString(j.StartDate, anchor, i.InstanceTime.Sub(anchor))
	}
	return j
}

// JournalOccurrence returns the occurrence of the recurring journal master
// at at, in the form of a new override: the date of the occurrence, the
// RECURRENCE-ID of at, and no rule and no date lists (issue #916). ok is
// false when master does not recur or has no occurrence at at. EXDATEs
// apply.
func JournalOccurrence(master journal.Journal, at time.Time) (journal.Journal, bool) {
	want := at.UTC()
	rid := want.Format(time.RFC3339)
	// journal.OccursAt holds the rule, so the CLI and CreateOverride agree.
	if !journal.OccursAt(master, rid) {
		return journal.Journal{}, false
	}
	j := JournalAtInstance(ExpandedJournal{Journal: master, InstanceTime: want})
	j.ID = 0
	j.RecurrenceID = rid
	j.RecurrenceRule, j.ExDates, j.RDates = "", "", ""
	return j, true
}

func (s *Service) expandRecurringJournalRows(ctx context.Context, rows []storage.Journal, from, to time.Time) ([]journal.Journal, error) {
	k := recurringKind[storage.Journal, journal.Journal, ExpandedJournal]{
		fromRow:  journal.FromStorage,
		expand:   ExpandJournal,
		instTime: func(i ExpandedJournal) time.Time { return i.InstanceTime },
		applyInstance: func(i ExpandedJournal) journal.Journal {
			jj := JournalAtInstance(i)
			if !i.lone {
				jj.RecurrenceTime = i.InstanceTime
			}
			return jj
		},
		uid:            func(r storage.Journal) string { return seriesKey(r.CalendarID, r.Uid) },
		dateOnly:       func(r storage.Journal) bool { return timeutil.IsDateOnly(storage.NullableToString(r.StartDate)) },
		status:         func(r storage.Journal) string { return r.Status },
		recurrenceID:   func(r storage.Journal) string { return r.RecurrenceID },
		overridesByUID: s.journalOverridesByUID,
		newOccChecker:  newJournalOccChecker,
		emitOverride: func(o storage.Journal, from, to time.Time) (journal.Journal, bool) {
			oj := journal.FromStorage(o)
			oj.RecurrenceTime = recurrenceTime(o.RecurrenceID)
			anchor := oj.ParseStartDate()
			if anchor.IsZero() {
				// No datable anchor: fall back to the replaced slot for the
				// window check. An unparseable recurrence_id leaves anchor zero,
				// which fails inWindow and is dropped (the orphan probe that
				// follows would drop it too).
				anchor, _ = timeutil.ParseRecurrenceID(o.RecurrenceID)
			}
			return oj, recurset.InWindow(anchor, from, to)
		},
	}
	return expandRecurringRowsBy(ctx, k, rows, from, to)
}

// ListFilteredJournals returns journals that match all supplied filters. When a
// date range is provided, recurring journals are expanded. Otherwise master
// entries are returned as-is. With only a lower bound, series expansion ends
// thirty days after it.
func (s *Service) ListFilteredJournals(ctx context.Context, p JournalListParams) ([]journal.Journal, error) {
	hasRange := !p.From.IsZero() || !p.To.IsZero()
	// A timed DTSTART is RFC 3339 UTC text, and a date-only DTSTART is
	// date text. The SQL bounds hold the rows of both forms. StartsIn
	// keeps the window.
	fromStr, toStr := timeutil.CoverDateBounds(p.From, p.To)

	rows, err := s.q.ListJournalsFiltered(ctx, storage.JournalFilterParams{
		CalendarID:     p.CalendarID,
		FilterStatus:   p.Status,
		HideCancelled:  p.HideCancelled,
		FromDate:       fromStr,
		ToDate:         toStr,
		IncludeDeleted: p.IncludeDeleted,
	})
	if err != nil {
		return nil, err
	}

	var result []journal.Journal
	for _, row := range rows {
		if j := journal.FromStorage(row); j.StartsIn(p.From, p.To) {
			result = append(result, j)
		}
	}

	recurringRows, err := s.q.ListRecurringJournalsFiltered(ctx, storage.JournalFilterParams{
		CalendarID:     p.CalendarID,
		FilterStatus:   p.Status,
		HideCancelled:  p.HideCancelled,
		IncludeDeleted: p.IncludeDeleted,
	})
	if err != nil {
		return nil, err
	}
	if hasRange {
		expandFrom, expandTo := expansionWindow(p.From, p.To)
		expanded, err := s.expandRecurringJournalRows(ctx, recurringRows, expandFrom, expandTo)
		if err != nil {
			return nil, err
		}
		result = append(result, expanded...)
	} else {
		for _, row := range recurringRows {
			result = append(result, journal.FromStorage(row))
		}
	}

	s.populateJournalCategories(ctx, result)
	sort.Slice(result, func(i, j int) bool {
		di := result[i].LocalStart()
		dj := result[j].LocalStart()
		if di.IsZero() {
			return false
		}
		if dj.IsZero() {
			return true
		}
		return di.Before(dj)
	})
	return result, nil
}
