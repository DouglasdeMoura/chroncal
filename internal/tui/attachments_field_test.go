package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/douglasdemoura/chroncal/internal/event"
	"github.com/douglasdemoura/chroncal/internal/model"
	"github.com/stretchr/testify/require"
)

func TestAttachmentsFieldValueRoundTrip(t *testing.T) {
	atts := []model.Attachment{
		{URI: "https://example.com/agenda.pdf"},
		{Filename: "notes.txt", FmtType: "text/plain"},
	}
	got := attachmentsFieldValue(atts)
	if got != "https://example.com/agenda.pdf, notes.txt" {
		t.Fatalf("attachmentsFieldValue = %q", got)
	}
}

func TestParseAttachmentsFieldURI(t *testing.T) {
	atts, _, err := parseAttachmentsField("https://example.com/a.pdf, https://example.com/b.pdf", nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(atts) != 2 || atts[0].URI != "https://example.com/a.pdf" {
		t.Fatalf("parsed = %+v", atts)
	}
}

func TestParseAttachmentsFieldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	atts, _, err := parseAttachmentsField(path, nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(atts) != 1 || atts[0].Filename != "notes.txt" || string(atts[0].Data) != "hello" {
		t.Fatalf("parsed file = %+v", atts)
	}
}

func TestParseAttachmentsFieldMimePrefix(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "doc")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	atts, _, err := parseAttachmentsField("application/pdf:"+path, nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(atts) != 1 || atts[0].FmtType != "application/pdf" {
		t.Fatalf("parsed = %+v", atts)
	}
}

// TestParseAttachmentsFieldKeepsStoredFile checks that an entry that names
// a stored inline file keeps that file. The form reads no file for it, so
// the edit works from any directory and the data stays.
func TestParseAttachmentsFieldKeepsStoredFile(t *testing.T) {
	stored := []model.Attachment{{Filename: "notes.txt", FmtType: "text/plain", Data: []byte("kept")}}
	atts, _, err := parseAttachmentsField("notes.txt, https://example.com/new.pdf", stored)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(atts) != 2 || string(atts[0].Data) != "kept" || atts[1].URI != "https://example.com/new.pdf" {
		t.Fatalf("parsed = %+v", atts)
	}
}

// TestParseAttachmentsFieldNamesBadEntry checks that the error names the
// entry that the form cannot read.
func TestParseAttachmentsFieldNamesBadEntry(t *testing.T) {
	_, bad, err := parseAttachmentsField("/no/such/file.pdf", nil)
	if err == nil || bad != "/no/such/file.pdf" {
		t.Fatalf("bad = %q, err = %v", bad, err)
	}
}

// TestParseAttachmentsFieldURISchemes checks that a value with any URI
// scheme is a URI, and that a comma inside a URI stays in that URI.
func TestParseAttachmentsFieldURISchemes(t *testing.T) {
	atts, _, err := parseAttachmentsField("cid:part1@example.com, mailto:a@b.c, https://x/a,b", nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := []string{"cid:part1@example.com", "mailto:a@b.c", "https://x/a,b"}
	if len(atts) != len(want) {
		t.Fatalf("parsed = %+v", atts)
	}
	for i, w := range want {
		if atts[i].URI != w {
			t.Errorf("entry %d = %q, want %q", i, atts[i].URI, w)
		}
	}
}

// TestSplitAttachmentEntries checks where a comma ends an entry.
func TestSplitAttachmentEntries(t *testing.T) {
	cases := map[string][]string{
		"https://a.com/x.pdf,https://b.com/y.pdf": {"https://a.com/x.pdf", "https://b.com/y.pdf"},
		"https://a.com,/tmp/notes.pdf":            {"https://a.com", "/tmp/notes.pdf"},
		"https://x/a,b":                           {"https://x/a,b"},
		"https://x/a,b, notes.txt":                {"https://x/a,b", "notes.txt"},
		"a.txt,b.txt":                             {"a.txt", "b.txt"},
	}
	for in, want := range cases {
		got := splitAttachmentEntries(in, nil)
		if len(got) != len(want) {
			t.Errorf("%q = %q, want %q", in, got, want)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%q = %q, want %q", in, got, want)
			}
		}
	}
}

// TestEventViewShowsAttachments checks that the event view lists the
// attachments of the event, with escape codes removed from the names.
func TestEventViewShowsAttachments(t *testing.T) {
	ev := event.Event{
		Title:     "Review",
		StartTime: time.Date(2026, 4, 10, 9, 0, 0, 0, time.UTC),
		EndTime:   time.Date(2026, 4, 10, 10, 0, 0, 0, time.UTC),
		Attachments: []model.Attachment{
			{URI: "https://example.com/agenda.pdf"},
			{Filename: "notes\x1b[2J.txt", FmtType: "text/plain"},
		},
	}
	m := NewEventViewDialogModel(ev, CalendarInfo{Name: "Work"}, Theme{}).SetSize(120, 40)
	out := m.View()
	if strings.Contains(out, "\x1b[2J") {
		t.Fatalf("view writes the escape code of a file name")
	}
	plain := stripANSI(out)
	for _, want := range []string{"Attachments", "https://example.com/agenda.pdf", "(text/plain)"} {
		if !strings.Contains(plain, want) {
			t.Errorf("view missing %q:\n%s", want, plain)
		}
	}
}

// TestParseAttachmentsFieldStoredLabels checks stored attachments whose
// label is unusual: a file name with a comma and an inline file with no
// name. A change of the field keeps both.
func TestParseAttachmentsFieldStoredLabels(t *testing.T) {
	stored := []model.Attachment{
		{Filename: "Q1, final.pdf", Data: []byte("q1")},
		{Data: []byte("blob")},
	}
	value := attachmentsFieldValue(stored)
	if value != "Q1, final.pdf, attachment-1" {
		t.Fatalf("field value = %q", value)
	}
	atts, bad, err := parseAttachmentsField(value+", https://x/y", stored)
	if err != nil {
		t.Fatalf("parse: %v (entry %q)", err, bad)
	}
	if len(atts) != 3 || string(atts[0].Data) != "q1" || string(atts[1].Data) != "blob" || atts[2].URI != "https://x/y" {
		t.Fatalf("parsed = %+v", atts)
	}
}

// TestParseAttachmentsFieldHomePath checks that "~/" names the home
// directory, because the TUI has no shell to expand it.
func TestParseAttachmentsFieldHomePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "agenda.pdf"), []byte("pdf"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	atts, bad, err := parseAttachmentsField("~/agenda.pdf", nil)
	if err != nil {
		t.Fatalf("parse: %v (entry %q)", err, bad)
	}
	if len(atts) != 1 || atts[0].Filename != "agenda.pdf" || string(atts[0].Data) != "pdf" {
		t.Fatalf("parsed = %+v", atts)
	}
}

