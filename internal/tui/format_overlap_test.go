package tui

import "testing"

func TestResolveOverlapsReusesColumns(t *testing.T) {
	tests := []struct {
		name    string
		ranges  [][2]int
		columns []int
	}{
		{
			name: "eight appointments need three columns",
			ranges: [][2]int{
				{0, 16}, {0, 4}, {0, 2}, {2, 4},
				{4, 8}, {4, 6}, {6, 8}, {8, 12},
			},
			columns: []int{3, 3, 3, 3, 3, 3, 3, 3},
		},
		{
			name:    "appointments that touch do not overlap",
			ranges:  [][2]int{{0, 4}, {4, 8}, {8, 12}},
			columns: []int{1, 1, 1},
		},
		{
			name:    "separate groups use separate widths",
			ranges:  [][2]int{{8, 12}, {0, 4}, {2, 6}},
			columns: []int{1, 2, 2},
		},
		{
			name:    "simultaneous appointments keep separate columns",
			ranges:  [][2]int{{0, 4}, {0, 4}, {0, 4}},
			columns: []int{3, 3, 3},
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
			}

			for row := range 16 {
				matches := findPlacedEvents(placed, row, 0)
				occupied := make(map[int]int64)
				for _, p := range matches {
					if id, ok := occupied[p.subCol]; ok {
						t.Fatalf("row %d: appointments %d and %d share column %d", row, id, p.event.ID, p.subCol)
					}
					occupied[p.subCol] = p.event.ID
					if got := hitSubCol(matches, p.subCol*10+5, p.numSubCols*10); got != p.event.ID {
						t.Errorf("row %d: click selects %d, want %d", row, got, p.event.ID)
					}
				}
			}
		})
	}
}
