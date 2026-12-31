package ui

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

type chatItem struct {
	Key      string
	Kind     string // "user" | "assistant" | "compaction" | "verification" | "note-side" | "note-info" | "tool"
	Text     string
	Meta     string
	Extra    string
	Target   string
	Card     session.Card
	ToolName string
	Args     string
}

// chatContentWidth computes the centered chat/composer column width:
// main card width minus 48 (24px side margins), capped to 840, min 200.
// Matches view_shell body padding/gaps: bodyLeft = 8 (0 when sidebar open),
// right pad 8, sidebar 264 + gap 8, rail RailWidth + gap 8.
func chatContentWidth(a *DesktopApp) float64 {
	vw := a.ViewportWSig.Get()
	sidebarOpen := a.SidebarOpenSig.Get()
	railOpen := a.RailOpenSig.Get()
	railW := a.RailWidthSig.Get()

	bodyLeft := 8.0
	if sidebarOpen {
		bodyLeft = 0
	}
	mainW := vw - bodyLeft - 8.0
	if sidebarOpen {
		mainW -= a.SidebarWidthSig.Get() + resizeHandleWidth
	}
	if railOpen {
		mainW -= railW + resizeHandleWidth
	}
	w := mainW - 48.0
	if w < 200 {
		w = 200
	}
	if w > 840 {
		w = 840
	}
	return w
}

// enterSpace activates onClick for keyboard Enter/Space without Repeat.
func enterSpace(onClick func()) func(kui.KeyEvent) bool {
	return func(ev kui.KeyEvent) bool {
		if ev.Repeat {
			return false
		}
		if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
			onClick()
			return true
		}
		return false
	}
}

// pressableRow builds a chrome-free focusable button row. Using kindRow rather
// than kindButton keeps explicit reactive Background colors intact when disabled.
func pressableRow(onClick func()) *kui.Node {
	r := kui.Row().Background(kui.ColorClear).Focusable(true)
	r.OnClick(onClick)
	r.OnKey(enterSpace(onClick))
	return r
}

// centeredChatColumn builds a centering wrapper Row and invokes content inside a
// Column whose width tracks chatContentWidth.
func centeredChatColumn(a *DesktopApp, gap float64, content func()) {
	r := kui.Row().FillWidth().Justify(kui.JustifyCenter)
	r.Children(func() {
		c := kui.Column().Width(func() float64 { return chatContentWidth(a) }).Gap(gap)
		c.Children(content)
	})
}

// buildChatItems preserves the text/note projection of history (tool cards are
// interleaved separately by orderedTimelineItems).
func buildChatItems(items []session.HistoryItem) []chatItem {
	out := make([]chatItem, 0, len(items))
	for _, h := range items {
		switch {
		case h.Message != nil:
			var texts []string
			for _, p := range h.Message.Parts {
				if t, ok := p.(message.Text); ok {
					s := strings.TrimSpace(string(t))
					if s != "" {
						texts = append(texts, s)
					}
				}
			}
			if len(texts) == 0 {
				continue
			}
			body := strings.Join(texts, "\n")
			role := h.Message.Role
			if role == "user" {
				if h.Source != "" && h.Source != "user" && h.Type != "message" {
					out = append(out, chatItem{Key: string(h.ID), Kind: "note-info", Text: body, Meta: h.Source})
					continue
				}
				out = append(out, chatItem{Key: string(h.ID), Kind: "user", Text: body})
			} else {
				out = append(out, chatItem{Key: string(h.ID), Kind: "assistant", Text: body})
			}
		case h.Type == "compaction":
			out = append(out, chatItem{Key: string(h.ID), Kind: "compaction", Text: "已压缩上下文", Meta: firstLine(h.Summary)})
		case h.Verification != nil:
			concl := map[string]string{"applied": "已生效", "not_applied": "未生效", "partial": "部分生效"}[h.Verification.Conclusion]
			out = append(out, chatItem{Key: string(h.ID), Kind: "verification", Text: h.Verification.Text, Meta: "核实：" + concl})
		case h.Source == "job_result" && !h.ModelVisible:
			out = append(out, chatItem{Key: string(h.ID), Kind: "note-side", Text: h.Summary, Meta: "旁路作业记录（不唤醒当前任务）"})
		case h.Source == "write_intent" || h.Source == "late_evidence":
			label := "写入基线 / 写入意图"
			if h.Source == "late_evidence" {
				label = "迟到证据（保留原结果不改写）"
			}
			out = append(out, chatItem{Key: string(h.ID), Kind: "note-info", Text: h.Summary, Meta: label})
		}
	}
	return out
}

// orderedTimelineItems interleaves user/assistant text, tool cards, and notes in
// history part order. Cards not yet present in history append at the end.
func orderedTimelineItems(hist []session.HistoryItem, cards []session.Card) []chatItem {
	cardsByCall := map[string]session.Card{}
	for _, c := range cards {
		sk := cardStableKey(c)
		callID := c.Key
		if callID == "" {
			callID = sk
		}
		cardsByCall[callID] = c
	}

	out := make([]chatItem, 0, len(hist)+len(cards))
	emitted := map[string]bool{}

	emitTool := func(callID, fallbackName, rawArgs string) {
		c, ok := cardsByCall[callID]
		if !ok {
			c = session.Card{Key: callID, Kind: "tool", Status: "running", Preview: fallbackName}
		}
		sk := cardStableKey(c)
		if emitted[sk] {
			return
		}
		emitted[sk] = true
		name := fallbackName
		if name == "" {
			name = c.Preview
		}
		args := summarizeToolArgs(rawArgs)
		out = append(out, chatItem{
			Key: "tool-" + sk, Kind: "tool", Card: c,
			ToolName: name, Args: args, Target: callID,
		})
	}

	for _, h := range hist {
		switch {
		case h.Message != nil:
			role := h.Message.Role
			textIdx := 0
			var buf []string
			flushText := func() {
				if len(buf) == 0 {
					return
				}
				body := strings.Join(buf, "\n")
				buf = nil
				key := string(h.ID)
				if textIdx > 0 {
					key = fmt.Sprintf("%s/t%d", h.ID, textIdx)
				}
				textIdx++
				if role == "user" {
					if h.Source != "" && h.Source != "user" && h.Type != "message" {
						out = append(out, chatItem{Key: key, Kind: "note-info", Text: body, Meta: h.Source})
						return
					}
					out = append(out, chatItem{Key: key, Kind: "user", Text: body})
					return
				}
				out = append(out, chatItem{Key: key, Kind: "assistant", Text: body})
			}
			for _, part := range h.Message.Parts {
				switch p := part.(type) {
				case message.Text:
					s := strings.TrimSpace(string(p))
					if s != "" {
						buf = append(buf, s)
					}
				case message.Call:
					flushText()
					callID := string(p.ID)
					emitTool(callID, p.Name, p.Arguments)
				}
			}
			flushText()
		case h.Type == "compaction":
			out = append(out, chatItem{Key: string(h.ID), Kind: "compaction", Text: "已压缩上下文", Meta: firstLine(h.Summary)})
		case h.Verification != nil:
			concl := map[string]string{"applied": "已生效", "not_applied": "未生效", "partial": "部分生效"}[h.Verification.Conclusion]
			out = append(out, chatItem{Key: string(h.ID), Kind: "verification", Text: h.Verification.Text, Meta: "核实：" + concl})
		case h.Source == "job_result" && !h.ModelVisible:
			out = append(out, chatItem{Key: string(h.ID), Kind: "note-side", Text: h.Summary, Meta: "旁路作业记录（不唤醒当前任务）"})
		case h.Source == "write_intent" || h.Source == "late_evidence":
			label := "写入基线 / 写入意图"
			if h.Source == "late_evidence" {
				label = "迟到证据（保留原结果不改写）"
			}
			out = append(out, chatItem{Key: string(h.ID), Kind: "note-info", Text: h.Summary, Meta: label})
		}
	}

	// Append live/pending cards that have not appeared in history parts yet.
	argsCache := map[string]string{}
	for _, c := range cards {
		sk := cardStableKey(c)
		if emitted[sk] {
			continue
		}
		callID := c.Key
		if callID == "" {
			callID = sk
		}
		args := argsCache[callID]
		if args == "" {
			args = summarizeToolArgs(toolCallArgsRaw(hist, callID))
		}
		emitted[sk] = true
		out = append(out, chatItem{
			Key: "tool-" + sk, Kind: "tool", Card: c,
			ToolName: c.Preview, Args: args, Target: callID,
		})
	}
	return out
}

func toolCallArgsRaw(hist []session.HistoryItem, callID string) string {
	for _, h := range hist {
		if h.Message == nil {
			continue
		}
		for _, part := range h.Message.Parts {
			if p, ok := part.(message.Call); ok && string(p.ID) == callID {
				return p.Arguments
			}
		}
	}
	return ""
}

func chipColors(tone string, p Palette) (kui.Color, kui.Color) {
	switch tone {
	case "run":
		return p.Accent, p.AccentSoft
	case "ok":
		return p.DiffGreen, p.SuccessSoft
	case "err":
		return p.DiffRed, p.DangerSoft
	case "warn":
		return p.Warn, p.WarnSoft
	default:
		return p.TextSecondary, p.BgInput
	}
}

