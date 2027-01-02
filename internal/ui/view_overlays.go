package ui

import (
	"strings"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

func shortID(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}

func (a *DesktopApp) subtleDivider() *kui.Node {
	return kui.Row().FillWidth().Height(1).NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().BorderSubtle })
}

func (a *DesktopApp) modalTextInput(sig *kui.Signal[string], placeholder string) *kui.Node {
	ti := kui.TextInput(sig).Placeholder(placeholder).FontSize(a.fs(FontMD)).
		FillWidth().Height(30).PadXY(10, 6).Radius(RadiusControl).
		Border(0, kui.ColorClear).
		Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
		Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
	return ti
}

func (a *DesktopApp) modalPasswordInput(sig *kui.Signal[string], placeholder string) *kui.Node {
	return a.modalTextInput(sig, placeholder).Password()
}

// editProviderKeyState reports the stored key state for the provider being
// edited, used for copy inside the edit-provider modal.
func editProviderKeyState(c *CatalogState) model.KeyState {
	id := c.EditTargetSig.Get()
	for _, p := range c.ViewSig.Peek().Providers {
		if p.Spec.ID == id {
			return p.KeyState
		}
	}
	return model.KeyMissing
}

// currentBuiltinPreset reports the selected built-in preset in add mode.
func currentBuiltinPreset(c *CatalogState) (model.ProviderPreset, bool) {
	pi := c.AddPresetSig.Get()
	if pi < 0 || pi >= len(c.Presets) {
		return model.ProviderPreset{}, false
	}
	p := c.Presets[pi]
	if p.PresetID == "custom" || p.PresetID == "" {
		return model.ProviderPreset{}, false
	}
	return p, true
}

func (a *DesktopApp) modalSelect(options []string, sel *kui.Signal[string]) *kui.Node {
	s := kui.Select(options, sel).FontSize(a.fs(FontMD)).FillWidth().Height(30).
		PadXY(10, 6).Radius(RadiusControl).
		Border(0, kui.ColorClear).
		Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
		Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
	return s
}

func (a *DesktopApp) modalHeaderRow(title func() string, onClose func(), closeKey string) *kui.Node {
	r := kui.Row().FillWidth().NoShrink().Align(kui.AlignCenter).Gap(8)
	r.Children(func() {
		t := kui.Text(title).FontSize(a.fs(FontLG)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
		semibold(t)
		kui.Spacer()
		a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, closeKey, onClose)
	})
	return r
}

func rightButtonsRow(build func()) *kui.Node {
	r := kui.Row().FillWidth().Justify(kui.JustifyEnd).Gap(8).Align(kui.AlignCenter)
	r.Children(build)
	return r
}

type paletteEntry struct {
	item      PaletteItem
	flatIndex int
	header    string
	divider   bool
}

func paletteRightHint(p PaletteItem) string {
	if strings.HasPrefix(p.Action, "session:") {
		return p.Detail
	}
	switch p.Action {
	case "win:new-session":
		return "⌘⇧N"
	case "win:toggle-rail":
		return "⌘T"
	}
	d := strings.TrimSpace(p.Detail)
	if d == "" {
		return ""
	}
	if strings.HasPrefix(d, "⌘") {
		first := strings.Fields(d)[0]
		if !strings.Contains(first, " ") && len([]rune(first)) <= 8 {
			return first
		}
	}
	return ""
}

func (a *DesktopApp) buildPaletteOverlay() {
	host := kui.Column().Width(0).Height(0).Key("palette-dialog-host")
	host.Dialog(a.PaletteOpenSig, kui.DialogOptions{Title: "", Width: 480, CloseOnScrim: false}, func() {
		if a.PaletteIndexSig.Peek() != 0 {
			a.PaletteIndexSig.Set(0)
		}
		kui.Watch(a.PaletteQuerySig.Get, func(_, _ string) {
			if a.PaletteIndexSig.Peek() != 0 {
				a.PaletteIndexSig.Set(0)
			}
		})
		root := kui.Column().FillWidth().Pad(4).Gap(12).Key("pg-command-palette")
		root.OnKey(func(ev kui.KeyEvent) bool {
			items := a.PaletteItems()
			switch ev.Key {
			case "Down":
				if len(items) == 0 {
					return true
				}
				idx := a.PaletteIndexSig.Peek() + 1
				if idx >= len(items) || idx < 0 {
					idx = 0
				}
				a.PaletteIndexSig.Set(idx)
				return true
			case "Up":
				if len(items) == 0 {
					return true
				}
				idx := a.PaletteIndexSig.Peek() - 1
				if idx < 0 {
					idx = len(items) - 1
				}
				a.PaletteIndexSig.Set(idx)
				return true
			case "Enter":
				if len(items) > 0 {
					i := a.PaletteIndexSig.Peek()
					if i < 0 || i >= len(items) {
						i = 0
					}
					a.RunPaletteItem(items[i])
				}
				return true
			}
			return false
		})
		root.Children(func() {
			// Custom header with non-focusable close so Dialog focuses the search input first.
			hdr := kui.Row().FillWidth().NoShrink().Align(kui.AlignCenter).Gap(8)
			hdr.Children(func() {
				t := kui.Text("命令面板").FontSize(a.fs(FontLG)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				semibold(t)
				kui.Spacer()
				cb := a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, "btn-palette-close", func() { a.PaletteOpenSig.Set(false) })
				cb.Focusable(false)
			})

			search := kui.Row().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
				Radius(RadiusControl).PadXY(10, 8).Gap(8).Align(kui.AlignCenter)
			search.Children(func() {
				lucideIcon("text-cursor-input", 15, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				kui.TextInput(a.PaletteQuerySig).Placeholder("搜索命令或会话").FontSize(a.fs(FontMD)).
					FillWidth().Height(22).Pad(0).Border(0, kui.ColorClear).
					Background(kui.ColorClear).
					Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).
					Key("palette-input")
			})

			sc := kui.Scroll().FillWidth().MaxHeight(280)
			sc.Children(func() {
				card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
					Radius(RadiusItem).PadXY(12, 10).Gap(4)
				card.Children(func() {
					kui.Each(func() []paletteEntry {
						items := a.PaletteItems()
						out := make([]paletteEntry, 0, len(items)+2)
						prevGroup := ""
						for i, it := range items {
							grp := "当前工作区"
							if strings.HasPrefix(it.Action, "session:") {
								grp = "会话"
							}
							if grp != prevGroup {
								out = append(out, paletteEntry{header: grp, divider: prevGroup != "" && grp == "会话"})
								prevGroup = grp
							}
							out = append(out, paletteEntry{item: it, flatIndex: i})
						}
						return out
					}, func(e paletteEntry) string {
						return e.header + "|" + e.item.Key
					}, func(e paletteEntry) {
						if e.header != "" {
							box := kui.Column().FillWidth().Gap(4)
							box.Children(func() {
								if e.divider {
									a.subtleDivider()
								}
								kui.Text(e.header).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							})
							return
						}
						p := e.item
						idx := e.flatIndex
						selected := func() bool { return a.PaletteIndexSig.Get() == idx }
						r := kui.Row().FillWidth().Height(34).PadXY(10, 0).Gap(8).Align(kui.AlignCenter).Radius(RadiusItem).Focusable(true)
						r.Background(func() kui.Color {
							if selected() {
								return a.activePaletteOnUI().BgInput
							}
							return kui.ColorClear
						})
						r.OnClick(func() { a.RunPaletteItem(p) })
						r.OnKey(func(ev kui.KeyEvent) bool {
							if ev.Key == "Enter" && !ev.Repeat {
								a.RunPaletteItem(p)
								return true
							}
							return false
						})
						r.Children(func() {
							lbl := kui.Text(p.Label).FontSize(a.fs(FontMD)).NoShrink().
								MaxLines(1, true).Ellipsis("…").
								Foreground(func() kui.Color {
									if selected() {
										return a.activePaletteOnUI().TextPrimary
									}
									return a.activePaletteOnUI().TextSecondary
								})
							medium(lbl)
							kui.Spacer()
							if hint := paletteRightHint(p); hint != "" {
								kui.Text(hint).FontSize(a.fs(FontXS)).NoShrink().
									Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							}
						})
					})
					kui.Show(func() bool { return len(a.PaletteItems()) == 0 }, func() {
						kui.Text("无匹配命令或会话").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					})
				})
			})
			kui.Text("↑ ↓ 选择　回车执行　Esc 关闭").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
		})
	})
}

