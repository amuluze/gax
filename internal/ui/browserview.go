package ui

import (
	"strings"

	"github.com/amu/gax/internal/rails"
	"github.com/vivaui/viva/ui"
)

// BrowserView 浏览器 rail 视图：URL 行 + screencast 位图（ui.Scroll 原生滚动）。
// P3c 范围为查看器：导航/历史/停止 + 帧显示；指针与键盘透传页面后置 P6
// （Viva 命中坐标透传需要事件 pass 里的全局指针位置，本期不做假实现）。
type BrowserView struct {
	b       *rails.BrowserSession
	urlEdit string
}

// NewBrowserView 装配视图。
func NewBrowserView(b *rails.BrowserSession) *BrowserView {
	return &BrowserView{b: b, urlEdit: b.URL()}
}

// URLBar 渲染地址输入框（导航由外层「前往」按钮触发）。
func (v *BrowserView) URLBar() {
	ui.TextField(&v.urlEdit, "地址", "example.com 或 https://…")
}

// NavigateCurrent 导航到地址框当前内容。
func (v *BrowserView) NavigateCurrent() {
	if target := strings.TrimSpace(v.urlEdit); target != "" {
		_ = v.b.Navigate(target)
	}
}

// Page 渲染页面位图区：原始像素尺寸，Scroll 提供内容滚动。
func (v *BrowserView) Page() {
	bmp := v.b.Bitmap()
	if bmp.Width <= 0 {
		ui.Text("等待页面帧…").Muted()
		return
	}
	ui.Image(bmp).Size(float32(bmp.Width), float32(bmp.Height))
}
