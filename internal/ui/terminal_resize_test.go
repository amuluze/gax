package ui

import (
	"strings"
	"testing"

	"github.com/amu/gax/internal/termhost"
	kui "github.com/amuluze/kite/ui"
)

// TestTerminalRailResizesToFitContentBox proves the PTY and footer follow the
// painted term-bg content box automatically after layout changes (400 -> 300):
// the kite/ui/terminal view requests the grid that fits, ptyDriver resizes the
// session and the rail applies the new snapshot, with no external viewport poll.
func TestTerminalRailResizesToFitContentBox(t *testing.T) {
	pool := termhost.NewPool(nil)
	defer pool.CloseAll(t.Context())
	cwd := t.TempDir()
	widthSig := kui.NewSignal(400.0)
	var rail *TerminalRail
	tt := kui.NewTester(func() {
		eng := kui.CurrentContext().Engine()
		rail = NewTerminalRail(eng.Post, pool, cwd, LightPalette())
		holder := kui.Column().Width(func() float64 { return widthSig.Get() }).NoShrink().FillHeight()
		holder.Children(func() {
			rail.BuildNode(func() {})
		})
	}, 900, 700)
	defer rail.CloseOnUI()
	if rail.Session() == nil {
		t.Fatal("rail session not started")
	}
	if rail.View() == nil {
		t.Fatal("terminal view missing after mount")
	}
	tt.Pump() // drain initial resize request -> session resize -> repaint
	tt.Pump()

	assertFit := func(label string) {
		t.Helper()
		snap := rail.Session().Snapshot()
		foot := rail.FooterSig.Peek()
		// Content box = view node bounds minus the 16/12 inner padding the rail applies.
		crW := rail.View().Node().Bounds().W - 32
		wantCols := max(20, int(crW/(rail.fontSize*0.6)))
		if crW <= 0 {
			t.Fatalf("%s: view node has no width", label)
		}
		if snap.Cols != wantCols {
			t.Fatalf("%s: cols = %d, want %d (content W=%.1f)", label, snap.Cols, wantCols, crW)
		}
		if snap.Cols == 80 {
			t.Fatalf("%s: PTY still at initial 80 cols after layout paint", label)
		}
		wantSize := itoa(snap.Cols) + "×" + itoa(snap.Rows)
		if !strings.HasPrefix(foot, "bash · ") || !strings.Contains(foot, wantSize) {
			t.Fatalf("%s: footer %q does not report live size %s", label, foot, wantSize)
		}
	}

	assertFit("initial 400 rail")
	cols400 := rail.Session().Snapshot().Cols

	widthSig.Set(300)
	tt.Pump() // relayout + paint at new width (posts resize)
	tt.Pump() // apply queued resize
	tt.Pump() // repaint with new snapshot

	assertFit("narrowed 300 rail")
	cols300 := rail.Session().Snapshot().Cols
	if cols300 >= cols400 {
		t.Fatalf("narrowing rail did not reduce cols: 400->%d cols, 300->%d cols", cols400, cols300)
	}
}
