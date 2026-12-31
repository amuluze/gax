package ui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/amu/gax/internal/term"
	"github.com/amu/gax/internal/termhost"
	kui "github.com/amuluze/kite/ui"
)

// TerminalRail is the per-workspace user terminal view state using K-CANVAS
// (Canvas.DrawMonoLine) and K-IME (Node.IMESurface) from the pinned Kite build.
// Terminal updates repaint the canvas directly and never touch chat signals,
// chat relayout or chat conversion cursor.
type TerminalRail struct {
	post func(func()) bool // target window Engine().Post (return value checked)
	eng  *kui.Engine       // used only in UI-thread callbacks for clipboard; never captured by workers
	pool *termhost.Pool
	cwd  string
	pal  Palette

	sess              *termhost.Session
	snap              termhost.Snapshot
	imeMarked         string // UI-thread source of truth for uncommitted IME preedit
	fontSize          float64
	gridNode          *kui.Node
	lastContentRect   kui.Rect // last painted term content box (inside 12/16 padding), UI thread only
	resizePostPending bool     // coalesces at most one queued resize per frame, UI thread only

	// Optional theme/scale signals wired by DesktopApp so style closures subscribe
	// to changes (Draw still reads plain t.pal / t.fontSize updated on UI thread).
	ThemeModeSig    *kui.Signal[string]
	FontScalePctSig *kui.Signal[int]
	IsDarkFn        func() bool
	closed          atomic.Bool

	FooterSig          *kui.Signal[string]
	ExitedSig          *kui.Signal[bool]
	StatusChip         *kui.Signal[string]
	ShowConfirmTermSig *kui.Signal[bool]
}

// NewTerminalRail builds a rail for workspace cwd. post must be the target
// window's Engine().Post method value.
func NewTerminalRail(post func(func()) bool, eng *kui.Engine, pool *termhost.Pool, cwd string, pal Palette) *TerminalRail {
	return &TerminalRail{
		post:               post,
		eng:                eng,
		pool:               pool,
		cwd:                cwd,
		pal:                pal,
		fontSize:           FontXS,
		FooterSig:          kui.NewSignal("login shell"),
		ExitedSig:          kui.NewSignal(false),
		StatusChip:         kui.NewSignal("login shell"),
		ShowConfirmTermSig: kui.NewSignal(false),
	}
}

// reactivePaletteOnUI returns the current theme palette and subscribes the
// caller's style binding to theme signals. Only call in reactive closures, never in Draw.
func (t *TerminalRail) reactivePaletteOnUI() Palette {
	if t.IsDarkFn != nil {
		if t.IsDarkFn() {
			return DarkPalette()
		}
		return LightPalette()
	}
	if t.ThemeModeSig != nil {
		if t.ThemeModeSig.Get() == "dark" {
			return DarkPalette()
		}
		return LightPalette()
	}
	return t.pal
}

func termFooterText(cwd string, cols, rows int, exited bool) string {
	if exited {
		return "bash · 已退出"
	}
	p := homeShorten(cwd)
	base := p
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		base = p[idx+1:]
	}
	br := []rune(base)
	if len(br) > 14 {
		base = string(br[:12]) + "…"
	}
	if len([]rune(p)) > 22 {
		p = "~/…/" + base
	}
	return fmt.Sprintf("bash · %d×%d · cwd %s", cols, rows, p)
}

func (t *TerminalRail) gridSizeForContent(innerW, innerH float64) (int, int) {
	cellW := t.fontSize * 0.6
	lineH := t.fontSize * 1.6
	if cellW <= 0 || lineH <= 0 {
		return 80, 24
	}
	cols := int(innerW / cellW)
	rows := int(innerH / lineH)
	if cols < 20 {
		cols = 20
	}
	if rows < 5 {
		rows = 5
	}
	return cols, rows
}

// scheduleResizeFromDrawOnUI records the painted content box and queues a PTY
// resize for the next frame when cols/rows drift from the session. Running the
// resize via Post keeps Signal.Set out of Draw (Kite forbids Signal.Set in Draw).
func (t *TerminalRail) scheduleResizeFromDrawOnUI(r kui.Rect) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	t.lastContentRect = r
	if t.sess == nil || t.closed.Load() || t.resizePostPending || t.post == nil {
		return
	}
	cols, rows := t.gridSizeForContent(r.W, r.H)
	if t.snap.Cols == cols && t.snap.Rows == rows {
		return
	}
	t.resizePostPending = true
	ok := t.post(func() {
		t.resizePostPending = false
		t.resizeToFitOnUI()
	})
	if !ok {
		t.resizePostPending = false
	}
}

