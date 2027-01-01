package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/amu/gax/internal/termhost"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	kui "github.com/amuluze/kite/ui"
)

func settingsDialogHeight(vh float64) float64 {
	h := vh - 40
	if h > 660 {
		h = 660
	}
	if h < 240 {
		h = 240
	}
	return h
}

func (a *DesktopApp) buildSettingsOverlay() {
	// Settings lives in the root Stack rather than a Kite overlay-layer Dialog:
	// Kite's wheel/scrollbar routing only inspects Engine.root, so a Scroll inside
	// an overlay-layer Dialog cannot scroll. The full-window scrim still blocks
	// background pointer input while the modal is open.
	kui.Show(a.SettingsOpenSig, func() {
		var card *kui.Node
		scrim := kui.Column().Key("settings-scrim").Fill().Align(kui.AlignCenter).Justify(kui.JustifyCenter).
			Background(func() kui.Color { return a.activePaletteOnUI().Scrim })
		// Swallow presses outside the card without capturing presses inside it;
		// capturing here would stop clicks on the nav and settings controls.
		scrim.OnPointerDown(func(pe kui.PointerEvent) bool {
			return card == nil || !card.Bounds().Contains(pe.X, pe.Y)
		})
		scrim.Children(func() {
			card = kui.Column().Key("ui-dialog-card").Width(760).
				Height(func() float64 { return settingsDialogHeight(a.ViewportHSig.Get()) }).
				Background(func() kui.Color { return a.activePaletteOnUI().BgMain }).
				Radius(RadiusModal).Pad(0).Gap(0).Align(kui.AlignStretch).Focusable()
			card.Children(func() {
				a.buildSettingsDialogBody()
			})
		})
	})
}

func (a *DesktopApp) buildSettingsDialogBody() {
	root := kui.Row().Key("settings-modal").Width(760).
		Height(func() float64 { return settingsDialogHeight(a.ViewportHSig.Get()) }).Gap(0)
	root.Children(func() {
		// Left navigation (SettingsBrand + 应用 / 系统 groups; Esc and header x close).
		nav := kui.Column().Width(200).FillHeight().Background(func() kui.Color {
			return a.activePaletteOnUI().BgSidebar
		}).Radius(RadiusCard).Style(kui.PaddingLTRB(14, 10, 10, 10)).Gap(4)
		nav.Children(func() {
			brand := kui.Row().Gap(8).PadXY(6, 4).MarginLTRB(0, 0, 0, 8).Align(kui.AlignCenter)
			brand.Children(func() {
				kui.Column().Width(18).Height(18).Radius(RadiusControl).Background(func() kui.Color { return a.activePaletteOnUI().Accent })
				semibold(kui.Text("设置").FontSize(a.fs(FontLG)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
			})
			a.buildSettingsNavGroup("应用", [][3]string{
				{"general", "常规", "sliders-horizontal"},
				{"model", "模型", "plug"},
				{"keys", "快捷键", "keyboard"},
			})
			a.buildSettingsNavGroup("系统", [][3]string{
				{"archive", "会话", "messages-square"},
				{"about", "关于", "info"},
			})
		})

		// Right content: fixed header + scrolling tab body.
		right := kui.Column().Grow(1).FillHeight().Style(kui.PaddingLTRB(20, 16, 20, 20)).Gap(20)
		right.Children(func() {
			hdr := kui.Row().FillWidth().Height(30).NoShrink().Align(kui.AlignCenter).Gap(12)
			hdr.Children(func() {
				semibold(kui.Text(func() string {
					switch a.SettingsTabSig.Get() {
					case "model":
						return "模型"
					case "keys":
						return "快捷键"
					case "archive":
						return "已归档的会话"
					case "about":
						return "关于"
					default:
						return "常规"
					}
				}).FontSize(a.fs(FontLG))).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				kui.Spacer()
				kui.Show(func() bool { return a.SettingsTabSig.Get() == "archive" }, func() {
					kui.Text(func() string { return itoa(len(a.ArchivedSig.Get())) + " 个" }).
						FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				})
				kui.Show(func() bool { return a.SettingsTabSig.Get() == "model" }, func() {
					c := a.catState
					a.iconActionBtn("添加服务商", "plus", true, func() bool {
						return c.ViewSig.Get().LoadError != nil
					}, "btn-add-provider", func() { c.OpenAddProvider(-1) })
				})
				a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "btn-close-settings", func() {
					a.SettingsOpenSig.Set(false)
				}).Tooltip("关闭设置")
			})
			// Rebuild the scroll container per tab so switching tabs starts at the top.
			kui.Each(func() []string { return []string{a.SettingsTabSig.Get()} }, func(s string) string { return s }, func(tab string) {
				body := kui.Scroll().FillWidth().Grow(1).Key("settings-body-scroll")
				body.Children(func() {
					content := kui.Column().FillWidth().Gap(12)
					content.Children(func() {
						switch tab {
						case "model":
							a.buildModelSettingsTab()
						case "keys":
							a.buildKeysSettingsTab()
						case "archive":
							a.buildArchiveSettingsTab()
						case "about":
							a.buildAboutSettingsTab()
						default:
							a.buildGeneralSettingsTab()
						}
					})
				})
			})
		})
	})
}

func (a *DesktopApp) buildSettingsNavGroup(label string, items [][3]string) {
	g := kui.Column().FillWidth().MarginLTRB(0, 6, 0, 0).Gap(4)
	g.Children(func() {
		gp := kui.Row().PadXY(10, 4)
		gp.Children(func() {
			semibold(kui.Text(label).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary }))
		})
		for _, item := range items {
			v, lbl, icon := item[0], item[1], item[2]
			b := kui.Row().FillWidth().Key("settings-nav-"+v).Radius(RadiusItem).PadXY(10, 7).Gap(10).
				Align(kui.AlignCenter).Focusable(true).
				Background(func() kui.Color {
					if a.SettingsTabSig.Get() == v {
						return a.activePaletteOnUI().BgCard
					}
					return kui.ColorClear
				})
			selectTab := func() { a.SettingsTabSig.Set(v) }
			b.OnClick(selectTab)
			b.OnKey(func(ev kui.KeyEvent) bool {
				if ev.Repeat {
					return false
				}
				if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
					selectTab()
					return true
				}
				return false
			})
			b.Children(func() {
				lucideIcon(icon, 14, func() kui.Color {
					if a.SettingsTabSig.Get() == v {
						return a.activePaletteOnUI().TextSecondary
					}
					return a.activePaletteOnUI().TextTertiary
				})
				lblColor := func() kui.Color {
					if a.SettingsTabSig.Get() == v {
						return a.activePaletteOnUI().TextPrimary
					}
					return a.activePaletteOnUI().TextSecondary
				}
				kui.Show(func() bool { return a.SettingsTabSig.Get() == v }, func() {
					medium(kui.Text(lbl).FontSize(a.fs(FontMD)).Foreground(lblColor))
				}, func() {
					regular(kui.Text(lbl).FontSize(a.fs(FontMD)).Foreground(lblColor))
				})
			})
		}
	})
}

