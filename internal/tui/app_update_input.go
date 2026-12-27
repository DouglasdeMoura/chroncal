package tui

import (
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

func (m Model) handleMouseWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	if !m.dialogOpen && !m.choiceOpen && !m.confirmOpen && !m.oauthFlowOpen {
		switch m.viewMode {
		case viewWeek:
			switch msg.Button {
			case tea.MouseWheelUp:
				m.week.scrollOffset -= m.week.linesPerHour
				if m.week.scrollOffset < 0 {
					m.week.scrollOffset = 0
				}
			case tea.MouseWheelDown:
				m.week.scrollOffset += m.week.linesPerHour
				if ms := m.week.maxScroll(); m.week.scrollOffset > ms {
					m.week.scrollOffset = ms
				}
			default:
				// A horizontal wheel does not scroll this view.
			}
		case viewDay:
			switch msg.Button {
			case tea.MouseWheelUp:
				m.day.scrollOffset -= m.day.linesPerHour
				if m.day.scrollOffset < 0 {
					m.day.scrollOffset = 0
				}
			case tea.MouseWheelDown:
				m.day.scrollOffset += m.day.linesPerHour
				if ms := m.day.maxScroll(); m.day.scrollOffset > ms {
					m.day.scrollOffset = ms
				}
			default:
				// A horizontal wheel does not scroll this view.
			}
		case viewAgenda:
			var cmd tea.Cmd
			switch msg.Button {
			case tea.MouseWheelUp:
				cmd = m.agenda.ScrollBy(-agendaWheelStep)
			case tea.MouseWheelDown:
				cmd = m.agenda.ScrollBy(agendaWheelStep)
			default:
				// A horizontal wheel does not scroll this view.
			}
			return m, cmd
		case viewYear:
			switch msg.Button {
			case tea.MouseWheelUp:
				m.year = m.year.ScrollPage(-1)
			case tea.MouseWheelDown:
				m.year = m.year.ScrollPage(1)
			default:
				// A horizontal wheel does not scroll this view.
			}
		default:
			// viewMonth: no wheel scrolling
		}
	}
	return m, nil
}

func (m Model) handleMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if msg.Button != tea.MouseLeft {
		return m, nil
	}
	// Footer label hit-test: clicking the context label (MONTH/WEEK/DAY/
	// AGENDA/YEAR) cycles through views. The sweep in View() populates the
	// tracker with the footer label's zone whenever no overlay is open.
	if target := MouseResolve(msg.X, msg.Y); target == "footer:label" {
		return m.cycleView()
	}
	// Sidebar hit-test. The sidebar content starts at (padding, padding)
	// inside the outer screen, with a 1-col right border. If the click
	// lands inside that x-range we dispatch to the sidebar in its local
	// coordinates instead of the main calendar.
	if m.showSidebar {
		padding := 1
		if msg.X >= padding && msg.X < sidebarWidth-padding {
			localX := msg.X - padding
			localY := msg.Y - padding
			// Moving focus to the sidebar mirrors keyboard navigation;
			// otherwise the chevrons would click but not visibly focus.
			if m.focus != focusSidebar {
				m.focus = focusSidebar
				m.sidebar = m.sidebar.Focus()
			}
			var cmd tea.Cmd
			m.sidebar, cmd = m.sidebar.HandleClick(localX, localY)
			return m, cmd
		}
	}
	// Click landed outside the sidebar. Pull focus back to the main
	// view. Later keystrokes then target the calendar, not the
	// sidebar that was last clicked.
	if m.focus == focusSidebar {
		m.sidebar = m.sidebar.Blur()
		m.focus = focusCalendar
	}
	ox, oy := m.calendarOffset()
	switch m.viewMode {
	case viewDay:
		day, ok := m.day.DayAtPosition(msg.X-ox, msg.Y-oy)
		if !ok {
			return m, nil
		}
		m.clickedEventID = m.day.EventAtPosition(msg.X-ox, msg.Y-oy)
		var cmd tea.Cmd
		m.day, cmd = m.day.selectDay(day)
		return m, cmd
	case viewWeek:
		day, ok := m.week.DayAtPosition(msg.X-ox, msg.Y-oy)
		if !ok {
			return m, nil
		}
		m.clickedEventID = m.week.EventAtPosition(msg.X-ox, msg.Y-oy)
		var cmd tea.Cmd
		m.week, cmd = m.week.selectDay(day)
		return m, cmd
	case viewAgenda:
		var cmd tea.Cmd
		m.agenda, cmd = m.agenda.HandleClick(msg.X-ox, msg.Y-oy)
		return m, cmd
	case viewYear:
		var cmd tea.Cmd
		m.year, cmd = m.year.HandleClick(msg.X-ox, msg.Y-oy, time.Now())
		return m, cmd
	default:
		day, ok := m.calendar.DayAtPosition(msg.X-ox, msg.Y-oy)
		if !ok {
			return m, nil
		}
		m.clickedEventID = m.calendar.EventAtPosition(msg.X-ox, msg.Y-oy)
		var cmd tea.Cmd
		m.calendar, cmd = m.calendar.selectDay(day)
		return m, cmd
	}
}

