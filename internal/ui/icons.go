package ui

import (
	"fmt"
	"math"
	"strconv"
	"sync"

	kui "github.com/amuluze/kite/ui"
)

// Lucide 24x24 stroke icon sources (stroke-width 2, round cap/join).
// Names follow .docs/design/desktop.md §5.5 icon vocabulary (no deprecated aliases).
var lucideIconSources = map[string]string{
	"archive":                    "M21 8v13H3V8M1 3h22v5H1zM10 12h4",
	"archive-restore":            "M21 8v13H3V8M1 3h22v5H1zM9 15l3-3 3 3M12 12v9",
	"arrow-up":                   "M12 19V5m-7 7 7-7 7 7",
	"chevron-down":               "m6 9 6 6 6-6",
	"chevron-right":              "m9 18 6-6-6-6",
	"chevron-up":                 "m18 15-6-6-6 6",
	"circle-plus":                "M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM8 12h8m-4-4v8",
	"circle-x":                   "M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zm3-13-6 6m0-6 6 6",
	"file-text":                  "M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8zM14 2v6h6M16 13H8m8 4H8m2-8H8",
	"file-pen":                   "M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8zM14 2v6h6m-5.5 5.5 4 4L13 21h-4v-4z",
	"file-search":                "M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h4M14 2v6h6m-4.5 2a3.5 3.5 0 1 0 0 7 3.5 3.5 0 0 0 0-7zm2.7 5.2L21 20",
	"folder":                     "M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z",
	"folder-open":                "m6 14 1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2",
	"git-branch":                 "M6 3a3 3 0 1 0 0 6 3 3 0 0 0 0-6zm0 12a3 3 0 1 0 0 6 3 3 0 0 0 0-6zm12-12a3 3 0 1 0 0 6 3 3 0 0 0 0-6zM6 9v6m12-9c0 6-12 6-12 9",
	"info":                       "M12 22a10 10 0 1 0 0-20 10 10 0 0 0 0 20zM12 16v-4m0-4h.01",
	"keyboard":                   "M4 6h16a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2zM6 10h.01M10 10h.01M14 10h.01M18 10h.01M7 14h10",
	"message-square-plus":        "M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2zM12 7v6M9 10h6",
	"messages-square":            "M14 9a2 2 0 0 1-2 2H6l-4 4V4a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2zM18 9h2a2 2 0 0 1 2 2v11l-4-4h-6a2 2 0 0 1-2-2v-1",
	"panel-left":                 "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM9 3v18",
	"pencil":                     "M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497zM15 5l4 4",
	"plug":                       "M12 22v-5M9 8V2m6 6V2M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8Z",
	"plug-zap":                   "M9 12V2M15 12V2M6 6h12M14 11l-5 6h6l-5 5",
	"plus":                       "M5 12h14M12 5v14",
	"refresh-cw":                 "M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8M3 3v5h5M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16M16 16h5v5",
	"settings":                   "M12.22 2h-.44a2 2 0 0 0-2 2v.18a2 2 0 0 1-1 1.73l-.43.25a2 2 0 0 1-2 0l-.15-.08a2 2 0 0 0-2.73.73l-.22.38a2 2 0 0 0 .73 2.73l.15.1a2 2 0 0 1 1 1.72v.51a2 2 0 0 1-1 1.74l-.15.09a2 2 0 0 0-.73 2.73l.22.38a2 2 0 0 0 2.73.73l.15-.08a2 2 0 0 1 2 0l.43.25a2 2 0 0 1 1 1.73V20a2 2 0 0 0 2 2h.44a2 2 0 0 0 2-2v-.18a2 2 0 0 1 1-1.73l.43-.25a2 2 0 0 1 2 0l.15.08a2 2 0 0 0 2.73-.73l.22-.39a2 2 0 0 0-.73-2.73l-.15-.08a2 2 0 0 1-1-1.74v-.5a2 2 0 0 1 1-1.74l.15-.09a2 2 0 0 0 .73-2.73l-.22-.38a2 2 0 0 0-2.73-.73l-.15.08a2 2 0 0 1-2 0l-.43-.25a2 2 0 0 1-1-1.73V4a2 2 0 0 0-2-2zM12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z",
	"sliders-horizontal":         "M21 4h-7m-4 0H3m18 8h-9M8 12H3m18 8h-5m-4 0H3M14 2v4M8 10v4m8 4v4",
	"sparkles":                   "m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3ZM5 3v4M3 5h4M19 17v4m-2-2h4",
	"square":                     "M6 4h12a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z",
	"square-plus":                "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zm7 5v8m-4-4h8",
	"square-terminal":            "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2zM7 9l2 2-2 2m5 0h4",
	"sun-moon":                   "M12 8a2.83 2.83 0 0 0 4 4 4 4 0 1 1-4-4m0-6v2m0 16v2M4.93 4.93l1.41 1.41m11.32 11.32 1.41 1.41M2 12h2m16 0h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41",
	"text-cursor-input":          "M17 22h-1a4 4 0 0 1-4-4V6a4 4 0 0 1 4-4h1M7 22h1a4 4 0 0 0 4-4v-1M7 2h1a4 4 0 0 1 4 4v1",
	"text-search":                "M21 6H3m13 6H3m13 6H3m8.5-4.5a3.5 3.5 0 1 0 0 7 3.5 3.5 0 0 0 0-7zm2.7 5.2L21 20",
	"trash":                      "M3 6h18M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m-6 5v6m4-6v6",
	"triangle-exclamation-point": "m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3M12 9v4m0 4h.01",
	"x":                          "M18 6 6 18M6 6l12 12",
}