// --- Shared settings row/card primitives ---

func (a *DesktopApp) settingsCard(title string, rows func()) {
	card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
		Radius(RadiusCard).PadXY(16, 14).Gap(0)
	card.Children(func() {
		if title != "" {
			tp := kui.Row().PadXY(0, 0).MarginLTRB(0, 0, 0, 12)
			tp.Children(func() {
				semibold(kui.Text(title).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
			})
		}
		rows()
	})
}

func (a *DesktopApp) settingsDivider() {
	kui.Column().FillWidth().Height(1).Background(func() kui.Color { return a.activePaletteOnUI().BorderSubtle })
}

func (a *DesktopApp) settingsLabelCol(title, desc string) {
	lc := kui.Column().Grow(1).Gap(2)
	lc.Children(func() {
		medium(kui.Text(title).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
		kui.Text(desc).FontSize(a.fs(FontXS)).LineHeight(16).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
	})
}

func (a *DesktopApp) settingsRow(title, desc string, control func()) {
	r := kui.Row().FillWidth().PadXY(0, 10).Gap(16).Align(kui.AlignCenter)
	r.Children(func() {
		a.settingsLabelCol(title, desc)
		control()
	})
}

// valueBox renders a 180x30 (or custom width) bg-input r6 value display box.
func (a *DesktopApp) valueBox(width float64, text func() string, mono bool, trailing string) *kui.Node {
	b := kui.Row().Width(width).Height(30).NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
		Radius(RadiusControl).PadXY(10, 6).Gap(8).Align(kui.AlignCenter)
	b.Children(func() {
		t := kui.Text(text).FontSize(a.fs(FontMD)).Grow(1).MinWidth(0).MaxLines(1, true).Ellipsis("…").Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
		if mono {
			t.Monospace()
		}
		if trailing != "" {
			lucideIcon(trailing, 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		}
	})
	return b
}

func (a *DesktopApp) dropdownControl(width float64, label func() string, mono bool, openSig *kui.Signal[bool], key string, buildOptions func(close func())) *kui.Node {
	open := func() { openSig.Set(!openSig.Peek()) }
	b := a.valueBox(width, label, mono, "chevron-down").Key(key).Focusable(true).OnClick(open)
	b.OnKey(func(ev kui.KeyEvent) bool {
		if ev.Repeat {
			return false
		}
		if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
			open()
			return true
		}
		return false
	})
	b.Popover(openSig, kui.PopoverOptions{Placement: kui.PopoverBottom, Width: width, Offset: 4}, func() {
		col := kui.Column().FillWidth().Gap(2)
		col.Children(func() {
			closeFn := func() { openSig.Set(false) }
			buildOptions(closeFn)
		})
	})
	return b
}

func (a *DesktopApp) dropdownOption(label string, key string, onPick func()) {
	r := kui.Row().FillWidth().Key(key).Radius(RadiusItem).PadXY(10, 6).Focusable(true).OnClick(onPick).
		Background(kui.ColorClear)
	r.OnKey(func(ev kui.KeyEvent) bool {
		if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
			onPick()
			return true
		}
		return false
	})
	r.Children(func() {
		kui.Text(label).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
	})
}

// toggleSwitch renders the exact 36x20 track + 16 knob switch and toggles via onToggle.
func (a *DesktopApp) toggleSwitch(key string, read func() bool, onToggle func()) *kui.Node {
	track := func(on bool) {
		t := kui.Row().Width(36).Height(20).Radius(10).Pad(2).Align(kui.AlignCenter).Key(key).Focusable(true)
		t.Background(func() kui.Color {
			if on {
				return a.activePaletteOnUI().Accent
			}
			return a.activePaletteOnUI().BgInput
		})
		t.OnClick(onToggle)
		t.OnKey(func(ev kui.KeyEvent) bool {
			if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
				onToggle()
				return true
			}
			return false
		})
		t.Children(func() {
			if on {
				kui.Spacer()
			}
			knobBg := a.activePaletteOnUI().TextSecondary
			if on {
				knobBg = a.activePaletteOnUI().TextInverse
			}
			kui.Column().Width(16).Height(16).Radius(8).Background(knobBg)
		})
	}
	w := kui.Show(func() bool { return read() }, func() { track(true) }, func() { track(false) })
	return w
}

func systemThemeLabel(mode string, sysDark bool) string {
	if mode == "system" {
		if sysDark {
			return "跟随系统（深色）"
		}
		return "跟随系统（浅色）"
	}
	if mode == "dark" {
		return "深色"
	}
	return "浅色"
}

func fontPxForPct(pct int) int {
	switch {
	case pct <= 87:
		return 11
	case pct <= 96:
		return 12
	case pct <= 103:
		return 13
	case pct <= 115:
		return 14
	default:
		return 16
	}
}

