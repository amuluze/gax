package ui

import (
	"fmt"
	"strings"

	"github.com/amu/gax/internal/rails"
	"github.com/amu/gax/internal/term"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/codeeditor"
	"github.com/vivaui/viva/window"
)

// 本文件实现终端 rail 面板：term 引擎单元格 → gfx 单宽文本 run 渲染；
// 键盘经 EncodeKeyEvent 进 PTY（用户通道语义：免审批不沙箱）。
// 布局语言对齐 motty 终端面板（深底、单宽网格、光标格反显）。

const (
	termFontSize = 13
	termLineH    = 18
	termPadX     = 8
	termPadY     = 6
	paletteANSI  = 16
)

// TermView 是终端 rail 的模型与画布（一实例一处使用）。
type TermView struct {
	canvas codeeditor.Canvas
	rail   *rails.Session
	// repaint 由外部在 rail.Wake() 时投递到窗口线程调用（触发重帧）。
	repaint func()
}

// NewTermView 构造；repaint 在 PTY 输出后被调（窗口线程投递由调用方负责）。
func NewTermView(repaint func()) *TermView {
	v := &TermView{repaint: repaint}
	v.canvas = codeeditor.Canvas{
		Role:    gfx.RoleTerminal,
		Draw:    v.draw,
		Key:     v.key,
		Scroll:  v.scroll,
		Pointer: v.pointer,
		Text:    v.text,
	}
	return v
}

// View 声明终端面板（label 供辅助技术）。
func (v *TermView) View(label string, rail *rails.Session) ui.Box {
	if rail != v.rail {
		v.rail = rail
	}
	return codeeditor.CanvasView(label, &v.canvas)
}

// ---- 渲染 ----

// ansiPalette 是 16 色 ANSI 调色板（深底友好的常用值）。
var ansiPalette = [paletteANSI][3]uint8{
	{0x00, 0x00, 0x00}, {0xcd, 0x31, 0x31}, {0x2e, 0xcc, 0x40}, {0xcd, 0xc5, 0x0c},
	{0x34, 0x65, 0xa4}, {0xb0, 0x53, 0x89}, {0x37, 0xa8, 0xa8}, {0xd0, 0xd0, 0xd0},
	{0x55, 0x55, 0x55}, {0xff, 0x55, 0x55}, {0x39, 0xdd, 0x58}, {0xff, 0xe0, 0x6e},
	{0x6e, 0x9e, 0xd8}, {0xd7, 0x83, 0xd7}, {0x5f, 0xd7, 0xd7}, {0xff, 0xff, 0xff},
}

// termColor 把 term.Color 解析为 gfx.Color；default 用 fallback。
func termColor(c term.Color, fallback gfx.Color) gfx.Color {
	switch c.Kind() {
	case term.TrueColor:
		return gfx.RGB(uint8(c>>16), uint8(c>>8), uint8(c))
	case term.PaletteColor:
		r, g, b := term.Resolve(c.Index(), &ansiPalette)
		return gfx.RGB(r, g, b)
	default:
		return fallback
	}
}

func (v *TermView) draw(d *ui.DrawContext) {
	if v.rail == nil {
		return
	}
	rect := d.Rect
	d.Canvas.Fill(rect, d.Theme.Background)

	v.rail.View(func(t *term.Terminal) { v.drawLocked(d, t) })
	// 死会话提示条。
	if v.rail.IsDead() {
		banner := "（会话已结束）"
		runes := len([]rune(banner))
		d.Canvas.LabelRuns(banner, gfx.Rect{X: rect.X + termPadX, Y: rect.Y,
			Width: rect.Width, Height: termLineH},
			gfx.TextStyle{Size: termFontSize, Color: d.Theme.Muted, Mono: true}, monoCellWidth(termFontSize),
			[]gfx.TextRun{{Column: 0, Cells: int32(runes), Color: d.Theme.Muted}})
	}
}

