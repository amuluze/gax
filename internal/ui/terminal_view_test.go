package ui

import (
	"strings"
	"testing"

	"github.com/amu/gax/internal/term"
	"github.com/amu/gax/internal/termhost"
	kui "github.com/amuluze/kite/ui"
)

// TestTerminalRailCoalescesSnapshotsAndRejectsStale guards the flicker fix:
// bursts of terminal snapshots queue at most one UI apply, and an older
// snapshot must never overwrite a newer grid/resize state.
func TestTerminalRailCoalescesSnapshotsAndRejectsStale(t *testing.T) {
	var queued []func()
	rail := NewTerminalRail(func(fn func()) bool {
		queued = append(queued, fn)
		return true
	}, nil, nil, "", LightPalette())
	defer rail.CloseOnUI()

	if !rail.postSnapshotOnUI(termhost.Snapshot{Revision: 1, Cols: 80, Rows: 24}) {
		t.Fatal("first snapshot post rejected")
	}
	if !rail.postSnapshotOnUI(termhost.Snapshot{Revision: 2, Cols: 81, Rows: 24}) {
		t.Fatal("second snapshot post rejected")
	}
	if len(queued) != 1 {
		t.Fatalf("queued UI closures = %d, want 1 (coalesced latest)", len(queued))
	}
	queued[0]()
	if rail.snap.Revision != 2 || rail.snap.Cols != 81 {
		t.Fatalf("applied snapshot = rev %d cols %d, want latest rev 2 cols 81", rail.snap.Revision, rail.snap.Cols)
	}

	// A late closure captured before Resize must not regress the applied grid.
	rail.applyTermSnapshotOnUI(termhost.Snapshot{Revision: 1, Cols: 80, Rows: 24})
	if rail.snap.Revision != 2 || rail.snap.Cols != 81 {
		t.Fatalf("stale snapshot overwrote newer grid: rev %d cols %d", rail.snap.Revision, rail.snap.Cols)
	}
}

// TestRailIMECaretUsesContentBoxOrigin guards IME candidate placement: Kite
// treats IMESurfaceState.Caret as view coordinates, so the caret must include
// the painted terminal content box origin rather than starting at (0,0).
func TestRailIMECaretUsesContentBoxOrigin(t *testing.T) {
	cellW, lineH := termCellMetrics(FontXS)
	rail := &TerminalRail{
		fontSize:        FontXS,
		lastContentRect: kui.Rect{X: 100, Y: 40, W: 300, H: 200},
		snap: termhost.Snapshot{
			Cols:   40,
			Rows:   10,
			Cursor: term.Cursor{X: 2, Y: 1, Visible: true},
		},
	}
	ime := &railIME{rail: rail}
	state := ime.IMESurfaceState()
	if !state.HasCaret {
		t.Fatal("IME surface missing caret for visible cursor")
	}
	wantX := 100 + 2*cellW
	wantY := 40 + 1*lineH
	if absF(state.Caret.X-wantX) > 0.01 || absF(state.Caret.Y-wantY) > 0.01 {
		t.Fatalf("IME caret = (%.2f, %.2f), want (%.2f, %.2f)", state.Caret.X, state.Caret.Y, wantX, wantY)
	}
	if absF(state.Caret.W-cellW) > 0.01 || absF(state.Caret.H-lineH) > 0.01 {
		t.Fatalf("IME caret size = %.2fx%.2f, want %.2fx%.2f", state.Caret.W, state.Caret.H, cellW, lineH)
	}

	rail.snap.Exited = true
	if got := ime.IMESurfaceState(); got.HasCaret {
		t.Fatal("exited terminal must not report an active IME caret")
	}
}

// TestDrawTermGridCursorKeepsGlyphVisible guards the missing-character report:
// the block cursor must be painted behind the text, with the glyph under the
// cursor recolored to TermBg so moving the cursor never hides a character.
func TestDrawTermGridCursorKeepsGlyphVisible(t *testing.T) {
	pal := LightPalette()
	cells := []term.Cell{{R: 'a'}, {R: 'b'}, {R: 'c'}}
	snap := termhost.Snapshot{
		Cols:   3,
		Rows:   1,
		Cursor: term.Cursor{X: 1, Y: 0, Visible: true},
		Lines:  []termhost.RowSnapshot{{Cells: cells}},
	}
	tt := kui.NewTester(func() {
		n := kui.Column().Width(200).Height(80).Background(pal.TermBg)
		n.Draw(func(c *kui.Canvas, r kui.Rect) {
			drawTermGrid(c, r, snap, pal, FontXS, "")
		})
	}, 220, 100)

	var text strings.Builder
	cursorIdx, firstTextIdx, cursorGlyphIdx := -1, -1, -1
	for i, op := range tt.Scene().Ops {
		switch op.Kind {
		case kui.OpRect:
			if op.Color == pal.TermGreen && absF(op.Rect.W-7) < 0.01 && absF(op.Rect.H-13) < 0.01 {
				cursorIdx = i
			}
		case kui.OpTextMono:
			if firstTextIdx < 0 {
				firstTextIdx = i
			}
			text.WriteString(op.Text)
			if op.Text == "b" && op.Color == pal.TermBg {
				cursorGlyphIdx = i
			}
		}
	}
	if text.String() != "abc" {
		t.Fatalf("rendered text = %q, want all glyphs abc", text.String())
	}
	if cursorIdx < 0 || firstTextIdx < 0 || cursorGlyphIdx < 0 {
		t.Fatalf("missing ops: cursor=%d firstText=%d cursorGlyph=%d", cursorIdx, firstTextIdx, cursorGlyphIdx)
	}
	if cursorIdx > firstTextIdx {
		t.Fatalf("cursor rect op %d painted after text op %d, hiding glyph", cursorIdx, firstTextIdx)
	}
}
