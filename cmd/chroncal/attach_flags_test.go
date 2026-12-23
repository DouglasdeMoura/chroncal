package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/douglasdemoura/chroncal/internal/model"
)

// TestParseAttachFlagsLimits checks that --attach refuses a file over the
// import limit and a path that is not a regular file, before any read.
func TestParseAttachFlagsLimits(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.txt")
	big := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(small, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(big, make([]byte, model.MaxInlineAttachmentBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if atts, err := parseAttachFlags([]string{small}); err != nil || len(atts) != 1 || string(atts[0].Data) != "hi" {
		t.Fatalf("small file = %+v, %v", atts, err)
	}
	if _, err := parseAttachFlags([]string{big}); err == nil || !strings.Contains(err.Error(), "larger than 1 MB") {
		t.Fatalf("big file err = %v, want the size refusal", err)
	}
	if _, err := parseAttachFlags([]string{dir}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory err = %v, want the kind refusal", err)
	}
}
