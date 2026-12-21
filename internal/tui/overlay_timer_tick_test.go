package tui

import (
	"testing"
	"time"
)

func TestPassFormHostPassesToastTick(t *testing.T) {
	if !passFormHost(toastTickMsg{}) {
		t.Fatal("passFormHost(toastTickMsg) = false, want true")
	}
	if !passFormHost(syncStatusExpiredMsg{}) {
		t.Fatal("passFormHost(syncStatusExpiredMsg) = false, want true")
	}
}

// TestTimerTicksReachHostUnderOverlays checks that the toast timer and the
// status-line timer reach the host Model under each overlay with a host
// filter. An overlay that keeps a tick leaves the toast or the status line
// on the screen until the next toast or status replaces it.
func TestTimerTicksReachHostUnderOverlays(t *testing.T) {
	overlays := []struct {
		name  string
		setup func(*Model)
	}{
		{"paletteOpen", func(m *Model) { m.paletteOpen = true }},
		{"formOpen", func(m *Model) {
			m.form, _ = NewEventFormModel(time.Date(2026, 4, 22, 0, 0, 0, 0, time.UTC), testEventFormCalendars(), Theme{})
			m.formOpen = true
		}},
		{"calendarManagerOpen", func(m *Model) { m.calendarManagerOpen = true }},
		{"accountCredentialsOpen", func(m *Model) { m.accountCredentialsOpen = true }},
		{"accountOAuthConfigOpen", func(m *Model) { m.accountOAuthConfigOpen = true }},
		{"accountRenameOpen", func(m *Model) { m.accountRenameOpen = true }},
	}
	for _, ov := range overlays {
		t.Run(ov.name, func(t *testing.T) {
			m := Model{syncStatus: "Synced 3 calendars", statusToken: 7}
			m.toast.state = ToastDeletedUnsynced
			m.toast.title = "Standup"
			m.toast.token = 4
			ov.setup(&m)

			next, _ := m.Update(toastTickMsg{token: 4})
			m = next.(Model)
			if m.toast.IsVisible() {
				t.Errorf("toast still visible after its dismiss tick under %s", ov.name)
			}

			next, _ = m.Update(syncStatusExpiredMsg{token: 7})
			m = next.(Model)
			if m.syncStatus != "" {
				t.Errorf("syncStatus = %q after its expiry tick under %s, want empty", m.syncStatus, ov.name)
			}
		})
	}
}
