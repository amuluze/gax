// Package ui builds the Kite desktop interface for gax. It imports only
// github.com/amuluze/kite/ui (and kite/ui/markdown) from Kite, never kite/app,
// and never posts to the process-level ui.Post queue.
package ui

import (
	"github.com/amu/gax/internal/term"
	kui "github.com/amuluze/kite/ui"
)

// Palette holds the .docs/design/desktop.md §4.3 semantic color tokens (no literal hex in views).
type Palette struct {
	BgSidebar     kui.Color
	BgMain        kui.Color
	BgCard        kui.Color
	BgInput       kui.Color
	BgHover       kui.Color
	BgActive      kui.Color
	Scrim         kui.Color
	BorderSubtle  kui.Color
	TextPrimary   kui.Color
	TextSecondary kui.Color
	TextTertiary  kui.Color
	Accent        kui.Color
	AccentSoft    kui.Color
	TextInverse   kui.Color
	SuccessSoft   kui.Color
	DangerSoft    kui.Color
	Warn          kui.Color
	WarnSoft      kui.Color
	DiffGreen     kui.Color
	DiffRed       kui.Color
	TermBg        kui.Color
	TermText      kui.Color
	TermDim       kui.Color
	TermGreen     kui.Color
	// TermANSI is the 16-color ANSI table used to resolve internal/term palette colors.
	TermANSI [16][3]uint8
	Dark     bool
}

const (
	// Radii from .docs/design/desktop.md §4.5.
	RadiusControl = 6.0
	RadiusItem    = 8.0
	RadiusCard    = 10.0
	RadiusSurface = 12.0
	RadiusModal   = 14.0
	RadiusPill    = 999.0

	// Font sizes from .docs/design/desktop.md §4.4 (base 1.0 scale).
	Font2XL = 20.0
	FontLG  = 14.0
	FontMD  = 13.0
	FontSM  = 12.0
	FontXS  = 11.0
	Font2XS = 10.0
)

// LightPalette returns .docs/design/desktop.md §4.3 light tokens.
func LightPalette() Palette {
	return Palette{
		BgSidebar:     kui.Hex("#F0EFEA"),
		BgMain:        kui.Hex("#F8F7F3"),
		BgCard:        kui.Hex("#FFFFFF"),
		BgInput:       kui.Hex("#EEEDE8"),
		BgHover:       kui.Hex("#E6E5E0"),
		BgActive:      kui.Hex("#CFCECA"),
		Scrim:         kui.Hex("#0A0A0999"),
		BorderSubtle:  kui.Hex("#D8D5CD"),
		TextPrimary:   kui.Hex("#24231F"),
		TextSecondary: kui.Hex("#59574F"),
		TextTertiary:  kui.Hex("#69665E"),
		Accent:        kui.Hex("#0B6862"),
		AccentSoft:    kui.Hex("#0B686224"),
		TextInverse:   kui.Hex("#F8F7F3"),
		SuccessSoft:   kui.Hex("#3FB27F26"),
		DangerSoft:    kui.Hex("#C4342B26"),
		Warn:          kui.Hex("#B45309"),
		WarnSoft:      kui.Hex("#FEBC2E26"),
		DiffGreen:     kui.Hex("#257048"),
		DiffRed:       kui.Hex("#B32B22"),
		TermBg:        kui.Hex("#F8F7F3"),
		TermText:      kui.Hex("#24231F"),
		TermDim:       kui.Hex("#69665E"),
		TermGreen:     kui.Hex("#257048"),
		Dark:          false,
		TermANSI: [16][3]uint8{
			{0x24, 0x23, 0x1F}, {0xB3, 0x2B, 0x22}, {0x25, 0x70, 0x48}, {0xB4, 0x53, 0x09},
			{0x1F, 0x4E, 0x8C}, {0x7A, 0x36, 0x8F}, {0x0B, 0x68, 0x62}, {0x69, 0x66, 0x5E},
			{0x69, 0x66, 0x5E}, {0xB3, 0x2B, 0x22}, {0x25, 0x70, 0x48}, {0xB4, 0x53, 0x09},
			{0x1F, 0x4E, 0x8C}, {0x7A, 0x36, 0x8F}, {0x0B, 0x68, 0x62}, {0x24, 0x23, 0x1F},
		},
	}
}

