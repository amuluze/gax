package ui

import (
	"sync"

	kui "github.com/amuluze/kite/ui"
)

// brandMarkSource is the gax G symbol (cursor-spur G; counter and cursor
// notches are true holes) in the 256x256 viewBox of assets/icon-symbol.svg.
// Filled even-odd so one path carries the letter and its holes.
const brandMarkSource = "M177.5,88.2 A62,62 0 1 0 192,128 L168,128 L168,111 L134,111 L134,145 L159.4,145 A34,34 0 1 1 156,106.1 Z"

// Symbol bounding box inside the 256 viewBox (x 68–192, y 66–190).
const (
	brandMarkEdge    = 124.0
	brandMarkOffsetX = 68.0
	brandMarkOffsetY = 66.0
)

var brandMarkPath = sync.OnceValues(func() (kui.Path, error) {
	return parseSVGPath(brandMarkSource)
})

// brandMark renders the gax G symbol filled with color at size x size points.
// Follows the lucideIcon node pattern: baked geometry, color Bind + Repaint,
// Draw never reads signals.
func brandMark(size float64, color func() kui.Color) *kui.Node {
	if size <= 0 {
		size = 16
	}
	base, err := brandMarkPath()
	if err != nil {
		base = kui.Path{}
	}
	s := size / brandMarkEdge
	n := kui.Column().Width(size).Height(size).NoShrink()
	n.Key("brand-mark")
	var fillColor kui.Color
	if color != nil {
		fillColor = color()
	}
	if color != nil {
		kui.Bind(color, func(c kui.Color) {
			fillColor = c
			n.Repaint()
		})
	}
	n.Draw(func(c *kui.Canvas, r kui.Rect) {
		c.PushTransform(kui.Translate(r.X, r.Y).Mul(kui.Scale(s, s)).Mul(kui.Translate(-brandMarkOffsetX, -brandMarkOffsetY)))
		c.DrawPath(base, kui.PathStyle{
			FillColor: fillColor,
			FillRule:  kui.FillEvenOdd,
		})
		c.PopTransform()
	})
	return n
}
