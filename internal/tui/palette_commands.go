package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// Palette action messages. The palette emits these via a selected command's
// Action func; the app-level Update handles them like any other tea.Msg.

// SwitchViewMsg requests a view-mode change.
type SwitchViewMsg struct{ Mode viewMode }

// GoToTodayMsg jumps the active view's cursor to today.
type GoToTodayMsg struct{}

// GoToDateMsg jumps the active view's cursor to a date.
// Date is the parsed goto target at local midnight.
type GoToDateMsg struct{ Date time.Time }

// NextEventMsg jumps the active view's cursor to the next event start.
type NextEventMsg struct{}

// PrevEventMsg jumps the active view's cursor to the prev event start.
type PrevEventMsg struct{}

// ToggleSidebarMsg toggles the sidebar panel.
type ToggleSidebarMsg struct{}

// ToggleWeekNumbersMsg toggles the ISO week-number gutter in month/week/year views.
type ToggleWeekNumbersMsg struct{}

// ToggleHourLinesMsg turns the hour lines of the week and the day views
// off or on.
type ToggleHourLinesMsg struct{}

// ToggleWeekendsMsg toggles Saturday and Sunday in the week view.
type ToggleWeekendsMsg struct{}

// ToggleDeclinedMsg toggles instances the owner declined in every view.
type ToggleDeclinedMsg struct{}

// ToggleWeekStartMsg switches the first day of the week between Sunday and Monday.
type ToggleWeekStartMsg struct{}