// TestParseAttachmentsFieldPathWithColon checks that a path with a colon
// is a path, not a media type and a file name.
func TestParseAttachmentsFieldPathWithColon(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes:v2.pdf")
	if err := os.WriteFile(path, []byte("v2"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	atts, bad, err := parseAttachmentsField(path, nil)
	if err != nil {
		t.Fatalf("parse: %v (entry %q)", err, bad)
	}
	if len(atts) != 1 || atts[0].Filename != "notes:v2.pdf" || string(atts[0].Data) != "v2" {
		t.Fatalf("parsed = %+v", atts)
	}
}

// TestParseAttachmentsFieldRefusesNonFiles checks that a directory and a
// file larger than the limit are refused with their reason.
func TestParseAttachmentsFieldRefusesNonFiles(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := parseAttachmentsField(dir, nil); !errors.Is(err, errAttachmentNotFile) {
		t.Fatalf("directory: err = %v, want errAttachmentNotFile", err)
	}
	big := filepath.Join(dir, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := f.Truncate(maxAttachmentBytes + 1); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	f.Close()
	_, bad, err := parseAttachmentsField(big, nil)
	if !errors.Is(err, errAttachmentTooLarge) {
		t.Fatalf("big file: err = %v, want errAttachmentTooLarge", err)
	}
	if got := attachmentErrorText(bad, err); got != big+" is larger than 1 MB; attach a link to it instead" {
		t.Fatalf("message = %q", got)
	}
}

// TestAttachmentsTotalCap checks that the field refuses new inline files
// over the total cap, and keeps stored files that already pass it.
func TestAttachmentsTotalCap(t *testing.T) {
	dir := t.TempDir()
	paths := make([]string, 0, 5)
	for i := range 5 {
		p := filepath.Join(dir, fmt.Sprintf("f%d.bin", i))
		if err := os.WriteFile(p, make([]byte, model.MaxInlineAttachmentBytes), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	if _, _, err := parseAttachmentsField(strings.Join(paths, ", "), nil); !errors.Is(err, errAttachmentsTotal) {
		t.Fatalf("err = %v, want errAttachmentsTotal", err)
	}
	stored := make([]model.Attachment, 0, 5)
	for i := range 5 {
		stored = append(stored, model.Attachment{Filename: fmt.Sprintf("s%d.bin", i), Data: make([]byte, model.MaxInlineAttachmentBytes)})
	}
	value := attachmentsFieldValue(stored) + ", https://x/y"
	if atts, _, err := parseAttachmentsField(value, stored); err != nil || len(atts) != 6 {
		t.Fatalf("stored files plus a link = %d, %v; want 6, nil", len(atts), err)
	}
}

// TestAttachmentLabelWithTab checks that a stored file name with a tab
// still matches the field, which shows the tab as a space.
func TestAttachmentLabelWithTab(t *testing.T) {
	stored := []model.Attachment{{Filename: "a\tb.pdf", Data: []byte("x")}}
	ti := fieldText(attachmentsFieldValue(stored))
	atts, bad, err := parseAttachmentsField(ti+", https://x/new", stored)
	if err != nil || len(atts) != 2 || atts[0].Filename != "a\tb.pdf" {
		t.Fatalf("atts = %+v, bad %q, err %v", atts, bad, err)
	}
}

// TestKeepStoredMeetingNote checks that an untouched value with a newline
// saves byte for byte, and an edit saves the field value.
func TestKeepStoredMeetingNote(t *testing.T) {
	stored := "line one\nline two"
	if got := keepStored(fieldText(stored), stored); got != stored {
		t.Fatalf("untouched = %q, want %q", got, stored)
	}
	if got := keepStored("https://n.so/new", stored); got != "https://n.so/new" {
		t.Fatalf("edited = %q", got)
	}
}

// TestOccurrenceEditKeepsSeriesFilesOnTheSeries checks the form of one
// occurrence. The field lists every attachment. A new override takes the
// links and no copy of the inline files of the series, a note says so,
// and an "All events" edit can remove a file of the series.
func TestOccurrenceEditKeepsSeriesFilesOnTheSeries(t *testing.T) {
	m, a := newDBBackedModel(t)
	ctx := context.Background()
	start := time.Date(2026, 4, 1, 14, 0, 0, 0, time.UTC)
	master, err := a.Events.Create(ctx, event.CreateParams{CalendarID: 1, Title: "Series", StartTime: start, EndTime: start.Add(time.Hour),
		RecurrenceRule: "FREQ=DAILY;COUNT=9", Attachments: []model.Attachment{
			{URI: "https://x/a.pdf"}, {Filename: "b.bin", Data: []byte("data")},
		}})
	require.NoError(t, err)
	stored, err := a.Events.ListAttachments(ctx, master.ID)
	require.NoError(t, err)
	ev := master
	ev.Attachments = stored
	cals := map[int64]CalendarInfo{1: {Name: "Work"}}

	names := func(id int64) []string {
		atts, err := a.Events.ListAttachments(ctx, id)
		require.NoError(t, err)
		out := make([]string, 0, len(atts))
		for _, att := range atts {
			out = append(out, att.URI+att.Filename)
		}
		return out
	}
	saveAt := func(inst time.Time, field string) EventFormSaveMsg {
		form, _ := NewEventFormModelForEditInstance(ev, inst, cals, NewTheme(true))
		require.Equal(t, "https://x/a.pdf, b.bin", form.attachmentsField.Value())
		atts, _, err := parseAttachmentsField(field, form.attachmentsStored)
		require.NoError(t, err)
		return EventFormSaveMsg{CalendarID: 1, Title: "Series", StartTime: inst, EndTime: inst.Add(time.Hour),
			InstanceTime: inst, Attachments: atts, AttachmentsChanged: field != form.attachmentsInitial, SeriesFiles: form.seriesFiles}
	}

	// The scope prompt says that "This event" takes no file, and only
	// when the list holds a file of the series.
	const note = "keeps links, not the attached files"
	m.form, _ = NewEventFormModelForEditInstance(ev, start.AddDate(0, 0, 3), cals, NewTheme(true))
	m.width, m.height = 80, 24
	for field, want := range map[string]bool{"https://x/a.pdf, b.bin": true, "https://x/a.pdf": false} {
		updated, _ := m.Update(saveAt(start.AddDate(0, 0, 3), field))
		pm := updated.(Model)
		require.True(t, pm.choiceOpen)
		view := strings.Join(strings.Fields(strings.ReplaceAll(stripANSI(pm.choiceDialog.View()), "│", " ")), " ")
		require.Equal(t, want, strings.Contains(view, note), "field %q: %s", field, view)
	}

	// This event, untouched: the override takes the link only.
	inst := start.AddDate(0, 0, 1)
	require.NoError(t, m.dispatchEditScope(master.ID, 0, saveAt(inst, "https://x/a.pdf, b.bin")).(eventUpdatedMsg).err)
	ov, err := a.Events.GetByUIDAndRecurrenceID(ctx, master.UID, inst.Format(time.RFC3339))
	require.NoError(t, err)
	require.Equal(t, []string{"https://x/a.pdf"}, names(ov.ID))

	// All events, with the file removed: the master drops it.
	inst = start.AddDate(0, 0, 2)
	require.NoError(t, m.dispatchEditScope(master.ID, 2, saveAt(inst, "https://x/a.pdf")).(eventUpdatedMsg).err)
	require.Equal(t, []string{"https://x/a.pdf"}, names(master.ID))
}

// TestAttachmentsTotalCountsOnlyNewFiles checks the total cap. A field
// that reads a new file meets the cap with every file of the list. A
// removal or a link passes, also over the cap.
func TestAttachmentsTotalCountsOnlyNewFiles(t *testing.T) {
	stored := []model.Attachment{{Filename: "big.bin", Data: make([]byte, 7<<19)}}
	path := filepath.Join(t.TempDir(), "new.bin")
	require.NoError(t, os.WriteFile(path, make([]byte, model.MaxInlineAttachmentBytes), 0o600))
	_, _, err := parseAttachmentsField("big.bin, "+path, stored)
	require.ErrorIs(t, err, errAttachmentsTotal)
	_, _, err = parseAttachmentsField(path, stored)
	require.NoError(t, err, "the file of the series left the list")

	over := make([]model.Attachment, 0, 5)
	for i := range 5 {
		over = append(over, model.Attachment{Filename: fmt.Sprintf("s%d.bin", i), Data: make([]byte, model.MaxInlineAttachmentBytes)})
	}
	_, _, err = parseAttachmentsField("s0.bin, s1.bin, s2.bin, s3.bin", over)
	require.NoError(t, err, "a removal from a list over the cap")

	small := filepath.Join(t.TempDir(), "small.bin")
	require.NoError(t, os.WriteFile(small, make([]byte, 1024), 0o600))
	_, _, err = parseAttachmentsField("s0.bin, s1.bin, s2.bin, s3.bin, "+small, over)
	require.NoError(t, err, "a swap for a smaller file")
}

// TestOccurrenceAttachmentsKeepsANewEqualFile checks that a new override
// keeps a file that the user adds, also when a file of the series has the
// same name and content.
func TestOccurrenceAttachmentsKeepsANewEqualFile(t *testing.T) {
	series := model.Attachment{ID: 7, Filename: "a.bin", Data: []byte("x")}
	added := model.Attachment{Filename: "a.bin", Data: []byte("x")}
	msg := EventFormSaveMsg{Attachments: []model.Attachment{series, added}, SeriesFiles: []model.Attachment{series}}
	require.Equal(t, []model.Attachment{added}, *msg.occurrenceAttachments())
}
