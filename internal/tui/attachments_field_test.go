package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/model"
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