var iconPathCache sync.Map // name -> parsed24Path

func iconBasePath(name string) (kui.Path, error) {
	if v, ok := iconPathCache.Load(name); ok {
		return v.(kui.Path), nil
	}
	src, ok := lucideIconSources[name]
	if !ok {
		return kui.Path{}, fmt.Errorf("unknown lucide icon %q", name)
	}
	p, err := parseSVGPath(src)
	if err != nil {
		return kui.Path{}, fmt.Errorf("icon %s: %w", name, err)
	}
	iconPathCache.Store(name, p)
	return p, nil
}

// lucideIcon renders a named Lucide stroke icon at size x size points.
func lucideIcon(name string, size float64, color func() kui.Color) *kui.Node {
	if size <= 0 {
		size = 16
	}
	base, err := iconBasePath(name)
	if err != nil {
		base = kui.Path{}
	}
	s := size / 24.0
	// Bake scaled geometry once per node so Draw allocates nothing per frame.
	scaled := transformPath(base, s)
	sw := 2.0 * s
	n := kui.Column().Width(size).Height(size).NoShrink()
	n.Key("icon-" + name)
	var strokeColor kui.Color
	if color != nil {
		strokeColor = color()
	}
	// Subscribe to color signals via Effect+Repaint (Draw must not call Signal.Get).
	if color != nil {
		kui.Bind(color, func(c kui.Color) {
			strokeColor = c
			n.Repaint()
		})
	}
	n.Draw(func(c *kui.Canvas, r kui.Rect) {
		c.PushTransform(kui.Translate(r.X, r.Y))
		c.DrawPath(scaled, kui.PathStyle{
			StrokeColor: strokeColor,
			StrokeWidth: sw,
			LineCap:     kui.CapRound,
			LineJoin:    kui.JoinRound,
		})
		c.PopTransform()
	})
	return n
}

func transformPath(p kui.Path, s float64) kui.Path {
	out := kui.Path{}
	for _, c := range p.Commands() {
		switch c.Kind {
		case kui.PathCmdMove:
			out = out.MoveTo(c.X0*s, c.Y0*s)
		case kui.PathCmdLine:
			out = out.LineTo(c.X0*s, c.Y0*s)
		case kui.PathCmdQuad:
			out = out.QuadTo(c.X0*s, c.Y0*s, c.X1*s, c.Y1*s)
		case kui.PathCmdCubic:
			out = out.CubicTo(c.X0*s, c.Y0*s, c.X1*s, c.Y1*s, c.X2*s, c.Y2*s)
		case kui.PathCmdClose:
			out = out.Close()
		}
	}
	return out
}

