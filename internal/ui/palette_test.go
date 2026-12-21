package ui

import (
	"strings"
	"testing"

	"github.com/amu/gax/internal/provider"
	"github.com/vivaui/viva/app"
)

// TestPaletteCommands 命令面板：⌘K 状态开 → Modal 渲染命令集、过滤生效、
// 命令执行器（与按钮同一 run 闭包）生效。Modal 内按钮点击路由依赖窗口
// 事件层，headless Driver 未模拟——执行侧直接调 run（与按钮同闭包）。
func TestPaletteCommands(t *testing.T) {
	deps, _, _ := newUIDeps(t, provider.DefaultDemoScript())
	deps.AxPath = deps.Workspace.Path + "/mini.ax"
	m := NewModel(deps)
	delivery := &app.Delivery{}
	m.delivery = delivery
	m.split.Pos = 220
	driver := openDriver(t, m, delivery)
	paintN(t, driver, 2)

	// 直开面板（快捷键注册属窗口面，状态开即同一渲染路径）。
	m.paletteOpen = true
	paintN(t, driver, 2)

	var labels []string
	for _, h := range driver.Snapshot().Hits {
		labels = append(labels, h.Label)
	}
	joined := strings.Join(labels, "|")
	for _, want := range []string{"新会话", "终端 rail", "画布 rail"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("命令缺失 %q: %v", want, labels)
		}
	}

	// 过滤：query=画布 → 只剩画布命令。
	m.paletteQuery = "画布"
	paintN(t, driver, 2)
	joined = ""
	for _, h := range driver.Snapshot().Hits {
		joined += h.Label + "|"
	}
	if strings.Contains(joined, "终端 rail") {
		t.Fatalf("过滤后仍见终端 rail: %s", joined)
	}
	if !strings.Contains(joined, "画布 rail") {
		t.Fatalf("过滤后丢画布 rail: %s", joined)
	}

	// 执行「新会话」：直接跑同源 run 闭包（按钮点击的就是它）。
	before := m.sessID
	for _, cmd := range m.paletteCommands() {
		if cmd.label == "新会话" {
			m.paletteOpen = false
			cmd.run()
		}
	}
	paintN(t, driver, 2)
	if m.sessID == before || m.sessID == "" {
		t.Fatalf("新会话未切换: %q", m.sessID)
	}
	// store 里确有新会话行。
	if len(m.rows) < 1 {
		t.Fatalf("rows = %d, want ≥1", len(m.rows))
	}
	if m.paletteOpen {
		t.Fatal("执行后面板应关闭")
	}
}