func chipColorsForRun(s session.Snapshot) (string, string) {
	switch s.State {
	case session.StateRunning:
		return "运行", "run"
	case session.StateWaiting, session.StateStopping:
		return "等", "warn"
	default:
		if s.LastRun != nil && s.LastRun.Outcome == session.RunFailed {
			return "失败", "err"
		}
		return "", "muted"
	}
}

func cardStableKey(c session.Card) string {
	if c.Key != "" {
		return c.Key
	}
	return fmt.Sprint(c.Batch) + "-" + fmt.Sprint(c.Ordinal)
}

func toolIconName(name string) string {
	switch name {
	case "bash":
		return "square-terminal"
	case "edit", "write":
		return "file-pen"
	case "glob":
		return "folder-open"
	case "grep":
		return "text-search"
	default: // read and unregistered tools use file-search
		return "file-search"
	}
}

func diffLineCounts(text string) (add, del int) {
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(ln, "+++") {
			continue
		}
		if strings.HasPrefix(ln, "---") {
			continue
		}
		if strings.HasPrefix(ln, "+") {
			add++
		} else if strings.HasPrefix(ln, "-") {
			del++
		}
	}
	return add, del
}

func formatToolBytes(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024.0*1024.0))
	}
}

// reactiveUnknownCount counts currently unknown tool results from ToolOutSig.
func reactiveUnknownCount(ctrl *SessionController) int {
	n := 0
	for _, r := range ctrl.ToolOutSig.Get() {
		if r.Status == message.ResultUnknown {
			n++
		}
	}
	return n
}

func sessionModelUnavailable(a *DesktopApp, s session.Snapshot) bool {
	if a.LoadStateSig.Get() != "" || s.ReadOnly {
		return false
	}
	return s.Stamp.At.Instance != "" && s.Model.Model == ""
}

func catalogHasUsableModel(v model.CatalogView) bool {
	if v.DefaultModel.Model != "" {
		return true
	}
	for _, p := range v.Providers {
		if !p.Spec.Enabled || len(p.Models) == 0 {
			continue
		}
		if p.KeyState == model.KeySet || p.KeyState == model.KeyNotRequired || p.KeyState == "" {
			return true
		}
	}
	return false
}

func sessionLoadBlocked(a *DesktopApp) bool {
	st := a.LoadStateSig.Get()
	return st == "loading" || st == "failed"
}

// buildSessionView builds the session page without a draft header bar.
func buildSessionView(a *DesktopApp, ctrl *SessionController) {
	root := kui.Column().FillWidth().FillHeight().Gap(0).Key("session-view")
	root.Children(func() {

		// Session menu dropdown (opened from command palette or Esc chain).
		kui.Show(ctrl.ShowSessionMenuSig, func() {
			box := kui.Column().MarginXY(24, 4).Pad(8).Gap(6).Radius(RadiusItem).
				Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
				Border(1, func() kui.Color { return a.activePaletteOnUI().BorderSubtle }).
				Key("session-menu-dropdown")
			box.Children(func() {
				menuBtn := func(label, key string, fn func()) *kui.Node {
					b := a.secBtn(func() string { return label }, key, func() {
						ctrl.ShowSessionMenuSig.Set(false)
						fn()
					})
					b.Height(26).FontSize(a.fs(FontXS)).PadXY(10, 0)
					return b
				}
				for _, pair := range [][2][]string{
					{{"从历史节点继续", "menu-navigate"}, {"在新会话分支", "menu-branch"}},
					{{"复制分叉", "menu-fork"}, {"整树复制分叉", "menu-fork-all"}},
					{{"立即保存", "menu-flush"}, {"重新绑定", "menu-rebind"}},
					{{"分享脱敏副本", "menu-export-share"}, {"私有备份", "menu-export-backup"}},
					{{"导出救援副本", "menu-export-rescue"}, {"重新加载技能", "menu-reload-skills"}},
				} {
					pp := pair
					row := kui.Row().Gap(6)
					row.Children(func() {
						for _, item := range pp {
							lbl, k := item[0], item[1]
							b := menuBtn(lbl, k, func() {
								switch k {
								case "menu-navigate":
									ctrl.OpenTreePickerMode("navigate")
								case "menu-branch":
									ctrl.OpenTreePickerMode("branch")
								case "menu-fork":
									ctrl.OpenTreePickerMode("fork")
								case "menu-fork-all":
									ctrl.OpenTreePickerMode("tree-fork-all")
								case "menu-flush":
									ctrl.FlushNow()
								case "menu-rebind":
									s := ctrl.SnapSig.Peek()
									a.RequestRebind(ctrl.Session().ID(), s.CWD, s.CWD)
								case "menu-export-share":
									a.runWindowAction("export-share", ctrl)
								case "menu-export-backup":
									a.runWindowAction("export-backup", ctrl)
								case "menu-export-rescue":
									a.runWindowAction("export-rescue", ctrl)
								case "menu-reload-skills":
									go ctrlReloadSkillsWorker(ctrl)
								}
							})
							b.Width(260)
						}
					})
				}
				wsRow := kui.Row().Gap(6)
				wsRow.Children(func() {
					kui.Show(func() bool { return ctrl.SnapSig.Get().WorkspaceEnabled }, func() {
						a.secBtn(func() string { return "停用工程操作" }, "menu-disable-workspace", func() {
							ctrl.ShowSessionMenuSig.Set(false)
							ctrl.EnableWorkspace(false)
						}).FontSize(a.fs(FontXS)).Height(26).Width(260)
					})
					kui.Show(func() bool { return !ctrl.SnapSig.Get().WorkspaceEnabled }, func() {
						a.secBtn(func() string { return "启用工程操作…" }, "menu-enable-workspace", func() {
							ctrl.ShowSessionMenuSig.Set(false)
							ctrl.EnableDialogSig.Set(true)
						}).FontSize(a.fs(FontXS)).Height(26).Width(260)
					})
					a.secBtn(func() string { return "关闭菜单" }, "menu-close", func() {
						ctrl.ShowSessionMenuSig.Set(false)
					}).FontSize(a.fs(FontXS)).Height(26).Width(260)
				})
			})
		})

		// Workspace not enabled banner -> opens first-run modal via EnableDialogSig.
		kui.Show(func() bool {
			s := ctrl.SnapSig.Get()
			return !s.ReadOnly && !s.WorkspaceEnabled && !sessionLoadBlocked(a)
		}, func() {
			centeredChatColumn(a, 0, func() { buildEnableWorkspaceBanner(a, ctrl) })
		})

		// Target confirmation banners (main request and summary target).
		kui.Show(func() bool {
			s := ctrl.SnapSig.Get()
			return !s.TargetConfirmed || (s.SummaryTargetID != "" && s.SummaryTargetID != s.TargetID && !s.SummaryTargetConfirmed)
		}, func() {
			centeredChatColumn(a, 0, func() {
				box := kui.Column().FillWidth().MarginXY(0, 4).Background(func() kui.Color { return a.activePaletteOnUI().WarnSoft }).PadXY(12, 8).Gap(6).Radius(RadiusItem)
				box.Children(func() {
					kui.Show(func() bool { return !ctrl.SnapSig.Get().TargetConfirmed }, func() {
						r := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
						r.Children(func() {
							col := kui.Column().Grow(1).Gap(2).MinWidth(0)
							col.Children(func() {
								t := kui.Text("发送目标已变化，确认前不会发送").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
								semibold(t)
								kui.Text(func() string { return targetDescriptorText(a, ctrl.SnapSig.Get(), false) }).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							})
							a.secBtn(func() string { return "确认发送目标" }, "btn-confirm-target", func() { ctrl.ConfirmTarget(false) })
						})
					})
					kui.Show(func() bool {
						s := ctrl.SnapSig.Get()
						return s.SummaryTargetID != "" && s.SummaryTargetID != s.TargetID && !s.SummaryTargetConfirmed
					}, func() {
						r := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
						r.Children(func() {
							col := kui.Column().Grow(1).Gap(2).MinWidth(0)
							col.Children(func() {
								t := kui.Text("独立摘要目标需要确认 · 摘要将把历史内容发送到这里").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
								medium(t)
								kui.Text(func() string { return targetDescriptorText(a, ctrl.SnapSig.Get(), true) }).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							})
							a.secBtn(func() string { return "确认摘要目标" }, "btn-confirm-summary-target", func() { ctrl.ConfirmTarget(true) })
						})
					})
				})
			})
		})

		// Compacting progress banner + CancelCompact.
		kui.Show(func() bool { return ctrl.SnapSig.Get().Compacting }, func() {
			centeredChatColumn(a, 0, func() {
				r := kui.Row().FillWidth().MarginXY(0, 4).PadXY(12, 8).Gap(8).Align(kui.AlignCenter).
					Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem)
				r.Children(func() {
					kui.Column().Width(7).Height(7).Radius(RadiusPill).NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().Accent })
					t := kui.Text("正在压缩…").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
					medium(t)
					kui.Spacer()
					b := a.secBtn(func() string { return "取消压缩" }, "btn-cancel-compact", func() {
						if ctrl.SnapSig.Peek().CompactID != "" {
							ctrl.CancelCompact()
						}
					})
					b.Style(kui.Disabled(func() bool { return ctrl.SnapSig.Get().CompactID == "" }))
				})
			})
		})

		// SaveErr banner (input preserved; never falsely report saved).
		kui.Show(func() bool { return ctrl.SnapSig.Get().SaveErr != "" }, func() {
			centeredChatColumn(a, 0, func() {
				row := kui.Row().FillWidth().MarginXY(0, 4).PadXY(12, 8).Gap(8).Background(func() kui.Color { return a.activePaletteOnUI().DangerSoft }).Radius(RadiusItem).Align(kui.AlignCenter)
				row.Children(func() {
					kui.Text("保存失败：当前输入与未同步内容已保留，不会误报已保存。").FontSize(a.fs(FontXS)).Grow(1).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
					b := a.secBtn(func() string { return "重试保存" }, "btn-retry-save", func() { ctrl.FlushNow() })
					b.Height(26).PadXY(10, 0)
				})
			})
		})

		// Message scroll area (always mounted so height is preserved while loading).
		msgs := kui.Scroll().FillWidth().Grow(1).Key("messages-scroll")
		msgs.Children(func() {
			wrap := kui.Row().FillWidth().Justify(kui.JustifyCenter).PadXY(24, 16)
			wrap.Children(func() {
				chat := kui.Column().Width(func() float64 { return chatContentWidth(a) }).Gap(12).Key("chat-column")
				chat.Children(func() {
					kui.Show(func() bool { return a.LoadStateSig.Get() == "loading" }, func() {
						kui.Text("正在载入会话…").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary }).Key("ld-loading")
					})
					kui.Show(func() bool { return a.LoadStateSig.Get() == "failed" }, func() {
						card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).PadXY(12, 10).Gap(8).Key("load-error")
						card.Children(func() {
							r := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
							r.Children(func() {
								t := kui.Text("无法载入会话").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
								semibold(t)
								kui.Spacer()
								b := a.secBtn(func() string { return "重试载入" }, "btn-retry-load", func() { a.RetryLoadSessionOnUI() })
								b.PadXY(10, 0)
							})
							kui.Wrap(func() string {
								if e := strings.TrimSpace(a.LoadErrorSig.Get()); e != "" {
									return e
								}
								return "历史记录不连续，无法确认最新消息。请检查本地数据后重试。"
							}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
						})
					})

					kui.Show(func() bool { return a.LoadStateSig.Get() == "" }, func() {
						kui.Each(func() []chatItem {
							return orderedTimelineItems(ctrl.HistSig.Get(), ctrl.CardsSig.Get())
						}, func(c chatItem) string { return c.Key }, func(c chatItem) {
							if c.Kind == "tool" {
								buildToolCardMeta(a, ctrl, c.Card, c.ToolName, c.Args)
								return
							}
							buildChatItemNode(a, c)
						})

						// Live stream blocks keyed by run/turn/attempt/block.
						kui.Each(ctrl.StreamsSig, func(sp session.StreamPreview) string {
							return streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block)
						}, func(sp session.StreamPreview) {
							buildStreamNode(a, sp)
						})

						// Failed stream previews (instance-local only).
						kui.Each(ctrl.FailedSig, func(sp session.StreamPreview) string {
							return streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block) + "/failed"
						}, func(sp session.StreamPreview) {
							if strings.TrimSpace(sp.Text) == "" {
								return
							}
							box := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 8).Gap(4)
							box.Children(func() {
								t := kui.Text("未完成预览").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
								medium(t)
								kui.Text(sp.Text).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							})
						})

						// End-of-run hint line.
						buildRunHint(a, ctrl)
					})
				})
			})
		})

		// Approval cards (centered to chat width, always outside scroll for direct access).
		kui.Show(func() bool {
			return ctrl.SnapSig.Get().State == session.StateRunning && len(ctrl.QuestionsSig.Get()) > 0
		}, func() {
			centeredChatColumn(a, 8, func() {
				kui.Each(func() []session.Interaction {
					s := ctrl.SnapSig.Get()
					if s.State != session.StateRunning {
						return nil
					}
					return ctrl.QuestionsSig.Get()
				}, func(q session.Interaction) string { return q.ID }, func(q session.Interaction) {
					buildApprovalCard(a, ctrl, q)
				})
			})
		})

		// Background jobs panel (keeps finite/service/unknown job actions).
		kui.Show(func() bool { return len(ctrl.JobsSig.Get()) > 0 }, func() {
			centeredChatColumn(a, 4, func() {
				buildJobsPanel(a, ctrl)
			})
		})

		// Run failure card.
		buildErrorCard(a, ctrl)

		// Composer.
		buildComposer(a, ctrl)
	})
}

