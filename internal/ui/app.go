// Package ui 实现 gax 的 Viva 窗口壳：左会话侧栏 / 中央 chat 流（流式
// markdown + 工具卡片）/ 底部 composer / 审批弹窗。布局语言参照 motty
// 工作台（紧凑密度、1px 分隔、Card 底侧栏），主题取 axiom 暗色基调（DarkTheme）。
package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"github.com/vivaui/viva/ui/markdown"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/canvas"
	"github.com/amu/gax/internal/provider"
	"github.com/amu/gax/internal/rails"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/internal/tool"
	"github.com/amu/gax/internal/workspace"
)

// Deps 是窗口模式的外部依赖。
type Deps struct {
	Workspace      *workspace.Root
	Registry       *tool.MapRegistry
	Store          *store.Store
	Transport      agent.Transport
	Limits         agent.Limits
	WorkspaceLabel string
	ModelLabel     string
	// SSHRegistryPath 为空用默认 ~/.gax/ssh-hosts.json（测试注入）。
	SSHRegistryPath string
	// ProfilesPath 为空用默认 ~/.gax/provider-profiles.json（测试注入）。
	ProfilesPath string
	// AxPath 非空 = 画布 rail 可用（.ax 设计稿路径）。
	AxPath string
}

// chatItem 是 chat 流的一个渲染项。
type chatItem struct {
	role   agent.Role
	text   string // user 纯文本 / tool 输出
	md     *markdown.State
	tool   string
	callID string // 工具卡与进度事件的匹配键
	isErr  bool
	live   bool // 正在流式
}

type approvalAnswer int

const (
	answerAllow approvalAnswer = iota
	answerDeny
)

// Model 是窗口模型（仅窗口线程读写；流事件经 Delivery.Post 进来）。
type Model struct {
	deps     Deps
	delivery *app.Delivery

	input   string
	running bool
	cancel  func()

	items   []*chatItem
	budget  string
	history []agent.Message
	sessID  string

	split  ui.SplitterState
	list   ui.ListState
	rows   []store.Session
	depths []int

	termOpen     bool
	termRail     *rails.Session
	termView     *TermView
	browser      *rails.BrowserSession
	browserView  *BrowserView
	canvasDoc    *canvas.CanvasDoc
	canvasPage   int
	canvasPageEl string
	canvasZoom   float64

	paletteOpen  bool
	paletteQuery string

	exportOpen    bool
	exportLight   bool
	exportZoom    float64
	exportZoomStr string

	settingsOpen  bool
	profiles      []provider.Profile
	profilesSel   int
	formProfileID string
	formProvider  string
	formEndpoint  string
	formModelID   string
	formSecret    string

	sshReg      *rails.HostRegistry
	sshHosts    []rails.SSHHost
	sshSelected string
	sshAddOpen  bool
	sshName     string
	sshUser     string
	sshHostStr  string
	sshPort     string

	approvalOpen bool
	approvalSeen bool
	approvalText string
	approvalCh   chan approvalAnswer
}

// NewModel 构造窗口模型。
func NewModel(deps Deps) *Model {
	return &Model{deps: deps, budget: "就绪 · bash 在 seatbelt 沙箱内 · 标准模式逐次审批"}
}

// Run 阻塞运行窗口主循环。
func Run(deps Deps) error {
	m := NewModel(deps)
	delivery := &app.Delivery{}
	m.delivery = delivery
	m.termView = NewTermView(func() { m.post(func() {}) })
	defer m.stopRail()
	theme := gfx.DarkTheme()
	return desktop.Run(app.Config{
		Title:    "gax",
		Width:    1180,
		Height:   780,
		Delivery: delivery,
	}, ui.PageConfig{View: m.page, Theme: &theme})
}

// post 把 fn 交给窗口线程（headless 时同线程直调）。
func (m *Model) post(fn func()) {
	if m.delivery != nil {
		m.delivery.Post(fn)
		return
	}
	fn()
}