// resizeToFitOnUI adapts PTY cols/rows to the visible term-bg content box (runs on UI thread).
func (t *TerminalRail) resizeToFitOnUI() {
	if t.sess == nil || t.gridNode == nil || t.closed.Load() {
		return
	}
	innerW, innerH := t.lastContentRect.W, t.lastContentRect.H
	if innerW <= 0 || innerH <= 0 {
		b := t.gridNode.Bounds()
		if b.W <= 0 || b.H <= 0 {
			return
		}
		// Fallback before first paint: g has 16/12 inner padding.
		innerW = b.W - 32
		innerH = b.H - 24
	}
	cols, rows := t.gridSizeForContent(innerW, innerH)
	snap := t.sess.Snapshot()
	if snap.Cols != cols || snap.Rows != rows {
		t.sess.Resize(cols, rows)
		// Apply immediately so footer and next paint reflect the new grid size.
		t.applyTermSnapshotOnUI(t.sess.Snapshot())
	}
}

// Session returns the underlying user PTY session (nil before OpenOnUI).
func (t *TerminalRail) Session() *termhost.Session { return t.sess }

// OpenOnUI obtains or reuses the workspace's pooled PTY session and starts refresh.
func (t *TerminalRail) OpenOnUI() {
	if t.closed.Load() || t.sess != nil {
		return
	}
	s, err := t.pool.Get(t.cwd)
	if err != nil {
		t.FooterSig.Set("启动终端失败：" + safeErrText(err))
		return
	}
	t.sess = s
	t.snap = s.Snapshot()
	t.ExitedSig.Set(t.snap.Exited)
	t.StatusChip.Set("login shell")
	t.FooterSig.Set(termFooterText(t.cwd, t.snap.Cols, t.snap.Rows, t.snap.Exited))
	go t.refreshWorker(t.sess, t.snap.Version, t.snap.Exited, t.snap.Marked)
}

func (t *TerminalRail) refreshWorker(s *termhost.Session, startVer uint64, startExit bool, startMark string) {
	lastVer, lastExit, lastMark := startVer, startExit, startMark
	lastCols, lastRows := 0, 0
	ticker := time.NewTicker(35 * time.Millisecond)
	defer ticker.Stop()
	for !t.closed.Load() {
		notify := s.Notify()
		select {
		case <-ticker.C:
		case <-notify:
		}
		if t.closed.Load() {
			return
		}
		snap := s.Snapshot()
		if lastCols == 0 {
			lastCols, lastRows = snap.Cols, snap.Rows
		}
		need := snap.Version != lastVer || snap.Exited != lastExit || snap.Marked != lastMark ||
			snap.Cols != lastCols || snap.Rows != lastRows
		if !need {
			continue
		}
		lastCols, lastRows = snap.Cols, snap.Rows
		if !t.post(func() { t.applyTermSnapshotOnUI(snap) }) {
			return // engine closed -> exit pump
		}
		lastVer, lastExit, lastMark = snap.Version, snap.Exited, snap.Marked
	}
}

// CloseOnUI stops this view's refresh loop. It does not terminate the pooled PTY
// unless TerminateSessionOnUI is called explicitly (collapse keeps reading bytes).
func (t *TerminalRail) CloseOnUI() {
	t.closed.Store(true)
}

func (t *TerminalRail) applyTermSnapshotOnUI(snap termhost.Snapshot) {
	if t.closed.Load() {
		return
	}
	t.snap = snap
	if snap.Exited != t.ExitedSig.Peek() {
		t.ExitedSig.Set(snap.Exited)
	}
	if t.StatusChip.Peek() != "login shell" {
		t.StatusChip.Set("login shell")
	}
	if t.IsDarkFn != nil {
		if t.IsDarkFn() {
			t.pal = DarkPalette()
		} else {
			t.pal = LightPalette()
		}
	}
	foot := termFooterText(t.cwd, snap.Cols, snap.Rows, snap.Exited)
	if foot != t.FooterSig.Peek() {
		t.FooterSig.Set(foot)
	}
	if t.gridNode != nil {
		t.gridNode.Repaint() // repaint display list only; zero chat relayout
	}
}

// TerminateUserShellOnUI kills only the user shell process group on a worker.
func (t *TerminalRail) TerminateUserShellOnUI() {
	t.ShowConfirmTermSig.Set(false)
	s := t.sess
	if s == nil {
		return
	}
	go t.terminateWorker(s)
}