// buildRunHint renders the end-of-run / live status hint row.
func buildRunHint(a *DesktopApp, ctrl *SessionController) {
	type hintInfo struct {
		text, sub, dotKind string
		show               bool
	}
	calc := func(s session.Snapshot) hintInfo {
		modelID := s.Model.Model
		switch s.State {
		case session.StateRunning:
			if len(s.Questions) > 0 {
				return hintInfo{text: "等待确认", sub: modelID, dotKind: "warn", show: true}
			}
			if s.Compacting {
				return hintInfo{text: "正在压缩…", sub: modelID, dotKind: "accent", show: true}
			}
			return hintInfo{text: "正在生成…", sub: modelID, dotKind: "accent", show: true}
		case session.StateStopping:
			return hintInfo{text: "正在停止…", sub: modelID, dotKind: "warn", show: true}
		case session.StateWaiting:
			return hintInfo{text: "等待后台命令", sub: modelID, dotKind: "warn", show: true}
		}
		if s.State == session.StateIdle && s.LastRun != nil {
			switch s.LastRun.Outcome {
			case session.RunCompleted:
				return hintInfo{text: "已完成", sub: modelID, dotKind: "done", show: true}
			case session.RunStopped:
				if s.LastRun.Reason == "user_abort" || s.LastRun.Reason == "canceled" {
					return hintInfo{text: "已停止", dotKind: "ring-stopped", show: true}
				}
				if s.LastRun.Reason == "session_closed" {
					return hintInfo{text: "已中断 · 应用退出时任务未完成。", dotKind: "ring-interrupted", show: true}
				}
				return hintInfo{text: "已中断", dotKind: "ring-interrupted", show: true}
			}
		}
		return hintInfo{}
	}
	fn := func() hintInfo { return calc(ctrl.SnapSig.Get()) }
	kui.Show(func() bool { return fn().show }, func() {
		r := kui.Row().Gap(8).Align(kui.AlignCenter).FillWidth().Key("run-hint")
		r.Children(func() {
			kui.Each(func() []string { return []string{fn().dotKind} }, func(s string) string { return s }, func(kind string) {
				switch kind {
				case "accent", "warn":
					d := kui.Column().Width(8).Height(8).Radius(RadiusPill).NoShrink()
					d.Background(func() kui.Color {
						p := a.activePaletteOnUI()
						if kind == "warn" {
							return p.Warn
						}
						return p.Accent
					})
				case "ring-stopped", "ring-interrupted":
					outer := kui.Row().Width(8).Height(8).Radius(RadiusPill).NoShrink().Pad(1.5).Align(kui.AlignCenter).Justify(kui.JustifyCenter)
					outer.Background(func() kui.Color {
						p := a.activePaletteOnUI()
						if kind == "ring-stopped" {
							return p.TextTertiary
						}
						return p.TextSecondary
					})
					outer.Children(func() {
						kui.Column().Width(5).Height(5).Radius(RadiusPill).Background(func() kui.Color { return a.activePaletteOnUI().BgMain })
					})
				}
			})
			txt := kui.Text(func() string { return fn().text }).FontSize(a.fs(FontXS))
			txt.Foreground(func() kui.Color {
				p := a.activePaletteOnUI()
				if fn().dotKind == "done" {
					return p.TextSecondary
				}
				return p.TextTertiary
			})
			weight(txt, kui.WeightRegular)
			if fn().dotKind == "done" {
				medium(txt)
			}
			kui.Show(func() bool { return fn().sub != "" }, func() {
				kui.Text(func() string { return fn().sub }).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			})
		})
	})
}

func buildEnableWorkspaceBanner(a *DesktopApp, ctrl *SessionController) {
	box := kui.Row().FillWidth().MarginXY(0, 4).PadXY(12, 8).Gap(8).Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).Align(kui.AlignCenter).Key("workspace-enable-banner")
	box.Children(func() {
		t := kui.Text("工程操作未启用").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).NoShrink()
		medium(t)
		kui.Text(func() string { return ctrl.SnapSig.Get().CWD }).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary }).MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(0)
		b := a.secBtn(func() string { return "启用工程操作" }, "btn-open-enable-workspace", func() {
			ctrl.EnableDialogSig.Set(true)
		})
		b.PadXY(10, 0)
	})
}

func targetDescriptorText(a *DesktopApp, s session.Snapshot, summary bool) string {
	ref := s.Model
	tid := s.TargetID
	if summary {
		tid = s.SummaryTargetID
	}
	v := a.catState.ViewSig.Get()
	proto, ep, cred := "", "", ""
	for _, p := range v.Providers {
		for _, m := range p.Models {
			match := m.TargetID != "" && m.TargetID == tid
			if !match && !summary && p.Spec.ID == ref.Provider && m.ModelID == ref.Model {
				match = true
			}
			if match {
				proto = p.Spec.APIType
				ep = p.Spec.Endpoint
				cred = "none"
				if p.Spec.EnvVar != "" {
					cred = "env:" + p.Spec.EnvVar
				}
			}
		}
	}
	return "协议 " + proto + " · Endpoint " + ep + " · 凭据来源 " + cred + " · TargetID " + tid
}