func (a *DesktopApp) buildTreeOverlay() {
	openSig, onClose := dialogBoolBridge(
		func() bool { _ = a.ActiveIDSig.Get(); return a.ShowTopTreeOpen() },
		func(v bool) {
			if !v {
				if c := a.ActiveCtrl(); c != nil {
					c.CloseTreePicker()
				}
			}
		},
	)
	host := kui.Column().Width(0).Height(0).Key("tree-dialog-host")
	host.Dialog(openSig, kui.DialogOptions{Title: "", Width: 480, CloseOnScrim: false, OnClose: onClose}, func() {
		ctrl := a.ActiveCtrl()
		if ctrl == nil {
			return
		}
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("tree-dialog")
		box.Children(func() {
			h := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
			h.Children(func() {
				t := kui.Text(func() string {
					switch ctrl.TreeModeSig.Get() {
					case "branch":
						return "在新会话分支（选择节点）"
					case "fork", "fork-tree":
						return "复制分叉（选择节点或整树）"
					default:
						return "从历史节点继续（选择节点）"
					}
				}).FontSize(a.fs(FontLG)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				semibold(t)
				kui.Spacer()
				a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, "btn-close-tree-dialog", func() { ctrl.CloseTreePicker() })
			})
			modes := kui.Row().Gap(6)
			modes.Children(func() {
				a.secBtn(func() string { return "继续" }, "tree-mode-navigate", func() { ctrl.TreeModeSig.Set("navigate") })
				a.secBtn(func() string { return "分支" }, "tree-mode-branch", func() { ctrl.TreeModeSig.Set("branch") })
				a.secBtn(func() string { return "分叉" }, "tree-mode-fork", func() { ctrl.TreeModeSig.Set("fork") })
				a.priBtn(func() string { return "整树分叉" }, "btn-fork-all-tree", func() {
					ctrl.TreeModeSig.Set("fork-tree")
					ctrl.ApplyTreePick("fork-tree", ctrl.TreeDraftActionSig.Peek())
				})
			})
			kui.Text("切点草稿处理：").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			dr := kui.Row().Gap(6)
			dr.Children(func() {
				a.secBtn(func() string { return "保留现稿" }, "tree-draft-preserve", func() { ctrl.TreeDraftActionSig.Set("preserve") })
				a.secBtn(func() string { return "暂存现稿并使用候选" }, "tree-draft-stage", func() { ctrl.TreeDraftActionSig.Set("stage") })
				a.secBtn(func() string { return "替换现稿" }, "tree-draft-replace", func() { ctrl.TreeDraftActionSig.Set("replace") })
			})
			sc := kui.Scroll().FillWidth().MaxHeight(360)
			sc.Children(func() {
				inner := kui.Column().FillWidth().Gap(3)
				inner.Children(func() {
					kui.Each(ctrl.TreeItemsSig, func(it session.HistoryItem) string { return string(it.ID) }, func(it session.HistoryItem) {
						r := kui.Row().FillWidth().Background(func() kui.Color {
							if ctrl.TreePickSig.Get() == string(it.ID) {
								return a.activePaletteOnUI().AccentSoft
							}
							return a.activePaletteOnUI().BgCard
						}).Radius(RadiusItem).Pad(8).Gap(6).Align(kui.AlignCenter)
						r.OnClick(func() { ctrl.TreePickSig.Set(string(it.ID)) })
						r.Children(func() {
							info := kui.Column().Grow(1).Gap(2)
							info.Children(func() {
								summary := it.Summary
								if summary == "" && it.Message != nil {
									for _, p := range it.Message.Parts {
										if t, ok := p.(message.Text); ok {
											summary = string(t)
											break
										}
									}
								}
								if summary == "" {
									summary = string(it.ID)
								}
								summary = firstLine(summary)
								kui.Text(summary).FontSize(a.fs(FontSM)).MaxLines(1, true).Ellipsis("…").Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
								meta := it.At.Format("15:04:05") + " · ID " + shortID(string(it.ID)) + " · 子节点 " + itoa(it.Children)
								kui.Text(meta).FontSize(a.fs(Font2XS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
							if it.Children > 1 {
								kui.Text("分支点").FontSize(a.fs(Font2XS)).Foreground(func() kui.Color { return a.activePaletteOnUI().Accent })
							}
							if it.OnPath {
								kui.Text("当前路径").FontSize(a.fs(Font2XS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffGreen })
							}
							if it.CanNavigate {
								a.secBtn(func() string { return "继续" }, "", func() {
									ctrl.TreePickSig.Set(string(it.ID))
									ctrl.TreeModeSig.Set("navigate")
									ctrl.ApplyTreePick("navigate", ctrl.TreeDraftActionSig.Peek())
								})
							}
							if it.CanBranch {
								a.secBtn(func() string { return "分支" }, "", func() {
									ctrl.TreePickSig.Set(string(it.ID))
									ctrl.ApplyTreePick("branch", ctrl.TreeDraftActionSig.Peek())
								})
							}
							if it.CanFork {
								a.secBtn(func() string { return "分叉" }, "", func() {
									ctrl.TreePickSig.Set(string(it.ID))
									ctrl.ApplyTreePick("fork", ctrl.TreeDraftActionSig.Peek())
								})
							}
						})
					})
				})
			})
			kui.Show(func() bool { return ctrl.ActionErrSig.Get() != "" }, func() {
				kui.Text(func() string { return ctrl.ActionErrSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().Warn })
			})
		})
	})
}

type presetView struct {
	idx   int
	id    string
	label string
	group string
}

func buildPresetViews(presetsLen int, nameAt func(int) (id, label, group string)) []presetView {
	out := make([]presetView, 0, presetsLen)
	for i := range presetsLen {
		id, label, group := nameAt(i)
		if id == "custom" {
			continue
		}
		if id == "demo" {
			label = "Demo"
		}
		out = append(out, presetView{idx: i, id: id, label: label, group: group})
	}
	return out
}

func (a *DesktopApp) buildCatalogOverlays() {
	c := a.catState
	// Add / edit provider 480 modal (never asks for key value — only env var name).
	host := kui.Column().Width(0).Height(0).Key("provider-add-dialog-host")
	host.Dialog(c.AddOpenSig, kui.DialogOptions{Title: "", Width: 480, CloseOnScrim: false}, func() {
		presetOpen := kui.NewSignal(false)
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("pg-settings-model-add")
		box.Children(func() {
			a.modalHeaderRow(func() string {
				if c.EditTargetSig.Get() != "" {
					return "编辑服务商"
				}
				return "添加服务商"
			}, func() { c.AddOpenSig.Set(false) }, "btn-close-provider-add")

			kui.Text(func() string {
				if c.EditTargetSig.Get() != "" {
					if c.IsBuiltinProvider(c.CurrentEditProvider()) {
						return "更新 API 密钥；留空保持不变，输入新密钥将覆盖已保存密钥。"
					}
					return "修改服务商配置；API 密钥留空保持不变。"
				}
				return "内建服务商只需填 API 密钥；自定义可展开高级字段。"
			}).FontSize(a.fs(FontXS)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })

			card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusCard).PadXY(16, 14).Gap(12)
			card.Children(func() {
				// Preset selector (add mode only).
				kui.Show(func() bool { return c.EditTargetSig.Get() == "" }, func() {
					f := kui.Column().FillWidth().Gap(4)
					f.Children(func() {
						lr := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
						lr.Children(func() {
							kui.Text("服务商").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							kui.Spacer()
							kui.Text("内建服务商已内置接口与地址").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						})
						field := kui.Row().FillWidth().Height(30).PadXY(10, 6).Gap(8).Align(kui.AlignCenter).
							Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Radius(RadiusControl).Key("btn-preset-dropdown")
						field.OnClick(func() { presetOpen.Set(!presetOpen.Peek()) })
						field.Children(func() {
							kui.Text(func() string {
								pi := c.AddPresetSig.Get()
								if pi < 0 || pi >= len(c.Presets) || c.Presets[pi].PresetID == "custom" {
									return "自定义"
								}
								return c.Presets[pi].DisplayName
							}).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
							kui.Spacer()
							kui.Each(func() []string {
								if presetOpen.Get() {
									return []string{"chevron-up"}
								}
								return []string{"chevron-down"}
							}, func(s string) string { return s }, func(ic string) {
								lucideIcon(ic, 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
						})
						// Expanded preset list replaces lower form fields inside the card (pg-settings-model-presets).
						kui.Show(presetOpen.Get, func() {
							list := kui.Column().FillWidth().Gap(2).Key("pg-settings-model-presets")
							list.Style(kui.PaddingLTRB(0, 4, 0, 0))
							list.Children(func() {
								selOpt := func() bool {
									pi := c.AddPresetSig.Get()
									return pi < 0 || pi >= len(c.Presets) || c.Presets[pi].PresetID == "custom"
								}
								cr := kui.Row().FillWidth().PadXY(10, 5).Radius(RadiusItem).Background(func() kui.Color {
									if selOpt() {
										return a.activePaletteOnUI().BgInput
									}
									return kui.ColorClear
								}).Key("preset-opt-custom")
								cr.OnClick(func() {
									kui.Batch(func() {
										c.ApplyPresetToForm(-1)
										c.NameSig.Set("")
										c.EndpointSig.Set("")
										c.EnvSig.Set("")
										if c.ProtoSig.Peek() == "demo" {
											c.ProtoSig.Set("openai-compatible")
										}
										presetOpen.Set(false)
									})
								})
								cr.Children(func() {
									t := kui.Text("自定义").FontSize(a.fs(FontMD)).Foreground(func() kui.Color {
										if selOpt() {
											return a.activePaletteOnUI().TextPrimary
										}
										return a.activePaletteOnUI().TextSecondary
									})
									medium(t)
								})

								buildItem := func(v presetView) *kui.Node {
									rr := kui.Column().PadXY(10, 5).Radius(RadiusItem).Background(func() kui.Color {
										if c.AddPresetSig.Get() == v.idx {
											return a.activePaletteOnUI().BgInput
										}
										return kui.ColorClear
									}).Key("preset-opt-" + itoa(v.idx))
									rr.OnClick(func() {
										kui.Batch(func() {
											c.ApplyPresetToForm(v.idx)
											presetOpen.Set(false)
										})
									})
									rr.Children(func() {
										t := kui.Text(v.label).FontSize(a.fs(FontMD)).Foreground(func() kui.Color {
											if c.AddPresetSig.Get() == v.idx {
												return a.activePaletteOnUI().TextPrimary
											}
											return a.activePaletteOnUI().TextSecondary
										})
										regular(t)
									})
									return rr
								}

								views := buildPresetViews(len(c.Presets), func(i int) (string, string, string) {
									p := c.Presets[i]
									return p.PresetID, p.DisplayName, p.GroupLabel
								})
								groupOrder := []string{"官方 API", "网关", "本地", "离线"}
								for _, g := range groupOrder {
									groupItems := []presetView{}
									for _, v := range views {
										if v.group == g {
											groupItems = append(groupItems, v)
										}
									}
									if len(groupItems) == 0 {
										continue
									}
									gh := kui.Column().FillWidth()
									gh.Style(kui.PaddingLTRB(10, 6, 10, 0))
									gh.Children(func() {
										gt := kui.Text(g).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
										semibold(gt)
									})
									if len(groupItems) == 1 {
										// Single-item groups (本地 / 离线) occupy full row (ps-p11, ps-p12).
										item := buildItem(groupItems[0])
										item.FillWidth()
									} else {
										// Multi-item groups use compact two-column rows with 4px gap (ps-row-*).
										for i := 0; i < len(groupItems); i += 2 {
											row := kui.Row().FillWidth().Gap(4)
											row.Children(func() {
												c1 := buildItem(groupItems[i])
												c1.FillWidth()
												if i+1 < len(groupItems) {
													c2 := buildItem(groupItems[i+1])
													c2.FillWidth()
												} else {
													kui.Column().FillWidth().Height(8)
												}
											})
										}
									}
								}
							})
						})
					})

				})

				// Shared advanced fields for custom providers and edit mode.
				// Built-in edit mode hides protocol/endpoint/credential labels
				// because those presets are fixed; only name + API key remain.
				renderAdvanced := func(edit, builtin bool) {
					nameF := kui.Column().FillWidth().Gap(4)
					nameF.Children(func() {
						kui.Text("名称").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						a.modalTextInput(c.NameSig, "我的服务商")
					})

					showTechnical := func() bool { return !(edit && builtin) }
					kui.Show(func() bool { return showTechnical() && c.ProtoSig.Get() == "demo" }, func() {
						kui.Text("离线回放，不需要 Endpoint 与密钥。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})

					kui.Show(func() bool { return showTechnical() && c.ProtoSig.Get() != "demo" }, func() {
						protoLabels := []string{}
						protoByLabel := map[string]string{}
						labelByAPI := map[string]string{}
						for _, p := range c.Protocols {
							if p.APIType == "demo" {
								continue
							}
							protoLabels = append(protoLabels, p.DisplayName)
							protoByLabel[p.DisplayName] = p.APIType
							labelByAPI[p.APIType] = p.DisplayName
						}
						curLabel := labelByAPI[c.ProtoSig.Peek()]
						if curLabel == "" && len(protoLabels) > 0 {
							curLabel = protoLabels[0]
						}
						pSig := kui.NewSignal(curLabel)
						protoF := kui.Column().FillWidth().Gap(4)
						protoF.Children(func() {
							kui.Text("接口类型").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							sel := a.modalSelect(protoLabels, pSig)
							sel.Style(kui.Disabled(func() bool {
								return edit || c.EditTargetSig.Get() != ""
							}))
							kui.Watch(pSig.Get, func(v, _ string) {
								if api, ok := protoByLabel[v]; ok && api != c.ProtoSig.Peek() {
									c.ProtoSig.Set(api)
								}
							})
							kui.Watch(c.ProtoSig.Get, func(api, _ string) {
								if lbl := labelByAPI[api]; lbl != "" && lbl != pSig.Peek() {
									pSig.Set(lbl)
								}
							})
						})
					})

					kui.Show(func() bool { return showTechnical() && c.ProtoSig.Get() != "demo" }, func() {
						epF := kui.Column().FillWidth().Gap(4)
						epF.Children(func() {
							kui.Text("Endpoint").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							a.modalTextInput(c.EndpointSig, "填服务商文档里的 API 地址")
						})
					})

					kui.Show(func() bool { return showTechnical() && c.ProtoSig.Get() != "demo" }, func() {
						envF := kui.Column().FillWidth().Gap(4)
						envF.Children(func() {
							kui.Text("凭据标识").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							a.modalTextInput(c.EnvSig, "OPENAI_API_KEY").Monospace()
							kui.Text("仅作为本地数据库键名，不读环境变量。").FontSize(a.fs(FontXS)).
								Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						})
					})

					if edit {
						kui.Show(func() bool { return c.ProtoSig.Get() != "demo" && c.EnvSig.Get() != "" }, func() {
							keyF := kui.Column().FillWidth().Gap(4)
							keyF.Children(func() {
								kui.Text("API 密钥").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
								a.modalPasswordInput(c.AddKeySig, "粘贴新的 API 密钥（留空保持不变）").Key("input-edit-provider-key")
								kui.Text(func() string {
									if editProviderKeyState(c) == model.KeyMissing {
										return "当前未保存 API 密钥；填入后保存即可生效。"
									}
									return "已设置密钥；留空保持不变，输入新密钥将加密覆盖。"
								}).FontSize(a.fs(FontXS)).LineHeight(16).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
						})
					}
				}

				// Add mode: lower form fields (hidden while preset list is expanded).
				kui.Show(func() bool { return c.EditTargetSig.Get() == "" && !presetOpen.Get() }, func() {
					isBuiltin := func() bool {
						_, ok := currentBuiltinPreset(c)
						return ok
					}
					// Built-in presets keep name/type/endpoint/env internal and ask
					// only for the API key.
					kui.Show(isBuiltin, func() {
						kui.Show(func() bool {
							p, _ := currentBuiltinPreset(c)
							return p.EnvVar != ""
						}, func() {
							keyF := kui.Column().FillWidth().Gap(4)
							keyF.Children(func() {
								kui.Text("API 密钥").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
								a.modalPasswordInput(c.AddKeySig, "粘贴 API Key").Key("input-add-provider-key")
								kui.Text(func() string {
									p, _ := currentBuiltinPreset(c)
									return "已内置 " + p.DisplayName + " 的接口、地址与模型发现；密钥加密保存在本地数据库，保存后立即生效。"
								}).FontSize(a.fs(FontXS)).LineHeight(16).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
						})
						kui.Show(func() bool {
							p, _ := currentBuiltinPreset(c)
							return p.EnvVar == ""
						}, func() {
							kui.Text(func() string {
								p, _ := currentBuiltinPreset(c)
								if p.PresetID == "demo" {
									return "离线回放，不需要 Endpoint 与密钥。"
								}
								return "已内置 " + p.DisplayName + " 的本地地址与模型发现，无需 API 密钥。"
							}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
						})
					})

					// Custom add form keeps advanced fields; the API key can be
					// filled later in the edit-provider modal.
					kui.Show(func() bool { return !isBuiltin() }, func() { renderAdvanced(false, false) })
				})

				// Edit mode: advanced fields plus the only API key update entry.
				kui.Show(func() bool { return c.EditTargetSig.Get() != "" }, func() {
					renderAdvanced(true, c.IsBuiltinProvider(c.CurrentEditProvider()))
				})
			})

			kui.Show(func() bool { return c.FormErrSig.Get() != "" }, func() {
				kui.Text(func() string { return c.FormErrSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
			})
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-provider-add", func() { c.AddOpenSig.Set(false) })
				a.priBtn(func() string {
					if c.EditTargetSig.Get() != "" {
						return "保存"
					}
					return "添加"
				}, "btn-save-provider", func() { c.SubmitProviderForm() })
			})
		})
	})

	// Remove provider/model 400 confirmation with Impact.Token (never expectedRevision).
	rmSig, rmClose := dialogBoolBridge(
		func() bool { return c.ImpactSig.Get() != nil },
		func(v bool) {
			if !v {
				c.ImpactSig.Set(nil)
			}
		},
	)
	rmHost := kui.Column().Width(0).Height(0).Key("provider-remove-dialog-host")
	rmHost.Dialog(rmSig, kui.DialogOptions{Title: "", Width: 400, CloseOnScrim: false, OnClose: rmClose}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("pg-settings-model-remove")
		box.Children(func() {
			a.modalHeaderRow(func() string {
				if pi := c.ImpactSig.Get(); pi != nil {
					return pi.Title
				}
				return "移除确认"
			}, func() { c.ImpactSig.Set(nil) }, "btn-close-remove-provider")
			kui.Text(func() string {
				if pi := c.ImpactSig.Get(); pi != nil {
					return pi.Detail
				}
				return ""
			}).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-remove-provider", func() { c.ImpactSig.Set(nil) })
				lbl := func() string {
					if pi := c.ImpactSig.Get(); pi != nil && pi.IsProvider {
						return "移除服务商"
					}
					return "移除模型"
				}
				b := kui.Button(lbl).Height(28).PadXY(14, 0).Radius(RadiusItem).
					FontSize(a.fs(FontSM)).Key("btn-confirm-remove").OnClick(func() { c.ConfirmRemove() })
				b.Background(func() kui.Color { return a.activePaletteOnUI().DiffRed })
				b.Foreground(func() kui.Color { return a.activePaletteOnUI().TextInverse })
				medium(b)
			})
		})
	})
}

// buildAttachmentPreviewOverlay mounts the active session's image preview
// dialog at window root; Escape/closes dismiss via the active controller.
func (a *DesktopApp) buildAttachmentPreviewOverlay() {
	openSig, onClose := dialogBoolBridge(
		func() bool {
			_ = a.ActiveIDSig.Get()
			ctrl := a.ActiveCtrl()
			return ctrl != nil && ctrl.PreviewOpenSig.Get()
		},
		func(v bool) {
			if !v {
				if ctrl := a.ActiveCtrl(); ctrl != nil {
					ctrl.DismissAttachmentPreviewOnUI()
				}
			}
		},
	)
	host := kui.Column().Width(0).Height(0).Key("attachment-preview-host")
	host.Dialog(openSig, kui.DialogOptions{Title: "", Width: 760, CloseOnScrim: false, OnClose: onClose}, func() {
		ctrl := a.ActiveCtrl()
		if ctrl == nil {
			return
		}
		buildAttachmentPreviewContent(a, ctrl)
	})
}

func (a *DesktopApp) buildConfirmOverlays() {
	// Tab close choice: 后台保留 vs 停止并释放 (400).
	tcSig, tcClose := dialogBoolBridge(
		func() bool { return a.TabCloseTargetSig.Get() != "" },
		func(v bool) {
			if !v {
				a.TabCloseTargetSig.Set("")
			}
		},
	)
	tcHost := kui.Column().Width(0).Height(0).Key("tab-close-dialog-host")
	tcHost.Dialog(tcSig, kui.DialogOptions{Title: "", Width: 400, CloseOnScrim: false, OnClose: tcClose}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("tab-close-choice")
		box.Children(func() {
			a.modalHeader("关闭会话标签页", func() { a.TabCloseTargetSig.Set("") }, "btn-close-tab-choice")
			kui.Text("「后台保留」只关闭界面标签，会话与后台任务继续运行；「停止并释放」将关闭会话句柄。").FontSize(a.fs(FontSM)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-tab-close", func() { a.TabCloseTargetSig.Set("") })
				a.secBtn(func() string { return "后台保留" }, "btn-close-background", func() {
					id := a.TabCloseTargetSig.Peek()
					a.TabCloseTargetSig.Set("")
					if id != "" {
						a.CloseTab(id, true)
					}
				})
				a.priBtn(func() string { return "停止并释放" }, "btn-close-release", func() {
					id := a.TabCloseTargetSig.Peek()
					a.TabCloseTargetSig.Set("")
					if id != "" {
						a.CloseTab(id, false)
					}
				})
			})
		})
	})

	// Add workspace (400).
	awHost := kui.Column().Width(0).Height(0).Key("add-workspace-dialog-host")
	awHost.Dialog(a.AddWDSig, kui.DialogOptions{Title: "", Width: 400, CloseOnScrim: false}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("add-workspace-dialog")
		box.Children(func() {
			a.modalHeader("添加工作区", func() { a.AddWDSig.Set(false) }, "btn-close-add-workspace")
			kui.Text("选择本机项目文件夹；只在宿主记录工作区，不修改目录内文件。").FontSize(a.fs(FontXS)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			pathBox := kui.Column().FillWidth().PadXY(10, 8).Radius(RadiusControl).
				Background(func() kui.Color { return a.activePaletteOnUI().BgInput })
			pathBox.Children(func() {
				kui.Show(func() bool { return a.AddWDPathSig.Get() != "" }, func() {
					kui.Wrap(func() string { return a.AddWDPathSig.Get() }).FontSize(a.fs(FontSM)).Monospace().
						Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				}, func() {
					kui.Text("尚未选择文件夹").FontSize(a.fs(FontSM)).
						Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				})
			})
			kui.Show(func() bool { return a.AddWDErrSig.Get() != "" }, func() {
				kui.Text(func() string { return a.AddWDErrSig.Get() }).FontSize(a.fs(FontXS)).
					Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
			}, func() {})
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-add-ws", func() { a.AddWDSig.Set(false) })
				a.secBtn(func() string { return "选择文件夹…" }, "btn-pick-add-ws", func() { a.pickWorkspaceFolder() })
				addBtn := a.priBtn(func() string { return "添加" }, "btn-confirm-add-ws", func() {
					p := strings.TrimSpace(a.AddWDPathSig.Peek())
					a.AddWDSig.Set(false)
					if p != "" {
						a.AddWorkspace(p)
						if len(a.deferredAttachPaths) > 0 && a.ActiveIDSig.Peek() == "" && a.ActiveCtrl() == nil {
							a.attachNewChatImages(nil)
						}
					}
				})
				addBtn.Style(kui.Disabled(func() bool { return a.AddWDPathSig.Get() == "" }))
			})
		})
	})

	// Remove workspace confirmation (400).
	rwHost := kui.Column().Width(0).Height(0).Key("remove-workspace-dialog-host")
	rwHost.Dialog(a.RemoveWDSig, kui.DialogOptions{Title: "", Width: 400, CloseOnScrim: false}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("remove-workspace-dialog")
		box.Children(func() {
			a.modalHeader("移除工作区", func() { a.RemoveWDSig.Set(false) }, "btn-close-remove-workspace")
			kui.Text(func() string { return a.RemoveWDTargetSig.Get() }).FontSize(a.fs(FontXS)).Monospace()
			kui.Text(func() string { return a.RemoveWDDetailSig.Get() }).FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-remove-ws", func() { a.RemoveWDSig.Set(false) })
				a.dangerBtn("移除工作区", "btn-confirm-remove-ws", func() { a.ConfirmRemoveWorkspace() })
			})
		})
	})

	// Rebind workspace (480, TC-23).
	rbHost := kui.Column().Width(0).Height(0).Key("rebind-dialog-host")
	rbHost.Dialog(a.RebindOpenSig, kui.DialogOptions{Title: "", Width: 480, CloseOnScrim: false}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("rebind-dialog")
		box.Children(func() {
			a.modalHeader("重新绑定工作区路径", func() { a.RebindOpenSig.Set(false) }, "btn-close-rebind")
			kui.Text("原路径：").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			kui.Text(func() string { return a.RebindOldCWD.Get() }).FontSize(a.fs(FontXS)).Monospace()
			kui.Text("选择新的工作区文件夹后将立即重新绑定；将先释放打开的会话句柄，成功后重新打开并重新启用授权与确认目标，不自动续跑。").FontSize(a.fs(FontXS)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			kui.Show(func() bool { return a.RebindErrSig.Get() != "" }, func() {
				kui.Text(func() string { return a.RebindErrSig.Get() }).FontSize(a.fs(FontXS)).
					Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
			}, func() {})
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-rebind", func() { a.RebindOpenSig.Set(false) })
				a.priBtn(func() string { return "选择文件夹…" }, "btn-pick-rebind", func() { a.pickRebindFolder(false) })
			})
		})
		// Open the native folder picker as soon as the dialog mounts.
		if a.opts.PickDirectory != nil {
			kui.NewEffect(func() { a.pickRebindFolder(true) })
		}
	})

	// Delete archived session confirmation (400).
	delSig, delClose := dialogBoolBridge(
		func() bool { return a.DeleteConfirmIDSig.Get() != "" },
		func(v bool) {
			if !v {
				a.DeleteConfirmIDSig.Set("")
			}
		},
	)
	delHost := kui.Column().Width(0).Height(0).Key("delete-session-dialog-host")
	delHost.Dialog(delSig, kui.DialogOptions{Title: "", Width: 400, CloseOnScrim: false, OnClose: delClose}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("delete-session-confirm")
		box.Children(func() {
			a.modalHeaderRow(func() string {
				title := a.DeleteConfirmTitleSig.Get()
				if title == "" {
					return "彻底删除会话？"
				}
				return "彻底删除会话「" + title + "」？"
			}, func() { a.DeleteConfirmIDSig.Set("") }, "btn-close-delete-session")
			kui.Text(func() string {
				if a.isArchivedSession(a.DeleteConfirmIDSig.Get()) {
					return "只从本机彻底删除这条归档会话及其消息，不影响工作区里的文件。删除后应用内不可恢复，仅清理不再被引用的附件。"
				}
				return "只从本机彻底删除这条会话及其消息（会先归档再删除），不影响工作区里的文件。删除后应用内不可恢复，仅清理不再被引用的附件。"
			}).FontSize(a.fs(FontSM)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-delete", func() { a.DeleteConfirmIDSig.Set("") })
				a.dangerBtn("彻底删除", "btn-confirm-delete", func() {
					id := a.DeleteConfirmIDSig.Peek()
					a.DeleteConfirmIDSig.Set("")
					if id != "" {
						a.DeleteSession(message.SessionID(id))
					}
				})
			})
		})
	})

	a.buildModelPickerDialog()

	// Window close confirmation (400, OnShouldClose flow; cleanup before w.Close/a.Quit).
	cwHost := kui.Column().Width(0).Height(0).Key("close-confirm-dialog-host")
	cwHost.Dialog(a.CloseConfirmSig, kui.DialogOptions{Title: "", Width: 400, CloseOnScrim: false}, func() {
		box := kui.Column().FillWidth().Pad(4).Gap(12).Key("close-confirm")
		box.Children(func() {
			a.modalHeader("关闭窗口", func() { a.CloseConfirmSig.Set(false) }, "btn-close-window-x")
			kui.Text("选择保留后台会话继续运行，还是停止并清理所有会话后退出 gax。").FontSize(a.fs(FontSM)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			rightButtonsRow(func() {
				a.secBtn(func() string { return "取消" }, "btn-cancel-close-window", func() { a.CloseConfirmSig.Set(false) })
				a.secBtn(func() string { return "后台保留" }, "btn-close-keep", func() { a.ResolveCloseWindow("background") })
				a.dangerBtn("退出并清理", "btn-close-quit", func() { a.ResolveCloseWindow("quit") })
			})
		})
	})
}