// parseSVGPath parses the M/L/H/V/C/S/Q/T/A/Z subset used by Lucide sources into
// absolute cubic/line segments in 24x24 coordinates. Arcs are approximated by
// short cubic segments on the unit circle radius (sufficient for small icon radii).
func parseSVGPath(d string) (kui.Path, error) {
	var p kui.Path
	var toks []string
	for i := 0; i < len(d); {
		ch := d[i]
		switch {
		case ch == ' ' || ch == ',' || ch == '\n' || ch == '\t':
			i++
		case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z'):
			toks = append(toks, string(ch))
			i++
		default:
			j := i
			if d[j] == '+' || d[j] == '-' {
				j++
			}
			seenDot := false
			for j < len(d) {
				c := d[j]
				if c == '.' {
					if seenDot {
						break
					}
					seenDot = true
					j++
					continue
				}
				if c >= '0' && c <= '9' {
					j++
					continue
				}
				break
			}
			if j == i || (j == i+1 && (d[i] == '-' || d[i] == '+')) {
				return p, fmt.Errorf("bad number at %q", d[i:])
			}
			toks = append(toks, d[i:j])
			i = j
		}
	}
	num := func(idx *int) (float64, error) {
		if *idx >= len(toks) {
			return 0, fmt.Errorf("unexpected end of path")
		}
		v, err := strconv.ParseFloat(toks[*idx], 64)
		*idx++
		return v, err
	}
	isCmd := func(i int) bool {
		return i < len(toks) && len(toks[i]) == 1 && ((toks[i][0] >= 'a' && toks[i][0] <= 'z') || (toks[i][0] >= 'A' && toks[i][0] <= 'Z'))
	}
	var cx, cy, sx, sy float64
	var cmd byte = 'M'
	i := 0
	for i < len(toks) {
		if isCmd(i) {
			cmd = toks[i][0]
			i++
			if cmd == 'Z' || cmd == 'z' {
				p = p.Close()
				cx, cy = sx, sy
				continue
			}
		}
		rel := cmd >= 'a' && cmd <= 'z'
		up := cmd
		if up >= 'a' && up <= 'z' {
			up = up - ('a' - 'A')
		}
		readPair := func() (float64, float64, error) {
			x, err := num(&i)
			if err != nil {
				return 0, 0, err
			}
			y, err := num(&i)
			return x, y, err
		}
		switch up {
		case 'M':
			x, y, err := readPair()
			if err != nil {
				return p, err
			}
			if rel {
				x += cx
				y += cy
			}
			cx, cy, sx, sy = x, y, x, y
			p = p.MoveTo(cx, cy)
			cmd = 'L'
			if rel {
				cmd = 'l'
			}
		case 'L':
			x, y, err := readPair()
			if err != nil {
				return p, err
			}
			if rel {
				x += cx
				y += cy
			}
			cx, cy = x, y
			p = p.LineTo(cx, cy)
		case 'H':
			x, err := num(&i)
			if err != nil {
				return p, err
			}
			if rel {
				x += cx
			}
			cx = x
			p = p.LineTo(cx, cy)
		case 'V':
			y, err := num(&i)
			if err != nil {
				return p, err
			}
			if rel {
				y += cy
			}
			cy = y
			p = p.LineTo(cx, cy)
		case 'C':
			x1, y1, err := readPair()
			if err != nil {
				return p, err
			}
			x2, y2, err := readPair()
			if err != nil {
				return p, err
			}
			x, y, err := readPair()
			if err != nil {
				return p, err
			}
			if rel {
				x1, y1, x2, y2, x, y = x1+cx, y1+cy, x2+cx, y2+cy, x+cx, y+cy
			}
			p = p.CubicTo(x1, y1, x2, y2, x, y)
			cx, cy = x, y
		case 'Q':
			x1, y1, err := readPair()
			if err != nil {
				return p, err
			}
			x, y, err := readPair()
			if err != nil {
				return p, err
			}
			if rel {
				x1, y1, x, y = x1+cx, y1+cy, x+cx, y+cy
			}
			p = p.QuadTo(x1, y1, x, y)
			cx, cy = x, y
		case 'A':
			rx, err := num(&i)
			if err != nil {
				return p, err
			}
			ry, err := num(&i)
			if err != nil {
				return p, err
			}
			_, err = num(&i) // rotation (all icon arcs use 0)
			if err != nil {
				return p, err
			}
			large, err := num(&i)
			if err != nil {
				return p, err
			}
			sweep, err := num(&i)
			if err != nil {
				return p, err
			}
			x, y, err := readPair()
			if err != nil {
				return p, err
			}
			if rel {
				x += cx
				y += cy
			}
			p = arcToCubic(p, cx, cy, rx, ry, large != 0, sweep != 0, x, y)
			cx, cy = x, y
		default:
			return p, fmt.Errorf("unsupported path cmd %c", cmd)
		}
	}
	return p, nil
}

