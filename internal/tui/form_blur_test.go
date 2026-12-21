package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// A blurred form holds no focus. Each key, each other message, and Init must
// not index the items with that state.
func TestForm_BlurredFormTakesInputWithoutPanic(t *testing.T) {
	msgs := map[string]tea.Msg{
		"enter":     keyPressMsg("enter"),
		"tab":       keyPressMsg("tab"),
		"shift+tab": keyPressMsg("shift+tab"),
		"left":      keyPressMsg("left"),
		"letter":    keyPressMsg("a"),
		"paste":     tea.PasteMsg{Content: "x"},
	}
	for name, msg := range msgs {
		t.Run(name, func(t *testing.T) {
			f := newTestForm(FormItem{Label: "Title", Field: NewTextField("x")}).Blur()
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("Update on a blurred form panicked: %v", r)
				}
			}()
			_ = f.Init()
			_ = f.FocusedLine()
			_ = updateForm(f, msg)
		})
	}
}

// The doc of Blur says that the next focus cycle enters at the first
// focusable item.
func TestForm_TabAfterBlurFocusesTheFirstField(t *testing.T) {
	f := newTestForm(
		FormItem{Label: "Name", Field: NewTextField("name")},
		FormItem{Label: "URL", Field: NewTextField("url")},
	).Blur()

	f = updateForm(f, keyPressMsg("tab"))
	if got := f.Focused(); got != 0 {
		t.Errorf("focus after tab = %d, want 0", got)
	}
}

// Shift+Tab and Up after Blur enter at the last slot, the Cancel button, and
// not at the slot before it.
func TestForm_ShiftTabAfterBlurFocusesCancel(t *testing.T) {
	for _, k := range []string{"shift+tab", "up"} {
		t.Run(k, func(t *testing.T) {
			f := newTestForm(FormItem{Label: "Name", Field: NewTextField("name")}).Blur()
			f = updateForm(f, keyPressMsg(k))
			if got, want := f.Focused(), f.cancelIndex(); got != want {
				t.Errorf("focus after %s = %d, want the cancel button at %d", k, got, want)
			}
		})
	}
}
