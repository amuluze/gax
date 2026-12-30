package ui

import (
	"strings"
	"testing"

	"github.com/amu/gax/internal/term"
	"github.com/amu/gax/internal/termhost"
	kui "github.com/amuluze/kite/ui"
)

// TestDrawTermGridMergesNarrowAndWideRuns guards span coalescing: narrow runs
// must merge into a single span per contiguous style run (not break every 2
// cells), and narrow/wide boundaries must start at exact cell columns.
func TestDrawTermGridMergesNarrowAndWideRuns(t *testing.T) {
	cells := make([]term.Cell, 30)
	for i := range 10 {
		cells[i] = term.Cell{R: 'a'}
	}
	// Two double-width CJK characters at columns 10..13 (each head + tail).
	cells[10] = term.Cell{R: '中', Attr: term.WideHead}
	cells[11] = term.Cell{Attr: term.WideTail}
	cells[12] = term.Cell{R: '文', Attr: term.WideHead}
	cells[13] = term.Cell{Attr: term.WideTail}
	// Bold narrow run at columns 14..19 must stay separate from plain narrow.
	for i := 14; i < 20; i++ {
		cells[i] = term.Cell{R: 'b', Attr: term.Bold}
	}
	snap := termhost.Snapshot{Cols: 30, Rows: 1, Lines: []termhost.RowSnapshot{{Cells: cells}}}

	tt := kui.NewTester(func() {
		n := kui.Column().Width(400).Height(80).Background(LightPalette().TermBg)
		n.Draw(func(c *kui.Canvas, r kui.Rect) {
			drawTermGrid(c, r, snap, LightPalette(), 10, "")
		})
	}, 420, 100)

	type spanInfo struct {
		text string
		x    float64
	}
	var got []spanInfo
	for _, op := range tt.Scene().Ops {
		if op.Kind == kui.OpTextMono {
			got = append(got, spanInfo{text: op.Text, x: op.X})
		}
	}
	cellW := 10.0 * 0.6
	want := []spanInfo{
		{text: "aaaaaaaaaa", x: 0},
		{text: "中文", x: 10 * cellW},
		{text: "bbbbbb", x: 14 * cellW},
		{text: strings.Repeat(" ", 10), x: 20 * cellW}, // 10 blank tail cells coalesce into one run
	}
	if len(got) != len(want) {
		t.Fatalf("got %d mono ops (%+v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].text != w.text || absF(got[i].x-w.x) > 0.01 {
			t.Fatalf("op[%d] = {%q X=%.2f}, want {%q X=%.2f} (all=%+v)", i, got[i].text, got[i].x, w.text, w.x, got)
		}
	}
}

func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
