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
	atts, err := parseAttachmentsField("https://example.com/a.pdf, https://example.com/b.pdf")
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
	atts, err := parseAttachmentsField(path)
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
	atts, err := parseAttachmentsField("application/pdf:" + path)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(atts) != 1 || atts[0].FmtType != "application/pdf" {
		t.Fatalf("parsed = %+v", atts)
	}
}