func questionStillCurrent(ctrl *SessionController, id string) bool {
	for _, q := range ctrl.QuestionsSig.Get() {
		if q.ID == id {
			return true
		}
	}
	return false
}

func buildApprovalCard(a *DesktopApp, ctrl *SessionController, q session.Interaction) {
	card := kui.Column().Width(func() float64 { return chatContentWidth(a) }).
		PadXY(14, 12).Gap(8).Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
		Radius(RadiusCard).Key("pg-waiting")
	card.Children(func() {
		// Header row.
		head := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		head.Children(func() {
			lucideIcon("triangle-exclamation-point", 13, func() kui.Color { return a.activePaletteOnUI().Warn })
			title := "需要确认：执行命令"
			if q.Kind != "" && q.Kind != "approval" {
				title = "需要确认：" + q.Kind
			}
			t := kui.Text(title).FontSize(a.fs(FontMD)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			semibold(t)
			kui.Spacer()
			a.chip(func() string { return ApprovalLabel(q.Mode) }, func() string { return "warn" })
		})

		// Meta lines: source, mode, impact.
		meta := kui.Column().FillWidth().Gap(2)
		meta.Children(func() {
			kui.Text(func() string {
				src := q.Source
				if src == "" {
					src = "会话工具请求"
				}
				ws := filepath.Base(ctrl.SnapSig.Get().CWD)
				if ws == "." || ws == "" {
					return "来源：" + src
				}
				return "来源：" + src + " · 工作区 " + ws
			}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			kui.Text("审批模式：" + ApprovalLabel(q.Mode)).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			kui.Text("影响：将在当前工作区执行最终参数所示操作，范围以参数为准。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
		})

		pl := kui.Text("最终参数").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		semibold(pl)
		params := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 8).Gap(2)
		params.Children(func() {
			kui.Wrap(q.Body).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).LineHeight(17).FillWidth()
			kui.Text(func() string { return "cwd " + homeShorten(ctrl.SnapSig.Get().CWD) }).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		})

		if q.Service {
			wt := kui.Text("服务可与其他操作同时修改文件。停止任务不会终止服务。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().Warn })
			medium(wt)
		}

		isExpired := func() bool { return !q.ExpiresAt.IsZero() && time.Now().After(q.ExpiresAt) }
		disabledFn := func() bool {
			s := ctrl.SnapSig.Get()
			return isExpired() || s.State != session.StateRunning || s.ReadOnly || !questionStillCurrent(ctrl, q.ID)
		}

		btns := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		btns.Children(func() {
			kui.Text("请求过期或运行撤销后不能再应答。").FontSize(a.fs(FontXS)).Grow(1).MinWidth(0).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			deny := a.secBtn(func() string { return "拒绝" }, "deny-"+q.ID, func() {
				if !disabledFn() {
					ctrl.Respond(q.ID, "deny")
				}
			}).PadXY(14, 0)
			deny.Style(kui.Disabled(disabledFn))
			allowLabel := "允许"
			if q.Service {
				allowLabel = "允许本次并行运行"
			}
			allow := a.priBtn(func() string { return allowLabel }, "allow-"+q.ID, func() {
				if !disabledFn() {
					ctrl.Respond(q.ID, "allow")
				}
			})
			allow.Style(kui.Disabled(disabledFn))
		})
	})
}

func buildJobsPanel(a *DesktopApp, ctrl *SessionController) {
	container := kui.Column().FillWidth().Gap(8).Key("jobs-panel")
	container.Children(func() {
		renderGroup := func(service bool) {
			jobs := ctrl.JobsSig.Get()
			var filtered []session.JobSummary
			for _, j := range jobs {
				if j.Service == service {
					filtered = append(filtered, j)
				}
			}
			if len(filtered) == 0 {
				return
			}
			title := "后台作业"
			if service {
				title = "并行服务（服务可与其他操作同时修改文件。停止任务不会终止服务。）"
			}
			box := kui.Column().FillWidth().Gap(4)
			box.Children(func() {
				t := kui.Text(title).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				semibold(t)
				for _, j := range filtered {
					jj := j
					buildJobRow(a, ctrl, jj)
				}
			})
		}
		renderGroup(false)
		renderGroup(true)
		kui.Show(func() bool { return ctrl.SnapSig.Get().State == session.StateWaiting }, func() {
			r := kui.Row().Gap(8).Align(kui.AlignCenter)
			r.Children(func() {
				t := kui.Text("等待后台命令").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().Warn })
				medium(t)
				kui.Text("有限后台命令运行中；模型等待其退出后再继续。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			})
		})
	})
}

func buildJobRow(a *DesktopApp, ctrl *SessionController, j session.JobSummary) {
	unknown := j.State == session.JobUnknown || j.NeedsReview
	st := JobStatusLabel(j)
	keySuffix := string(j.ID)
	box := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).PadXY(12, 8).Gap(4)
	if unknown {
		box.Key("job-unknown-" + keySuffix)
	}
	box.Children(func() {
		r := kui.Row().Gap(8).Align(kui.AlignCenter)
		r.Children(func() {
			kui.Text(j.Command).FontSize(a.fs(FontSM)).Monospace().MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(0).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			a.staticChip(st, jobChipTone(j, unknown))
		})
		if unknown {
			kui.Text("请先检查进程是否已退出；只记录核实，不会终止进程。受阻的冲突操作需核实后才放行。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			r2 := kui.Row().Gap(8).Align(kui.AlignCenter)
			r2.Children(func() {
				in := kui.TextInput(ctrl.VerificationNoteSig).Placeholder("核实说明（可选）").FontSize(a.fs(FontXS)).
					Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Border(0, kui.ColorClear).
					Radius(RadiusControl).Height(28).PadXY(8, 4).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				in.Width(220)
				a.secBtn(func() string { return "记录作业核实" }, "resolve-job-"+keySuffix, func() {
					ctrl.ResolveJob(j.ID, ctrl.VerificationNoteSig.Peek())
				}).FontSize(a.fs(FontXS)).Height(28)
			})
			return
		}
		r3 := kui.Row().Gap(8).Align(kui.AlignCenter)
		r3.Children(func() {
			if j.State == session.JobRunning || j.State == session.JobStarting {
				a.secBtn(func() string { return "终止作业" }, "cancel-job-"+keySuffix, func() { ctrl.CancelJob(j.ID) }).FontSize(a.fs(FontXS)).Height(26).PadXY(10, 0)
			}
			b := a.secBtn(func() string { return "查看输出" }, "job-output-"+keySuffix, func() { ctrl.ReadJobOutput(j.ID) })
			b.FontSize(a.fs(FontXS)).Height(26).PadXY(10, 0)
			kui.Show(func() bool { return ctrl.JobGapSig.Get()[j.ID] }, func() {
				kui.Text("输出存在缺口（较早输出已截断）").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().Warn })
			})
		})
		kui.Show(func() bool { return ctrl.JobOutSig.Get()[j.ID] != "" }, func() {
			out := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 6)
			out.Children(func() {
				kui.Text(func() string { return ctrl.JobOutSig.Get()[j.ID] }).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			})
		})
	})
}

func jobChipTone(j session.JobSummary, unknown bool) string {
	if unknown {
		return "warn"
	}
	switch j.State {
	case session.JobRunning, session.JobStarting:
		return "run"
	case session.JobCompleted, session.JobResolved:
		return "ok"
	case session.JobFailed:
		return "err"
	default:
		return "muted"
	}
}

func buildChatItemNode(a *DesktopApp, c chatItem) {
	switch c.Kind {
	case "user":
		row := kui.Row().FillWidth().Justify(kui.JustifyEnd).Key("user-row-" + c.Key)
		row.Children(func() {
			b := kui.Column().Background(func() kui.Color { return a.activePaletteOnUI().AccentSoft }).
				Radius(RadiusSurface).PadXY(12, 10).
				MaxWidth(func() float64 { return chatContentWidth(a) * 0.8 }).
				Key("user-bubble-" + c.Key)
			b.Children(func() {
				kui.Wrap(c.Text).FillWidth().FontSize(a.fs(FontMD)).LineHeight(20).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			})
		})
	case "assistant":
		b := kui.Column().FillWidth().Gap(4).Key("chat-text-" + c.Key)
		b.Children(func() {
			a.markdownNode(c.Text)
		})
	case "compaction":
		b := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 8).Gap(2)
		b.Children(func() {
			t := kui.Text(c.Text).FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			semibold(t)
			if strings.TrimSpace(c.Meta) != "" {
				kui.Text(c.Meta).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			}
		})
	case "verification":
		b := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 6).Gap(2)
		b.Children(func() {
			t := kui.Text(c.Meta + "（用户核实）").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffGreen })
			semibold(t)
			if c.Text != "" {
				kui.Text(c.Text).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			}
		})
	default:
		b := kui.Column().FillWidth().PadXY(2, 2).Gap(2)
		b.Children(func() {
			if c.Meta != "" {
				kui.Text(c.Meta).FontSize(a.fs(Font2XS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			}
			kui.Text(c.Text).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
		})
	}
}

func buildStreamNode(a *DesktopApp, sp session.StreamPreview) {
	box := kui.Column().FillWidth().Gap(2)
	box.Children(func() {
		if sp.Kind == "reasoning" {
			kui.Text("思考中…").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			kui.Text(sp.Text).FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			return
		}
		if strings.TrimSpace(sp.Text) != "" {
			a.markdownNode(sp.Text)
		}
	})
}