func (a *DesktopApp) buildGeneralSettingsTab() {
	themeOpen := kui.NewSignal(false)
	fontOpen := kui.NewSignal(false)
	apOpen := kui.NewSignal(false)

	a.settingsCard("界面", func() {
		a.settingsRow("主题", "跟随系统，或固定为深色 / 浅色。", func() {
			a.dropdownControl(180, func() string {
				sysDark := a.SystemDarkSig != nil && a.SystemDarkSig.Get()
				return systemThemeLabel(a.ThemeModeSig.Get(), sysDark)
			}, false, themeOpen, "select-theme-mode", func(close func()) {
				sysDark := a.SystemDarkSig != nil && a.SystemDarkSig.Peek()
				opts := []struct{ label, key, mode string }{
					{systemThemeLabel("system", sysDark), "theme-opt-system", "system"},
					{"浅色", "theme-opt-light", "light"},
					{"深色", "theme-opt-dark", "dark"},
				}
				for _, o := range opts {
					o := o
					a.dropdownOption(o.label, o.key, func() { a.SetThemeMode(o.mode); close() })
				}
			})
		})
		a.settingsDivider()
		a.settingsRow("界面字号", "界面文字按比例缩放，终端与代码块同比例跟随。", func() {
			a.dropdownControl(180, func() string {
				return itoa(fontPxForPct(a.FontScalePctSig.Get())) + "px"
			}, true, fontOpen, "select-font-size", func(close func()) {
				for _, o := range []struct{ pct, px int }{{85, 11}, {100, 13}, {108, 14}, {123, 16}} {
					p := o.pct
					a.dropdownOption(itoa(o.px)+"px", "font-opt-"+itoa(p), func() {
						a.FontScalePctSig.Set(p)
						close()
					})
				}
			})
		})
		a.settingsDivider()
		a.settingsRow("状态条", "在窗口底部显示工作区路径、分支与版本。", func() {
			a.toggleSwitch("switch-status-bar", func() bool { return a.ShowStatusBarSig.Get() }, func() {
				a.ShowStatusBarSig.Set(!a.ShowStatusBarSig.Peek())
			})
		})
	})

	ws := kui.Column().FillWidth().Gap(12)
	ws.Children(func() {
		a.settingsCard("工作区", func() {
			a.settingsRow("数据目录", "存放会话、模型配置与附件。", func() {
				a.valueBox(180, a.dataDirLabel, true, "folder-open")
			})
			a.settingsDivider()
			ctrl := a.ActiveCtrl()
			apDesc := "读取与写入自动允许；执行命令前请求确认。"
			if ctrl != nil {
				apLabel := kui.NewSignal(ApprovalLabel(ctrl.SnapSig.Peek().ApprovalMode))
				kui.Watch(apLabel.Get, func(v, _ string) {
					if m := ApprovalModeForLabel(v); m != "" && m != ctrl.SnapSig.Peek().ApprovalMode {
						ctrl.SetApprovalMode(m)
					}
				})
				kui.Watch(func() string { return ApprovalLabel(ctrl.SnapSig.Get().ApprovalMode) }, func(lbl string, _ string) {
					if apLabel.Peek() != lbl {
						apLabel.Set(lbl)
					}
				})
				a.settingsRow("审批模式", apDesc, func() {
					a.dropdownControl(180, func() string { return apLabel.Get() }, false, apOpen, "select-approval-mode", func(close func()) {
						for _, lbl := range ApprovalOptionLabels {
							l := lbl
							a.dropdownOption(l, "approval-opt-"+l, func() {
								apLabel.Set(l)
								close()
							})
						}
					})
				})
				a.settingsDivider()
				a.settingsRow("工程操作", "按会话启用文件与命令工具授权。", func() {
					st := kui.Row().Gap(10).Align(kui.AlignCenter)
					st.Children(func() {
						kui.Text(func() string {
							s := ctrl.SnapSig.Get()
							if s.WorkspaceEnabled {
								return "工作区已启用"
							}
							return "工作区未启用"
						}).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
						a.secBtn(func() string {
							if ctrl.SnapSig.Get().WorkspaceEnabled {
								return "停用本次工程操作"
							}
							return "启用工程操作"
						}, "btn-toggle-workspace", func() {
							ctrl.EnableWorkspace(!ctrl.SnapSig.Peek().WorkspaceEnabled)
						})
					})
				})
			} else {
				a.settingsRow("审批模式", apDesc, func() {
					a.valueBox(180, func() string { return "读写自动" }, false, "chevron-down")
				})
			}
		})
	})
	a.buildTerminalSettingsCard()
}

func (a *DesktopApp) dataDirLabel() string {
	dir := a.opts.DataDir
	if dir == "" {
		return "~/.gax"
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if dir == home {
			return "~"
		}
		if strings.HasPrefix(dir, home+string(os.PathSeparator)) {
			return "~" + strings.TrimPrefix(dir, home)
		}
	}
	return dir
}

// --- 模型 tab ---

