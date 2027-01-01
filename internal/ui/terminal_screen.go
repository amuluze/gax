package ui

import (
	"github.com/amu/gax/internal/term"
	"github.com/amu/gax/internal/termhost"
	"github.com/amuluze/kite/ui/terminal"
)

// railScreen exposes an owned termhost snapshot to kite/ui/terminal through
// its pull interface. Snapshots are values copied under the session lock, so
// reads need no locking; nothing is copied a second time.
type railScreen struct{ snap termhost.Snapshot }

func (s railScreen) Size() (int, int) { return s.snap.Cols, s.snap.Rows }

func (s railScreen) Cursor() terminal.Cursor {
	c := s.snap.Cursor
	return terminal.Cursor{X: c.X, Y: c.Y, Visible: c.Visible, Style: cursorStyleToView(c.Style)}
}

func (s railScreen) Ended() bool { return s.snap.Exited }

func (s railScreen) Cell(row, col int) terminal.Cell {
	if row < 0 || row >= len(s.snap.Lines) {
		return terminal.Cell{}
	}
	cells := s.snap.Lines[row].Cells
	if col < 0 || col >= len(cells) {
		return terminal.Cell{}
	}
	c := cells[col]
	return terminal.Cell{R: c.R, FG: colorToView(c.FG), BG: colorToView(c.BG), Attr: terminal.Attr(c.Attr)}
}

// The view's attribute bits mirror internal/term's one for one, so Cell casts
// the mask. This index fails to compile if either side reorders its bits.
var _ = [1]struct{}{}[uint(term.Bold)^uint(terminal.Bold)|
	uint(term.Dim)^uint(terminal.Dim)|
	uint(term.Italic)^uint(terminal.Italic)|
	uint(term.Underline)^uint(terminal.Underline)|
	uint(term.Blink)^uint(terminal.Blink)|
	uint(term.Inverse)^uint(terminal.Inverse)|
	uint(term.Hidden)^uint(terminal.Hidden)|
	uint(term.Strikethrough)^uint(terminal.Strikethrough)|
	uint(term.WideHead)^uint(terminal.WideHead)|
	uint(term.WideTail)^uint(terminal.WideTail)]

func cursorStyleToView(s term.CursorStyle) terminal.CursorStyle {
	switch s {
	case term.CursorUnderline:
		return terminal.CursorUnderline
	case term.CursorBar:
		return terminal.CursorBar
	}
	return terminal.CursorBlock
}

func colorToView(c term.Color) terminal.Color {
	switch c.Kind() {
	case term.TrueColor:
		r, g, b := c.Components()
		return terminal.TrueColor(r, g, b)
	case term.PaletteColor:
		return terminal.PaletteColor(c.Index())
	}
	return 0
}