// buildPaletteCommands returns the default commands exposed through the
// palette, with bindings to the current app state (cursor, etc.).
func buildPaletteCommands(m Model) []PaletteCommand {
	cursor, _ := m.viewCursorAndToday()
	commands := make([]PaletteCommand, 0, 21)
	commands = append(commands,
		PaletteCommand{
			ID:       "nav.today",
			Title:    "Go to Today",
			Category: "Navigation",
			Shortcut: "t",
			Action:   func() tea.Msg { return GoToTodayMsg{} },
		},
		PaletteCommand{
			ID:       "nav.goto",
			Title:    "Go to Date (type goto YYYY-MM-DD)",
			Category: "Navigation",
			Action:   func() tea.Msg { return nil },
			NeedsArg: true,
		},
		PaletteCommand{
			ID:       "nav.next",
			Title:    "Next Event",
			Category: "Navigation",
			Action:   func() tea.Msg { return NextEventMsg{} },
		},
		PaletteCommand{
			ID:       "nav.prev",
			Title:    "Previous Event",
			Category: "Navigation",
			Action:   func() tea.Msg { return PrevEventMsg{} },
		},
		PaletteCommand{
			ID:       "share.availability",
			Title:    "Share Availability",
			Category: "Share",
			Action:   func() tea.Msg { return ShareAvailabilityMsg{} },
		},
		PaletteCommand{
			ID:       "event.new",
			Title:    "Create Event",
			Category: "Event",
			Shortcut: keyLabel(m.keys.Create),
			Action:   func() tea.Msg { return EventCreateMsg{Day: cursor} },
		},
		PaletteCommand{
			ID:       "view.month",
			Title:    "Month View",
			Category: "View",
			Shortcut: keyLabel(m.keys.MonthView),
			Action:   func() tea.Msg { return SwitchViewMsg{Mode: viewMonth} },
		},
		PaletteCommand{
			ID:       "view.week",
			Title:    "Week View",
			Category: "View",
			Shortcut: keyLabel(m.keys.WeekView),
			Action:   func() tea.Msg { return SwitchViewMsg{Mode: viewWeek} },
		},
		PaletteCommand{
			ID:       "view.day",
			Title:    "Day View",
			Category: "View",
			Shortcut: keyLabel(m.keys.DayView),
			Action:   func() tea.Msg { return SwitchViewMsg{Mode: viewDay} },
		},
		PaletteCommand{
			ID:       "view.agenda",
			Title:    "Agenda View",
			Category: "View",
			Shortcut: keyLabel(m.keys.AgendaView),
			Action:   func() tea.Msg { return SwitchViewMsg{Mode: viewAgenda} },
		},
		PaletteCommand{
			ID:       "view.year",
			Title:    "Year View",
			Category: "View",
			Shortcut: keyLabel(m.keys.YearView),
			Action:   func() tea.Msg { return SwitchViewMsg{Mode: viewYear} },
		},
		PaletteCommand{
			ID:       "calendar.manage",
			Title:    "Calendars",
			Category: "Calendar",
			Shortcut: keyLabel(m.keys.CalendarList),
			Action:   func() tea.Msg { return CalendarManagerRequestedMsg{Target: CalendarManagerTargetRoot} },
		},
		PaletteCommand{
			ID:       "calendar.create",
			Title:    "New Calendar…",
			Category: "Calendar",
			Action:   func() tea.Msg { return CalendarManagerRequestedMsg{Target: CalendarManagerTargetLocalCreate} },
		},
		PaletteCommand{
			ID:       "calendar.add_account",
			Title:    "Add Account…",
			Category: "Calendar",
			Action:   func() tea.Msg { return CalendarManagerRequestedMsg{Target: CalendarManagerTargetAccountConnect} },
		},
		PaletteCommand{
			ID:       "calendar.sync",
			Title:    "Sync All Calendars",
			Category: "Calendar",
			Shortcut: keyLabel(m.keys.Sync),
			Action:   func() tea.Msg { return SyncAllRequestedMsg{} },
		},
		PaletteCommand{
			ID:       "ui.sidebar",
			Title:    "Toggle Sidebar",
			Category: "View",
			Shortcut: keyLabel(m.keys.Sidebar),
			Action:   func() tea.Msg { return ToggleSidebarMsg{} },
		},
		PaletteCommand{
			ID:       "ui.week_numbers",
			Title:    "Toggle Week Numbers",
			Category: "View",
			Shortcut: keyLabel(m.keys.WeekNumbers),
			Action:   func() tea.Msg { return ToggleWeekNumbersMsg{} },
		},
		PaletteCommand{
			ID:       "ui.hour_lines",
			Title:    hourLinesPaletteTitle(m.hideHourLines),
			Category: "View",
			Shortcut: keyLabel(m.keys.HourLines),
			Action:   func() tea.Msg { return ToggleHourLinesMsg{} },
		},
		PaletteCommand{
			ID:       "ui.weekends",
			Title:    "Toggle Weekends",
			Category: "View",
			Action:   func() tea.Msg { return ToggleWeekendsMsg{} },
		},
		PaletteCommand{
			ID:       "ui.declined_events",
			Title:    "Toggle Declined Events",
			Category: "View",
			Action:   func() tea.Msg { return ToggleDeclinedMsg{} },
		},
		PaletteCommand{
			ID:       "ui.week_start",
			Title:    weekStartPaletteTitle(m.weekStart),
			Category: "View",
			Shortcut: keyLabel(m.keys.WeekStart),
			Action:   func() tea.Msg { return ToggleWeekStartMsg{} },
		},
		PaletteCommand{
			ID:       "trash.view",
			Title:    "Recently Deleted",
			Category: "View",
			Shortcut: keyLabel(m.keys.TrashView),
			Action:   func() tea.Msg { return TrashViewRequestedMsg{} },
		},
		PaletteCommand{
			ID:       "ui.help",
			Title:    "Help",
			Category: "View",
			Shortcut: keyLabel(m.keys.Help),
			Action:   func() tea.Msg { return HelpDialogRequestedMsg{} },
		},
		PaletteCommand{
			ID:       "app.quit",
			Title:    "Quit",
			Category: "App",
			Shortcut: keyLabel(m.keys.Quit),
			Action:   func() tea.Msg { return tea.QuitMsg{} },
		},
	)
	return commands
}

func weekStartPaletteTitle(weekStart time.Weekday) string {
	if weekStart == time.Monday {
		return "Start Week on Sunday"
	}
	return "Start Week on Monday"
}

// hourLinesPaletteTitle names the change that the hour-lines command makes
// from the current state.
func hourLinesPaletteTitle(hidden bool) string {
	if hidden {
		return "Show Hour Lines"
	}
	return "Hide Hour Lines"
}
