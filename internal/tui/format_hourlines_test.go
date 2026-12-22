package tui

import (
	"image/color"
	"testing"
	"time"
)

// benchGridNow is a fixed day for the grid benchmarks. The benchmarks
// render a week and a day with no events at 200x60, the size of a large
// terminal.
var benchGridNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)

func BenchmarkWeekGridHourLines(b *testing.B) {
	opts := WeekOptions{
		WeekStart:     benchGridNow.AddDate(0, 0, -int(benchGridNow.Weekday())),
		Today:         benchGridNow,
		Selected:      benchGridNow,
		Width:         200,
		Height:        60,
		SelectedColor: color.RGBA{200, 50, 50, 255},
		LinesPerHour:  2,
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = WeekGrid(opts)
	}
}

func BenchmarkDayGridHourLines(b *testing.B) {
	opts := DayOptions{Day: benchGridNow, Today: benchGridNow, Width: 200, Height: 60, LinesPerHour: 2}
	b.ReportAllocs()
	for b.Loop() {
		_ = DayGrid(opts)
	}
}
