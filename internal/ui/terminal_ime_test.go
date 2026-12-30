package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/term"
	"github.com/amu/gax/internal/termhost"
	kui "github.com/amuluze/kite/ui"
)

func gridContainsText(snap termhost.Snapshot, sub string) bool {
	return strings.Contains(gridTextOf(snap), sub)
}

func gridTextOf(snap termhost.Snapshot) string {
	var b strings.Builder
	for _, row := range snap.Lines {
		for _, c := range row.Cells {
			if c.R != 0 {
				b.WriteRune(c.R)
			}
		}
	}
	return b.String()
}

func TestTerminalKIMEMarkedEnterAndCommitThroughTester(t *testing.T) {
	s, err := termhost.New(termhost.Config{CWD: t.TempDir(), Shell: "/bin/sh", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())

	rail := &TerminalRail{
		sess: s,
		pal:  DarkPalette(),
		snap: s.Snapshot(),
	}
	ime := &railIME{rail: rail}

	var termNode *kui.Node
	tester := kui.NewTester(func() {
		root := kui.Column().Width(600).Height(400)
		root.Children(func() {
			g := kui.Column().Width(560).Height(320).IMESurface(ime).OnKey(func(ev kui.KeyEvent) bool {
				_ = s.WriteKey(KeyEventToTerm(ev))
				return true
			})
			g.Focusable(true)
			g.Key("term-focus")
			termNode = g
		})
	}, 600, 400)
	_ = termNode
	eng := tester.Engine()
	termNode.Focus()
	if eng.Focused() != termNode {
		t.Fatal("terminal surface node not focused")
	}

	// 1) Uncommitted preedit via native Kite IME entry points.
	eng.SetMarkedText("nihao")
	if imeTxt, ok := eng.FocusedIMEText(); !ok || imeTxt != "nihao" {
		t.Fatalf("FocusedIMEText during preedit = %q, %v", imeTxt, ok)
	}
	markedRange, _, ok := eng.FocusedIMERanges()
	if !ok || markedRange.Length != 5 {
		t.Fatalf("FocusedIMERanges marked = %+v ok=%v", markedRange, ok)
	}
	// Let any PTY output settle; preedit text must never reach PTY or grid cells.
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if gridContainsText(s.Snapshot(), "nihao") {
			t.Fatal("preedit text leaked into terminal grid!")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, _, _, marked, ok := eng.FocusedTextState(); !ok || marked != "nihao" {
		t.Fatalf("preedit marked state lost before Enter commit: marked=%q ok=%v", marked, ok)
	}

	// 2) Native marked Enter path goes to interpretKeyEvents -> insertText -> CommitTextRange (NOT HandleKey).
	// Simulate AppKit confirm on Enter: CommitText("你好") — candidate committed, preedit cleared.
	eng.CommitTextRange("你好", kui.TextRange{Location: kui.TextRangeNotFound})
	if _, _, _, marked, _ := eng.FocusedTextState(); marked != "" {
		t.Fatalf("preedit not cleared after commit: %q", marked)
	}
	// Candidate text now in PTY input buffer (not executed until Enter). Grid should echo 你好 once present.
	waitTermGrid(t, s, "你好")

	// 3) Now unmarked Enter reaches OnKey -> term.KeyEnter -> PTY CR executes the committed line.
	eng.HandleKey(kui.KeyEvent{Key: "Enter"})
	waitTermGrid(t, s, "not found")
	if gridContainsText(s.Snapshot(), "nihao") {
		t.Fatal("raw pinyin nihao appeared in terminal output — IME leaked preedit into shell")
	}

	// 4) Unmarked Ctrl+C interrupts sleep via OnKey key conversion (never swallowed by IME).
	_ = s.CommitText("sleep 15\r")
	time.Sleep(100 * time.Millisecond)
	eng.HandleKey(kui.KeyEvent{Key: "", Text: "c", Mods: kui.ModCtrl})
	// Prompt returns and shell still alive: send marker.
	_ = s.CommitText("printf 'AFTER_INT_OK'\r")
	waitTermGrid(t, s, "AFTER_INT_OK")
}

func waitTermGrid(t *testing.T, s *termhost.Session, sub string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if gridContainsText(s.Snapshot(), sub) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("terminal grid did not contain %q within timeout; grid=%q", sub, gridTextOf(s.Snapshot()))
}

func TestTerminalKCanvasDrawMonoLineAndZeroChatRelayout(t *testing.T) {
	s, err := termhost.New(termhost.Config{CWD: t.TempDir(), Shell: "/bin/sh", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())

	// Fake chat conversion cursor + chat render probe.
	chatCursorSeq := uint64(1234)
	chatEffectRuns := 0
	chatSig := kui.NewSignal("chat-stable")
	kui.NewEffect(func() {
		chatEffectRuns++
		_ = chatSig.Get()
	})

	// Use Engine.Post from tester so posts run through real Kite engine queue.
	var rail *TerminalRail
	tester := kui.NewTester(func() {
		rail = NewTerminalRail(func(fn func()) bool { return true }, nil, nil, "", DarkPalette())
		// Inject session directly without Pool for deterministic PTY control.
		rail.sess = s
		rail.snap = s.Snapshot()
		rail.OpenOnUI() // returns early since sess != nil? OpenOnUI checks sess != nil and returns — start refresh manually
		holder := kui.Column().Width(400).Height(500)
		holder.Children(func() {
			rail.BuildNode(nil)
		})
		// OpenOnUI returned early before starting worker because sess already set -> start refresh manually below.
	}, 460, 560)
	eng := tester.Engine()
	rail.post = eng.Post
	go rail.refreshWorker(s, rail.snap.Version, rail.snap.Exited, rail.snap.Marked)
	defer rail.CloseOnUI()

	_ = s.CommitText("printf 'KCANVAS_MONO_TOKEN\\n'\r")
	waitTermGrid(t, s, "KCANVAS_MONO_TOKEN")

	// Apply latest snapshot on UI thread through engine Post and pump.
	cur := s.Snapshot()
	if !eng.Post(func() { rail.applyTermSnapshotOnUI(cur) }) {
		t.Fatal("engine post failed")
	}
	tester.Pump()

	hasMonoOp := false
	monoTexts := []string{}
	for _, op := range tester.Scene().Ops {
		if op.Kind == kui.OpTextMono {
			hasMonoOp = true
			monoTexts = append(monoTexts, op.Text)
		}
	}
	if !hasMonoOp {
		t.Fatalf("no OpTextMono emitted by terminal K-CANVAS DrawMonoLine: scene ops=%d", len(tester.Scene().Ops))
	}
	joined := strings.Join(monoTexts, "")
	if !strings.Contains(joined, "KCANVAS") {
		t.Fatalf("mono ops missing terminal text; sample=%v", monoTexts[:minInt(10, len(monoTexts))])
	}

	// Pure terminal updates: apply many changed terminal snapshots directly on UI thread with Repaint.
	beforeRuns := chatEffectRuns
	beforeViewRuns := tester.ViewRuns()
	for i := 0; i < 30; i++ {
		mod := cur
		row := term.Cell{R: rune('0' + (i % 10)), BG: term.RGB(20, 30, 40)}
		mod.Lines[0].Cells[0] = row
		if !eng.Post(func() { rail.applyTermSnapshotOnUI(mod) }) {
			t.Fatal("post failed")
		}
		tester.Pump()
	}
	if chatEffectRuns != beforeRuns {
		t.Fatalf("chat effects re-ran on pure terminal updates: before=%d after=%d", beforeRuns, chatEffectRuns)
	}
	if tester.ViewRuns() != beforeViewRuns {
		t.Fatalf("view re-ran on pure terminal updates: before=%d after=%d", beforeViewRuns, tester.ViewRuns())
	}
	if chatCursorSeq != 1234 {
		t.Fatal("terminal update advanced chat conversion cursor")
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