// arcToCubic converts an SVG elliptical arc to cubic segments (standard endpoint-to-center conversion).
func arcToCubic(p kui.Path, x0, y0, rx, ry float64, large, sweep bool, x1, y1 float64) kui.Path {
	rx = math.Abs(rx)
	ry = math.Abs(ry)
	if rx == 0 || ry == 0 || (x0 == x1 && y0 == y1) {
		return p.LineTo(x1, y1)
	}
	// All icon arcs are axis-aligned circular arcs; guard non-circular radii with simple cubic approximation.
	if math.Abs(rx-ry) > 1e-6 {
		return p.CubicTo(x0+(x1-x0)*0.3, y0+(y1-y0)*0.1, x1-(x1-x0)*0.1, y1-(y1-y0)*0.3, x1, y1)
	}
	// SVG spec F.6.5 endpoint-to-center conversion (phi = 0, top-left screen coords).
	if math.Hypot(x1-x0, y1-y0)/2 > rx {
		k := (math.Hypot(x1-x0, y1-y0) / 2) / rx
		rx *= k
		ry *= k
	}
	dx2, dy2 := (x0-x1)/2, (y0-y1)/2
	num := rx*rx*ry*ry - rx*rx*dy2*dy2 - ry*ry*dx2*dx2
	den := rx*rx*dy2*dy2 + ry*ry*dx2*dx2
	co := 0.0
	if den > 0 && num > 0 {
		co = math.Sqrt(num / den)
	}
	if large != sweep {
		// SVG spec sign = large_arc_flag != sweep_flag ? +1 : -1; co already positive.
	} else {
		co = -co
	}
	r := rx
	mx, my := (x0+x1)/2, (y0+y1)/2
	cxm := co*(rx*dy2/ry) + mx
	cym := co*(-ry*dx2/rx) + my
	start := math.Atan2(y0-cym, x0-cxm)
	end := math.Atan2(y1-cym, x1-cxm)
	delta := end - start
	if sweep && delta < 0 {
		delta += 2 * math.Pi
	} else if !sweep && delta > 0 {
		delta -= 2 * math.Pi
	}
	segs := int(math.Ceil(math.Abs(delta)/(math.Pi/2))) + 1
	d := delta / float64(segs)
	ang := start
	for range segs {
		a1, a2 := ang, ang+d
		kappa := 4.0 / 3.0 * math.Tan(d/4.0)
		p1x, p1y := cxm+r*math.Cos(a1), cym+r*math.Sin(a1)
		p2x, p2y := cxm+r*math.Cos(a2), cym+r*math.Sin(a2)
		c1x, c1y := p1x-kappa*r*math.Sin(a1), p1y+kappa*r*math.Cos(a1)
		c2x, c2y := p2x+kappa*r*math.Sin(a2), p2y-kappa*r*math.Cos(a2)
		p = p.CubicTo(c1x, c1y, c2x, c2y, p2x, p2y)
		ang = a2
	}
	return p
}