func (a *DesktopApp) buildModelSettingsTab() {
	c := a.catState

	kui.Show(func() bool { return c.ErrorSig.Get() != "" }, func() {
		kui.Text(func() string { return c.ErrorSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
	})
	kui.Show(func() bool { return c.NoticeSig.Get() != "" }, func() {
		kui.Text(func() string { return c.NoticeSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffGreen })
	})

	kui.Show(func() bool { return c.ViewSig.Get().LoadError != nil }, func() {
		errBox := kui.Column().FillWidth().Gap(12).Key("pg-settings-model-error")
		errBox.Children(func() {
			errCard := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusCard).PadXY(16, 14)
			errCard.Children(func() {
				r := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
				r.Children(func() {
					lucideIcon("circle-x", 14, func() kui.Color { return a.activePaletteOnUI().DiffRed })
					tc := kui.Column().Grow(1).Gap(2)
					tc.Children(func() {
						v := c.ViewSig.Get()
						msg := ""
						if v.LoadError != nil {
							msg = v.LoadError.Message
						}
						kui.Text("models.yml 无法解析，已拒绝读取：" + msg + "。").FontSize(a.fs(FontXS)).LineHeight(17).Width(412).
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
						kui.Text("列表不会回退为空，添加服务商在修复前不可用。").FontSize(a.fs(FontXS)).LineHeight(17).Width(412).
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
					})
					a.secBtn(func() string { return "重试" }, "btn-reload-catalog", func() { c.ReloadOnUI() })
				})
			})
			guide := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusCard).PadXY(16, 14).Gap(2)
			guide.Children(func() {
				kui.Text("修复或移除这个文件后点「重试」：").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				kui.Text("~/.gax/models.yml").FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				kui.Text("损坏时不会覆盖原文件。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
		})
	})

	kui.Show(func() bool { return c.ViewSig.Get().LoadError == nil }, func() {
		// ONE provider list card holding all providers separated by 1px lines.
		listCard := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusCard).PadXY(16, 14)
		listCard.Children(func() {
			kui.Show(func() bool { return len(c.ViewSig.Get().Providers) == 0 }, func() {
				emp := kui.Column().FillWidth().Gap(4).Key("pg-settings-model-empty")
				emp.Children(func() {
					medium(kui.Text("还没有添加服务商").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
					kui.Text("点「添加服务商」选一个内建服务商，或填自定义地址；添加后在这里为它添加模型。").
						FontSize(a.fs(FontXS)).LineHeight(17).Width(440).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				})
			})
			kui.Each(func() []string {
				list := c.ViewSig.Get().Providers
				keys := make([]string, 0, len(list))
				for _, p := range list {
					keys = append(keys, providerCardKey(c, p))
				}
				return keys
			}, func(s string) string { return s }, func(k string) {
				pid := k
				if i := strings.IndexByte(k, '|'); i >= 0 {
					pid = k[:i]
				}
				v := c.ViewSig.Get()
				for idx, p := range v.Providers {
					if p.Spec.ID == pid {
						if idx > 0 {
							a.settingsDivider()
						}
						a.buildProviderCard(c, p)
						break
					}
				}
			})
		})
	})
}

func providerCardKey(c *CatalogState, p model.CatalogProvider) string {
	var b strings.Builder
	b.WriteString(p.Spec.ID)
	b.WriteString("|")
	fmt.Fprintf(&b, "%d:%v:%s:%s:%s:%s:%s:", c.ViewSig.Peek().Revision, p.Spec.Enabled, p.Spec.Name, p.Spec.Endpoint, p.Spec.EnvVar, p.Spec.APIType, p.Spec.Discovery)
	b.WriteString(string(p.KeyState))
	for _, m := range p.Models {
		fmt.Fprintf(&b, "|%s:%s:%d:%d", m.ModelID, m.Name, m.ContextWindow, m.MaxOutput)
	}
	v := c.ViewSig.Peek()
	b.WriteString(fmt.Sprintf("|def=%s/%s", v.DefaultModel.Provider, v.DefaultModel.Model))
	return b.String()
}

func protocolDisplayName(apiType string, protos []model.ProtocolInfo) string {
	switch apiType {
	case "anthropic":
		return "Anthropic"
	case "openai-compatible":
		return "OpenAI 兼容"
	case "openai-responses":
		return "OpenAI Responses"
	case "gemini":
		return "Gemini"
	case "demo":
		return "Demo"
	}
	for _, p := range protos {
		if p.APIType == apiType && p.DisplayName != "" {
			return p.DisplayName
		}
	}
	return apiType
}

func keyStateChipTone(ks model.KeyState) string {
	switch ks {
	case model.KeySet:
		return "ok"
	case model.KeyMissing:
		return "warn"
	default:
		return "plain"
	}
}

func (a *DesktopApp) buildProviderCard(c *CatalogState, p model.CatalogProvider) {
	pid := p.Spec.ID
	isExpanded := func() bool { return c.ExpandedProviderSig.Get() == pid }
	toggleExpand := func() {
		if c.ExpandedProviderSig.Peek() == pid {
			c.ExpandedProviderSig.Set("")
		} else {
			c.ExpandedProviderSig.Set(pid)
		}
	}

	card := kui.Column().FillWidth().Key("provider-" + pid).Gap(0)
	card.Children(func() {
		// Header row: clickable left zone (chevron/name/count/默认 chip) + right actions/switch.
		hdr := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter).Style(kui.PaddingLTRB(0, 10, 0, func() float64 {
			if isExpanded() {
				return 2
			}
			return 10
		}))
		hdr.Children(func() {
			left := kui.Row().Grow(1).Gap(8).Align(kui.AlignCenter).MinHeight(func() float64 {
				if isExpanded() {
					return 28
				}
				return 20
			}).Key("provider-toggle-" + pid).Focusable(true).
				OnClick(toggleExpand)
			left.OnKey(func(ev kui.KeyEvent) bool {
				if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
					toggleExpand()
					return true
				}
				return false
			})
			left.Children(func() {
				kui.Show(isExpanded, func() {
					lucideIcon("chevron-up", 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				}, func() {
					lucideIcon("chevron-down", 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				})
				nameColor := func() kui.Color {
					if isExpanded() {
						return a.activePaletteOnUI().TextPrimary
					}
					return a.activePaletteOnUI().TextSecondary
				}
				kui.Show(isExpanded, func() {
					medium(kui.Text(p.Spec.Name).FontSize(a.fs(FontMD)).Foreground(nameColor))
				}, func() {
					regular(kui.Text(p.Spec.Name).FontSize(a.fs(FontMD)).Foreground(nameColor))
				})
				if len(p.Models) > 0 {
					kui.Text(itoa(len(p.Models)) + " 个模型").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				}
				kui.Show(func() bool {
					v := c.ViewSig.Get()
					return !isExpanded() && v.DefaultModel.Provider == pid && v.DefaultModel.Model != ""
				}, func() {
					a.staticChip("默认", "run")
				})
				kui.Spacer()
			})
			// Expanded inline icon actions (刷新发现 / 测试连接 / 编辑 / 删除).
			kui.Show(isExpanded, func() {
				acts := kui.Row().Gap(4).Align(kui.AlignCenter)
				acts.Children(func() {
					if p.Spec.Discovery != "" {
						a.iconBtn("sparkles", 15, func() kui.Color {
							if c.RefreshingDiscovery(pid) {
								return a.activePaletteOnUI().Accent
							}
							return a.activePaletteOnUI().TextSecondary
						}, "refresh-discovery-"+pid, func() {
							c.RefreshDiscovery(pid)
						}).Tooltip("刷新模型发现").Style(kui.Disabled(func() bool {
							return c.RefreshingDiscovery(pid)
						}))
					}
					testBtn := a.iconBtn("plug-zap", 15, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "test-conn-"+pid, func() {
						c.TestConnection(pid, "")
					}).Tooltip("测试连接")
					testBtn.Style(kui.Disabled(func() bool {
						return len(providerModels(c, pid)) == 0 || c.TestingSig.Get()[pid]
					})).Foreground(func() kui.Color {
						if len(providerModels(c, pid)) == 0 {
							return a.activePaletteOnUI().TextTertiary
						}
						return a.activePaletteOnUI().TextSecondary
					})
					a.iconBtn("file-pen", 15, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "edit-provider-"+pid, func() {
						c.OpenEditProvider(p.Spec)
					}).Tooltip("编辑服务商")
					a.iconBtn("trash", 15, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "remove-provider-"+pid, func() {
						c.RequestRemoveProvider(pid)
					}).Tooltip("删除服务商")
				})
			})
			a.toggleSwitch("toggle-provider-"+pid, func() bool {
				return providerEnabled(c, pid, p.Spec.Enabled)
			}, func() {
				cur := providerEnabled(c, pid, p.Spec.Enabled)
				c.ToggleProvider(pid, !cur)
			})
		})

		// Expanded body.
		kui.Show(isExpanded, func() {
			exp := kui.Column().FillWidth().MarginLTRB(21, 0, 0, 2).Gap(0)
			exp.Children(func() {
				// 说明行: protocol · endpoint + key status chip (same place as design).
				metaBottom := func() float64 {
					if p.Spec.Discovery != "" || c.TestConnectionLabel(pid) != "" {
						return 4
					}
					return 10
				}
				meta := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter).Style(kui.MarginLTRB(0, 0, 0, metaBottom))
				meta.Children(func() {
					left := kui.Row().Grow(1).MinWidth(0).Gap(4).Align(kui.AlignCenter)
					left.Children(func() {
						kui.Text(protocolDisplayName(p.Spec.APIType, c.Protocols)).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						kui.Text("·").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						kui.Text(p.Spec.Endpoint).FontSize(a.fs(FontXS)).Monospace().LineHeight(17).Width(280).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					})
					ksChip := a.staticChip(KeyStateLabel(string(p.KeyState)), keyStateChipTone(p.KeyState))
					if p.KeyState == model.KeyMissing {
						ksChip.Key("pg-settings-model-nokey")
					}
				})
				if p.Spec.Discovery != "" {
					statusBottom := func() float64 {
						if c.TestConnectionLabel(pid) != "" {
							return 4
						}
						return 10
					}
					status := kui.Row().FillWidth().Gap(6).Align(kui.AlignCenter).Style(kui.MarginLTRB(0, 0, 0, statusBottom))
					status.Children(func() {
						lucideIcon("sparkles", 13, func() kui.Color {
							switch {
							case c.RefreshingDiscovery(pid):
								return a.activePaletteOnUI().Accent
							case p.Discovery != nil && p.Discovery.Cached && p.Discovery.Stale:
								return a.activePaletteOnUI().Warn
							default:
								return a.activePaletteOnUI().TextTertiary
							}
						})
						kui.Text(func() string { return c.DiscoveryStatusLabel(p) }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color {
							if p.Discovery != nil && p.Discovery.Cached && p.Discovery.Stale {
								return a.activePaletteOnUI().Warn
							}
							return a.activePaletteOnUI().TextSecondary
						})
					})
					status.Key("discovery-status-" + pid)
				}

				// 测试结果行（一次只出现一份「正在测试…」/「连接正常」/「连接失败：…」）。
				kui.Show(func() bool { return c.TestConnectionLabel(pid) != "" }, func() {
					res := kui.Row().Gap(6).Align(kui.AlignCenter).Style(kui.MarginLTRB(0, 0, 0, 10))
					res.Children(func() {
						lucideIcon("plug-zap", 13, func() kui.Color {
							r, ok := c.TestResultSig.Get()[pid]
							if ok && !r.OK {
								return a.activePaletteOnUI().DiffRed
							}
							return a.activePaletteOnUI().DiffGreen
						})
						kui.Text(func() string { return c.TestConnectionLabel(pid) }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color {
							r, ok := c.TestResultSig.Get()[pid]
							if ok && !r.OK {
								return a.activePaletteOnUI().DiffRed
							}
							return a.activePaletteOnUI().TextSecondary
						})
					})
				})
				a.settingsDivider()

				// 密钥行（仅 EnvVar != ""）。
				if p.Spec.EnvVar != "" {
					kr := kui.Row().FillWidth().Gap(8).MarginLTRB(0, 10, 0, 6).Align(kui.AlignCenter)
					kr.Children(func() {
						semibold(kui.Text("API 密钥").FontSize(a.fs(FontXS)).Width(56).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary }))
						kui.Text(p.Spec.EnvVar).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})
				}
				if p.KeyState == model.KeyMissing {
					hint := kui.Row().FillWidth().Gap(6).MarginLTRB(0, 0, 0, 8).Align(kui.AlignStart)
					hint.Children(func() {
						lucideIcon("triangle-exclamation-point", 13, func() kui.Color { return a.activePaletteOnUI().Warn })
						kui.Text("设置这个环境变量后重启 gax，模型才可用。").FontSize(a.fs(FontXS)).LineHeight(17).Width(290).
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})
				}

				// 模型表标题 + 添加模型/收起按钮。
				mh := kui.Row().FillWidth().MarginLTRB(0, 10, 0, 8).Align(kui.AlignCenter)
				mh.Children(func() {
					semibold(kui.Text("模型").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary }))
					kui.Spacer()
					toggleAddForm := func() {
						if a.isAddFormOpen(c, p) {
							c.ActiveFormForSig.Set(closedFormSentinelFor(pid))
						} else {
							c.FormErrSig.Set("")
							c.ActiveFormForSig.Set(pid)
						}
					}
					kui.Show(func() bool { return a.isAddFormOpen(c, p) }, func() {
						a.iconActionBtn("收起", "", false, nil, "add-model-btn-"+pid, toggleAddForm)
					}, func() {
						a.iconActionBtn("添加模型", "plus", false, nil, "add-model-btn-"+pid, toggleAddForm)
					})
				})

				if len(p.Models) == 0 {
					em := kui.Column().FillWidth().Gap(4).MarginLTRB(0, 8, 0, 10).Key("pg-settings-model-nomodels")
					em.Children(func() {
						medium(kui.Text("还没有添加 " + p.Spec.Name + " 模型").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
						kui.Text("填入模型 ID 后点「添加」，它会出现在这里。").FontSize(a.fs(FontXS)).LineHeight(17).Width(300).
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					})
					a.settingsDivider()
				} else {
					// 列头
					ch := kui.Row().FillWidth().Gap(8).MarginLTRB(0, 0, 0, 4).Align(kui.AlignCenter)
					ch.Children(func() {
						kui.Text("默认").FontSize(a.fs(Font2XS)).Width(22).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						kui.Text("模型").FontSize(a.fs(Font2XS)).Grow(1).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						colHdr := func(label string, w float64) {
							b := kui.Row().Width(w).Justify(kui.JustifyEnd)
							b.Children(func() {
								kui.Text(label).FontSize(a.fs(Font2XS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
						}
						colHdr("上下文", 40)
						colHdr("输出上限", 44)
						kui.Column().Width(28).Height(14)
					})
					for _, m := range p.Models {
						a.buildModelRow(c, p, m)
					}
				}

				// 添加模型表单（当前服务商无模型时默认展开）。
				kui.Show(func() bool { return a.isAddFormOpen(c, p) }, func() {
					a.buildAddModelForm(c, pid)
				})
			})
		})
	})
}

func providerModels(c *CatalogState, pid string) []model.ModelSpec {
	for _, pr := range c.ViewSig.Peek().Providers {
		if pr.Spec.ID == pid {
			return pr.Models
		}
	}
	return nil
}

func providerEnabled(c *CatalogState, pid string, fallback bool) bool {
	for _, pr := range c.ViewSig.Peek().Providers {
		if pr.Spec.ID == pid {
			return pr.Spec.Enabled
		}
	}
	return fallback
}

func (a *DesktopApp) isAddFormOpen(c *CatalogState, p model.CatalogProvider) bool {
	f := c.ActiveFormForSig.Get()
	return f == p.Spec.ID || (len(p.Models) == 0 && f != closedFormSentinelFor(p.Spec.ID))
}

func formatTokenK(n int) string {
	if n >= 1000 {
		if n%1000 == 0 {
			return itoa(n/1000) + "K"
		}
		// Round to nearest K for compact column values.
		return itoa((n+500)/1000) + "K"
	}
	return itoa(n)
}

func (a *DesktopApp) buildModelRow(c *CatalogState, p model.CatalogProvider, m model.ModelSpec) {
	pid, mid := p.Spec.ID, m.ModelID
	missing := p.KeyState == model.KeyMissing
	mr := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter).Key("model-row-" + pid + "-" + mid).
		Style(kui.PaddingLTRB(8, 8, 0, 8))
	mr.Children(func() {
		isDef := func() bool {
			v := c.ViewSig.Get()
			return v.DefaultModel.Provider == pid && v.DefaultModel.Model == mid
		}
		ring := kui.Column().Width(14).Height(14).NoShrink().Radius(RadiusPill).Pad(1.5).
			Key("model-radio-" + pid + "-" + mid).Align(kui.AlignCenter).Justify(kui.JustifyCenter)
		ring.Background(func() kui.Color {
			if isDef() && !missing {
				return a.activePaletteOnUI().Accent
			}
			return a.activePaletteOnUI().TextTertiary
		})
		ring.Children(func() {
			inner := kui.Column().Width(11).Height(11).Radius(5.5)
			inner.Background(func() kui.Color {
				if isDef() && !missing {
					return a.activePaletteOnUI().Accent
				}
				return a.activePaletteOnUI().BgCard
			})
		})
		if missing {
			ring.Style(kui.Disabled(true)).Tooltip("缺密钥")
		} else {
			ring.Focusable(true).OnClick(func() { c.SetDefaultModel(pid, mid) }).Tooltip("设为默认")
		}

		name := m.Name
		if name == "" {
			name = m.ModelID
		}
		medium(kui.Text(name).FontSize(a.fs(FontMD)).LineHeight(18).Width(120).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
		kui.Text(m.ModelID).FontSize(a.fs(FontXS)).Monospace().LineHeight(16).Width(173).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })

		ctxWrap := kui.Row().Width(40).NoShrink().Justify(kui.JustifyEnd)
		ctxWrap.Children(func() {
			kui.Text(formatTokenK(m.ContextWindow)).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
		})
		outWrap := kui.Row().Width(44).NoShrink().Justify(kui.JustifyEnd)
		outWrap.Children(func() {
			kui.Text(formatTokenK(m.MaxOutput)).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		})
		a.iconBtn("trash", 15, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "remove-model-"+pid+"-"+mid, func() {
			c.RequestRemoveModel(pid, mid)
		}).Tooltip("删除模型")
	})
}

func (a *DesktopApp) buildAddModelForm(c *CatalogState, pid string) {
	form := kui.Column().FillWidth().MarginLTRB(0, 10, 0, 0).Gap(8)
	form.Children(func() {
		f1 := kui.Column().FillWidth().Gap(4)
		f1.Children(func() {
			lr := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
			lr.Children(func() {
				kui.Text("模型").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				kui.Spacer()
				kui.Text("填入供应商文档里的模型 ID").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
			in := kui.TextInput(c.NewModelIDSig).Placeholder("模型 ID").Height(30).FillWidth().Key("input-new-model-id").
				PadXY(10, 6).Radius(RadiusControl).Border(0, kui.ColorClear).FontSize(a.fs(FontMD)).
				Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
				Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			_ = in
		})
		meta := kui.Row().FillWidth().Gap(12).Align(kui.AlignCenter)
		meta.Children(func() {
			numInput := func(sig *kui.Signal[string], key string) {
				kui.TextInput(sig).Height(30).Width(88).Key(key).Monospace().PadXY(10, 6).Radius(RadiusControl).
					Border(0, kui.ColorClear).FontSize(a.fs(FontMD)).
					Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).
					Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			}
			field := func(label, key string, sig *kui.Signal[string]) {
				g := kui.Row().Gap(6).Align(kui.AlignCenter)
				g.Children(func() {
					kui.Text(label).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					numInput(sig, key)
				})
			}
			field("上下文窗口", "input-model-context", c.NewModelContextSig)
			field("输出上限", "input-model-output", c.NewModelOutputSig)
		})
		kui.Show(func() bool { return c.FormErrSig.Get() != "" }, func() {
			kui.Text(func() string { return c.FormErrSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
		})
		acts := kui.Row().FillWidth().Gap(8).Justify(kui.JustifyEnd).Align(kui.AlignCenter)
		acts.Children(func() {
			a.secBtn(func() string { return "取消" }, "cancel-add-model-"+pid, func() {
				c.FormErrSig.Set("")
				c.ActiveFormForSig.Set(closedFormSentinelFor(pid))
			})
			a.priBtn(func() string { return "添加" }, "confirm-add-model-"+pid, func() {
				c.SubmitAddModel(pid)
			})
		})
	})
}

func findKeyState(list []model.CatalogProvider, pid string) model.KeyState {
	for _, pr := range list {
		if pr.Spec.ID == pid {
			return pr.KeyState
		}
	}
	return model.KeyNotRequired
}

// --- 终端设置卡片（常规页） ---

func (a *DesktopApp) buildTerminalSettingsCard() {
	a.settingsCard("终端", func() {
		a.settingsRow("字体", "未安装时回退系统等宽字体。", func() {
			a.valueBox(180, func() string { return "JetBrains Mono" }, true, "chevron-down")
		})
		a.settingsDivider()
		a.settingsRow("字号", "终端 rail 与输出块共用。", func() {
			a.valueBox(180, func() string { return "11px" }, true, "")
		})
		a.settingsDivider()
		a.settingsRow("回滚行数", "超出后最早的输出被丢弃。", func() {
			a.valueBox(180, func() string { return strconv.Itoa(termhost.DefaultScrollback) }, true, "")
		})
	})
}

// --- 快捷键 ---

func (a *DesktopApp) buildKeysSettingsTab() {
	groups := [][]string{
		{"新会话", "⌘", "⇧", "N"},
		{"命令面板", "⌘", "K"},
		{"终端 rail 开关", "⌘", "T"},
		{"发送 / 调整方向", "⌘", "回车"},
		{"关闭最上层弹层", "Esc"},
		{"面板内移动与执行", "↑", "↓", "Enter"},
	}
	a.settingsCard("", func() {
		for i, g := range groups {
			g := g
			if i > 0 {
				a.settingsDivider()
			}
			r := kui.Row().FillWidth().PadXY(0, 10).Gap(6).Align(kui.AlignCenter)
			r.Children(func() {
				medium(kui.Text(g[0]).FontSize(a.fs(FontMD)).Grow(1).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
				for _, k := range g[1:] {
					cap := kui.Row().PadXY(6, 2).Radius(RadiusControl).Background(func() kui.Color { return a.activePaletteOnUI().BgInput })
					cap.Children(func() {
						kui.Text(k).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})
				}
			})
		}
	})
	kui.Text("非 macOS 平台把 ⌘ 换成 Ctrl。快捷键暂不可自定义。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
}

// --- 会话归档 ---

func (a *DesktopApp) buildArchiveSettingsTab() {
	kui.Each(func() []string {
		list := a.ArchivedSig.Get()
		parts := make([]string, 0, len(list)+1)
		parts = append(parts, itoa(len(list)))
		for _, s := range list {
			parts = append(parts, string(s.ID)+":"+s.Title+":"+s.CWD+":"+strconv.FormatInt(s.UpdatedAt.Unix(), 10))
		}
		return []string{strings.Join(parts, "|")}
	}, func(s string) string { return s }, func(string) {
		list := a.ArchivedSig.Get()
		if len(list) == 0 {
			emp := kui.Column().FillWidth().Gap(8).Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).
				Radius(RadiusCard).Pad(16).Key("pg-settings-sessions")
			emp.Children(func() {
				lucideIcon("archive-restore", 18, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
				medium(kui.Text("还没有已归档的会话").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
				kui.Text("在侧栏会话行上点「归档会话」，归档后的会话会出现在这里，可恢复或删除。").
					FontSize(a.fs(FontXS)).LineHeight(17).Width(320).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			})
		} else {
			groups := map[string][]sessionSummaryView{}
			var order []string
			for _, s := range list {
				if _, ok := groups[s.CWD]; !ok {
					order = append(order, s.CWD)
				}
				groups[s.CWD] = append(groups[s.CWD], sessionSummaryView{
					ID: string(s.ID), Title: s.Title, CWD: s.CWD,
					Date: s.UpdatedAt.Format("2006/01/02"), Count: s.EntryCount,
				})
			}
			sort.Strings(order)
			grpWrap := kui.Column().FillWidth().Gap(12).Key("pg-settings-sessions")
			grpWrap.Children(func() {
				for _, cwd := range order {
					wcwd := cwd
					items := groups[wcwd]
					card := kui.Column().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusCard).PadXY(14, 12)
					card.Children(func() {
						gh := kui.Row().FillWidth().Gap(10).Align(kui.AlignCenter)
						gh.Children(func() {
							lucideIcon("folder", 15, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							gc := kui.Column().Grow(1).Gap(2)
							gc.Children(func() {
								name := filepath.Base(wcwd)
								if name == "." || name == "/" || name == "" {
									name = wcwd
								}
								medium(kui.Text(name).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
								kui.Text(wcwd).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							})
							kui.Text(itoa(len(items)) + " 个").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						})
						kp := kui.Row().FillWidth().PadXY(0, 10)
						kp.Children(func() { a.settingsDivider() })
						rows := kui.Column().FillWidth().Gap(2).PadXY(0, 8)
						rows.Children(func() {
							for _, it := range items {
								it := it
								r := kui.Row().FillWidth().Radius(RadiusItem).PadXY(10, 8).Gap(10).Align(kui.AlignCenter)
								r.Children(func() {
									lc := kui.Column().Grow(1).Gap(2)
									lc.Children(func() {
										t := it.Title
										if t == "" {
											t = it.ID
										}
										medium(kui.Text(t).FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }))
										meta := it.Date
										if it.Count > 0 {
											meta += " · " + itoa(it.Count) + " 条消息"
										}
										kui.Text(meta).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
									})
									acts := kui.Row().Gap(4).Align(kui.AlignCenter)
									acts.Children(func() {
										restore := kui.Row().Key("restore-archived-"+it.ID).Gap(4).PadXY(8, 6).Radius(RadiusItem).Align(kui.AlignCenter).Focusable(true)
										restore.OnClick(func() { a.ArchiveSession(messageSessionID(it.ID), false) })
										restore.Children(func() {
											lucideIcon("archive-restore", 13, func() kui.Color { return a.activePaletteOnUI().TextSecondary })
											kui.Text("恢复").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
										})
										del := kui.Row().Key("delete-archived-"+it.ID).Gap(4).PadXY(8, 6).Radius(RadiusItem).Align(kui.AlignCenter).Focusable(true)
										del.OnClick(func() {
											a.DeleteConfirmIDSig.Set(it.ID)
											a.DeleteConfirmTitleSig.Set(it.Title)
										})
										del.Children(func() {
											lucideIcon("trash", 13, func() kui.Color { return a.activePaletteOnUI().DiffRed })
											kui.Text("删除").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
										})
									})
								})
							}
						})
					})
				}
			})
		}
	})
	// Footer note bar (ss-note).
	fn := kui.Row().FillWidth().Gap(8).PadXY(12, 8).Radius(RadiusItem).Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Align(kui.AlignCenter)
	fn.Children(func() {
		lucideIcon("info", 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary })
		kui.Text("归档会话不会自动删除。删除后应用内不可恢复，仅清理不再被引用的附件。").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
	})
}

type sessionSummaryView struct {
	ID    string
	Title string
	CWD   string
	Date  string
	Count int
}

func messageSessionID(s string) message.SessionID { return message.SessionID(s) }

// --- 关于页 ---

func goMajorMinor() string {
	v := strings.TrimPrefix(runtime.Version(), "go")
	parts := strings.Split(v, ".")
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return v
}

func (a *DesktopApp) buildAboutSettingsTab() {
	brand := kui.Column().FillWidth().Gap(6).PadXY(0, 4)
	brand.Children(func() {
		r := kui.Row().Gap(8).Align(kui.AlignCenter)
		r.Children(func() {
			kui.Column().Width(18).Height(18).Radius(RadiusControl).Background(func() kui.Color { return a.activePaletteOnUI().Accent })
			kui.Text("gax").FontSize(a.fs(Font2XL)).Bold().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
		})
		ver := kui.Row().PadXY(8, 2).Radius(RadiusPill).Background(func() kui.Color { return a.activePaletteOnUI().BgInput })
		ver.Children(func() {
			medium(kui.Text(Version).FontSize(a.fs(FontMD)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary }))
		})
		kui.Text("go" + goMajorMinor() + " · " + runtime.GOOS + "/" + runtime.GOARCH).FontSize(a.fs(FontXS)).Monospace().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
	})

	infoRow := func(title, desc, val string, last bool) {
		a.settingsRow(title, desc, func() {
			a.valueBox(180, func() string { return val }, true, "")
		})
		if !last {
			a.settingsDivider()
		}
	}
	a.settingsCard("运行环境", func() {
		infoRow("Kite", "原生窗口与自绘界面。", a.AboutKiteVer, false)
		infoRow("Go", "构建工具链。", goMajorMinor(), false)
		infoRow("数据目录", "存放会话、模型配置与附件。", a.dataDirLabel(), true)
	})
	a.settingsCard("致谢", func() {
		infoRow("终端引擎", "internal/term 自研 VT 屏幕模型。", "VT100 / xterm", false)
		infoRow("画布字体", "设计稿导出用的内嵌子集。", "Noto Sans SC · OFL", true)
	})
}
