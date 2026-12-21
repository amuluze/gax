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
			m.exportOpen = true
		}
	})
	m.exportModal()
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

// canvasExportDefault 用当前导出参数快捷导出（命令面板入口）。
func (m *Model) canvasExportDefault() (string, error) {
	if m.exportZoom == 0 {
		m.exportZoom = 1
	}
	return m.canvasExport()
}

// canvasExport 把当前页 PNG 写进工作区 .gax-export/（主题/倍率取导出参数）。
func (m *Model) canvasExport() (string, error) {
	dir := filepath.Join(m.deps.Workspace.Path, ".gax-export")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	box, err := m.canvasDoc.LayoutPage(m.canvasPage)
	if err != nil {
		return "", err
	}
	theme := canvas.ThemeDark
	if m.exportLight {
		theme = canvas.ThemeLight
	}
	scale := canvasFitScale(box.W) * m.exportZoom
	path := filepath.Join(dir, fmt.Sprintf("page-%02d-%s.png", m.canvasPage+1, theme))
	img, err := m.canvasDoc.RenderPage(m.canvasPage, theme, scale)
	if err != nil {
		return "", err
	}
	if err := WritePNG(path, img); err != nil {
		return "", err
	}
	return path, nil
}

// exportModal 是导出参数对话框（页随当前选中、主题/倍率可选）。
func (m *Model) exportModal() {
	ui.Modal(&m.exportOpen, "导出 PNG", ui.ModalSpec{Width: 360}, func() {
		ui.Text(fmt.Sprintf("页 %d %s", m.canvasPage+1, m.canvasDoc.PageName(m.canvasPage))).Muted()
		ui.Checkbox(&m.exportLight, "浅色主题")
		ui.TextField(&m.exportZoomStr, "倍率", "1 = fit 基准")
		ui.Row().FillWidth().Gap(6).Children(func() {
			if ui.Button("导出").Outline().Clicked() {
				zoom := 1.0
				if f, err := strconv.ParseFloat(strings.TrimSpace(m.exportZoomStr), 64); err == nil && f > 0 {
					zoom = f
				}
				m.exportZoom = zoom
				m.exportOpen = false
				if path, err := m.canvasExport(); err != nil {
					m.budget = "导出失败：" + err.Error()
				} else {
					m.budget = "已导出 " + path
				}
			}
			if ui.Button("取消").Ghost().Clicked() {
				m.exportOpen = false
			}
		})
	}, nil)
}
