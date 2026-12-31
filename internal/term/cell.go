// Package term is gax's VT/xterm terminal emulator core: it consumes the
// byte stream a shell writes and maintains the character grid, cursor and
// scrollback that stream describes. It is implemented in pure Go with only
// the standard library and has no GUI or Kite dependencies.
//
// A Terminal is not safe for concurrent use. The owner feeds it from one
// goroutine and reads its state from that same goroutine.
package term

// Attr is a bitmask of character attributes for a cell.
type Attr uint16

const (
	Bold Attr = 1 << iota
	Dim
	Italic
	Underline
	Blink
	Inverse
	Hidden
	Strikethrough

	// WideHead marks the first cell of a double-width character.
	WideHead
	// WideTail marks the second cell occupied by a double-width character.
	WideTail
)

// ColorKind distinguishes the three color representations.
type ColorKind uint8

const (
	DefaultColor ColorKind = iota
	PaletteColor
	TrueColor
)

const (
	colorKindShift = 30
	colorKindMask  = 3 << colorKindShift
)

// Color is a cell color: the default, a palette index, or true color. The
// zero value is the default color.
type Color uint32

// Indexed returns a color from the 256-entry palette.
func Indexed(index uint8) Color {
	return Color(uint32(PaletteColor)<<colorKindShift) | Color(index)
}

// RGB returns a 24-bit true color.
func RGB(red, green, blue uint8) Color {
	return Color(uint32(TrueColor)<<colorKindShift) | Color(uint32(red)<<16|uint32(green)<<8|uint32(blue))
}

// Kind reports how the color is encoded.
func (color Color) Kind() ColorKind {
	return ColorKind((uint32(color) & colorKindMask) >> colorKindShift)
}

// Index returns the palette index for a PaletteColor. Other kinds return 0.
func (color Color) Index() uint8 {
	if color.Kind() != PaletteColor {
		return 0
	}
	return uint8(color)
}

// Components returns the red, green and blue components of a TrueColor.
func (color Color) Components() (red, green, blue uint8) {
	if color.Kind() != TrueColor {
		return 0, 0, 0
	}
	return uint8(color >> 16), uint8(color >> 8), uint8(color)
}

// Resolve maps a palette index onto an ANSI 16-color table, falling back to
// the standard xterm values when ansi is nil.
func Resolve(index uint8, ansi *[16][3]uint8) (red, green, blue uint8) {
	if index < 16 {
		if ansi != nil {
			c := ansi[index]
			return c[0], c[1], c[2]
		}
		return defaultANSI[index][0], defaultANSI[index][1], defaultANSI[index][2]
	}
	if index < 232 {
		i := index - 16
		r := i / 36
		g := (i / 6) % 6
		b := i % 6
		level := func(v uint8) uint8 {
			if v == 0 {
				return 0
			}
			return 55 + v*40
		}
		return level(r), level(g), level(b)
	}
	v := uint8(8 + (index-232)*10)
	return v, v, v
}

var defaultANSI = [16][3]uint8{
	{0, 0, 0}, {205, 0, 0}, {0, 205, 0}, {205, 205, 0},
	{0, 0, 238}, {205, 0, 205}, {0, 205, 205}, {229, 229, 229},
	{127, 127, 127}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0},
	{92, 92, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255},
}

// Cell is one grid position. R is 0 for an empty cell.
type Cell struct {
	R    rune
	FG   Color
	BG   Color
	Attr Attr
}

// CursorStyle selects the glyph drawn for the cursor.
type CursorStyle uint8

const (
	CursorBlock CursorStyle = iota
	CursorUnderline
	CursorBar
)

// Cursor is where the cursor is drawn, in view rows and columns.
type Cursor struct {
	X, Y    int
	Visible bool
	Style   CursorStyle
	Steady  bool
}

// Row is a snapshot of one terminal row. Cells is a live view into the
// terminal's storage and is only valid until the next Write or Resize.
type Row struct {
	Cells   []Cell
	ID      uint64
	Version uint32
	Used    int
	Wrapped bool
}