// drawLocked 在会话锁内绘制引擎网格（paint 原语不回调会话）。
func (v *TermView) drawLocked(d *ui.DrawContext, t *term.Terminal) {
	rect := d.Rect
	theme := d.Theme
	cols, rows := t.Size()
	if cols == 0 || rows == 0 {
		return
	}
	// 图片解码 job 落位（帧线程职责；有进展说明还有未 apply 的，催一帧）。
	if t.ApplyImages() {
		v.repaint()
	}
	cellW := monoCellWidth(termFontSize)
	lineH := float32(termLineH)
	visible := int(rect.Height) / termLineH
	if visible > rows {
		visible = rows
	}
	viewOff := t.ViewOffset()
	cursor := t.Cursor()

	defaultFG := theme.Foreground
	// in-cells 图片（sixel/iterm）垫在文字下面。
	v.drawImages(d.Canvas, t, rect, viewOff, visible, cellW, lineH, true)
	for row := 0; row < visible; row++ {
		lineIdx := viewOff + row
		trow := t.Row(lineIdx)
		bounds := gfx.Rect{X: rect.X + termPadX, Y: rect.Y + float32(row)*lineH,
			Width: rect.Width - 2*termPadX, Height: lineH}
		v.paintRow(d.Canvas, trow, cols, bounds, cellW, defaultFG, theme.Background,
			cursor.Y == lineIdx, cursor.X)
	}
	// kitty 图片浮在文字上面（引擎语义：显式 delete 才移除）。
	v.drawImages(d.Canvas, t, rect, viewOff, visible, cellW, lineH, false)
}

// drawImages 上屏终端图片（kitty/sixel/iterm 解析产物）。
// inCells=true 画占格图（垫文字下），否则画浮动图。锚定行不可见时跳过；
// 越界部分用 Clip 切掉。
func (v *TermView) drawImages(canvas *gfx.Canvas, t *term.Terminal, rect gfx.Rect,
	viewOff, visible int, cellW, lineH float32, inCells bool) {
	placements := t.Images()
	if len(placements) == 0 {
		return
	}
	canvas.Clip(rect)
	defer canvas.Unclip()
	for _, p := range placements {
		if p.Cells != inCells || p.Image == nil || len(p.Image.Pix) == 0 {
			continue
		}
		rel, ok := t.ImageRow(p.LineID)
		if !ok || rel < 0 || rel >= visible {
			continue // 锚定行在视口外：图片完全不可见
		}
		wPx := float32(p.WidthPixels)
		hPx := float32(p.HeightPixels)
		if p.HeightCells > 0 {
			hPx = float32(p.HeightCells) * lineH
		}
		if p.WidthCells > 0 {
			wPx = float32(p.WidthCells) * cellW
		}
		if wPx <= 0 || hPx <= 0 {
			wPx = float32(p.Image.Width)
			hPx = float32(p.Image.Height)
		}
		bitmap := gfx.Bitmap{Pix: p.Image.Pix, Width: p.Image.Width,
			Height: p.Image.Height, Stride: p.Image.Stride, ID: p.Image.ID, Version: 1}
		bounds := gfx.Rect{X: rect.X + termPadX + float32(p.Column)*cellW,
			Y: rect.Y + float32(rel)*lineH, Width: wPx, Height: hPx}
		if sw, sh := float32(p.SourceWidth), float32(p.SourceHeight); sw > 0 && sh > 0 {
			canvas.DrawBitmapRegion(bitmap,
				gfx.Rect{X: float32(p.SourceX), Y: float32(p.SourceY), Width: sw, Height: sh}, bounds)
		} else {
			canvas.DrawBitmap(bitmap, bounds)
		}
	}
}

// paintRow 把一行单元格按同样式分组画成 runs。
func (v *TermView) paintRow(canvas *gfx.Canvas, trow term.Row, cols int,
	bounds gfx.Rect, cellW float32, defaultFG, defaultBG gfx.Color,
	isCursorRow bool, cursorCol int) {
	text := make([]rune, 0, cols)
	var runs []gfx.TextRun
	runStart := -1
	runCells := int32(0)
	var runStyle cellStyle

	flush := func() {
		if runStart < 0 {
			return
		}
		if len(text) > 0 {
			runs = append(runs, gfx.TextRun{
				Column:    int32(runStart),
				Cells:     runCells,
				Color:     runStyle.fg,
				Weight:    runStyle.weight,
				Underline: runStyle.underline,
			})
			text = text[:0]
		}
		runStart = -1
		runCells = 0
	}

	startRun := func(col int, style cellStyle) {
		runStart = col
		runCells = 0
		runStyle = style
	}

	for col := range cols {
		var cell term.Cell
		if col < len(trow.Cells) {
			cell = trow.Cells[col]
		}
		style := resolveStyle(cell, defaultFG, defaultBG)
		wide := cell.Attr&term.WideHead != 0
		tail := cell.Attr&term.WideTail != 0
		blank := cell.R == 0 || cell.R == ' ' || tail
		if isCursorRow && col == cursorCol {
			// 光标格：反显。
			style.fg, style.bg = style.bg, style.fg
			if style.bg == defaultBG {
				style.bg = defaultFG
			}
		}
		if style.bg != defaultBG {
			w := cellW
			if wide {
				w = cellW * 2
			}
			canvas.Fill(gfx.Rect{X: bounds.X + float32(col)*cellW, Y: bounds.Y,
				Width: w, Height: bounds.Height}, style.bg)
		}
		if blank {
			flush()
			continue
		}
		if runStart < 0 {
			startRun(col, style)
		} else if style != runStyle {
			flush()
			startRun(col, style)
		}
		text = append(text, cell.R)
		if wide {
			runCells += 2
		} else {
			runCells++
		}
	}
	flush()
	if len(runs) == 0 {
		return
	}
	value := string(text)
	if value == "" {
		return
	}
	canvas.LabelRunsWithIdentity(gfx.TextIdentity{Owner: 1, Item: trow.ID},
		value, bounds, gfx.TextStyle{Size: termFontSize, Color: defaultFG, Mono: true},
		cellW, runs)
}

