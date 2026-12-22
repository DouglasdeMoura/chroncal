package tui

import (
	"image/color"

	"charm.land/bubbles/v2/help"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// DefaultThemeName is the built-in theme loaded when nothing overrides it.
// "system" inherits the terminal's ANSI palette for chrome. It also
// inherits the live terminal background for the selection highlight. The
// TUI then follows themed terminal setups (Omarchy, Catppuccin, Gruvbox,
// …) out of the box. The fixed-palette designer theme is still available
// as "default".
const DefaultThemeName = "system"

// Theme holds resolved colors for the current terminal background.
//
// Tokens are semantic, not presentational. Structural chrome (Primary,
// Border, Surface, …) lives alongside dedicated groups for badges, forms,
// and buttons. Recolor every on-screen element by a swap of one theme.
// Do not hunt hardcoded values.
type Theme struct {
	// Structural chrome
	Primary  color.Color
	Accent   color.Color
	Muted    color.Color
	Text     color.Color
	TextDim  color.Color
	Border   color.Color
	Today    color.Color
	Selected color.Color
	// SelectedText is the foreground color to use when painting text on
	// top of Selected. On themes where Selected and Text may converge
	// (e.g. Base16 system themes where both resolve to dark indices),
	// this token lets the theme break the tie explicitly.
	SelectedText color.Color
	Surface      color.Color
	Error        color.Color

	// Badge pills. Text-on-accent foreground is computed at render time
	// via oklch.ContrastingFg(bg) so the contrast tracks the resolved
	// terminal palette automatically.
	BadgeOK      color.Color
	BadgeWarn    color.Color
	BadgeDanger  color.Color
	BadgeInfo    color.Color
	BadgeNeutral color.Color

	// Form internals.
	FormLabel     color.Color
	FormRequired  color.Color
	FormError     color.Color
	FormHighlight color.Color // select flash + focused-button accent

	// Buttons. The danger variant uses Theme.Error as its foreground
	// instead of a separate bg, so there is only one button background
	// token.
	ButtonBg color.Color

	// Calendar color palette (hex swatches shown in the calendar dialog).
	CalendarSwatches []string
}

// activeTheme is the package-level theme consulted by helpers that cannot
// easily receive a Theme through their call chain. Examples: badges, default
// form styles, per-field flash colors. The app installs the real theme via
// SetActiveTheme at boot and on a background change. Tests inherit a
// sensible default from the init() below.
var activeTheme Theme

// activePalette is the terminal's 16-color ANSI palette as reported via
// OSC 4 at boot. The theme loader consults it to resolve ANSI index
// references (for example primary = "4") to the terminal's actual rendered
// RGB. Themes can then lean on terminal-supplied accents. OKLCh contrast
// computations still work against real hex values. Nil when no OSC 4
// responses arrived (older terminals, tmux without passthrough).
var activePalette *Palette

func init() {
	activeTheme = NewTheme(true)
}

// SetActiveTheme installs a theme for package-level helpers. Safe to call
// multiple times; the most recent call wins.
func SetActiveTheme(t Theme) { activeTheme = t }

// ActiveTheme returns the currently installed package-level theme.
func ActiveTheme() Theme { return activeTheme }

// activeColorProfile is the color profile of the terminal. Bubble Tea
// reports it with tea.ColorProfileMsg at start. Unknown means no report
// yet, and the TUI then draws for a color terminal.
var activeColorProfile colorprofile.Profile

// SetActiveColorProfile installs the color profile of the terminal.
func SetActiveColorProfile(p colorprofile.Profile) { activeColorProfile = p }

// ActiveColorProfile returns the installed color profile of the terminal.
func ActiveColorProfile() colorprofile.Profile { return activeColorProfile }

// SetActivePalette installs the terminal's queried ANSI palette. Pass
// nil to revert to lipgloss's default ANSI render.
func SetActivePalette(p *Palette) { activePalette = p }

// ActivePalette returns the currently installed terminal palette, or nil
// when no OSC 4 responses have been recorded.
func ActivePalette() *Palette { return activePalette }

func newThemedHelp(theme Theme) help.Model {
	h := help.New()
	h.ShortSeparator = " · "
	h.Styles = help.Styles{
		ShortKey:       lipgloss.NewStyle().Foreground(theme.Text),
		ShortDesc:      lipgloss.NewStyle().Foreground(theme.TextDim),
		ShortSeparator: lipgloss.NewStyle().Foreground(theme.Muted),
		FullKey:        lipgloss.NewStyle().Foreground(theme.Text),
		FullDesc:       lipgloss.NewStyle().Foreground(theme.TextDim),
		FullSeparator:  lipgloss.NewStyle().Foreground(theme.Muted),
		Ellipsis:       lipgloss.NewStyle().Foreground(theme.Muted),
	}
	return h
}

// NewTheme returns a Theme with colors resolved for light or dark
// backgrounds. It delegates to the embedded built-in theme named by
// DefaultThemeName. Any failure is a bug: the file ships inside the binary.
func NewTheme(hasDarkBG bool) Theme {
	t, err := LoadBuiltinTheme(DefaultThemeName, hasDarkBG)
	if err != nil {
		panic("built-in default theme failed to load: " + err.Error())
	}
	return t
}