func buildToolCard(a *DesktopApp, ctrl *SessionController, c session.Card) {
	buildToolCardMeta(a, ctrl, c, "", "")
}

func buildToolCardMeta(a *DesktopApp, ctrl *SessionController, c session.Card, toolNameHint, argsHint string) {
	key := cardStableKey(c)
	cardKey := c.Key
	if cardKey == "" {
		cardKey = key
	}
	label, _ := ToolStatusInfo(c.Status)
	isUnknown := label == "执行结果待核实" || c.Status == string(message.ResultUnknown)

	nameFn := func() string {
		if n := ctrl.ToolNamesSig.Get()[cardKey]; n != "" {
			return n
		}
		if toolNameHint != "" {
			return toolNameHint
		}
		if c.Preview != "" {
			return c.Preview
		}
		return "tool"
	}
	argsFn := func() string {
		if argsHint != "" {
			return argsHint
		}
		return toolCallArgSummary(ctrl, cardKey)
	}
	iconName := toolIconName(nameFn())

	container := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).PadXY(12, 8).Gap(8)
	if isUnknown {
		container.Key("pg-tool-unknown")
	} else {
		container.Key("tool-card-" + key)
	}
	if isUnknown {
		container.PadXY(12, 10)
	}

	container.Children(func() {
		expandedNow := func() bool {
			m := ctrl.ExpandedCardsSig.Get()
			if v, ok := m[key]; ok {
				return v
			}
			return isUnknown
		}
		headToggle := func() {
			setCardExpanded(ctrl, key, !expandedNow())
		}
		head := pressableRow(headToggle).FillWidth().Gap(8).Align(kui.AlignCenter).Key("tool-toggle-" + key)
		head.Children(func() {
			lucideIcon(iconName, 13, func() kui.Color { return a.activePaletteOnUI().Accent })
			nt := kui.Text(nameFn).Monospace().FontSize(a.fs(FontSM)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			semibold(nt)
			argsText := argsFn()
			if argsText != "" {
				kt := kui.Text(argsFn).Monospace().FontSize(a.fs(FontSM))
				regular(kt)
				kt.Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary }).MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(0).Tooltip("参数详情见展开输出")
			} else {
				kui.Spacer()
			}

			// +N -N diff counts for edit/write results (cached by result text).
			var lastDiffText string
			lastDiffOK := false
			diffAdd, diffDel := 0, 0
			counts := func() (int, int) {
				n := nameFn()
				if n != "edit" && n != "write" {
					return 0, 0
				}
				res, ok := ctrl.ToolOutSig.Get()[cardKey]
				if !ok {
					return 0, 0
				}
				if !lastDiffOK || res.Text != lastDiffText {
					lastDiffText, lastDiffOK = res.Text, true
					diffAdd, diffDel = diffLineCounts(res.Text)
				}
				return diffAdd, diffDel
			}
			kui.Show(func() bool { a, _ := counts(); return a > 0 }, func() {
				kui.Text(func() string { a, _ := counts(); return fmt.Sprintf("+%d", a) }).
					FontSize(a.fs(FontXS)).Monospace().NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().DiffGreen })
			})
			kui.Show(func() bool { _, d := counts(); return d > 0 }, func() {
				kui.Text(func() string { _, d := counts(); return fmt.Sprintf("-%d", d) }).
					FontSize(a.fs(FontXS)).Monospace().NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
			})
			a.chip(func() string { return label }, func() string { _, tone := ToolStatusInfo(c.Status); return tone })
			kui.Show(func() bool { _, ok := ctrl.ToolOutSig.Get()[cardKey]; return ok }, func() {
				kui.Text(func() string {
					res, ok := ctrl.ToolOutSig.Get()[cardKey]
					if !ok {
						return ""
					}
					return formatToolBytes(len(res.Text))
				}).FontSize(a.fs(FontXS)).Monospace().NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
			kui.Each(func() []string {
				if expandedNow() {
					return []string{"chevron-up"}
				}
				return []string{"chevron-down"}
			}, func(s string) string { return s }, func(ic string) {
				lucideIcon(ic, 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
		})

		// Expanded output block for normal cards; unknown renders detail block below.
		if !isUnknown {
			kui.Show(func() bool { return ctrl.ExpandedCardsSig.Get()[key] }, func() {
				buildToolOutputBlock(a, ctrl, cardKey)
			})
		}

		if isUnknown {
			kui.Show(expandedNow, func() {
				buildUnknownVerificationDetail(a, ctrl, c, cardKey, key)
			})
		}
	})
}

func buildToolOutputBlock(a *DesktopApp, ctrl *SessionController, cardKey string) {
	outBox := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 8).Gap(4)
	outBox.Children(func() {
		res, ok := ctrl.ToolOutSig.Get()[cardKey]
		if !ok {
			kui.Text("输出尚未返回").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			return
		}
		sc := kui.Scroll().FillWidth().Height(func() float64 {
			r, ok := ctrl.ToolOutSig.Get()[cardKey]
			if !ok {
				return 22
			}
			n := strings.Count(strings.TrimSuffix(r.Text, "\n"), "\n") + 1
			if n > 16 {
				return 16*18 + 8
			}
			return float64(n)*18 + 4
		})
		sc.Children(func() {
			col := kui.Column().FillWidth().Gap(0)
			col.Children(func() {
				r, ok := ctrl.ToolOutSig.Get()[cardKey]
				if !ok {
					return
				}
				renderOutputLines(a, r.Text)
			})
		})
		if res.RawBlob != nil {
			kui.Text("含完整原始输出附件（RawBlob）").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		}
	})
}

func buildUnknownVerificationDetail(a *DesktopApp, ctrl *SessionController, c session.Card, cardKey, key string) {
	showChanges := kui.NewSignal(false)
	vf := kui.Column().FillWidth().Gap(8)
	vf.Children(func() {
		// 1px divider like pg-tool-unknown.
		kui.Column().FillWidth().Height(1).Background(func() kui.Color { return a.activePaletteOnUI().BorderSubtle })

		kui.Wrap(func() string {
			n := nameOfTool(ctrl, cardKey, c)
			if n == "bash" {
				return "应用退出时没有收到命令结果。请核对进程与文件状态，避免重复执行。"
			}
			return "应用退出时没有收到写入结果。请核对文件，避免重复修改。"
		}).FontSize(a.fs(FontMD)).LineHeight(20).FillWidth().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })

		pathRow := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		pathRow.Children(func() {
			pth := func() string {
				if p := toolCallArgPath(ctrl, cardKey); p != "" {
					return p
				}
				if s := toolCallArgSummary(ctrl, cardKey); s != "" {
					return s
				}
				return cardKey
			}
			kui.Text(pth).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary }).MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(0)
			a.secBtn(func() string { return "查看变更" }, "view-changes-"+key, func() {
				showChanges.Set(true)
			}).PadXY(10, 0)
		})

		kui.Show(showChanges.Get, func() {
			buildToolOutputBlock(a, ctrl, cardKey)
		})

		// 2-step choice buttons (selection only; nothing persisted until save).
		choiceRow := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		choiceRow.Children(func() {
			for _, item := range [][2]string{{"已生效", "applied"}, {"未生效", "not_applied"}, {"部分生效", "partial"}} {
				lbl, concl := item[0], item[1]
				btnKey := map[string]string{"applied": "verify-applied-" + key, "not_applied": "verify-not-" + key, "partial": "verify-partial-" + key}[concl]
				b := pressableRow(func() {
					ctrl.VerifChoiceSig.Set(concl)
					ctrl.VerifChoiceKeySig.Set(key)
				}).Height(28).PadXY(10, 0).Radius(RadiusItem).Align(kui.AlignCenter).Justify(kui.JustifyCenter).Key(btnKey)
				b.Background(func() kui.Color {
					p := a.activePaletteOnUI()
					if ctrl.VerifChoiceSig.Get() == concl && ctrl.VerifChoiceKeySig.Get() == key {
						return p.AccentSoft
					}
					return p.BgInput
				})
				b.Children(func() {
					t := kui.Text(lbl).FontSize(a.fs(FontSM)).Foreground(func() kui.Color {
						p := a.activePaletteOnUI()
						if ctrl.VerifChoiceSig.Get() == concl && ctrl.VerifChoiceKeySig.Get() == key {
							return p.Accent
						}
						return p.TextPrimary
					})
					medium(t)
				})
			}
		})

		kui.TextInput(ctrl.VerificationNoteSig).
			Placeholder("填写核实依据；部分生效时说明已修改的范围。").
			FontSize(a.fs(FontXS)).
			Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Border(0, kui.ColorClear).
			Radius(RadiusControl).Height(30).PadXY(10, 6).FillWidth().
			Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })

		bottom := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		bottom.Children(func() {
			kui.Text("无法确认时请暂缓处理。记录后不会自动重试。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary }).Grow(1).MinWidth(0)
			saveDisabled := func() bool {
				choice := ctrl.VerifChoiceSig.Get()
				return ctrl.VerifBusySig.Get() || choice == "" ||
					ctrl.VerifChoiceKeySig.Get() != key || ctrl.SnapSig.Get().ReadOnly
			}
			save := pressableRow(func() {
				if saveDisabled() {
					return
				}
				choice := ctrl.VerifChoiceSig.Peek()
				if ctrl.VerifChoiceKeySig.Peek() != key || choice == "" {
					return
				}
				target := ctrl.UnknownTargetEntry(cardKey)
				ctrl.RecordVerification(target, choice, ctrl.VerificationNoteSig.Peek())
			}).Height(28).PadXY(10, 0).Radius(RadiusItem).Align(kui.AlignCenter).Justify(kui.JustifyCenter).
				Key("btn-save-verification-" + key).NoShrink().
				Style(kui.Disabled(saveDisabled))
			save.Background(func() kui.Color {
				p := a.activePaletteOnUI()
				if saveDisabled() {
					return p.BgInput
				}
				return p.Accent
			})
			save.Children(func() {
				t := kui.Text("记录核实结果").FontSize(a.fs(FontSM)).NoShrink()
				medium(t)
				t.Foreground(func() kui.Color {
					p := a.activePaletteOnUI()
					if saveDisabled() {
						return p.TextTertiary
					}
					return p.TextInverse
				})
			})
		})
	})
}

