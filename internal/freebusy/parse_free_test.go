package freebusy

import (
	"strings"
	"testing"
	"time"
)

// TestParseCalendarKeepsFreeType checks that the parse keeps FBTYPE=FREE.
// The share export writes that type, so a free period must not read back
// as busy.
func TestParseCalendarKeepsFreeType(t *testing.T) {
	t.Parallel()
	ics := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//test//EN
BEGIN:VFREEBUSY
UID:fb-free
DTSTAMP:20260403T120000Z
DTSTART:20260410T000000Z
DTEND:20260411T000000Z
FREEBUSY;FBTYPE=FREE:20260410T090000Z/20260410T100000Z
FREEBUSY;FBTYPE=free:20260410T110000Z/PT30M
END:VFREEBUSY
END:VCALENDAR`
	results, err := ParseCalendar(strings.NewReader(ics))
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	if len(results) != 1 || len(results[0].Periods) != 2 {
		t.Fatalf("results = %+v, want two periods", results)
	}
	for i, p := range results[0].Periods {
		if p.Type != Free {
			t.Fatalf("period %d type = %q, want %q", i, p.Type, Free)
		}
	}
}

// TestParseComponentLevelFreeTypeIsFree checks the Radicale form: a
// component-level FBTYPE=FREE with DTSTART and DTEND gives a free period,
// not a busy period over the whole window.
func TestParseComponentLevelFreeTypeIsFree(t *testing.T) {
	t.Parallel()
	ics := `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//test//test//EN
BEGIN:VFREEBUSY
UID:fb-free-comp
DTSTAMP:20260403T120000Z
DTSTART:20260410T090000Z
DTEND:20260410T100000Z
FBTYPE:FREE
END:VFREEBUSY
END:VCALENDAR`
	results, err := ParseCalendar(strings.NewReader(ics))
	if err != nil {
		t.Fatalf("ParseCalendar: %v", err)
	}
	if len(results) != 1 || len(results[0].Periods) != 1 {
		t.Fatalf("results = %+v, want one period", results)
	}
	if got := results[0].Periods[0].Type; got != Free {
		t.Fatalf("period type = %q, want %q", got, Free)
	}
}

// TestNormalizePeriodsDropsFree checks that the merge never counts a free
// period as busy.
func TestNormalizePeriodsDropsFree(t *testing.T) {
	t.Parallel()
	at := func(h int) time.Time { return time.Date(2026, 4, 10, h, 0, 0, 0, time.UTC) }
	got := normalizePeriods([]Period{
		{Start: at(9), End: at(12), Type: Free},
		{Start: at(10), End: at(11), Type: Busy},
	})
	if len(got) != 1 {
		t.Fatalf("periods = %+v, want one busy period", got)
	}
	if got[0].Type != Busy || !got[0].Start.Equal(at(10)) || !got[0].End.Equal(at(11)) {
		t.Fatalf("period = %+v, want BUSY 10:00-11:00", got[0])
	}
}

// TestExportKeepsFreeType checks that a free period exports with
// FBTYPE=FREE, so a remote result with a free period does not export as
// busy.
func TestExportKeepsFreeType(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC)
	data, err := Export(Result{
		Start:   start,
		End:     start.Add(8 * time.Hour),
		Periods: []Period{{Start: start, End: start.Add(time.Hour), Type: Free}},
	}, "")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if !strings.Contains(string(data), "FBTYPE=FREE") {
		t.Fatalf("export lacks FBTYPE=FREE:\n%s", data)
	}
}