// page 声明窗口内容（每帧执行，仅窗口线程）。
func (m *Model) page() {
	m.paletteActions()
	theme := ui.PageTheme()
	ui.Column().Fill().Children(func() {
		// 顶条（motty 顶栏语言：细条、名字 + 上下文）。
		ui.Row().FillWidth().PadX(12).PadY(8).Gap(8).Items(ui.Center).
			Background(theme.Card).Children(func() {
			ui.Text("gax").Bold()
			ui.Text(m.deps.WorkspaceLabel).Muted()
			ui.Spacer()
			label := "终端"
			if m.termOpen && m.browser == nil {
				label = "终端 ✓"
			}
			if ui.Button(label).Outline().Clicked() {
				m.toggleRail()
			}
			bLabel := "浏览器"
			if m.termOpen && m.browser != nil {
				bLabel = "浏览器 ✓"
			}
			if ui.Button(bLabel).Outline().Clicked() {
				if m.termOpen && m.browser != nil {
					m.stopRail()
				} else {
					m.openBrowserRail("about:blank")
				}
			}
			if m.deps.AxPath != "" {
				cLabel := "画布"
				if m.canvasDoc != nil {
					cLabel = "画布 ✓"
				}
				if ui.Button(cLabel).Outline().Clicked() {
					if m.canvasDoc != nil {
						m.canvasDoc = nil
					} else {
						m.openCanvasRail()
					}
				}
			}
			m.settingsButton()
			ui.Text("标准模式").Muted()
		})
		ui.Divider()

		ui.Row().Fill().Children(func() {
			// 左侧栏：会话列表（Card 底，motty 文件面板语言）。
			ui.Column().Width(m.split.Pos).Background(theme.Card).Children(func() {
				ui.Row().FillWidth().PadX(12).PadY(8).Children(func() {
					ui.Text("会话").Bold()
				})
				ui.Divider()
				ui.List(&m.list, len(m.rows), m.sessionRow).Grow(1).Label("会话列表")
				ui.Divider()
				ui.Row().FillWidth().PadX(8).PadY(6).Gap(6).Children(func() {
					if ui.Button("分支").Outline().Clicked() {
						if _, err := m.branchSelected("branch"); err != nil {
							m.budget = "分支失败：" + err.Error()
						}
					}
					if ui.Button("重试").Outline().Clicked() {
						if _, err := m.branchSelected("retry"); err != nil {
							m.budget = "重试失败：" + err.Error()
						}
					}
					if ui.Button("新会话").Outline().Clicked() {
						m.newSession()
					}
				})
				ui.Divider()
				ui.Row().FillWidth().PadX(12).PadY(8).Children(func() {
					ui.Wrap(m.deps.ModelLabel)
				})
			})
			ui.Splitter(&m.split).Mins(160, 400).Label("调整侧栏宽度")
			m.chatPane(theme)
		})

		ui.Divider()
		ui.Row().FillWidth().PadX(12).PadY(6).Children(func() {
			ui.Wrap(m.budget)
		})
	})
	m.approvalDialog()
	m.paletteModal()
	m.settingsModal()
}

func (m *Model) sessionRow(r ui.ListRow) {
	theme := ui.PageTheme()
	r.Element.Pad(6).PadX(12).Hover(ui.Look{}.Background(theme.Hover))
	if r.Index == m.list.Selected() {
		r.Element.Background(theme.Hover)
	}
	title := m.rows[r.Index].Title
	if title == "" {
		title = "（无标题）"
	}
	// 树缩进 + 分支类型标记。
	if r.Index < len(m.depths) {
		depth := m.depths[r.Index]
		if depth > 0 {
			title = strings.Repeat("    ", depth) + "└ " + title
		}
	}
	if r.Index < len(m.rows) {
		switch m.rows[r.Index].BranchKind {
		case "retry":
			title += " ⟳"
		case "branch":
			title += " ⑂"
		}
	}
	ui.Wrap(title)
}

