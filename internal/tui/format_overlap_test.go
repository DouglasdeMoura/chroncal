package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestResolveOverlapsReusesColumns(t *testing.T) {
	tests := []struct {
		name    string
		ranges  [][2]int
		columns []int
		spans   []int
	}{
		{
			name: "eight appointments need three columns",
			ranges: [][2]int{
				{0, 16}, {0, 4}, {0, 2}, {2, 4},
				{4, 8}, {4, 6}, {6, 8}, {8, 12},
			},
			columns: []int{3, 3, 3, 3, 3, 3, 3, 3},
			spans:   []int{1, 1, 1, 1, 1, 1, 1, 2},
		},
		{
			name:    "appointments that touch do not overlap",
			ranges:  [][2]int{{0, 4}, {4, 8}, {8, 12}},
			columns: []int{1, 1, 1},
			spans:   []int{1, 1, 1},
		},
		{
			name:    "separate groups use separate widths",
			ranges:  [][2]int{{8, 12}, {0, 4}, {2, 6}},
			columns: []int{1, 2, 2},
			spans:   []int{1, 1, 1},
		},
		{
			name:    "simultaneous appointments keep separate columns",
			ranges:  [][2]int{{0, 4}, {0, 4}, {0, 4}},
			columns: []int{3, 3, 3},
			spans:   []int{1, 1, 1},
		},
		{
			name:    "later overlap prevents expansion",
			ranges:  [][2]int{{0, 16}, {0, 2}, {0, 2}, {2, 10}, {6, 8}},
			columns: []int{3, 3, 3, 3, 3},
			spans:   []int{1, 1, 1, 1, 1},
		},
		{
			name:    "appointment spans all adjacent free columns",
			ranges:  [][2]int{{0, 16}, {0, 2}, {0, 2}, {0, 2}, {2, 8}},
			columns: []int{4, 4, 4, 4, 4},
			spans:   []int{1, 1, 1, 1, 3},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var placed []placedEvent
			for i, span := range tt.ranges {
				placed = append(placed, placedEvent{
					event:    CalendarEvent{ID: int64(i + 1)},
					startRow: span[0], endRow: span[1],
				})
			}
			resolveOverlaps(placed)
			for i, p := range placed {
				if p.numSubCols != tt.columns[i] {
					t.Fatalf("appointment %d uses %d columns, want %d", p.event.ID, p.numSubCols, tt.columns[i])
				}
				if p.colSpan != tt.spans[i] {
					t.Fatalf("appointment %d spans %d columns, want %d", p.event.ID, p.colSpan, tt.spans[i])
				}
			}

			for row := range 16 {
				matches := findPlacedEvents(placed, row, 0)
				occupied := make(map[int]int64)
				for _, p := range matches {
					for col := p.subCol; col < p.subCol+p.colSpan; col++ {
						if id, ok := occupied[col]; ok {
							t.Fatalf("row %d: appointments %d and %d share column %d", row, id, p.event.ID, col)
						}
						occupied[col] = p.event.ID
						if got := hitSubCol(matches, col*10+5, p.numSubCols*10); got != p.event.ID {
							t.Errorf("row %d: click selects %d, want %d", row, got, p.event.ID)
						}
					}
				}
			}
		})
	}
}

func TestExpandedAppointmentRenderingAndHitBounds(t *testing.T) {
	placed := []placedEvent{
		{event: CalendarEvent{ID: 1}, startRow: 0, endRow: 16},
		{event: CalendarEvent{ID: 2}, startRow: 0, endRow: 4},
		{event: CalendarEvent{ID: 3}, startRow: 0, endRow: 4},
		{event: CalendarEvent{ID: 4, Title: "Two-column meeting"}, startRow: 4, endRow: 8},
	}
	resolveOverlaps(placed)
	matches := findPlacedEvents(placed, 4, 0)
	rendered := ansi.Strip(renderOverlappingCells(matches, 4, 31, strings.Repeat(" ", 31)))
	if want := strings.Repeat(" ", 11) + " Two-column meeting "; rendered != want {
		t.Fatalf("rendered %q, want %q", rendered, want)
	}
	for x := -1; x <= 31; x++ {
		var want int64
		switch {
		case x >= 0 && x < 11:
			want = 1
		case x >= 11 && x < 31:
			want = 4
		}
		if got := hitSubCol(matches, x, 31); got != want {
			t.Errorf("click at %d selects %d, want %d", x, got, want)
		}
	}
	for _, width := range []int{1, 2, 31, 32} {
		for row := range 16 {
			matches := findPlacedEvents(placed, row, 0)
			rendered := renderOverlappingCells(matches, row, width, strings.Repeat(" ", width))
			if strings.Contains(rendered, "\n") || ansi.StringWidth(rendered) != width {
				t.Errorf("row %d at width %d renders %q", row, width, rendered)
			}
		}
	}
}