func nameOfTool(ctrl *SessionController, cardKey string, c session.Card) string {
	if n := ctrl.ToolNamesSig.Peek()[cardKey]; n != "" {
		return n
	}
	return c.Preview
}

func renderOutputLines(a *DesktopApp, text string) {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	const maxLines = 500
	if len(lines) > maxLines {
		lines = append(append([]string{}, lines[:maxLines]...), "…（展开内容已截断显示，完整内容见 Artifacts / RawBlob）")
	}
	for _, ln := range lines {
		line := ln
		col := func() kui.Color { return a.activePaletteOnUI().TextPrimary }
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			col = func() kui.Color { return a.activePaletteOnUI().DiffGreen }
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			col = func() kui.Color { return a.activePaletteOnUI().DiffRed }
		}
		kui.Wrap(line).FillWidth().FontSize(a.fs(FontXS)).Monospace().LineHeight(18).Foreground(col)
	}
}

func buildErrorCard(a *DesktopApp, ctrl *SessionController) {
	kui.Show(func() bool {
		s := ctrl.SnapSig.Get()
		return s.LastRun != nil && s.LastRun.Outcome == session.RunFailed &&
			s.State != session.StateRunning && s.State != session.StateWaiting && s.State != session.StateStopping &&
			!sessionLoadBlocked(a)
	}, func() {
		centeredChatColumn(a, 0, func() {
			box := kui.Column().FillWidth().MarginXY(0, 2).
				Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).PadXY(12, 8).Gap(8).
				Key("er-error")
			box.Children(func() {
				reasonFn := func() string {
					if s := ctrl.SnapSig.Get(); s.LastRun != nil {
						return s.LastRun.Reason
					}
					return ""
				}
				canNow := func() (bool, string) {
					return SafeContinue(ctrl.SnapSig.Get(), reactiveUnknownCount(ctrl))
				}

				head := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
				head.Children(func() {
					lucideIcon("circle-x", 13, func() kui.Color { return a.activePaletteOnUI().DiffRed })
					t := kui.Text("运行失败").FontSize(a.fs(FontSM)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
					semibold(t)
					kui.Spacer()
					kui.Show(func() bool { can, _ := canNow(); return can }, func() {
						a.secBtn(func() string { return "继续请求" }, "btn-continue-run", func() {
							if can, _ := canNow(); can {
								ctrl.SubmitDraft(true)
							}
						}).PadXY(14, 0)
					})
					kui.Show(func() bool { _, why := canNow(); return why == "compact_first" }, func() {
						a.secBtn(func() string { return "立即压缩" }, "btn-compact-first", func() { ctrl.StartCompact() })
					})
					kui.Show(func() bool { _, why := canNow(); return why == "save_failed" }, func() {
						a.secBtn(func() string { return "重试保存" }, "btn-retry-save-card", func() { ctrl.FlushNow() })
					})
				})

				kui.Show(func() bool {
					r := reasonFn()
					return r == "output_truncated" || r == "run_budget" || r == "no_progress"
				}, func() {
					kui.Text(func() string {
						switch reasonFn() {
						case "output_truncated":
							return "输出已截断，本次工具调用未执行"
						case "run_budget":
							return "本次任务已达到运行上限"
						case "no_progress":
							return "工具重复执行，没有取得进展"
						default:
							return ""
						}
					}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				})
				kui.Wrap(reasonFn).FontSize(a.fs(FontXS)).Monospace().LineHeight(18).FillWidth().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				kui.Wrap(func() string {
					can, why := canNow()
					r := reasonFn()
					if why == "tool_unknown" {
						return "存在待核实工具结果，请先记录核实。"
					}
					if why == "target_unconfirmed" {
						return "发送目标未确认，请先确认发送目标。"
					}
					if !can && (r == "run_budget" || r == "no_progress") {
						return "不会自动重启。"
					}
					return "从上次工具结果继续请求模型，不会重跑测试。"
				}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			})
		})
	})
}

func setCardExpanded(ctrl *SessionController, key string, val bool) {
	m := map[string]bool{}
	for k, v := range ctrl.ExpandedCardsSig.Peek() {
		m[k] = v
	}
	m[key] = val
	ctrl.ExpandedCardsSig.Set(m)
}

// buildModelUnavailableNotice renders the non-blocking pg-model-unavailable strip.
func buildModelUnavailableNotice(a *DesktopApp) {
	row := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter).Key("model-unavailable-notice")
	row.Children(func() {
		g := kui.Row().Gap(6).Align(kui.AlignCenter).Grow(1).MinWidth(0)
		g.Children(func() {
			kui.Column().Width(7).Height(7).Radius(RadiusPill).NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().Warn })
			t := kui.Wrap("尚无可用模型。添加模型或检查密钥后再发送，草稿会保留。").FontSize(a.fs(FontXS)).Grow(1).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			medium(t)
		})
		a.secBtn(func() string { return "打开模型设置" }, "btn-open-model-settings", func() {
			a.SettingsTabSig.Set("model")
			a.SettingsOpenSig.Set(true)
		}).PadXY(10, 0)
	})
}

// buildContextBarRow renders the composer context percentage + 2px track and
// binds the non-layout-shifting context Popover when popSig != nil.
func buildContextBarRow(a *DesktopApp, trackWidthFn func() float64, usageFn func() session.ContextUsage, popSig *kui.Signal[bool], extraPopContent func()) *kui.Node {
	crow := kui.Row().FillWidth().Gap(6).Align(kui.AlignCenter).Height(14).Key("btn-context-popover")
	crow.Children(func() {
		t := kui.Text(func() string { return ContextPercentLabel(usageFn()) }).Monospace().FontSize(a.fs(Font2XS)).Width(28).Height(14).NoShrink().TextAlign(kui.TextStart).
			Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary }).Key("ctx-pct")
		medium(t)

		tr := kui.Row().FillWidth().Height(2).Radius(1).Background(func() kui.Color { return a.activePaletteOnUI().BgInput })
		tr.Children(func() {
			kui.Show(func() bool {
				u := usageFn()
				return u.Known && u.WindowTokens > 0 && u.InputTokens > 0
			}, func() {
				f := kui.Column().Height(2).Radius(1).Key("ctx-fill").Width(func() float64 {
					u := usageFn()
					if !u.Known || u.WindowTokens <= 0 || u.InputTokens <= 0 {
						return 0
					}
					tw := trackWidthFn()
					pct := float64(u.InputTokens) * 100.0 / float64(u.WindowTokens)
					w := math.Round(tw * pct / 100.0)
					if w < 0 {
						w = 0
					}
					if w > tw {
						w = tw
					}
					return w
				})
				f.Background(func() kui.Color {
					p := a.activePaletteOnUI()
					switch ContextBarTone(usageFn()) {
					case "warn":
						return p.Warn
					case "diff-red":
						return p.DiffRed
					default:
						return p.Accent
					}
				})
			})
		})
	})

	if popSig != nil {
		crow.Popover(popSig, kui.PopoverOptions{Placement: kui.PopoverTop, Width: 280}, func() {
			box := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusItem).PadXY(10, 8).Gap(2).Key("context-popover")
			box.Children(func() {
				ls := func() []string { return ContextSummaryLines(usageFn()) }
				t1 := kui.Text(func() string {
					lines := ls()
					if len(lines) > 0 {
						return lines[0]
					}
					return ""
				}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				semibold(t1)
				kui.Show(func() bool { return len(ls()) > 1 }, func() {
					kui.Text(func() string {
						lines := ls()
						if len(lines) > 1 {
							return lines[1]
						}
						return ""
					}).
						FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				})
				kui.Show(func() bool { return len(ls()) > 2 }, func() {
					kui.Text(func() string {
						lines := ls()
						if len(lines) > 2 {
							return lines[2]
						}
						return ""
					}).
						FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				})
				if extraPopContent != nil {
					extraPopContent()
				}
			})
		})

		knownAndIdle := func() bool { return usageFn().Known && !sessionLoadBlocked(a) }
		togglePop := func() {
			if popSig.Peek() {
				popSig.Set(false)
			} else if knownAndIdle() {
				popSig.Set(true)
			}
		}
		crow.Focusable(true).OnClick(togglePop).OnKey(enterSpace(togglePop))
		crow.OnHover(func(h bool) {
			if h && knownAndIdle() && !popSig.Peek() {
				popSig.Set(true)
			}
		})
	}
	return crow
}