// chatPane 是中央 chat 流 + composer。
func (m *Model) chatPane(theme *ui.Theme) {
	// 终端 rail：用户通道（login shell，不沙箱不审批）。
	if m.termOpen {
		ui.Row().Grow(1).Children(func() {
			m.chatColumn(theme)
			ui.Divider()
			ui.Column().Width(420).Background(theme.Background).Children(func() {
				// SSH 主机行：选择已注册主机连接；添加表单可展开。
				ui.Row().FillWidth().PadX(8).PadY(6).Gap(6).Items(ui.Center).Children(func() {
					names := make([]string, len(m.sshHosts))
					for i, h := range m.sshHosts {
						names[i] = h.Name
					}
					if len(names) > 0 {
						ui.Select(&m.sshSelected, names, func(s string) string { return s })
					} else {
						ui.Text("无已注册主机").Muted()
					}
					if ui.Button("连接").Outline().Clicked() {
						for _, h := range m.sshHosts {
							if h.Name == m.sshSelected {
								m.connectSSH(h)
								break
							}
						}
					}
					if ui.Button("添加主机").Outline().Clicked() {
						m.sshAddOpen = !m.sshAddOpen
					}
					ui.Spacer()
				})
				if m.sshAddOpen {
					ui.Column().FillWidth().PadX(8).PadY(4).Gap(4).Children(func() {
						ui.TextField(&m.sshName, "名称", "prod")
						ui.TextField(&m.sshUser, "用户名", "deploy")
						ui.TextField(&m.sshHostStr, "主机", "10.0.0.1")
						ui.TextField(&m.sshPort, "端口（可选）", "22")
						ui.Row().FillWidth().Gap(6).Children(func() {
							if ui.Button("保存").Clicked() {
								port, _ := strconv.Atoi(strings.TrimSpace(m.sshPort))
								err := m.sshReg.Add(rails.SSHHost{
									Name: strings.TrimSpace(m.sshName),
									User: strings.TrimSpace(m.sshUser),
									Host: strings.TrimSpace(m.sshHostStr),
									Port: port,
								})
								if err != nil {
									m.budget = "保存主机失败：" + err.Error()
								} else {
									m.sshAddOpen = false
									m.sshName, m.sshUser, m.sshHostStr, m.sshPort = "", "", "", ""
									m.sshHosts = m.loadHosts()
								}
							}
							if ui.Button("取消").Outline().Clicked() {
								m.sshAddOpen = false
							}
						})
					})
				}
				ui.Divider()
				if m.canvasDoc != nil {
					// 画布 rail：页切换 + 缩放 + 导出 + 位图。
					m.canvasPanel()
				} else if m.browser != nil {
					// 浏览器 rail：导航行 + 页面位图（查看器）。
					ui.Row().FillWidth().PadX(8).PadY(4).Gap(6).Items(ui.Center).Children(func() {
						if ui.Button("←").Ghost().Clicked() {
							_ = m.browser.Back()
						}
						if ui.Button("→").Ghost().Clicked() {
							_ = m.browser.Forward()
						}
						if ui.Button("✕").Ghost().Clicked() {
							_ = m.browser.StopLoading()
						}
						m.browserView.URLBar()
						if ui.Button("前往").Outline().Clicked() {
							m.browserView.NavigateCurrent()
						}
						if ui.Button("⟳").Ghost().Clicked() {
							_ = m.browser.Navigate(m.browser.URL())
						}
					})
					ui.Divider()
					ui.Scroll().Grow(1).Children(func() {
						m.browserView.Page()
					})
				} else {
					ui.Scroll().Grow(1).Children(func() {
						m.termView.View("终端", m.termRail).Grow(1)
					})
				}
				ui.Divider()
				ui.Row().FillWidth().PadX(8).PadY(4).Children(func() {
					if m.canvasDoc != nil {
						ui.Text(clipRunes(m.canvasDoc.PageName(m.canvasPage), 48)).Muted()
					} else if m.browser != nil {
						ui.Text(clipRunes(m.browser.URL(), 48)).Muted()
					} else {
						ui.Text(m.termView.StatusLine()).Muted()
					}
					ui.Spacer()
					if ui.Button("关闭").Outline().Clicked() {
						m.stopRail()
					}
				})
			})
		})
		return
	}
	m.chatColumn(theme)
}