type cellStyle struct {
	fg        gfx.Color
	bg        gfx.Color
	weight    float32
	underline bool
}

func resolveStyle(cell term.Cell, defaultFG, defaultBG gfx.Color) cellStyle {
	s := cellStyle{fg: termColor(cell.FG, defaultFG), bg: termColor(cell.BG, defaultBG), weight: 400}
	if cell.Attr&term.Bold != 0 {
		s.weight = 700
	}
	if cell.Attr&term.Dim != 0 {
		s.fg = s.fg.WithAlpha(0.6)
	}
	s.underline = cell.Attr&term.Underline != 0
	return s
}

// monoCellWidth 是单宽字体格宽（与 viva MonoCellSize 对齐的近似值）。
func monoCellWidth(size float32) float32 {
	return size * 0.6
}

// ---- 输入 ----

func (v *TermView) key(event gfx.KeyEvent) gfx.EventResult {
	if v.rail == nil || v.rail.IsDead() {
		return gfx.EventResult{}
	}
	var data []byte
	v.rail.View(func(t *term.Terminal) {
		data = term.EncodeKeyEventWithModifyOtherKeys(event, t.KeyboardFlags(),
			t.ModifyOtherKeys(), false, '\x7f')
	})
	if len(data) > 0 {
		_, _ = v.rail.Write(data)
		return gfx.EventResult{Handled: true}
	}
	return gfx.EventResult{}
}

func (v *TermView) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if v.rail == nil {
		return gfx.EventResult{}
	}
	if event.DeltaY != 0 {
		v.rail.View(func(t *term.Terminal) { t.Scroll(-int(event.DeltaY)) })
		if v.repaint != nil {
			v.repaint()
		}
	}
	return gfx.EventResult{Handled: true}
}

func (v *TermView) pointer(event gfx.PointerEvent) gfx.EventResult {
	// 点击聚焦由控件层处理；此处消费按下避免穿透。
	return gfx.EventResult{Handled: event.Kind == gfx.PointerDown}
}

// text 给平台输入法一个终端编辑面（RoleTerminal：preedit 覆盖光标格）。
func (v *TermView) text(context window.TextInputContext) *window.TextInput {
	if v.rail == nil {
		return nil
	}
	var cur term.Cursor
	v.rail.View(func(t *term.Terminal) { cur = t.Cursor() })
	cellW := monoCellWidth(termFontSize)
	context.Terminal = true
	context.NavigationKeys = true
	context.Bounds = gfx.Rect{
		X:      context.Bounds.X + float32(cur.X)*cellW,
		Y:      context.Bounds.Y + float32(cur.Y)*termLineH,
		Width:  cellW * 12,
		Height: termLineH,
	}
	return &window.TextInput{
		OnEvent: func(e window.TextEvent) (window.TextState, error) {
			switch e.Kind {
			case window.TextInsert, window.TextPaste:
				if e.Text != "" {
					_, _ = v.rail.Write([]byte(e.Text))
				}
				return window.TextState{}, nil
			default:
				return window.TextState{}, nil
			}
		},
	}
}

// StatusLine 是 rail 底部状态（shell 名与尺寸）。
func (v *TermView) StatusLine() string {
	if v.rail == nil {
		return "终端未启动"
	}
	var cols, rows int
	v.rail.View(func(t *term.Terminal) { cols, rows = t.Size() })
	return fmt.Sprintf("%s · %dx%d", v.rail.ShellPath(), cols, rows)
}

// unused 防误删提示（strings 供未来 gutter 使用）。
var _ = strings.TrimSpace