func (t *TerminalRail) terminateWorker(s *termhost.Session) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.Terminate(ctx)
	snap := s.Snapshot()
	_ = t.post(func() { t.applyTermSnapshotOnUI(snap) })
}

// RestartUserShellOnUI restarts an exited shell explicitly on a worker.
func (t *TerminalRail) RestartUserShellOnUI() {
	s := t.sess
	if s == nil {
		return
	}
	go t.restartWorker(s)
}

func (t *TerminalRail) restartWorker(s *termhost.Session) {
	err := s.Restart()
	_ = err
	snap := s.Snapshot()
	_ = t.post(func() { t.applyTermSnapshotOnUI(snap) })
}

// BuildNode constructs the Kite rail card once.
func (t *TerminalRail) BuildNode(onToggleClose func()) *kui.Node {
	t.OpenOnUI()
	ime := &railIME{rail: t}

	container := kui.Column().FillWidth().FillHeight().Background(func() kui.Color { return t.reactivePaletteOnUI().BgMain }).Radius(RadiusSurface)
	container.Children(func() {
		// Header row per t-rail header: square-terminal 14 accent + 终端 + login shell chip + 终止 + x close.
		hdr := kui.Row().Height(44).FillWidth().NoShrink().PadXY(12, 8).Gap(8).Align(kui.AlignCenter)
		hdr.Children(func() {
			lucideIcon("square-terminal", 14, func() kui.Color { return t.reactivePaletteOnUI().Accent })
			tt := kui.Text("终端").FontSize(FontMD).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextPrimary })
			medium(tt)
			chip := kui.Row().NoShrink().Align(kui.AlignCenter).PadXY(8, 2).Radius(RadiusPill).Background(func() kui.Color { return t.reactivePaletteOnUI().BgInput })
			chip.Children(func() {
				ct := kui.Text(func() string { return t.StatusChip.Get() }).FontSize(Font2XS).NoShrink().Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextTertiary })
				regular(ct)
			})
			kui.Spacer()
			kui.Show(func() bool { return !t.ExitedSig.Get() }, func() {
				kb := kui.Button("终止").Height(28).PadXY(10, 0).NoShrink().Radius(RadiusItem).FontSize(FontSM).Key("term-terminate")
				kb.Background(func() kui.Color { return t.reactivePaletteOnUI().BgInput })
				kb.Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextPrimary })
				regular(kb)
				kb.OnClick(func() { t.ShowConfirmTermSig.Set(true) })
			})
			closeB := kui.Column().Width(28).Height(28).NoShrink().Pad(0).Radius(RadiusItem).Align(kui.AlignCenter).Justify(kui.JustifyCenter).Background(kui.ColorClear).Focusable(true).Key("term-collapse").Tooltip("收起终端 rail (⌘T)")
			closeB.OnClick(func() {
				t.ShowConfirmTermSig.Set(false)
				if onToggleClose != nil {
					onToggleClose()
				}
			})
			closeB.OnKey(func(ev kui.KeyEvent) bool {
				if ev.Key == "Enter" {
					if onToggleClose != nil {
						onToggleClose()
					}
					return true
				}
				return false
			})
			closeB.Children(func() {
				lucideIcon("x", 15, func() kui.Color { return t.reactivePaletteOnUI().TextSecondary })
			})
		})
		// Confirm-terminate banner (never affects Agent)
		kui.Show(t.ShowConfirmTermSig, func() {
			box := kui.Column().FillWidth().Background(func() kui.Color { return t.reactivePaletteOnUI().WarnSoft }).Radius(RadiusItem).Pad(8).Gap(6).MarginXY(12, 2)
			box.Children(func() {
				kui.Text("终止用户终端？只结束该终端的 shell，不影响 Agent 任务。").FontSize(FontSM).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextPrimary })
				row := kui.Row().Gap(8)
				row.Children(func() {
					kui.Button("确认终止").FontSize(FontSM).Background(func() kui.Color { return t.reactivePaletteOnUI().DiffRed }).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextInverse }).
						Key("term-confirm-kill").OnClick(func() { t.TerminateUserShellOnUI() })
					kui.Button("取消").FontSize(FontSM).OnClick(func() { t.ShowConfirmTermSig.Set(false) })
				})
			})
		})
		// Terminal grid area: outer 4/12/0/12 wrap, inner term-bg r14 with 12/16 inner padding.
		wrap := kui.Column().FillWidth().FillHeight().Grow(1)
		wrap.Style(kui.PaddingLTRB(12, 4, 12, 0))
		wrap.Children(func() {
			g := kui.Column().FillWidth().FillHeight().Background(func() kui.Color { return t.reactivePaletteOnUI().TermBg }).Radius(RadiusModal).Key("term-canvas")
			g.Style(kui.PaddingLTRB(16, 12, 16, 12))
			g.Focusable(true)
			g.IMESurface(ime)
			g.OnPointerDown(func(pe kui.PointerEvent) bool {
				g.Focus()
				return false
			})
			g.OnKey(func(ev kui.KeyEvent) bool {
				return t.onTermKeyOnUI(ev, g)
			})
			g.Draw(func(c *kui.Canvas, r kui.Rect) {
				t.scheduleResizeFromDrawOnUI(r)
				snap := t.snap // plain Go state updated on UI thread; no Signal.Set in Draw
				drawTermGrid(c, r, snap, t.pal, t.fontSize, t.imeMarked)
			})
			t.gridNode = g
		})
		// Exit bar (pg-rail-exited): 终端已退出 · 退出码 N + 重新启动 button.
		kui.Show(t.ExitedSig, func() {
			row := kui.Row().FillWidth().PadXY(12, 6).Gap(8).Align(kui.AlignCenter)
			row.Children(func() {
				code := 0
				if s := t.sess; s != nil {
					code = t.snap.ExitCode
				}
				et := kui.Text(fmt.Sprintf("终端已退出 · 退出码 %d", code)).FontSize(FontXS).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextSecondary })
				_ = et
				kui.Spacer()
				rb := kui.Button("重新启动").Height(28).PadXY(10, 0).Radius(RadiusItem).FontSize(FontSM).Key("term-exit-restart")
				rb.Background(func() kui.Color { return t.reactivePaletteOnUI().BgInput })
				rb.Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextPrimary })
				medium(rb)
				rb.OnClick(func() { t.RestartUserShellOnUI() })
			})
		})
		// Footer
		ft := kui.Row().Height(28).FillWidth().PadXY(12, 6).Gap(8).Align(kui.AlignCenter)
		ft.Children(func() {
			kui.Text(func() string { return t.FooterSig.Get() }).FontSize(FontXS).MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(0).Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextTertiary }).Monospace()
			kui.Text("⌘T").FontSize(FontXS).NoShrink().Foreground(func() kui.Color { return t.reactivePaletteOnUI().TextTertiary })
		})
	})
	return container
}

