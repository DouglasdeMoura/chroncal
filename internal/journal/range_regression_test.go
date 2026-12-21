package journal

import (
	"context"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/testutil"
)

// TestListByDateRangeUsesLocalDay checks that a range of one local day
// holds the timed journals of that day and the date-only journal of its date, in
// every zone. A timed DTSTART is RFC 3339 UTC text. A compare with the local
// date text put the journal on the wrong day near UTC midnight.
func TestListByDateRangeUsesLocalDay(t *testing.T) {
	testutil.ForEachLocalZone(t, func(t *testing.T) {
		db, q := testutil.NewTestDB(t)
		svc := NewService(db, q)
		ctx := context.Background()

		at := func(d, h, m int) string {
			return time.Date(2026, 4, d, h, m, 0, 0, time.Local).UTC().Format(time.RFC3339)
		}
		dues := map[string]string{
			"early":    at(22, 0, 30),
			"late":     at(22, 23, 30),
			"date":     "2026-04-22",
			"before":   at(21, 23, 30),
			"after":    at(23, 0, 30),
			"dateNext": "2026-04-23",
		}
		for summary, due := range dues {
			if _, err := svc.Create(ctx, CreateParams{CalendarID: 1, Summary: summary, StartDate: due}); err != nil {
				t.Fatalf("create %s: %v", summary, err)
			}
		}

		from := time.Date(2026, 4, 22, 0, 0, 0, 0, time.Local)
		got, err := svc.ListByDateRange(ctx, from, from.AddDate(0, 0, 1))
		if err != nil {
			t.Fatalf("ListByDateRange: %v", err)
		}
		want := map[string]bool{"early": true, "late": true, "date": true}
		if len(got) != len(want) {
			t.Fatalf("ListByDateRange = %d journals, want %d", len(got), len(want))
		}
		for _, td := range got {
			if !want[td.Summary] {
				t.Fatalf("ListByDateRange holds %q (start %s)", td.Summary, td.StartDate)
			}
		}
	})
}

// TestListByDateRangeZeroToStaysOpen checks that a zero upper bound
// gives no upper bound. The date text of the zero time is "0001-01-01".
func TestListByDateRangeZeroToStaysOpen(t *testing.T) {
	db, q := testutil.NewTestDB(t)
	svc := NewService(db, q)
	ctx := context.Background()
	for _, due := range []string{"2026-06-15", "2026-06-15T10:00:00Z"} {
		if _, err := svc.Create(ctx, CreateParams{CalendarID: 1, Summary: "Later", StartDate: due}); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	got, err := svc.ListByDateRange(ctx, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Time{})
	if err != nil {
		t.Fatalf("ListByDateRange: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListByDateRange = %d, want 2", len(got))
	}
}