func (m Model) handleKeyPress(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Palette):
		return m.openPalette()
	case key.Matches(msg, m.keys.MonthView):
		return m.switchToView(viewMonth)
	case key.Matches(msg, m.keys.WeekView):
		return m.switchToView(viewWeek)
	case key.Matches(msg, m.keys.DayView):
		return m.switchToView(viewDay)
	case key.Matches(msg, m.keys.AgendaView):
		return m.switchToView(viewAgenda)
	case key.Matches(msg, m.keys.YearView):
		return m.switchToView(viewYear)
	case key.Matches(msg, m.keys.Sidebar):
		return m.toggleSidebar()
	case key.Matches(msg, m.keys.WeekNumbers):
		return m.toggleWeekNumbers()
	case key.Matches(msg, m.keys.HourLines):
		return m.toggleHourLines()
	case key.Matches(msg, m.keys.WeekStart):
		return m.toggleWeekStart()
	case key.Matches(msg, m.keys.CalendarList):
		return m, func() tea.Msg { return CalendarManagerRequestedMsg{Target: CalendarManagerTargetRoot} }
	case key.Matches(msg, m.keys.Sync):
		return m, func() tea.Msg { return SyncAllRequestedMsg{} }
	case key.Matches(msg, m.keys.SwitchFocus):
		// The switch_focus key enters the sidebar from the main view. A
		// shifted key (shift+tab by default) lands on the last sidebar
		// stop (the bottom calendar list row). Any other key lands on the
		// first stop (the prev-month chevron).
		if m.showSidebar && m.focus != focusSidebar {
			m.focus = focusSidebar
			if isShiftedKey(msg.String()) {
				m.sidebar = m.sidebar.FocusAtEnd()
			} else {
				m.sidebar = m.sidebar.FocusAtStart()
			}
			return m, nil
		}
		// Inside the sidebar, tab and shift+tab move between the sidebar
		// stops and leave at either end (m.sidebar.Update emits
		// SidebarFocusEscapedMsg). Another switch_focus key goes back to
		// the main view at once, as the footer hint says.
		if m.focus == focusSidebar && !isSidebarStepKey(msg.String()) {
			m.sidebar = m.sidebar.Blur()
			m.focus = focusCalendar
			return m, nil
		}
		// Fall through to the sidebar routing below.
	case key.Matches(msg, m.keys.Create):
		var cursor time.Time
		switch m.viewMode {
		case viewDay:
			cursor = m.day.Cursor()
		case viewWeek:
			cursor = m.week.Cursor()
		case viewAgenda:
			cursor = m.agenda.SelectedDay()
		case viewYear:
			cursor = m.year.Cursor()
		default:
			cursor = m.calendar.Cursor()
		}
		start := slotStartFromCursor(cursor, m.viewMode)
		form, cmd := NewEventFormModelWithStart(cursor, start, eventFormCalendars(m.calendars), m.theme, m.formDefaultCalendarID())
		return m.openEventForm(form, cmd)
	}
	if m.focus == focusCalendar {
		switch m.viewMode {
		case viewDay:
			var cmd tea.Cmd
			m.day, cmd = m.day.Update(msg)
			return m, cmd
		case viewWeek:
			var cmd tea.Cmd
			m.week, cmd = m.week.Update(msg)
			return m, cmd
		case viewAgenda:
			var cmd tea.Cmd
			m.agenda, cmd = m.agenda.Update(msg)
			return m, cmd
		case viewYear:
			var cmd tea.Cmd
			m.year, cmd = m.year.Update(msg)
			return m, cmd
		default:
			var cmd tea.Cmd
			m.calendar, cmd = m.calendar.Update(msg)
			return m, cmd
		}
	}
	if m.focus == focusSidebar {
		var cmd tea.Cmd
		m.sidebar, cmd = m.sidebar.Update(msg)
		return m, cmd
	}
	return m, nil
}