func (t *TerminalRail) onTermKeyOnUI(ev kui.KeyEvent, node *kui.Node) bool {
	s := t.sess
	if s == nil {
		return false
	}
	if t.ExitedSig.Peek() {
		// Exited terminal never writes to the dead PTY (pg-rail-exited disables input).
		if ev.Mods&kui.ModCmd != 0 || ev.Key == "Escape" {
			return false
		}
		return true
	}
	// Global shortcuts bubble to window root handler.
	if ev.Mods&kui.ModCmd != 0 {
		switch strings.ToLower(ev.Text) {
		case "k", "t":
			return false
		case "n":
			if ev.Mods&kui.ModShift != 0 {
				return false
			}
		}
		if strings.EqualFold(ev.Text, "v") {
			if t.eng != nil {
				clip := t.eng.ReadClipboardText()
				_ = s.PasteText(clip)
			}
			return true
		}
		return false
	}
	tke := KeyEventToTerm(ev)
	if err := s.WriteKey(tke); err != nil {
		return true
	}
	return true
}

type railIME struct{ rail *TerminalRail }

func (m *railIME) IMESurfaceState() kui.IMESurfaceState {
	t := m.rail
	lineH := t.fontSize * 1.6
	cellW := t.fontSize * 0.6
	cur := t.snap.Cursor
	return kui.IMESurfaceState{
		Text:     "",
		SelStart: 0,
		SelEnd:   0,
		Marked:   t.imeMarked,
		Caret:    kui.Rect{X: float64(cur.X) * cellW, Y: float64(cur.Y) * lineH, W: cellW, H: lineH},
		HasCaret: cur.Visible,
	}
}

func (m *railIME) SetMarkedText(text string, selected, replacement kui.TextRange) {
	m.rail.imeMarked = text
	if m.rail.gridNode != nil {
		m.rail.gridNode.Repaint()
	}
	if m.rail.sess != nil {
		m.rail.sess.SetMarked(text)
	}
}

