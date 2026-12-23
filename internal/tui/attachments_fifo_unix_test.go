//go:build unix

package tui

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestReadAttachmentFileRefusesFIFO checks that a named pipe is refused
// before the open. An open of a pipe with no writer blocks the TUI.
func TestReadAttachmentFileRefusesFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readAttachmentFile(path)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errAttachmentNotFile) {
			t.Fatalf("err = %v, want errAttachmentNotFile", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readAttachmentFile blocks on a named pipe")
	}
}