// chatColumn 是聊天主列（chatPane 的非 rail 形态）。
func (m *Model) chatColumn(theme *ui.Theme) {
	ui.Column().Grow(1).Children(func() {
		ui.Scroll().Grow(1).Children(func() {
			ui.Column().FillWidth().Pad(16).Gap(10).Children(func() {
				if len(m.items) == 0 {
					ui.Wrap("开始你的第一个任务。写入与命令逐次审批；bash 始终在 seatbelt 沙箱内执行。")
				}
				for _, it := range m.items {
					m.renderItem(theme, it)
				}
			})
		})
		ui.Divider()
		ui.Column().FillWidth().PadX(16).PadY(10).Gap(8).Children(func() {
			ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
				ui.Text("任务").Bold()
				ui.Spacer()
			})
			ui.Row().FillWidth().Gap(8).Items(ui.End).Children(func() {
				ui.TextArea(&m.input, "任务", "描述你要完成的工程任务…（⌘⏎ 发送）").Grow(1).MaxHeight(120)
				if m.running {
					if ui.Button("停止").Outline().Clicked() {
						m.stopRun()
					}
				} else if ui.Button("发送").Clicked() {
					m.submit()
				}
			})
		})
	})
}

// renderItem 渲染单条消息（motty AI 面板语言：用户气泡靠右、正文 markdown、
// 工具折叠卡）。
func (m *Model) renderItem(theme *ui.Theme, it *chatItem) {
	switch it.role {
	case agent.RoleUser:
		ui.Row().FillWidth().Justify(ui.End).Children(func() {
			ui.Column().MaxWidth(560).Background(theme.Accent).Pad(10).PadX(12).Children(func() {
				ui.Wrap(it.text)
			})
		})
	case agent.RoleAssistant:
		ui.Column().FillWidth().Children(func() {
			if it.md != nil {
				markdown.View("回答", it.md).FillWidth()
			}
			if it.live {
				ui.Text("▍").Muted()
			}
		})
	case agent.RoleTool:
		label := "工具 " + it.tool
		if it.isErr {
			label += " · 已拒绝"
		}
		ui.Column().FillWidth().Background(theme.Card).Pad(8).PadX(12).Children(func() {
			ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
				ui.Text(label).Bold()
			})
			if it.text != "" {
				ui.Wrap(it.text)
			}
		})
	}
}

// approvalDialog 渲染审批弹窗并回传决定。
func (m *Model) approvalDialog() {
	if m.approvalOpen {
		if ui.AlertDialog(&m.approvalOpen, ui.AlertDialogSpec{
			Title:         "允许执行？",
			Description:   m.approvalText,
			ActionLabel:   "允许一次",
			CancelLabel:   "拒绝",
			ActionVariant: ui.ButtonDanger,
		}) {
			m.answerApproval(answerAllow)
		}
		m.approvalSeen = true
		return
	}
	if m.approvalSeen {
		// 从开到关但未确认 = 取消/Escape。
		m.approvalSeen = false
		m.answerApproval(answerDeny)
	}
}

func (m *Model) answerApproval(a approvalAnswer) {
	if m.approvalCh != nil {
		ch := m.approvalCh
		m.approvalCh = nil
		m.approvalOpen = false
		ch <- a
	}
}

// ---- 交互动作（窗口线程）----

func (m *Model) submit() {
	text := strings.TrimSpace(m.input)
	if text == "" || m.running {
		return
	}
	m.input = ""
	m.startRun(text)
}

func (m *Model) stopRun() {
	if m.cancel != nil {
		m.cancel()
	}
}

