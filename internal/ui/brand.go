package ui

import (
	"sync"

	kui "github.com/amuluze/kite/ui"
)

// brandMarkSource is the gax G symbol (round-cap C with a dot in its mouth;
// the counter is a true hole) in the 256x256 viewBox of assets/icon-symbol.svg.
// Filled even-odd so one path carries the letter and its holes.
const brandMarkSource = "M171.84,84.16 A62,62 0 1 0 171.84,171.84 A14,14 0 0 0 152.04,152.04 A34,34 0 1 1 152.04,103.96 A14,14 0 0 0 171.84,84.16 Z M124,128 A16,16 0 1 0 156,128 A16,16 0 1 0 124,128 Z"

// Symbol bounding box inside the 256 viewBox (x 66–175.94, y 66–190); the box
// is square on the taller side, so the mark is centred by its bounding box.
const (
	brandMarkEdge    = 124.0
	brandMarkOffsetX = 58.97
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