type modelPickerEntry struct {
	key     string
	group   string
	pid     string
	mid     string
	name    string
	context int
	output  int
	count   int
	isGroup bool
	divider bool
	index   int
}

// modelPickerEntries groups providers in catalog order and filters by provider
// name/id or model name/id. Deterministic keys let Kite's Each reuse rows while
// typing. The second return value is the number of selectable model rows.
func modelPickerEntries(v model.CatalogView, query string) ([]modelPickerEntry, int) {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]modelPickerEntry, 0, len(v.Providers))
	idx := 0
	first := true
	for _, p := range v.Providers {
		pname := p.Spec.Name
		if pname == "" {
			pname = p.Spec.ID
		}
		providerMatch := q == "" ||
			strings.Contains(strings.ToLower(pname), q) ||
			strings.Contains(strings.ToLower(p.Spec.ID), q)
		matched := make([]model.ModelSpec, 0, len(p.Models))
		for _, m := range p.Models {
			label := m.Name
			if label == "" {
				label = m.ModelID
			}
			if providerMatch ||
				strings.Contains(strings.ToLower(label), q) ||
				strings.Contains(strings.ToLower(m.ModelID), q) {
				matched = append(matched, m)
			}
		}
		if len(matched) == 0 {
			continue
		}
		out = append(out, modelPickerEntry{
			key: "g-" + p.Spec.ID, group: pname, pid: p.Spec.ID,
			count: len(matched), isGroup: true, divider: !first, index: -1,
		})
		first = false
		for _, m := range matched {
			label := m.Name
			if label == "" {
				label = m.ModelID
			}
			out = append(out, modelPickerEntry{
				key: "m-" + p.Spec.ID + "-" + m.ModelID, group: pname,
				pid: p.Spec.ID, mid: m.ModelID, name: label,
				context: m.ContextWindow, output: m.MaxOutput, index: idx,
			})
			idx++
		}
	}
	return out, idx
}