// ensureSession 懒建本窗口的会话。
func (m *Model) ensureSession() {
	if m.sessID != "" {
		return
	}
	m.sessID = agent.NewID("sess")
	_ = m.deps.Store.CreateSession(store.Session{
		ID: m.sessID, Workspace: m.deps.Workspace.Path, Provider: "ui",
	})
	m.reloadRows()
}

// newSession 开新会话（当前上下文清空）。
func (m *Model) newSession() {
	m.sessID = agent.NewID("sess")
	m.history = nil
	_ = m.deps.Store.CreateSession(store.Session{
		ID: m.sessID, Workspace: m.deps.Workspace.Path, Provider: "ui",
	})
	m.reloadRows()
}

// switchSession 切换到既有会话：历史载入内存，下一条 prompt 在其上继续。
func (m *Model) switchSession(id string) error {
	msgs, err := m.deps.Store.ListMessages(id)
	if err != nil {
		return err
	}
	m.sessID = id
	m.history = msgs
	m.reloadRows()
	return nil
}

// branchSelected 对侧栏选中会话做分支/重试：语义层截取前缀
// （branch = 全量；retry = 回退到最后含调用 assistant 的轮起点），
// store 前缀复制出新子会话并切换过去。
func (m *Model) branchSelected(kind string) (string, error) {
	idx := m.list.Selected()
	if idx < 0 || idx >= len(m.rows) {
		return "", fmt.Errorf("未选中会话")
	}
	parent := m.rows[idx]
	msgs, err := m.deps.Store.ListMessages(parent.ID)
	if err != nil {
		return "", err
	}
	if len(msgs) == 0 {
		return "", fmt.Errorf("会话为空，无从分支")
	}
	var prefix []agent.Message
	if kind == "retry" {
		// 找最后一条带 tool call 的 assistant；没有则回退整段。
		last := -1
		for i, msg := range msgs {
			if msg.Role == agent.RoleAssistant && msg.HasToolCalls() {
				last = i
			}
		}
		if last >= 0 {
			boundary, berr := agent.RetryBoundaryFor(msgs, msgs[last].ID)
			if berr != nil {
				return "", berr
			}
			prefix, err = agent.BranchHistoryPrefix(msgs, boundary)
			if err != nil {
				return "", err
			}
		}
	}
	if prefix == nil {
		// branch 全量：以最后一条消息为锚（组完整性校验顺带把关）。
		prefix, err = agent.BranchHistoryPrefix(msgs, msgs[len(msgs)-1].ID)
		if err != nil {
			return "", err
		}
	}
	child, err := m.deps.Store.BranchSession(parent, kind, prefix)
	if err != nil {
		return "", err
	}
	// 切换到子会话继续工作。
	m.sessID = child.ID
	m.history = append([]agent.Message{}, prefix...)
	m.reloadRows()
	return child.ID, nil
}

func (m *Model) reloadRows() {
	// 分支树展开：depth 缩进 + 分支类型标记（对齐 motty 文件树语言）。
	if nodes, err := m.deps.Store.SessionTree(50); err == nil {
		m.rows = make([]store.Session, len(nodes))
		for i, n := range nodes {
			m.rows[i] = n.Session
		}
		m.depths = make([]int, len(nodes))
		copy(m.depths, func() []int {
			out := make([]int, len(nodes))
			for i := range nodes {
				out[i] = nodes[i].Depth
			}
			return out
		}())
		m.list.Label = func(i int) string {
			if i < len(m.rows) && m.rows[i].Title != "" {
				return m.rows[i].Title
			}
			return "（无标题）"
		}
	}
}

