package tui

import (
	"fmt"
	"os"
	"testing"
)

// TestMain points the state and the config directories at a scratch
// directory. A view toggle saves the UI state, so without this a test
// replaces the state.json of the person who runs it, and that file can
// change the result of a test.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "chroncal-tui-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	_ = os.Setenv("XDG_STATE_HOME", dir+"/state")
	_ = os.Setenv("XDG_CONFIG_HOME", dir+"/config")
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
