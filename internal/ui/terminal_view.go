package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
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
	post     func(func()) bool // target window Engine().Post (return value checked)
	delivery *UIDelivery       // coalesces full-grid snapshots: at most one in-flight UI apply
	eng      *kui.Engine       // used only in UI-thread callbacks for clipboard; never captured by workers
	pool     *termhost.Pool
	cwd      string
	pal      Palette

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
	done            chan struct{}
	closeOnce       sync.Once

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
		delivery:           NewUIDelivery(post, "terminal-snapshot"),
		eng:                eng,
		pool:               pool,
		cwd:                cwd,
		pal:                pal,
		fontSize:           FontXS,
		done:               make(chan struct{}),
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

func termCellMetrics(fontSize float64) (cellW, lineH float64) {
	if fontSize <= 0 {
		fontSize = FontXS
	}
	return fontSize * 0.6, fontSize * 1.6
}

func (t *TerminalRail) gridSizeForContent(innerW, innerH float64) (int, int) {
	if t.fontSize <= 0 {
		return 80, 24
	}
	cellW, lineH := termCellMetrics(t.fontSize)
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

// contentRectOnUI returns the terminal content box in view coordinates. The
// last painted content rect is authoritative; before the first paint fall back
// to the grid node bounds minus its 16/12 inner padding.
func (t *TerminalRail) contentRectOnUI() kui.Rect {
	if t.lastContentRect.W > 0 && t.lastContentRect.H > 0 {
		return t.lastContentRect
	}
	if t.gridNode != nil {
		b := t.gridNode.Bounds()
		if b.W > 32 && b.H > 24 {
			return kui.Rect{X: b.X + 16, Y: b.Y + 12, W: b.W - 32, H: b.H - 24}
		}
	}
	return kui.Rect{}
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
	go t.refreshWorker(t.sess, t.snap.Revision)
}

// postSnapshotOnUI schedules the latest full-grid snapshot for the UI thread.
// UIDelivery.PostLatest keeps at most one closure in flight, so a burst of PTY
// output coalesces into one apply/repaint instead of queueing every frame.
func (t *TerminalRail) postSnapshotOnUI(snap termhost.Snapshot) bool {
	if t.delivery != nil {
		return t.delivery.PostLatest("terminal-snapshot", snap, func(v any) {
			t.applyTermSnapshotOnUI(v.(termhost.Snapshot))
		})
	}
	if t.post == nil {
		return false
	}
	return t.post(func() { t.applyTermSnapshotOnUI(snap) })
}

func (t *TerminalRail) refreshWorker(s *termhost.Session, startRev uint64) {
	lastRev := startRev
	for {
		select {
		case <-t.done:
			return
		case <-s.Notify():
		}
		if t.closed.Load() {
			return
		}
		snap := s.Snapshot()
		if snap.Revision == lastRev {
			continue
		}
		lastRev = snap.Revision
		if !t.postSnapshotOnUI(snap) {
			return // engine closed -> exit pump
		}
	}
}

// CloseOnUI stops this view's refresh loop. It does not terminate the pooled PTY
// unless TerminateSessionOnUI is called explicitly (collapse keeps reading bytes).
func (t *TerminalRail) CloseOnUI() {
	t.closed.Store(true)
	t.closeOnce.Do(func() {
		if t.done != nil {
			close(t.done)
		}
	})
	if t.delivery != nil {
		t.delivery.Release()
	}
}

func (t *TerminalRail) applyTermSnapshotOnUI(snap termhost.Snapshot) {
	if t.closed.Load() {
		return
	}
	// Reject a snapshot captured before an already-applied Resize/Restart/exit.
	// Without this an older queued closure can overwrite a newer grid and make
	// the next Draw request another resize (visible flicker).
	if snap.Revision != 0 && t.snap.Revision != 0 && snap.Revision < t.snap.Revision {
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
	t.postSnapshotOnUI(s.Snapshot())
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
	t.postSnapshotOnUI(s.Snapshot())
}

// BuildNode constructs the Kite rail card once.
func (t *TerminalRail) BuildNode(onToggleClose func()) *kui.Node {
	t.OpenOnUI()
	ime := &railIME{rail: t}

	// Keep only the inner terminal operation card; no outer surface, header or footer.
	container := kui.Column().FillWidth().FillHeight().Gap(6)
	container.Children(func() {
		// Confirm-terminate banner (never affects Agent)
		kui.Show(t.ShowConfirmTermSig, func() {
			box := kui.Column().FillWidth().Background(func() kui.Color { return t.reactivePaletteOnUI().WarnSoft }).Radius(RadiusItem).Pad(8).Gap(6)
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
		g := kui.Column().FillWidth().FillHeight().Grow(1).Background(func() kui.Color { return t.reactivePaletteOnUI().TermBg }).Radius(RadiusSurface).Key("term-canvas")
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
		// Header actions remain reachable from the terminal card's context menu.
		g.ContextMenu(
			kui.MenuItem{Title: "终止用户终端", OnClick: func() { t.ShowConfirmTermSig.Set(true) }},
			kui.MenuItem{Title: "收起终端", Shortcut: "⌘T", OnClick: func() {
				if onToggleClose != nil {
					onToggleClose()
				}
			}},
		)
		t.gridNode = g
		// Exit bar (pg-rail-exited): 终端已退出 · 退出码 N + 重新启动 button.
		kui.Show(t.ExitedSig, func() {
			row := kui.Row().FillWidth().PadXY(4, 2).Gap(8).Align(kui.AlignCenter)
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
	cellW, lineH := termCellMetrics(t.fontSize)
	cur := t.snap.Cursor
	// Caret is in view coordinates (Kite maps it to the window/screen without
	// adding node origin), so include the terminal content-box origin.
	box := t.contentRectOnUI()
	return kui.IMESurfaceState{
		Text:     "",
		SelStart: 0,
		SelEnd:   0,
		Marked:   t.imeMarked,
		Caret: kui.Rect{
			X: box.X + float64(cur.X)*cellW,
			Y: box.Y + float64(cur.Y)*lineH,
			W: cellW,
			H: lineH,
		},
		HasCaret: cur.Visible && !t.snap.Exited,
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
	cellW, lineH := termCellMetrics(fontSize)
	spans := make([]kui.MonoSpan, 0, 256)
	cur := snap.Cursor

	maxRowY := r.Y + r.H
	maxCols := int(r.W / cellW)
	if maxCols < 0 {
		maxCols = 0
	}
	// Draw the block cursor before text so the glyph under it stays visible:
	// the cursor cell's span is recolored to TermBg below.
	cursorRow, cursorCol := -1, -1
	if cur.Visible && !snap.Exited && cur.X >= 0 && cur.Y >= 0 &&
		float64(cur.X)*cellW < r.W && float64(cur.Y)*lineH < r.H {
		cursorRow, cursorCol = cur.Y, cur.X
		x := r.X + float64(cur.X)*cellW
		y := r.Y + float64(cur.Y)*lineH
		curW := fontSize * (7.0 / 11.0)
		curH := fontSize * (13.0 / 11.0)
		if curH > lineH {
			curH = lineH
		}
		c.FillRect(kui.Rect{X: x, Y: y + (lineH-curH)/2, W: curW, H: curH}, pal.TermGreen)
	}
	for rowIdx, row := range snap.Lines {
		baselineY := r.Y + float64(rowIdx)*lineH + lineH*0.78
		if baselineY > maxRowY {
			break
		}
		spans = spans[:0]
		lastSpanWide := false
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
			if rowIdx == cursorRow && col <= cursorCol && cursorCol < col+wCells {
				fg = pal.TermBg
				hasBG = false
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
	// Uncommitted IME preedit overlay above cursor line (not in PTY).
	if preedit != "" {
		x := r.X + float64(cur.X)*cellW
		y := r.Y + float64(cur.Y)*lineH
		c.FillRect(kui.Rect{X: x, Y: y, W: float64(len([]rune(preedit))) * cellW, H: lineH}, pal.BgInput)
		c.DrawText(preedit, x, y+lineH*0.78, fontSize, pal.Accent, true)
		c.FillRect(kui.Rect{X: x, Y: y + lineH - 2, W: float64(len([]rune(preedit))) * cellW, H: 1.5}, pal.Accent)
	}
}