// startRun 起 runner goroutine；流事件经 post 回窗口线程。
func (m *Model) startRun(prompt string) {
	m.ensureSession()
	m.running = true
	m.budget = "运行中…"
	m.items = append(m.items,
		&chatItem{role: agent.RoleUser, text: prompt},
		&chatItem{role: agent.RoleAssistant, live: true, md: &markdown.State{
			Style: markdown.Style{Size: 13, LineHeight: 20},
		}},
	)
	live := m.items[len(m.items)-1]

	runner := &agent.Runner{
		Transport:     m.deps.Transport,
		Tools:         m.deps.Registry,
		Limits:        m.deps.Limits,
		Approvals:     &uiGate{m: m},
		ContextPolicy: agent.DefaultContextPolicy(),
		Summarizer:    agent.NewTransportSummarizer(m.deps.Transport),
		Externalizer: agent.ExternalizeFunc(func(kind, content string) (*agent.ArtifactRef, error) {
			return m.deps.Store.SaveArtifact(kind, content)
		}),
	}
	runner.Emit = func(e agent.UIEvent) {
		m.post(func() { m.applyUIEvent(live, e) })
	}
	runner.Progress = func(p agent.RunProgress) {
		m.post(func() { m.applyProgress(p) })
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel

	go func() {
		res, rerr := runner.Run(ctx, m.sessID, m.history, prompt)
		m.post(func() {
			m.running = false
			m.cancel = nil
			if rerr != nil {
				m.budget = "错误：" + rerr.Error()
				return
			}
			m.budget = fmt.Sprintf("%d 轮 · %d 工具 · 计费 %d tok · 结束 %s",
				res.Turns, res.ToolCalls, res.Usage.Billable(), res.StopReason)
			// 用消息序列重建 chat（覆盖流式 live 项，工具卡带真实输出）。
			m.rebuildFrom(res.Messages)
			m.history = append(m.history, res.Messages...)
			for _, msg := range res.Messages {
				if err := m.deps.Store.AppendMessage(m.sessID, msg); err != nil {
					m.budget = "持久化失败：" + err.Error()
				}
			}
			_ = m.deps.Store.TouchSession(m.sessID, firstLine(prompt))
			m.reloadRows()
		})
	}()
}

// applyUIEvent 把流事件落到 live 助手项（窗口线程）。工具卡由
// applyProgress 驱动（RunProgress 带调用 ID，可实时更新状态）。
func (m *Model) applyUIEvent(live *chatItem, e agent.UIEvent) {
	if e.Type == agent.UITextDelta && live.md != nil {
		live.md.Source += e.Delta
	}
}

// toggleRail 开/关终端 rail（惰性启动 login shell 会话）。
func (m *Model) toggleRail() {
	if m.termOpen && m.browser == nil {
		m.stopRail()
		return
	}
	m.openTerminalRail()
	m.sshHosts = m.loadHosts()
}

// openTerminalRail 起本地终端。
func (m *Model) openTerminalRail() {
	m.openRail(func() (*rails.Session, error) {
		return rails.Start(m.deps.Workspace.Path, 64, 30)
	})
}

// openBrowserRail 起浏览器 rail（发现不了浏览器时状态行报错）。
func (m *Model) openBrowserRail(url string) bool {
	m.stopRail()
	if _, err := rails.FindBrowser(); err != nil {
		m.budget = "浏览器 rail：" + err.Error()
		return false
	}
	b, err := rails.StartBrowser(url)
	if err != nil {
		m.budget = "浏览器启动失败：" + err.Error()
		return false
	}
	m.browser = b
	m.termOpen = true
	go func() {
		for {
			select {
			case <-b.Wake():
				m.post(func() {})
			case <-b.Dead():
				m.post(func() { m.budget = "浏览器会话已结束" })
				return
			}
		}
	}()
	m.browserView = NewBrowserView(b)
	return true
}

// connectSSH 用注册表主机起 SSH 会话。
func (m *Model) connectSSH(h rails.SSHHost) bool {
	if m.sshReg == nil {
		path := m.deps.SSHRegistryPath
		if path == "" {
			path = rails.DefaultRegistryPath()
		}
		reg, err := rails.NewHostRegistry(path)
		if err != nil {
			m.budget = "SSH 注册表读取失败（fail-closed）：" + err.Error()
			return false
		}
		m.sshReg = reg
	}
	cm := filepath.Join(dataDirForRail(), "cm")
	started := m.openRail(func() (*rails.Session, error) {
		return rails.StartSSH(h, cm, 64, 30)
	})
	if started {
		m.sshHosts = m.loadHosts()
	}
	return started
}

// openRail 起 rail 会话并接输出泵（共用装配）。
func (m *Model) openRail(start func() (*rails.Session, error)) bool {
	m.stopRail()
	s, err := start()
	if err != nil {
		m.budget = "rail 启动失败：" + err.Error()
		return false
	}
	m.termRail = s
	m.termOpen = true
	go func() {
		for {
			select {
			case <-s.Wake():
				if v := m.termView; v != nil && v.repaint != nil {
					v.repaint()
				}
			case <-s.Dead():
				m.post(func() { m.budget = "终端会话已结束" })
				return
			}
		}
	}()
	return true
}

// stopRail 关闭 rail（终端或浏览器）。
func (m *Model) stopRail() {
	if m.termRail != nil {
		m.termRail.Close()
		m.termRail = nil
	}
	if m.browser != nil {
		m.browser.Close()
		m.browser = nil
	}
	m.canvasDoc = nil
	m.termOpen = false
}

// dataDirForRail 是 gax 数据目录（ControlMaster 套接字父目录；路径短，
// 满足 unix 套接字 104 字节限制）。
func dataDirForRail() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "/tmp/gax-cm"
	}
	return filepath.Join(home, ".gax")
}

