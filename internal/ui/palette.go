package ui

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// 命令面板：⌘K 呼出，查询过滤，条目与侧栏/顶栏动作同源（同一 Model 方法）。

// paletteCommand 是一条可执行命令。
type paletteCommand struct {
	label string
	run   func()
}

// paletteCommands 汇集当前模型可用命令（随 rail 状态增减）。
func (m *Model) paletteCommands() []paletteCommand {
	cmds := []paletteCommand{
		{"新会话", func() { m.newSession() }},
	}
	if m.termOpen {
		cmds = append(cmds, paletteCommand{"关闭 rail", func() { m.stopRail() }})
	} else {
		cmds = append(cmds,
			paletteCommand{"终端 rail", func() { m.openTerminalRail() }},
		)
		if m.browser == nil {
			cmds = append(cmds, paletteCommand{"浏览器 rail", func() { m.openBrowserRail("about:blank") }})
		}
		if m.canvasDoc == nil && m.deps.AxPath != "" {
			cmds = append(cmds, paletteCommand{"画布 rail", func() { m.openCanvasRail() }})
		}
	}
	if m.list.Selected() >= 0 && m.list.Selected() < len(m.rows) {
		cmds = append(cmds,
			paletteCommand{"分支选中会话", func() {
				if _, err := m.branchSelected("branch"); err != nil {
					m.budget = "分支失败：" + err.Error()
				}
			}},
			paletteCommand{"重试选中会话", func() {
				if _, err := m.branchSelected("retry"); err != nil {
					m.budget = "重试失败：" + err.Error()
				}
			}},
		)
	}
	if m.canvasDoc != nil {
		cmds = append(cmds, paletteCommand{"导出当前页 PNG（默认参数）", func() {
			if path, err := m.canvasExportDefault(); err != nil {
				m.budget = "导出失败：" + err.Error()
			} else {
				m.budget = "已导出 " + path
			}
		}})
	}
	return cmds
}

// paletteActions 注册页面级快捷键（⌘K 呼出面板）。每个 paint 声明一次。
func (m *Model) paletteActions() {
	ui.Actions(ui.Action{
		Label: "命令面板",
		Key:   ui.ActionKey{Modifiers: gfx.ModifierMeta, Key: "k"},
		Run:   func() { m.paletteOpen = true },
	})
}

// paletteModal 渲染命令面板（查询框 + 过滤命令列表）。
func (m *Model) paletteModal() {
	ui.Modal(&m.paletteOpen, "命令面板", ui.ModalSpec{Width: 420}, func() {
		ui.TextField(&m.paletteQuery, "过滤", "输入命令名…")
		query := strings.ToLower(strings.TrimSpace(m.paletteQuery))
		for _, cmd := range m.paletteCommands() {
			if query != "" && !strings.Contains(strings.ToLower(cmd.label), query) {
				continue
			}
			if ui.Button(cmd.label).Outline().Clicked() {
				m.paletteOpen = false
				cmd.run()
			}
		}
	}, nil)
}