// modelPickerCurrentRef returns the model that will serve the next request:
// the active session's selection when set, otherwise the catalog default.
func (a *DesktopApp) modelPickerCurrentRef() (model.ModelRef, bool) {
	if ctrl := a.ActiveCtrl(); ctrl != nil {
		m := ctrl.SnapSig.Get().Model
		if m.Provider != "" && m.Model != "" {
			return model.ModelRef{Provider: m.Provider, Model: m.Model}, true
		}
	}
	v := a.catState.ViewSig.Get()
	if v.DefaultModel.Provider != "" && v.DefaultModel.Model != "" {
		return v.DefaultModel, true
	}
	return model.ModelRef{}, false
}

func (a *DesktopApp) buildModelPickerDialog() {
	host := kui.Column().Width(0).Height(0).Key("model-picker-dialog-host")
	querySig := kui.NewSignal("")
	indexSig := kui.NewSignal(0)
	host.Dialog(a.ModelPickerOpenSig, kui.DialogOptions{Title: "", Width: 480, CloseOnScrim: false}, func() {
		busy := kui.NewSignal(false)
		errSig := kui.NewSignal("")

		// Reset the filter and highlight the next-request model on each open.
		querySig.Set("")
		openIdx := 0
		if cur, ok := a.modelPickerCurrentRef(); ok {
			entries, _ := modelPickerEntries(a.catState.ViewSig.Peek(), "")
			for _, e := range entries {
				if !e.isGroup && e.pid == cur.Provider && e.mid == cur.Model {
					openIdx = e.index
					break
				}
			}
		}
		indexSig.Set(openIdx)
		kui.Watch(querySig.Get, func(_, _ string) {
			indexSig.Set(0)
		})

		selectModel := func(pid, mid string) {
			if busy.Peek() {
				return
			}
			errSig.Set("")
			ctrl := a.ActiveCtrl()
			if ctrl == nil {
				errSig.Set("打开会话后可切换模型")
				return
			}
			busy.Set(true)
			sel := session.ModelSelection{Provider: pid, Model: mid}
			snap := ctrl.SnapSig.Peek()
			if snap.Model.Provider == pid && snap.Model.Model == mid && snap.TargetID != "" {
				sel.TargetID = snap.TargetID
			}
			ctrl.SetModel(sel, func(err error) {
				busy.Set(false)
				if err == nil {
					a.ModelPickerOpenSig.Set(false)
				} else {
					msg := ctrl.ActionErrSig.Peek()
					if msg == "" {
						msg = "切换模型失败：" + safeErrText(err)
					}
					errSig.Set(msg)
				}
			})
		}

		box := kui.Column().FillWidth().Pad(4).Gap(10).Key("pg-model-picker")
		box.OnKey(func(ev kui.KeyEvent) bool {
			entries, n := modelPickerEntries(a.catState.ViewSig.Get(), querySig.Get())
			switch ev.Key {
			case "Down":
				if n == 0 {
					return true
				}
				idx := indexSig.Peek() + 1
				if idx < 0 || idx >= n {
					idx = 0
				}
				indexSig.Set(idx)
				return true
			case "Up":
				if n == 0 {
					return true
				}
				idx := indexSig.Peek() - 1
				if idx < 0 {
					idx = n - 1
				}
				indexSig.Set(idx)
				return true
			case "Enter":
				if ev.Mods != 0 {
					return false
				}
				if ev.Repeat {
					return true
				}
				if n == 0 {
					return true
				}
				idx := indexSig.Peek()
				if idx < 0 || idx >= n {
					idx = 0
				}
				for _, e := range entries {
					if !e.isGroup && e.index == idx {
						selectModel(e.pid, e.mid)
						break
					}
				}
				return true
			}
			return false
		})
		box.Children(func() {
			// Custom header with a non-focusable close button so the filter
			// input receives initial focus on open.
			hdr := kui.Row().FillWidth().NoShrink().Align(kui.AlignCenter).Gap(8)
			hdr.Children(func() {
				t := kui.Text("选择下一条消息的模型").FontSize(a.fs(FontLG)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				semibold(t)
				kui.Spacer()
				cb := a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, "btn-close-model-picker", func() {
					a.ModelPickerOpenSig.Set(false)
				})
				cb.Focusable(false)
			})

			// Current model summary row.
			curRow := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
			curRow.Children(func() {
				kui.Text("当前请求").FontSize(a.fs(FontXS)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				kui.Text(func() string {
					ref, ok := a.modelPickerCurrentRef()
					if !ok {
						return "— / —"
					}
					return ref.Provider + " / " + ref.Model
				}).FontSize(a.fs(FontXS)).Monospace().MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(0).
					Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				kui.Text("切换从下一次请求生效").FontSize(a.fs(FontXS)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			})

			search := kui.Row().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
				Radius(RadiusControl).PadXY(10, 6).Gap(8).Align(kui.AlignCenter)
			search.Children(func() {
				lucideIcon("text-search", 14, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				kui.TextInput(querySig).Placeholder("筛选服务商或模型").FontSize(a.fs(FontMD)).
					FillWidth().Height(22).Pad(0).Border(0, kui.ColorClear).
					Background(kui.ColorClear).
					Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).
					Key("model-picker-search")
			})

			sc := kui.Scroll().FillWidth().MaxHeight(300)
			sc.Children(func() {
				card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
					Radius(RadiusItem).PadXY(8, 8).Gap(1)
				card.Children(func() {
					kui.Each(func() []modelPickerEntry {
						entries, _ := modelPickerEntries(a.catState.ViewSig.Get(), querySig.Get())
						return entries
					}, func(e modelPickerEntry) string { return e.key }, func(e modelPickerEntry) {
						if e.isGroup {
							grp := kui.Column().FillWidth().Gap(1)
							grp.Children(func() {
								if e.divider {
									gap := kui.Column().FillWidth().Height(7)
									gap.Children(func() { a.subtleDivider() })
								}
								gh := kui.Row().FillWidth().Gap(6).Align(kui.AlignCenter).Style(kui.PaddingLTRB(2, 4, 2, 2))
								gh.Children(func() {
									gt := kui.Text(e.group).FontSize(a.fs(FontXS)).MaxLines(1, true).Ellipsis("…").
										Grow(1).MinWidth(0).
										Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
									medium(gt)
									kui.Text(itoa(e.count) + " 个模型").FontSize(a.fs(Font2XS)).NoShrink().
										Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
								})
							})
							return
						}
						pid, mid, idx := e.pid, e.mid, e.index
						isCurrent := func() bool {
							cur, ok := a.modelPickerCurrentRef()
							return ok && cur.Provider == pid && cur.Model == mid
						}
						isDefault := func() bool {
							v := a.catState.ViewSig.Get()
							return v.DefaultModel.Provider == pid && v.DefaultModel.Model == mid
						}
						selected := func() bool { return indexSig.Get() == idx }
						r := kui.Row().FillWidth().MinHeight(42).PadXY(10, 6).Gap(10).Align(kui.AlignCenter).
							Radius(RadiusItem).Key("model-opt-" + pid + "-" + mid).Tooltip(pid + " / " + mid)
						r.OnHover(func(h bool) {
							if h && !busy.Peek() && indexSig.Peek() != idx {
								indexSig.Set(idx)
							}
						})
						r.OnClick(func() { selectModel(pid, mid) })
						r.Background(func() kui.Color {
							p := a.activePaletteOnUI()
							if selected() {
								return p.BgInput
							}
							if isCurrent() {
								return p.AccentSoft
							}
							return kui.ColorClear
						})
						r.Children(func() {
							info := kui.Column().Grow(1).MinWidth(0).Gap(1)
							info.Children(func() {
								lbl := kui.Text(e.name).FontSize(a.fs(FontMD)).MaxLines(1, true).Ellipsis("…").FillWidth().
									Foreground(func() kui.Color {
										p := a.activePaletteOnUI()
										if selected() || isCurrent() {
											return p.TextPrimary
										}
										return p.TextSecondary
									})
								medium(lbl)
								if e.name != mid {
									kui.Text(mid).FontSize(a.fs(FontXS)).Monospace().MaxLines(1, true).Ellipsis("…").FillWidth().
										Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
								}
							})
							right := kui.Row().Gap(8).Align(kui.AlignCenter).NoShrink()
							right.Children(func() {
								if e.context > 0 {
									kui.Text(formatTokenK(e.context)).FontSize(a.fs(FontXS)).Monospace().
										Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
								}
								kui.Show(isDefault, func() {
									a.staticChip("全局默认", "run")
								})
								kui.Show(isCurrent, func() {
									kui.Text("下一条").FontSize(a.fs(FontXS)).NoShrink().
										Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
								})
							})
						})
					})
					kui.Show(func() bool {
						_, n := modelPickerEntries(a.catState.ViewSig.Get(), querySig.Get())
						return n == 0
					}, func() {
						kui.Text(func() string {
							if strings.TrimSpace(querySig.Get()) != "" {
								return "没有匹配的模型"
							}
							return "暂无可用模型"
						}).FontSize(a.fs(FontXS)).Style(kui.PaddingLTRB(2, 6, 2, 6)).
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					})
				})
			})

			kui.Show(func() bool { return errSig.Get() != "" }, func() {
				kui.Text(func() string { return errSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
			})
			kui.Text("已发出的请求不会改写；待发在投递时使用届时选择的模型。").FontSize(a.fs(FontXS)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			kui.Text("↑ ↓ 选择　回车切换　Esc 关闭").FontSize(a.fs(FontXS)).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			ft := kui.Row().FillWidth().Align(kui.AlignCenter).Gap(8)
			ft.Children(func() {
				a.secBtn(func() string { return "打开模型设置" }, "btn-model-picker-settings", func() {
					a.ModelPickerOpenSig.Set(false)
					a.SettingsTabSig.Set("model")
					a.SettingsOpenSig.Set(true)
				})
				kui.Spacer()
				a.secBtn(func() string { return "取消" }, "btn-model-picker-cancel", func() { a.ModelPickerOpenSig.Set(false) })
			})
		})
	})
}