// loadHosts 读注册表（fail-closed：损坏时状态行报错，不回退空集）。
func (m *Model) loadHosts() []rails.SSHHost {
	path := m.deps.SSHRegistryPath
	if path == "" {
		path = rails.DefaultRegistryPath()
	}
	if m.sshReg == nil {
		reg, err := rails.NewHostRegistry(path)
		if err != nil {
			m.budget = "SSH 注册表读取失败：" + err.Error()
			return nil
		}
		m.sshReg = reg
	}
	hosts, err := m.sshReg.List()
	if err != nil {
		m.budget = "SSH 注册表读取失败：" + err.Error()
		return nil
	}
	return hosts
}

// applyProgress 把结构化进度落到工具卡与状态行（窗口线程）。
func (m *Model) applyProgress(p agent.RunProgress) {
	switch p.Kind {
	case "tool_start":
		m.items = append(m.items, &chatItem{
			role: agent.RoleTool, tool: p.ToolName, callID: p.ToolCallID,
			text: "运行中…",
		})
	case "tool_done":
		for i := len(m.items) - 1; i >= 0; i-- {
			it := m.items[i]
			if it.role == agent.RoleTool && it.callID == p.ToolCallID {
				it.text = p.Detail
				it.live = false
				return
			}
		}
		// 进度起点缺失（旧流）：补一张完成卡。
		m.items = append(m.items, &chatItem{role: agent.RoleTool, tool: p.ToolName, text: p.Detail})
	case "compact", "budget":
		m.budget = p.Detail
	}
}

// rebuildFrom 用 run 的消息序列重建 chat 项。
func (m *Model) rebuildFrom(msgs []agent.Message) {
	m.items = m.items[:0]
	for i := range msgs {
		msg := &msgs[i]
		switch msg.Role {
		case agent.RoleUser:
			m.items = append(m.items, &chatItem{role: agent.RoleUser, text: msg.TextContent()})
		case agent.RoleAssistant:
			text := msg.TextContent()
			item := &chatItem{role: agent.RoleAssistant}
			if text != "" {
				item.md = &markdown.State{Source: text, Style: markdown.Style{Size: 13, LineHeight: 20}}
			}
			m.items = append(m.items, item)
		case agent.RoleTool:
			m.items = append(m.items, &chatItem{
				role: agent.RoleTool, tool: msg.ToolName,
				text:  msg.TextContent(),
				isErr: strings.HasPrefix(msg.TextContent(), "error:"),
			})
		}
	}
}

// firstLine 取首行作标题。
// clipRunes 按 rune 截断加省略号。
func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	return string(r[:n-1]) + "…"
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}