// DarkPalette returns .docs/design/desktop.md §4.3 dark tokens.
func DarkPalette() Palette {
	return Palette{
		BgSidebar:     kui.Hex("#1C1B19"),
		BgMain:        kui.Hex("#161514"),
		BgCard:        kui.Hex("#232220"),
		BgInput:       kui.Hex("#2F2E2B"),
		BgHover:       kui.Hex("#2D2C2A"),
		BgActive:      kui.Hex("#3E3D3B"),
		Scrim:         kui.Hex("#0A0A0999"),
		BorderSubtle:  kui.Hex("#3A3934"),
		TextPrimary:   kui.Hex("#F2F1EC"),
		TextSecondary: kui.Hex("#A6A498"),
		TextTertiary:  kui.Hex("#9B998F"),
		Accent:        kui.Hex("#14B8A6"),
		AccentSoft:    kui.Hex("#14B8A624"),
		TextInverse:   kui.Hex("#0E0E0D"),
		SuccessSoft:   kui.Hex("#3FB27F24"),
		DangerSoft:    kui.Hex("#F4716B24"),
		Warn:          kui.Hex("#FEBC2E"),
		WarnSoft:      kui.Hex("#FEBC2E24"),
		DiffGreen:     kui.Hex("#3FB27F"),
		DiffRed:       kui.Hex("#F57F79"),
		TermBg:        kui.Hex("#161514"),
		TermText:      kui.Hex("#F2F1EC"),
		TermDim:       kui.Hex("#9B998F"),
		TermGreen:     kui.Hex("#3FB27F"),
		Dark:          true,
		TermANSI: [16][3]uint8{
			{0x1C, 0x1B, 0x19}, {0xF5, 0x7F, 0x79}, {0x3F, 0xB2, 0x7F}, {0xFE, 0xBC, 0x2E},
			{0x5B, 0x9B, 0xFF}, {0xC4, 0x7A, 0xE8}, {0x14, 0xB8, 0xA6}, {0x9B, 0x99, 0x8F},
			{0x6E, 0x6C, 0x66}, {0xF5, 0x7F, 0x79}, {0x3F, 0xB2, 0x7F}, {0xFE, 0xBC, 0x2E},
			{0x5B, 0x9B, 0xFF}, {0xC4, 0x7A, 0xE8}, {0x14, 0xB8, 0xA6}, {0xF2, 0xF1, 0xEC},
		},
	}
}

// KiteTheme maps .docs/design/desktop.md tokens onto a ui.Theme with font scaling.
func KiteTheme(dark bool, fontScale float64) kui.Theme {
	th := kui.DefaultTheme
	pal := LightPalette()
	if dark {
		th = kui.DarkTheme
		pal = DarkPalette()
	}
	if fontScale <= 0 {
		fontScale = 1.0
	}
	th.Background = pal.BgSidebar
	th.Surface = pal.BgMain
	th.SurfaceAlt = pal.BgCard
	th.Field = pal.BgInput
	th.Text = pal.TextPrimary
	th.Muted = pal.TextSecondary
	th.Accent = pal.Accent
	th.OnAccent = pal.TextInverse
	th.Border = pal.BorderSubtle
	th.Hover = pal.BgHover
	th.Pressed = pal.BgActive
	th.Focus = pal.TextSecondary
	th.Error = pal.DiffRed
	th.Metrics.RadiusSmall = RadiusControl
	th.Metrics.RadiusControl = RadiusControl
	th.Metrics.RadiusLarge = RadiusCard
	th.Metrics.FontSizeBody = FontMD * fontScale
	th.Metrics.FontSizeCaption = FontSM * fontScale
	th.Metrics.FontSizeTitle = FontLG * fontScale
	return th
}

// TermColor resolves an internal/term Color to a ui.Color using term-* defaults and ANSI palette.
func (p Palette) TermColor(c term.Color, background bool) kui.Color {
	switch c.Kind() {
	case term.TrueColor:
		r, g, b := c.Components()
		return kui.RGB(r, g, b)
	case term.PaletteColor:
		r, g, b := term.Resolve(c.Index(), &p.TermANSI)
		return kui.RGB(r, g, b)
	default:
		if background {
			return p.TermBg
		}
		return p.TermText
	}
}