// buildDraftTextArea renders the transparent auto-growing draft TextArea inside
// a FillWidth wrapper. Placeholder changes rebuild the TextArea via keyed Each
// while DraftSig preserves the draft text.
func buildDraftTextArea(a *DesktopApp, sig *kui.Signal[string], placeholderFn func() string, disabledFn func() bool, onSubmit func()) *kui.Node {
	holder := kui.Column().FillWidth().MinWidth(0)
	holder.Children(func() {
		kui.Each(func() []string { return []string{placeholderFn()} }, func(s string) string { return s }, func(ph string) {
			kui.TextArea(sig).
				Placeholder(ph).
				FontSize(a.fs(FontMD)).
				LineHeight(20).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).
				Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
				Border(0, kui.ColorClear).
				Radius(RadiusControl).
				PadXY(0, 4).
				FillWidth().
				Height(func() float64 {
					lines := strings.Count(sig.Get(), "\n") + 1
					if lines < 1 {
						lines = 1
					}
					if lines > 8 {
						lines = 8
					}
					return float64(lines)*20 + 8
				}).
				Key("composer-input").
				OnSubmit(func() {
					if !disabledFn() {
						onSubmit()
					}
				}).
				Style(kui.Disabled(disabledFn))
		})
	})
	return holder
}

type composerBarConfig struct {
	modelLabelFn func() string
	cwdFn        func() string
	draftFn      func() string
	iconFn       func() string // "square" or "arrow-up"
	activeFn     func() bool   // solid accent with draft-inactive styling
	disabledFn   func() bool
	actionTextFn func() string
	onPress      func()
}