func (m *railIME) UnmarkText() {
	m.rail.imeMarked = ""
	if m.rail.gridNode != nil {
		m.rail.gridNode.Repaint()
	}
	if m.rail.sess != nil {
		m.rail.sess.SetMarked("")
	}
}

func (m *railIME) CommitText(text string, replacement kui.TextRange) {
	m.rail.imeMarked = ""
	if m.rail.gridNode != nil {
		m.rail.gridNode.Repaint()
	}
	if m.rail.sess == nil {
		return
	}
	// Commit clears preedit and sends ONLY committed text to PTY.
	m.rail.sess.SetMarked("")
	_ = m.rail.sess.CommitText(text)
}

// drawTermGrid paints cells using K-CANVAS DrawMonoLine. Wide and narrow runs
// are split so monospace glyph advance never misaligns after CJK characters.
func drawTermGrid(c *kui.Canvas, r kui.Rect, snap termhost.Snapshot, pal Palette, fontSize float64, preedit string) {
	if fontSize <= 0 {
		fontSize = FontXS
	}
	cellW := fontSize * 0.6
	lineH := fontSize * 1.6
	spans := make([]kui.MonoSpan, 0, 256)
	cur := snap.Cursor

	maxRowY := r.Y + r.H
	for rowIdx, row := range snap.Lines {
		baselineY := r.Y + float64(rowIdx)*lineH + lineH*0.78
		if baselineY > maxRowY {
			break
		}
		spans = spans[:0]
		lastSpanWide := false
		maxCols := int(r.W / cellW)
		if maxCols < 0 {
			maxCols = 0
		}
		for col := 0; col < len(row.Cells) && col < maxCols; col++ {
			cell := row.Cells[col]
			if cell.Attr&term.WideTail != 0 {
				continue
			}
			fg := pal.TermColor(cell.FG, false)
			bg := pal.TermColor(cell.BG, true)
			hasBG := cell.BG.Kind() != term.DefaultColor
			if cell.Attr&term.Inverse != 0 {
				fg, bg = bg, fg
				hasBG = true
			}
			if cell.Attr&term.Hidden != 0 {
				cell.R = ' '
			}
			rn := cell.R
			if rn == 0 {
				rn = ' '
			}
			wCells := 1
			if cell.Attr&term.WideHead != 0 {
				wCells = 2
			}
			bold := cell.Attr&term.Bold != 0
			curWide := wCells == 2
			// Split on wide/narrow boundary, style change, or non-contiguous column.
			// Track width kind per span: last.Cells is total span cells, not glyph width.
			if len(spans) > 0 {
				last := &spans[len(spans)-1]
				if last.Col+last.Cells == col && last.Color == fg && last.BG == bg && last.HasBG == hasBG && last.Bold == bold && lastSpanWide == curWide {
					last.Text += string(rn)
					last.Cells += wCells
					continue
				}
			}
			lastSpanWide = curWide
			spans = append(spans, kui.MonoSpan{Col: col, Cells: wCells, Text: string(rn), Color: fg, BG: bg, HasBG: hasBG, Bold: bold})
		}
		// Background default fill for whole row band is already TermBg from node.
		c.DrawMonoLine(r.X, baselineY, lineH, cellW, fontSize, spans)
	}
	// Cursor block (drawn via DrawOver or before text: draw using FillRect in overlay? Keep subtle outline bar)
	if cur.Visible && !snap.Exited && float64(cur.X)*cellW < r.W && float64(cur.Y)*lineH < r.H {
		x := r.X + float64(cur.X)*cellW
		y := r.Y + float64(cur.Y)*lineH
		c.FillRect(kui.Rect{X: x, Y: y, W: 7, H: 13}, pal.TermGreen)
	}
	// Uncommitted IME preedit overlay above cursor line (not in PTY).
	if preedit != "" {
		x := r.X + float64(cur.X)*cellW
		y := r.Y + float64(cur.Y)*lineH
		c.FillRect(kui.Rect{X: x, Y: y, W: float64(len([]rune(preedit))) * cellW, H: lineH}, pal.BgInput)
		c.DrawText(preedit, x, y+lineH*0.78, fontSize, pal.Accent, true)
		c.FillRect(kui.Rect{X: x, Y: y + lineH - 2, W: float64(len([]rune(preedit))) * cellW, H: 1.5}, pal.Accent)
	}
}
