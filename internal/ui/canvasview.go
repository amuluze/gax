package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/amu/gax/internal/canvas"
	"github.com/vivaui/viva/ui"
)

// 画布 rail：.ax 设计稿查看器——页切换、fit 缩放位图、PNG 导出。
// 渲染离屏（canvas 包），视图用 ui.Scroll+ui.Image（与浏览器 rail 同一原语）。

// openCanvasRail 加载 .ax 并进入画布 rail。
func (m *Model) openCanvasRail() {
	doc, err := canvas.LoadCanvasDoc(m.deps.AxPath)
	if err != nil {
		m.budget = "画布加载失败：" + err.Error()
		return
	}
	m.stopRail()
	m.canvasDoc = doc
	m.termOpen = true
	m.canvasPage = 0
	m.canvasPageEl = "0"
	m.canvasZoom = 1 // 相对 fit 的倍率
}

// canvasPagesCount 安全取页数。
func (m *Model) canvasPagesCount() int {
	if m.canvasDoc == nil {
		return 0
	}
	return m.canvasDoc.Pages()
}

// canvasFitScale 计算适配 rail 宽度的比例（rail 420px，留 16 边距）。
func canvasFitScale(boxW float64) float64 {
	const railInner = 404
	if boxW <= 0 {
		return 1
	}
	s := railInner / boxW
	if s > 4 {
		s = 4
	}
	if s < 0.05 {
		s = 0.05
	}
	return s
}

// canvasPanel 渲染画布 rail 内容（在 rail 槽位被调用）。
func (m *Model) canvasPanel() {
	names := make([]string, m.canvasPagesCount())
	for i := range names {
		names[i] = fmt.Sprintf("%d %s", i+1, m.canvasDoc.PageName(i))
	}
	ui.Row().FillWidth().PadX(8).PadY(4).Gap(6).Items(ui.Center).Children(func() {
		ui.Select(&m.canvasPageEl, names, func(s string) string { return s })
		if idx, perr := strconv.Atoi(strings.SplitN(m.canvasPageEl, " ", 2)[0]); perr == nil {
			idx-- // Select 值 "1 首页" → 0 基页序
			if idx < 0 {
				idx = 0
			}
			if idx >= m.canvasPagesCount() {
				idx = m.canvasPagesCount() - 1
			}
			m.canvasPage = idx
		}
		ui.Spacer()
		if ui.Button("−").Ghost().Clicked() {
			if m.canvasZoom > 0.25 {
				m.canvasZoom /= 1.25
			}
		}
		if ui.Button("＋").Ghost().Clicked() {
			if m.canvasZoom < 8 {
				m.canvasZoom *= 1.25
			}
		}
		if ui.Button("导出").Outline().Clicked() {
			if path, err := m.canvasExport(); err != nil {
				m.budget = "导出失败：" + err.Error()
			} else {
				m.budget = "已导出 " + path
			}
		}
	})
	ui.Divider()
	ui.Scroll().Grow(1).Children(func() {
		box, err := m.canvasDoc.LayoutPage(m.canvasPage)
		if err != nil {
			ui.Text("布局失败：" + err.Error()).Muted()
			return
		}
		scale := canvasFitScale(box.W) * m.canvasZoom
		img, err := m.canvasDoc.RenderPage(m.canvasPage, canvas.ThemeDark, scale)
		if err != nil {
			ui.Text("渲染失败：" + err.Error()).Muted()
			return
		}
		bmp := BitmapFromImage(img)
		ui.Image(bmp).Size(float32(bmp.Width), float32(bmp.Height))
	})
}

// canvasExport 把当前页 PNG 写进工作区 .gax-export/。
func (m *Model) canvasExport() (string, error) {
	dir := filepath.Join(m.deps.Workspace.Path, ".gax-export")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	box, err := m.canvasDoc.LayoutPage(m.canvasPage)
	if err != nil {
		return "", err
	}
	scale := canvasFitScale(box.W) * m.canvasZoom
	path := filepath.Join(dir, fmt.Sprintf("page-%02d.png", m.canvasPage+1))
	img, err := m.canvasDoc.RenderPage(m.canvasPage, canvas.ThemeDark, scale)
	if err != nil {
		return "", err
	}
	if err := WritePNG(path, img); err != nil {
		return "", err
	}
	return path, nil
}