// buildComposerBottomBar renders the 30px-tall bottom bar: model chip, branch,
// spacer, shortcut hint, and 30x30 circular primary button.
func buildComposerBottomBar(a *DesktopApp, cfg composerBarConfig) *kui.Node {
	bar := kui.Row().FillWidth().Height(30).Gap(14).Align(kui.AlignCenter)

	bar.Children(func() {
		// Model picker chip button (transparent, keyboard accessible).
		mb := kui.ButtonBase().Height(30).Gap(7).Align(kui.AlignCenter).Background(kui.ColorClear).Key("btn-model-picker").
			OnClick(func() { a.ModelPickerOpenSig.Set(true) })
		mb.Children(func() {
			lucideIcon("sparkles", 14, func() kui.Color { return a.activePaletteOnUI().Accent })
			mt := kui.Text(cfg.modelLabelFn).FontSize(a.fs(FontMD)).MaxLines(1, true).Ellipsis("…").MaxWidth(180).MinWidth(0).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			medium(mt)
			lucideIcon("chevron-down", 12, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		})

		// Branch badge (only when branch known; never fabricate main).
		kui.Each(func() []string {
			b := a.branchForCWD(cfg.cwdFn())
			if b == "" {
				return nil
			}
			return []string{b}
		}, func(s string) string { return s }, func(branch string) {
			r := kui.Row().Gap(4).Align(kui.AlignCenter).NoShrink()
			r.Children(func() {
				lucideIcon("git-branch", 12, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				kui.Text(branch).FontSize(a.fs(FontXS)).Monospace().MaxLines(1, true).Ellipsis("…").MaxWidth(96).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
		})

		kui.Spacer()

		kui.Show(func() bool { return cfg.actionTextFn() != "" }, func() {
			kui.Text(cfg.actionTextFn).FontSize(a.fs(FontXS)).MaxLines(1, true).Ellipsis("…").MinWidth(0).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		})

		// 30x30 circular button (kindColumn keeps explicit disabled bg from theme override).
		bgFn := func() kui.Color {
			p := a.activePaletteOnUI()
			if cfg.disabledFn() {
				return p.BgInput
			}
			if cfg.activeFn() || strings.TrimSpace(cfg.draftFn()) != "" {
				return p.Accent
			}
			return p.AccentSoft
		}
		fgFn := func() kui.Color {
			p := a.activePaletteOnUI()
			if cfg.disabledFn() {
				return p.TextTertiary
			}
			if cfg.activeFn() || strings.TrimSpace(cfg.draftFn()) != "" {
				return p.TextInverse
			}
			return p.Accent
		}
		guardedPress := func() {
			if !cfg.disabledFn() {
				cfg.onPress()
			}
		}
		btn := kui.Column().Width(30).Height(30).Radius(RadiusPill).NoShrink().Align(kui.AlignCenter).Justify(kui.JustifyCenter).
			Background(bgFn).Key("btn-primary-send").Focusable(true).
			OnClick(guardedPress).OnKey(enterSpace(guardedPress)).
			Style(kui.Disabled(cfg.disabledFn)).Tooltip("发送 / 投递调整方向 / 停止")
		btn.Children(func() {
			kui.Each(func() []string { return []string{cfg.iconFn()} }, func(s string) string { return s }, func(ic string) {
				sz := 15.0
				if ic == "square" {
					sz = 12
				}
				lucideIcon(ic, sz, fgFn)
			})
		})
	})
	return bar
}

// buildNewChatComposer builds the standalone composer for the empty new-chat page.
// Parent places the returned node inside its centered max-840 wrapper.
func buildNewChatComposer(a *DesktopApp) *kui.Node {
	modelUnavailable := func() bool {
		v := a.catState.ViewSig.Get()
		return v.Path != "" && !catalogHasUsableModel(v)
	}

	root := kui.Column().FillWidth().Gap(8).Key("new-chat-composer")
	root.Children(func() {
		card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
			Radius(RadiusSurface).Style(kui.PaddingLTRB(16, 10, 16, 12)).Gap(10)
		card.Children(func() {
			kui.Show(modelUnavailable, func() {
				buildModelUnavailableNotice(a)
			})

			buildContextBarRow(a, func() float64 { return chatContentWidth(a) - 32 - 28 - 6 },
				func() session.ContextUsage { return session.ContextUsage{} }, nil, nil)

			inputRow := kui.Row().FillWidth().Gap(10).Align(kui.AlignStart)
			inputRow.Children(func() {
				ic := lucideIcon("text-cursor-input", 15, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				ic.MarginXY(0, 3)
				buildDraftTextArea(a, a.NewChatDraftSig,
					func() string { return "向 gax 描述任务，⌘回车发送。运行中投递调整方向。" },
					modelUnavailable, func() {
						txt := a.NewChatDraftSig.Peek()
						if !modelUnavailable() && strings.TrimSpace(txt) != "" {
							a.submitNewChatDraft(txt)
						}
					})
			})

			buildComposerBottomBar(a, composerBarConfig{
				modelLabelFn: func() string {
					if modelUnavailable() {
						return "无可用模型"
					}
					d := a.catState.ViewSig.Get().DefaultModel.Model
					if d != "" {
						return d
					}
					return "选择模型"
				},
				cwdFn: func() string {
					ws := a.WorkspacesSig.Get()
					if len(ws) > 0 {
						return ws[0].Path
					}
					return ""
				},
				draftFn:    func() string { return a.NewChatDraftSig.Get() },
				iconFn:     func() string { return "arrow-up" },
				activeFn:   func() bool { return false },
				disabledFn: modelUnavailable,
				actionTextFn: func() string {
					_ = a.NewChatDraftSig.Get()
					if modelUnavailable() {
						return ""
					}
					return "⌘回车 发送"
				},
				onPress: func() { a.submitNewChatDraft(a.NewChatDraftSig.Peek()) },
			})
		})
	})
	return root
}

func buildPendingSummaryStrip(a *DesktopApp, ctrl *SessionController) {
	box := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).PadXY(12, 8).Gap(4).Key("run-queue-strip")
	box.Children(func() {
		top := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
		top.Children(func() {
			g := kui.Row().Gap(6).Align(kui.AlignCenter).NoShrink()
			g.Children(func() {
				d := kui.Column().Width(7).Height(7).Radius(RadiusPill).NoShrink()
				d.Background(func() kui.Color {
					p := a.activePaletteOnUI()
					if len(ctrl.SnapSig.Get().Pending) > 0 {
						return p.Warn
					}
					return p.TextTertiary
				})
				lt := kui.Text(func() string {
					cur := ctrl.SnapSig.Get()
					np, ns, nr := len(cur.Pending), len(cur.Staged), len(cur.Restores)
					label := ""
					switch {
					case np > 0:
						label = fmt.Sprintf("待发 %d 条", np)
						if ns > 0 {
							label += fmt.Sprintf(" · 暂存 %d 条", ns)
						}
						if nr > 0 {
							label += fmt.Sprintf(" · 待领取 %d 条", nr)
						}
					case ns > 0:
						label = fmt.Sprintf("暂存 %d 条", ns)
						if nr > 0 {
							label += fmt.Sprintf(" · 待领取 %d 条", nr)
						}
					default:
						label = fmt.Sprintf("待领取 %d 条", nr)
					}
					return label
				}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				medium(lt)
			})
			kui.Text(func() string {
				cur := ctrl.SnapSig.Get()
				if len(cur.Pending) > 0 {
					return "下一安全边界生效"
				}
				if cur.LastRun != nil && cur.LastRun.Outcome == session.RunStopped {
					if cur.LastRun.Reason == "user_abort" || cur.LastRun.Reason == "canceled" {
						return "停止后未投递，不自动发送"
					}
					return "中断后未投递，不自动发送"
				}
				return "不自动发送"
			}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			kui.Spacer()
			mb := a.secBtn(func() string { return "管理待发" }, "btn-manage-pending", func() {
				ctrl.ShowPendingPanelSig.Set(true)
			}).PadXY(10, 0)
			medium(mb)
		})

		kui.Text(func() string {
			cur := ctrl.SnapSig.Get()
			if len(cur.Pending) > 0 {
				txt := cur.Pending[0].Text
				if strings.TrimSpace(txt) == "" {
					txt = fmt.Sprintf("附件 %d 项", len(cur.Pending[0].Files))
				}
				return "下一条 · 调整方向：" + txt
			}
			if len(cur.Staged) > 0 {
				return "最近暂存：" + cur.Staged[0].Text
			}
			if len(cur.Restores) > 0 && len(cur.Restores[0].Items) > 0 {
				return "待领取：" + cur.Restores[0].Items[0].Text
			}
			return "待领取批次可转入暂存或合并到草稿"
		}).FontSize(a.fs(FontXS)).MaxLines(1, true).Ellipsis("…").FillWidth().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
	})
}

func buildComposer(a *DesktopApp, ctrl *SessionController) {
	modelUnavailable := func() bool { return sessionModelUnavailable(a, ctrl.SnapSig.Get()) }
	inputDisabled := func() bool {
		return sessionLoadBlocked(a) || ctrl.SnapSig.Get().ReadOnly || modelUnavailable()
	}
	sendDisabled := func() bool {
		s := ctrl.SnapSig.Get()
		return inputDisabled() || s.State == session.StateStopping || s.Compacting || ctrl.CancellingAdmissionSig.Get()
	}

	outer := kui.Row().FillWidth().Justify(kui.JustifyCenter)
	outer.Children(func() {
		col := kui.Column().Width(func() float64 { return chatContentWidth(a) }).PadXY(0, 8).Gap(8)
		col.Children(func() {
			// A. Pending summary strip (only when non-empty).
			kui.Show(func() bool {
				s := ctrl.SnapSig.Get()
				return len(s.Pending)+len(s.Staged)+len(s.Restores) > 0
			}, func() {
				buildPendingSummaryStrip(a, ctrl)
			})

			// Tool unknown non-blocking hold notice.
			kui.Show(func() bool {
				if reactiveUnknownCount(ctrl) > 0 {
					return true
				}
				for _, c := range ctrl.CardsSig.Get() {
					if l, _ := ToolStatusInfo(c.Status); l == "执行结果待核实" {
						return true
					}
				}
				return false
			}, func() {
				r := kui.Row().FillWidth().Gap(6).Align(kui.AlignCenter).Key("tool-unknown-hold")
				r.Children(func() {
					kui.Column().Width(7).Height(7).Radius(RadiusPill).NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					t := kui.Text("单个工具结果待核实，不阻塞会话；记录后不会自动重试。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					medium(t)
				})
			})

			// Model unavailable notice above input card.
			kui.Show(modelUnavailable, func() {
				buildModelUnavailableNotice(a)
			})

			// CompactErr / ActionErr as standalone small lines (not in error card).
			kui.Show(func() bool { return ctrl.CompactErrSig.Get() != "" }, func() {
				kui.Wrap(func() string { return ctrl.CompactErrSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().Warn })
			})
			kui.Show(func() bool { return ctrl.ActionErrSig.Get() != "" }, func() {
				kui.Wrap(func() string { return ctrl.ActionErrSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
			})

			// Workspace unavailable replacement card (pg-workspace-missing).
			kui.Show(func() bool { return ctrl.SnapSig.Get().ReadOnly }, func() {
				wsBox := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).PadXY(12, 10).Gap(8).Key("workspace-missing-card")
				wsBox.Children(func() {
					r := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
					r.Children(func() {
						t := kui.Text("工作区不可用，只能查看历史").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
						medium(t)
						kui.Spacer()
						a.secBtn(func() string { return "重新绑定" }, "btn-rebind-workspace", func() {
							s := ctrl.SnapSig.Peek()
							a.RequestRebind(ctrl.Session().ID(), s.CWD, s.CWD)
						}).PadXY(10, 0)
					})
					kui.Text(func() string { return homeShorten(ctrl.SnapSig.Get().CWD) }).FontSize(a.fs(FontXS)).Monospace().MaxLines(1, true).Ellipsis("…").Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				})
			})

			// Normal composer card.
			kui.Show(func() bool { return !ctrl.SnapSig.Get().ReadOnly }, func() {
				card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
					Radius(RadiusSurface).Style(kui.PaddingLTRB(16, 10, 16, 12)).Gap(10).Key("composer-card")
				card.Children(func() {
					// Context row with popover actions.
					buildContextBarRow(a, func() float64 { return chatContentWidth(a) - 32 - 28 - 6 },
						func() session.ContextUsage { return ctrl.SnapSig.Get().Context },
						ctrl.ShowContextPopSig,
						func() {
							br := kui.Row().Gap(8).Align(kui.AlignCenter).MarginLTRB(0, 6, 0, 0)
							br.Children(func() {
								cb := a.secBtn(func() string { return "立即压缩" }, "btn-compact-now", func() {
									s := ctrl.SnapSig.Peek()
									if s.State != session.StateWaiting && !s.Compacting {
										ctrl.StartCompact()
									}
								}).FontSize(a.fs(FontXS)).Height(26).PadXY(10, 0)
								cb.Style(kui.Disabled(func() bool {
									s := ctrl.SnapSig.Get()
									return s.State == session.StateWaiting || s.Compacting
								}))
								kui.Show(func() bool { return ctrl.SnapSig.Get().Compacting }, func() {
									a.secBtn(func() string { return "取消压缩" }, "btn-cancel-compact-pop", func() { ctrl.CancelCompact() }).FontSize(a.fs(FontXS)).Height(26).PadXY(10, 0)
								})
								a.secBtn(func() string { return "添加图片" }, "btn-attach-image", func() {
									if a.opts.OpenFiles != nil {
										ctrl.AttachImages(a.opts.OpenFiles())
									}
								}).FontSize(a.fs(FontXS)).Height(26).PadXY(10, 0)
							})
						})

					// Local image count hint above input when images attached.
					kui.Show(func() bool { return len(ctrl.PendingFilesSig.Get()) > 0 }, func() {
						kui.Text(func() string {
							return fmt.Sprintf("本地图片 %d 张（发送时上传）", len(ctrl.PendingFilesSig.Get()))
						}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})

					// Input row.
					inputRow := kui.Row().FillWidth().Gap(10).Align(kui.AlignStart)
					inputRow.Children(func() {
						ic := lucideIcon("text-cursor-input", 15, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						ic.MarginXY(0, 3)
						buildDraftTextArea(a, ctrl.DraftSig, func() string {
							switch a.LoadStateSig.Get() {
							case "loading":
								return "载入后可继续输入。"
							case "failed":
								return "载入失败，暂不可发送。"
							default:
								return "向 gax 描述任务，⌘回车发送。运行中投递调整方向。"
							}
						}, inputDisabled, func() { ctrl.SubmitDraft(false) })
					})

					// Draft notice line (image save status, submit feedback).
					kui.Show(func() bool { return ctrl.NoticeSig.Get() != "" }, func() {
						kui.Text(func() string { return ctrl.NoticeSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})

					// Bottom bar.
					buildComposerBottomBar(a, composerBarConfig{
						modelLabelFn: func() string {
							switch a.LoadStateSig.Get() {
							case "loading":
								return "载入中"
							case "failed":
								return "模型未知"
							}
							if modelUnavailable() {
								return "无可用模型"
							}
							s := ctrl.SnapSig.Get()
							if s.Model.Model != "" {
								return s.Model.Model
							}
							return "选择模型"
						},
						cwdFn:   func() string { return ctrl.SnapSig.Get().CWD },
						draftFn: func() string { return ctrl.DraftSig.Get() },
						iconFn: func() string {
							s := ctrl.SnapSig.Get()
							if len(s.Admitting) > 0 || s.State == session.StateRunning || s.State == session.StateWaiting {
								return "square"
							}
							return "arrow-up"
						},
						activeFn: func() bool {
							s := ctrl.SnapSig.Get()
							return len(s.Admitting) > 0 || s.State == session.StateRunning || s.State == session.StateWaiting
						},
						disabledFn: sendDisabled,
						actionTextFn: func() string {
							if inputDisabled() {
								return ""
							}
							s := ctrl.SnapSig.Get()
							if s.State == session.StateStopping {
								return "停止期间不可提交"
							}
							if s.State == session.StateRunning || s.State == session.StateWaiting {
								return "⌘回车 投递调整方向"
							}
							if (s.LastRun != nil && s.LastRun.Outcome == session.RunStopped) || strings.TrimSpace(ctrl.DraftSig.Get()) != "" {
								return "⌘回车 发送"
							}
							return ""
						},
						onPress: func() { ctrl.PrimaryButtonAction() },
					})
				})
			})
		})
	})

	// Debounced draft persistence (single Watch for this view).
	kui.Watch(ctrl.DraftSig.Get, func(v, _ string) { ctrl.OnDraftEdited(v) })
}

func ctrlReloadSkillsWorker(ctrl *SessionController) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, _ = ctrl.sess.Config().Reload(ctx, session.ReloadSkills)
}
