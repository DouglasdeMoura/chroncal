package storage

import (
	"context"
	"strings"
	"unicode"
)

// hasFTSToken reports whether w contains at least one character the FTS5
// unicode61 tokenizer treats as part of a token (a letter or a digit).
// Tokens made up solely of separators/punctuation produce no tokens once
// indexed. Quotes around them then yield an empty MATCH phrase.
func hasFTSToken(w string) bool {
	for _, r := range w {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return true
		}
	}
	return false
}

// FTSQuery converts a user search string into safe FTS5 query syntax.
// Each word gets quotes and a * suffix for prefix match. That approximates
// the old LIKE '%word%' behaviour at token boundaries.
//
// Words that carry no FTS-significant characters (e.g. "-" or "!") are
// skipped. Quotes around them would emit an empty phrase ("-"*). FTS5 then
// matches against nothing or rejects as a syntax error. When every word is
// dropped the result is "". The caller can then bypass FTS entirely.
func FTSQuery(input string) string {
	words := strings.Fields(input)
	parts := make([]string, 0, len(words))
	for _, w := range words {
		if !hasFTSToken(w) {
			continue
		}
		w = strings.ReplaceAll(w, "\"", "\"\"")
		parts = append(parts, "\""+w+"\""+"*")
	}
	return strings.Join(parts, " ")
}

func (q *Queries) SearchEventsFTS(ctx context.Context, query string, calendarID int64, fromTime, toTime, filterStatus string) ([]Event, error) {
	var w whereBuilder
	w.addSoftDeleteFilter(false, false)
	w.add("id IN (SELECT rowid FROM events_fts WHERE events_fts MATCH ?)", query)
	if calendarID != 0 {
		w.add("calendar_id = ?", calendarID)
	}
	if fromTime != "" {
		w.add("end_time >= ?", fromTime)
	}
	if toTime != "" {
		w.add("start_time < ?", toTime)
	}
	if filterStatus != "" {
		w.add("status = ?", filterStatus)
	}
	where, args := w.build()
	return q.queryEvents(ctx, where, args, "start_time ASC")
}

func (q *Queries) SearchTodosFTS(ctx context.Context, query string, calendarID int64, filterStatus string, completedFilter CompletedFilter) ([]Todo, error) {
	var w whereBuilder
	w.addSoftDeleteFilter(false, false)
	w.add("id IN (SELECT rowid FROM todos_fts WHERE todos_fts MATCH ?)", query)
	if calendarID != 0 {
		w.add("calendar_id = ?", calendarID)
	}
	if filterStatus != "" {
		w.add("status = ?", filterStatus)
	}
	switch completedFilter {
	case CompletedOnly:
		w.add("completed_at IS NOT NULL")
	case OpenOnly:
		w.add("completed_at IS NULL")
	}
	where, args := w.build()
	return q.queryTodos(ctx, where, args, "due_date ASC, summary ASC")
}

func (q *Queries) SearchJournalsFTS(ctx context.Context, query string, calendarID int64, filterStatus string) ([]Journal, error) {
	var w whereBuilder
	w.addSoftDeleteFilter(false, false)
	w.add("id IN (SELECT rowid FROM journals_fts WHERE journals_fts MATCH ?)", query)
	if calendarID != 0 {
		w.add("calendar_id = ?", calendarID)
	}
	if filterStatus != "" {
		w.add("status = ?", filterStatus)
	}
	where, args := w.build()
	return q.queryJournals(ctx, where, args, "start_date ASC, summary ASC")
}
