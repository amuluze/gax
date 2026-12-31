package ui

import (
	"strings"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

// TitleBarHeight is the custom hidden-titlebar header height in points.
const TitleBarHeight = 44.0

// Pane resize bounds; resizeHandleWidth is the draggable divider between panes.
const (
	resizeHandleWidth = 8.0
	sidebarMinWidth   = 200.0
	sidebarMaxWidth   = 420.0
	railMinWidth      = 260.0
	railMaxWidth      = 640.0
	paneMinMainWidth  = 320.0
)

func viewportBandForWidth(w float64) int {
	switch {
	case w >= 1180:
		return 3
	case w >= 1130:
		return 2
	case w >= 960:
		return 1
	default:
		return 0
	}
}

// ApplyViewportOnUI applies .docs/design/desktop.md §7.2 responsive rail widths and automatic
// sidebar bands without overriding manual user toggles inside the same band.
func (a *DesktopApp) ApplyViewportOnUI(width, height float64) {
	a.ViewportWSig.Set(width)
	if height > 0 {
		a.ViewportHSig.Set(height)
	}
	railBand := 1
	railW := 300.0
	if width >= 1180 {
		railBand, railW = 3, 400
	} else if width >= 960 {
		railBand, railW = 2, 360
	}
	newBand := viewportBandForWidth(width)
	if a.viewportBand == 0 && width >= 960 {
		a.viewportBand = newBand
	}
	if a.RailOpenSig.Peek() {
		for _, r := range a.rails {
			r.resizeToFitOnUI()
		}
	}
	if newBand != a.viewportBand {
		oldBand := a.viewportBand
		a.viewportBand = newBand
		switch {
		case newBand == 0:
			if a.SidebarOpenSig.Peek() {
				a.SidebarOpenSig.Set(false)
				a.sidebarAutoCollapsed = true
			}
		case newBand == 1 && oldBand >= 2 && a.RailOpenSig.Peek():
			if a.SidebarOpenSig.Peek() {
				a.SidebarOpenSig.Set(false)
				a.sidebarAutoCollapsed = true
			}
		case newBand >= 2 && a.sidebarAutoCollapsed:
			a.SidebarOpenSig.Set(true)
			a.sidebarAutoCollapsed = false
		}
	}
	// Apply the band default only when the width band changes; keep manual drag
	// widths while resizing inside the same band.
	if a.railSizeBand == 0 || a.railSizeBand != railBand {
		a.railSizeBand = railBand
		if w := a.clampRailWidth(railW); a.RailWidthSig.Peek() != w {
			a.RailWidthSig.Set(w)
		}
	}
}

// clampSidebarWidth keeps the sidebar within bounds and leaves room for the
// main card and open terminal rail.
func (a *DesktopApp) clampSidebarWidth(w float64) float64 {
	vw := a.ViewportWSig.Peek()
	maxW := sidebarMaxWidth
	if vw > 0 {
		reserve := 8.0 + resizeHandleWidth + paneMinMainWidth
		if a.RailOpenSig.Peek() {
			reserve += a.RailWidthSig.Peek() + resizeHandleWidth
		}
		if m := vw - reserve; m < maxW {
			maxW = m
		}
	}
	if maxW < sidebarMinWidth {
		maxW = sidebarMinWidth
	}
	if w < sidebarMinWidth {
		w = sidebarMinWidth
	}
	if w > maxW {
		w = maxW
	}
	return w
}

// clampRailWidth keeps the terminal rail within bounds and leaves room for the
// main card and sidebar.
func (a *DesktopApp) clampRailWidth(w float64) float64 {
	vw := a.ViewportWSig.Peek()
	maxW := railMaxWidth
	if vw > 0 {
		reserve := 8.0 + resizeHandleWidth + paneMinMainWidth
		if a.SidebarOpenSig.Peek() {
			reserve += a.SidebarWidthSig.Peek() + resizeHandleWidth
		}
		if m := vw - reserve; m < maxW {
			maxW = m
		}
	}
	if maxW < railMinWidth {
		maxW = railMinWidth
	}
	if w < railMinWidth {
		w = railMinWidth
	}
	if w > maxW {
		w = maxW
	}
	return w
}

func (a *DesktopApp) toggleSidebarOnUI() {
	a.sidebarAutoCollapsed = false
	a.SidebarOpenSig.Set(!a.SidebarOpenSig.Peek())
}

// BuildRootView builds the Kite window view once (runs inside App.NewWindow view func).
func (a *DesktopApp) BuildRootView() *kui.Node {
	overlay := kui.Stack().Fill().Key("gax-root")
	kui.WatchOn(true, a.ThemeModeSig.Get, func(m string, _ string) { a.applyThemeOnUI(m) })
	kui.Watch(a.FontScalePctSig.Get, func(p int, _ int) { a.applyThemeOnUI(a.ThemeModeSig.Peek()) })
	kui.Watch(a.SystemDarkSig.Get, func(d bool, _ bool) {
		if a.ThemeModeSig.Peek() == "system" {
			a.applyThemeOnUI("system")
		}
	})
	overlay.OnKey(func(ev kui.KeyEvent) bool { return a.handleGlobalKeyOnUI(ev) })
	overlay.Children(func() {
		base := kui.Column().Fill().Background(func() kui.Color { return a.activePaletteOnUI().BgSidebar })
		base.Children(func() {
			a.buildTitleBar()
			body := kui.Row().FillWidth().Grow(1).Gap(0)
			body.Style(kui.PaddingLTRB(func() float64 {
				if a.SidebarOpenSig.Get() {
					return 0
				}
				return 8
			}, 4, 8, 8))
			body.Children(func() {
				kui.Show(a.SidebarOpenSig, func() {
					a.buildSidebar()
					a.buildPaneResizeHandle("sidebar-resize", a.SidebarWidthSig, a.clampSidebarWidth, 1)
				})
				mainCard := kui.Column().Fill().Grow(1).Background(func() kui.Color { return a.activePaletteOnUI().BgMain }).Radius(RadiusSurface)
				mainCard.Children(func() { a.buildMainCard() })
				kui.Show(func() bool { return a.RailOpenSig.Get() && a.ActiveIDSig.Get() != "" }, func() {
					a.buildPaneResizeHandle("rail-resize", a.RailWidthSig, a.clampRailWidth, -1)
					kui.Each(func() []string {
						if !a.RailOpenSig.Get() || a.ActiveCtrl() == nil {
							return nil
						}
						cwd := a.ActiveCtrl().SnapSig.Get().CWD
						if cwd == "" {
							return nil
						}
						return []string{cwd}
					}, func(s string) string { return s }, func(cwd string) {
						r := a.ensureRailOnUI(cwd)
						holder := kui.Column().Width(func() float64 { return a.RailWidthSig.Get() }).NoShrink().FillHeight()
						holder.Children(func() {
							r.BuildNode(func() { a.RailOpenSig.Set(false) })
						})
					})
				})
			})
			kui.Show(a.ShowStatusBarSig, func() { a.buildStatusBar() })
		})
		a.buildOverlays()
	})
	return overlay
}

func (a *DesktopApp) isDarkForMode(mode string) bool {
	if mode == "dark" {
		return true
	}
	if mode == "light" {
		return false
	}
	return a.SystemDarkSig.Get()
}

func (a *DesktopApp) activePaletteOnUI() Palette {
	if a.isDarkForMode(a.ThemeModeSig.Get()) {
		return DarkPalette()
	}
	return LightPalette()
}

// buildStatusBar renders the window-wide bottom StatusBar (§5.2, TC-21).
func (a *DesktopApp) buildStatusBar() {
	sb := kui.Row().Height(27).FillWidth().NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().BgSidebar }).PadXY(16, 6).Gap(12).Align(kui.AlignCenter)
	sb.Children(func() {
		a.statusBarLeftNode(sb)
		kui.Spacer()
		ver := kui.Text("gax " + Version).FontSize(a.fs(FontXS)).Monospace()
		medium(ver)
		ver.Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
	})
}

func (a *DesktopApp) statusBarLeftNode(sb *kui.Node) {
	kui.Show(func() bool { return a.statusBarAlert() != "" }, func() {
		t := kui.Text(func() string { return a.statusBarAlertText() }).FontSize(a.fs(FontXS)).NoShrink()
		t.Foreground(func() kui.Color {
			if a.statusBarAlert() == "err" {
				return a.activePaletteOnUI().DiffRed
			}
			return a.activePaletteOnUI().Warn
		})
	})
	kui.Show(func() bool { return a.statusBarAlert() == "" }, func() {
		t := kui.Text(func() string { return a.statusBarLeftText() }).FontSize(a.fs(FontXS)).Monospace()
		t.Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
	})
}

func (a *DesktopApp) statusBarAlert() string {
	ctrl := a.ActiveCtrl()
	if ctrl == nil {
		return ""
	}
	s := ctrl.SnapSig.Get()
	if s.LastRun != nil && s.LastRun.Outcome == session.RunFailed && (s.State == session.StateIdle || s.State == session.StateClosed) {
		return "err"
	}
	if ctrl.UnknownCount() > 0 {
		return "warn"
	}
	return ""
}

func (a *DesktopApp) statusBarAlertText() string {
	ctrl := a.ActiveCtrl()
	if ctrl == nil {
		return ""
	}
	s := ctrl.SnapSig.Get()
	if a.statusBarAlert() == "err" && s.LastRun != nil {
		return "运行失败：" + s.LastRun.Reason
	}
	// Unknown summary: resolve target file path from matching tool call if present.
	targetPath := ""
	cards := ctrl.CardsSig.Get()
	for _, c := range cards {
		label, _ := ToolStatusInfo(c.Status)
		if label != "执行结果待核实" {
			continue
		}
		targetPath = toolCallArgPath(ctrl, c.Key)
		if targetPath != "" {
			break
		}
	}
	if targetPath == "" {
		targetPath = s.CWD
	}
	return "执行结果待核实：" + homeShorten(targetPath)
}

func (a *DesktopApp) statusBarLeftText() string {
	_ = a.ActiveIDSig.Get()
	if ctrl := a.ActiveCtrl(); ctrl != nil {
		cwd := ctrl.SnapSig.Get().CWD
		if b := a.branchForCWD(cwd); b != "" {
			return homeShorten(cwd) + " · " + b
		}
		return homeShorten(cwd)
	}
	if !a.WorkspacesLoadedSig.Get() {
		return "未打开会话"
	}
	ws := a.WorkspacesSig.Get()
	if len(ws) == 0 {
		return "未选择工作区"
	}
	p := homeShorten(ws[0].Path)
	if b := a.branchForCWD(ws[0].Path); b != "" {
		return p + " · " + b
	}
	return p
}

func (a *DesktopApp) handleGlobalKeyOnUI(ev kui.KeyEvent) bool {
	// Cmd on macOS; Ctrl accepted as cross-platform equivalent (§7.2).
	if ev.Mods&(kui.ModCmd|kui.ModCtrl) != 0 {
		l := strings.ToLower(ev.Text)
		if l == "" && strings.HasPrefix(ev.Key, "Cmd") {
			l = strings.ToLower(strings.TrimPrefix(ev.Key, "Cmd"))
		}
		switch l {
		case "k":
			if ev.Key == "" || strings.HasPrefix(ev.Key, "Cmd") {
				a.PaletteOpenSig.Set(!a.PaletteOpenSig.Peek())
				a.PaletteIndexSig.Set(0)
				return true
			}
		case "t":
			if ev.Key == "" || strings.HasPrefix(ev.Key, "Cmd") {
				a.ToggleRail()
				return true
			}
		case "n":
			if ev.Mods&kui.ModShift != 0 {
				a.NewSession("")
				return true
			}
		}
	}
	// Escape for modal Dialogs is handled by Kite's overlay stack before page bubble.
	// Only non-modal inline menus fall back here (or direct test calls to this method).
	if ev.Key == "Escape" && ev.Mods == 0 {
		if a.PaletteOpenSig.Peek() {
			a.PaletteOpenSig.Set(false)
			return true
		}
		if a.ModelPickerOpenSig.Peek() {
			a.ModelPickerOpenSig.Set(false)
			return true
		}
		if a.SettingsOpenSig.Peek() {
			a.SettingsOpenSig.Set(false)
			return true
		}
		if ctrl := a.ActiveCtrl(); ctrl != nil {
			if ctrl.ShowSessionMenuSig.Peek() {
				ctrl.ShowSessionMenuSig.Set(false)
				return true
			}
			if ctrl.ShowTreeSig.Peek() {
				ctrl.CloseTreePicker()
				return true
			}
		}
	}
	return false
}

func (a *DesktopApp) ShowTopTreeOpen() bool {
	if ctrl := a.ActiveCtrl(); ctrl != nil {
		return ctrl.ShowTreeSig.Get()
	}
	return false
}

func (a *DesktopApp) iconBtnBox(icon string, size float64, fg func() kui.Color, bg func() kui.Color, key, tip string, onClick func()) *kui.Node {
	b := a.iconBtn(icon, size, fg, key, onClick)
	if tip != "" {
		b.Tooltip(tip)
	}
	if bg != nil {
		b.Background(bg)
	}
	return b
}

func (a *DesktopApp) buildTitleBar() {
	bar := kui.Row().Height(TitleBarHeight).FillWidth().NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().BgSidebar }).PadXY(16, 0).Gap(10).Align(kui.AlignCenter).WindowDrag()
	bar.Children(func() {
		// Native traffic lights (TitleBarHidden) occupy x≈10..61pt; keep controls clear.
		kui.Column().Width(52).Height(1).NoShrink()
		a.iconBtnBox("panel-left", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, nil, "btn-toggle-sidebar", "侧栏开关", a.toggleSidebarOnUI)
		kui.Show(func() bool { return len(a.TabsSig.Get()) > 0 }, func() {
			row := kui.Row().Height(30).Gap(6).Align(kui.AlignCenter).NoShrink()
			row.Children(func() {
				kui.Each(a.TabsSig, func(t TabItem) string { return t.ID }, func(t TabItem) {
					a.buildTabPill(t)
				})
			})
		})
		a.iconBtnBox("plus", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, nil, "btn-new-session", "新会话 ⌘⇧N", func() { a.NewSession("") })
		kui.Spacer()
		right := kui.Row().Height(28).Gap(10).Align(kui.AlignCenter).NoShrink()
		right.Children(func() {
			termFg := func() kui.Color {
				p := a.activePaletteOnUI()
				if a.RailOpenSig.Get() {
					return p.Accent
				}
				if a.ActiveIDSig.Get() == "" {
					return p.TextTertiary
				}
				return p.TextSecondary
			}
			termBg := func() kui.Color {
				if a.RailOpenSig.Get() {
					return a.activePaletteOnUI().BgActive
				}
				return kui.ColorClear
			}
			a.iconBtnBox("square-terminal", 16, termFg, termBg, "btn-toggle-rail", "终端 rail ⌘T", a.ToggleRail)
			a.iconBtnBox("sun-moon", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, nil, "btn-toggle-theme", "切换主题", func() {
				if a.isDarkForMode(a.ThemeModeSig.Peek()) {
					a.SetThemeMode("light")
				} else {
					a.SetThemeMode("dark")
				}
			})
			a.iconBtnBox("settings", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, nil, "btn-open-settings", "设置", func() { a.SettingsOpenSig.Set(true) })
		})
	})
}

func (a *DesktopApp) tabDotKind(t TabItem) string {
	if ctrl, ok := a.sessions[t.ID]; ok {
		s := ctrl.SnapSig.Get()
		switch {
		case s.State == session.StateRunning && len(s.Questions) > 0:
			return "run"
		case s.State == session.StateRunning:
			return "run"
		case s.State == session.StateStopping || s.State == session.StateWaiting:
			return "muted"
		case s.LastRun != nil && s.LastRun.Outcome == session.RunFailed:
			return "err"
		case s.LastRun != nil && s.LastRun.Outcome == session.RunStopped:
			if s.LastRun.Reason == "user_abort" || s.LastRun.Reason == "canceled" {
				return "stopped"
			}
			return "interrupted"
		}
		return ""
	}
	return ""
}

func (a *DesktopApp) buildTabPill(t TabItem) {
	bgFn := func() kui.Color {
		if a.ActiveIDSig.Get() == t.ID {
			return a.activePaletteOnUI().BgCard
		}
		return kui.ColorClear
	}
	pill := kui.Row().Height(30).Background(bgFn).Radius(RadiusItem).Gap(8).PadXY(10, 4).Align(kui.AlignCenter).NoShrink()
	pill.OnClick(func() { a.activateTabOnUI(t.ID) })
	pill.Children(func() {
		kui.Show(func() bool { k := a.tabDotKind(t); return k == "run" || k == "err" || k == "muted" }, func() {
			outer := kui.Column().Width(7).Height(7).Radius(999).NoShrink()
			outer.Background(func() kui.Color {
				p := a.activePaletteOnUI()
				switch a.tabDotKind(t) {
				case "run":
					return p.Accent
				case "err":
					return p.DiffRed
				default:
					return p.TextTertiary
				}
			})
		})
		kui.Show(func() bool { k := a.tabDotKind(t); return k == "stopped" || k == "interrupted" }, func() {
			outer := kui.Column().Width(7).Height(7).Radius(999).Align(kui.AlignCenter).Justify(kui.JustifyCenter).NoShrink()
			outer.Background(func() kui.Color {
				p := a.activePaletteOnUI()
				if a.tabDotKind(t) == "interrupted" {
					return p.TextSecondary
				}
				return p.TextTertiary
			})
			outer.Children(func() {
				kui.Column().Width(4).Height(4).Radius(999).NoShrink().Background(func() kui.Color { return a.activePaletteOnUI().BgCard })
			})
		})
		tt := kui.Text(t.Title).FontSize(a.fs(FontMD)).MaxLines(1, true).Ellipsis("…").Width(110).NoShrink()
		medium(tt)
		tt.Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary }).OnClick(func() { a.activateTabOnUI(t.ID) }).Tooltip(t.Title)
		a.iconBtn("x", 12, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, "tab-close-"+t.ID, func() {
			a.TabCloseTargetSig.Set(t.ID)
		}).Tooltip("关闭会话")
	})
}

// buildPaneResizeHandle renders a draggable vertical divider that resizes the
// target signal pane by pointer dx (sign +1 grows with rightward drag, -1 with
// leftward drag).
func (a *DesktopApp) buildPaneResizeHandle(key string, widthSig *kui.Signal[float64], clampFn func(float64) float64, sign float64) *kui.Node {
	hover := kui.NewSignal(false)
	dragging := kui.NewSignal(false)
	h := kui.Column().Width(resizeHandleWidth).FillHeight().NoShrink().Key(key).Align(kui.AlignCenter)
	var startX, startW float64
	h.OnHover(func(on bool) {
		hover.Set(on)
		if !on && (a.eng == nil || a.eng.PointerCapture() != h) {
			dragging.Set(false)
		}
	})
	h.OnPointerDown(func(pe kui.PointerEvent) bool {
		startX = pe.X
		startW = widthSig.Peek()
		dragging.Set(true)
		return true
	})
	h.OnPointerMove(func(pe kui.PointerEvent) bool {
		if a.eng == nil || a.eng.PointerCapture() != h {
			return false
		}
		dx := pe.X - startX
		widthSig.Set(clampFn(startW + sign*dx))
		return true
	})
	h.OnPointerUp(func(pe kui.PointerEvent) bool {
		dragging.Set(false)
		return false
	})
	h.Children(func() {
		bar := kui.Column().Width(2).FillHeight().NoShrink().Radius(1).Background(func() kui.Color {
			p := a.activePaletteOnUI()
			if dragging.Get() {
				return p.Accent
			}
			if hover.Get() {
				return p.BorderSubtle
			}
			return kui.ColorClear
		})
		_ = bar
	})
	return h
}

func (a *DesktopApp) buildSidebar() {
	sb := kui.Column().Width(func() float64 { return a.SidebarWidthSig.Get() }).NoShrink().FillHeight().Background(func() kui.Color { return a.activePaletteOnUI().BgSidebar }).Gap(4)
	sb.Style(kui.PaddingLTRB(12, 0, 12, 12))
	sb.Children(func() {
		// Top navigation: new task / workspace docs.
		nav := kui.Column().FillWidth().Gap(2)
		nav.Style(kui.PaddingLTRB(0, 8, 0, 4))
		nav.Children(func() {
			a.buildSidebarNavRow("circle-plus", "新任务", "⌘⇧N", "sb-new-task", func() bool { return false }, func() {
				a.NewSession("")
			})
			a.buildSidebarNavRow("file-text", "文档", "", "sb-docs", func() bool { return a.DocsOpenSig.Get() }, func() {
				a.OpenDocs()
			})
		})

		// WorkspaceLabel symbol.
		gl := kui.Row().FillWidth().Height(30).Align(kui.AlignCenter).Gap(8).PadXY(10, 2)
		gl.Children(func() {
			gt := kui.Text("工作区").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			semibold(gt)
			kui.Spacer()
			a.iconBtn("square-plus", 15, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "btn-add-workspace", func() {
				a.openAddWorkspaceDialog()
			}).Tooltip("添加工作区")
		})

		list := kui.Scroll().FillWidth().Grow(1)
		list.Children(func() {
			inner := kui.Column().FillWidth().Gap(6)
			inner.Children(func() {
				// Key rows by path only so toggling collapsed/renaming fields in
				// WorkspacesSig does not rebuild the group (which would reset
				// in-place list state like "显示更早会话" and remount rows).
				kui.Each(func() []string {
					ws := a.WorkspacesSig.Get()
					paths := make([]string, 0, len(ws))
					for _, w := range ws {
						paths = append(paths, w.Path)
					}
					return paths
				}, func(p string) string { return p }, func(p string) {
					for _, w := range a.WorkspacesSig.Peek() {
						if w.Path == p {
							a.buildWorkspaceGroup(w)
							return
						}
					}
				})
			})
		})
	})
}

// buildSidebarNavRow renders one top navigation entry (icon + label + optional shortcut).
func (a *DesktopApp) buildSidebarNavRow(icon, label, shortcut, key string, selected func() bool, onClick func()) {
	hover := kui.NewSignal(false)
	row := kui.Row().FillWidth().Height(30).Radius(RadiusItem).Gap(8).Align(kui.AlignCenter).PadXY(8, 0)
	row.Key(key).Focusable(true)
	row.OnHover(func(h bool) { hover.Set(h) })
	row.OnClick(onClick)
	row.OnKey(func(ev kui.KeyEvent) bool {
		if ev.Repeat {
			return false
		}
		if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
			onClick()
			return true
		}
		return false
	})
	row.Background(func() kui.Color {
		p := a.activePaletteOnUI()
		if selected() {
			return p.BgCard
		}
		if hover.Get() {
			return p.BgHover
		}
		return kui.ColorClear
	})
	row.Children(func() {
		lucideIcon(icon, 15, func() kui.Color {
			if selected() {
				return a.activePaletteOnUI().TextSecondary
			}
			return a.activePaletteOnUI().TextTertiary
		})
		kui.Show(selected, func() {
			t := kui.Text(label).FontSize(a.fs(FontMD)).Grow(1).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			medium(t)
		}, func() {
			t := kui.Text(label).FontSize(a.fs(FontMD)).Grow(1).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
			regular(t)
		})
		if shortcut != "" {
			st := kui.Text(shortcut).FontSize(a.fs(FontXS)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
			_ = st
		}
	})
}

func (a *DesktopApp) buildWorkspaceGroup(w WorkspaceEntry) {
	grp := kui.Column().FillWidth().Gap(2)
	showAll := kui.NewSignal(false)
	whover := kui.NewSignal(false)
	isActive := func() bool { return a.activeWorkspacePath() == w.Path }
	grp.Children(func() {
		wr := kui.Row().FillWidth().MinHeight(32).Radius(RadiusItem).PadXY(8, 2).Gap(8).Align(kui.AlignCenter)
		wr.Background(func() kui.Color {
			p := a.activePaletteOnUI()
			if isActive() {
				return p.AccentSoft
			}
			if whover.Get() {
				return p.BgHover
			}
			return kui.ColorClear
		})
		wr.OnHover(func(h bool) { whover.Set(h) })
		wr.Focusable(true).Key("ws-row-" + w.Path)
		wr.OnClick(func() { a.ToggleWorkspaceCollapsed(w.Path) })
		wr.OnKey(func(ev kui.KeyEvent) bool {
			if ev.Repeat {
				return false
			}
			if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
				a.ToggleWorkspaceCollapsed(w.Path)
				return true
			}
			return false
		})
		wr.Children(func() {
			// Collapsed shows chevron-down + closed folder; expanded shows chevron-up + open folder.
			// Active workspace uses an accent folder icon on an accent-soft row.
			chevronColor := func() kui.Color { return a.activePaletteOnUI().TextTertiary }
			folderColor := func() kui.Color {
				if isActive() {
					return a.activePaletteOnUI().Accent
				}
				return a.activePaletteOnUI().TextSecondary
			}
			kui.Show(func() bool { return a.workspaceCollapsed(w.Path) }, func() {
				lucideIcon("chevron-down", 12, chevronColor)
				lucideIcon("folder", 15, folderColor)
			}, func() {
				lucideIcon("chevron-up", 12, chevronColor)
				lucideIcon("folder-open", 15, folderColor)
			})
			nm := kui.Text(w.Name).FontSize(a.fs(FontMD)).MaxLines(1, true).Ellipsis("…").Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
			medium(nm)
			// Missing-directory indicator when active session for this CWD is read-only.
			kui.Show(func() bool { return a.isWorkspaceUnavailable(w.Path) }, func() {
				kui.Spacer()
				ms := kui.Text("目录不可用").FontSize(a.fs(FontXS)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				_ = ms
			})
			kui.Show(func() bool { return !a.isWorkspaceUnavailable(w.Path) }, func() {
				kui.Show(func() bool { return a.branchForCWD(w.Path) != "" }, func() {
					bp := kui.Row().PadXY(8, 2).Radius(RadiusPill).Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).NoShrink()
					bp.Children(func() {
						bpt := kui.Text(func() string { return a.branchForCWD(w.Path) }).FontSize(a.fs(FontXS)).Monospace()
						medium(bpt)
						bpt.Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})
				})
			})
			kui.Spacer()
			// Row actions appear only while the workspace row is hovered.
			kui.Show(whover.Get, func() {
				a.iconBtn("message-square-plus", 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, "ws-new-"+w.Path, func() {
					a.NewSession(w.Path)
				}).Tooltip("新会话 ⌘⇧N")
				a.iconBtn("trash", 13, func() kui.Color { return a.activePaletteOnUI().TextTertiary }, "ws-remove-"+w.Path, func() {
					a.RequestRemoveWorkspace(w.Path)
				}).Tooltip("移除工作区")
			})
		})
		wr.Tooltip(w.Path)

		// Indented session list (left 20, top 4, gap 2 per §5.2 / fr-sb-list).
		// Hidden entirely while the workspace is collapsed.
		kui.Show(func() bool { return !a.workspaceCollapsed(w.Path) }, func() {
			slist := kui.Column().FillWidth().Gap(2)
			slist.Style(kui.PaddingLTRB(20, 4, 0, 0))
			slist.Children(func() {
				// Empty session list copy inside list flow (pg-first-run fr-empty).
				kui.Show(func() bool { return a.totalNonArchivedCount() == 0 && w.Path == a.firstWorkspacePath() }, func() {
					box := kui.Column().FillWidth().Gap(6)
					box.Style(kui.PaddingLTRB(10, 10, 10, 0))
					box.Children(func() {
						col := kui.Column().FillWidth().Gap(2)
						col.Children(func() {
							et := kui.Text("还没有会话").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
							medium(et)
							ed := kui.Text("发送第一条任务后会出现在这里。").FontSize(a.fs(FontXS)).Width(200).LineHeight(15).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
							_ = ed
						})
					})
				})

				// New-chat placeholder row on current workspace when no tab selected (pg-new n-sb-newchat).
				kui.Show(func() bool {
					return a.ActiveIDSig.Get() == "" && w.Path == a.firstWorkspacePath() && a.totalNonArchivedCount() > 0
				}, func() {
					nr := kui.Row().FillWidth().Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Radius(RadiusItem).Gap(8).Align(kui.AlignCenter)
					nr.Style(kui.PaddingLTRB(12, 7, 8, 7))
					nr.Children(func() {
						nt := kui.Text("新会话").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
						medium(nt)
						kui.Spacer()
						kt := kui.Text("⌘⇧N").FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						_ = kt
					})
				})

				visible := func() []sdk.SessionSummary {
					list := a.sessionsForWorkspace(w.Path)
					if !showAll.Get() && len(list) > 5 {
						return list[:5]
					}
					return list
				}
				kui.Each(visible, func(s sdk.SessionSummary) string { return string(s.ID) }, func(s sdk.SessionSummary) {
					a.buildSessionRow(s)
				})
				kui.Show(func() bool { return !showAll.Get() && len(a.sessionsForWorkspace(w.Path)) > 5 }, func() {
					more := kui.Row().FillWidth().Radius(RadiusItem).PadXY(12, 7)
					more.OnClick(func() { showAll.Set(true) }).Focusable(true).Key("ws-more-" + w.Path)
					more.Children(func() {
						mt := kui.Text(func() string {
							return "显示更早会话（" + itoa(len(a.sessionsForWorkspace(w.Path))-5) + "）"
						}).FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						_ = mt
					})
				})
			})
		}, func() {})
	})
}

func (a *DesktopApp) isWorkspaceUnavailable(path string) bool {
	for _, c := range a.sessions {
		s := c.SnapSig.Get()
		if s.CWD == path && s.ReadOnly {
			return true
		}
	}
	return false
}

func (a *DesktopApp) totalNonArchivedCount() int {
	return len(a.SummariesSig.Get())
}

func (a *DesktopApp) firstWorkspacePath() string {
	ws := a.WorkspacesSig.Get()
	if len(ws) == 0 {
		return ""
	}
	return ws[0].Path
}

// activeWorkspacePath returns the workspace containing the active session, or
// the first workspace when no session is active (new-chat page targets it).
func (a *DesktopApp) activeWorkspacePath() string {
	if id := a.ActiveIDSig.Get(); id != "" {
		if ctrl, ok := a.sessions[id]; ok {
			if cwd := ctrl.SnapSig.Get().CWD; cwd != "" {
				return cwd
			}
		}
		for _, s := range a.SummariesSig.Get() {
			if string(s.ID) == id {
				return s.CWD
			}
		}
	}
	return a.firstWorkspacePath()
}

func (a *DesktopApp) sessionsForWorkspace(wPath string) []sdk.SessionSummary {
	var out []sdk.SessionSummary
	for _, s := range a.SummariesSig.Get() {
		if s.CWD == wPath {
			out = append(out, s)
		}
	}
	return out
}

func (a *DesktopApp) sidebarChipForSession(s sdk.SessionSummary) (string, string) {
	sid := string(s.ID)
	if ctrl, ok := a.sessions[sid]; ok {
		snap := ctrl.SnapSig.Get()
		label := RunChipLabel(snap)
		tone := "muted"
		switch label {
		case "运行中":
			tone = "run"
		case "失败":
			tone = "err"
		case "已停止":
			tone = "plain"
		}
		if label == "" && snap.State == session.StateIdle && ctrl.UnknownCount() > 0 {
			return "待核实", "warn"
		}
		return label, tone
	}
	switch s.State {
	case session.StateRunning:
		return "运行中", "run"
	case session.StateWaiting:
		return "等待后台命令", "muted"
	case session.StateStopping:
		return "正在停止", "muted"
	}
	return "", "muted"
}

func (a *DesktopApp) buildSessionRow(s sdk.SessionSummary) {
	sid := string(s.ID)
	sel := func() bool { return a.ActiveIDSig.Get() == sid }
	hover := kui.NewSignal(false)
	showActions := func() bool { return hover.Get() || sel() }
	row := kui.Row().FillWidth().Radius(RadiusItem).Gap(6).Align(kui.AlignCenter)
	row.Key("session-row-" + sid)
	row.OnHover(func(h bool) { hover.Set(h) })
	row.Background(func() kui.Color {
		if sel() {
			return a.activePaletteOnUI().BgCard
		}
		if hover.Get() {
			return a.activePaletteOnUI().BgHover
		}
		return kui.ColorClear
	})
	padY := func() float64 {
		if showActions() {
			return 2
		}
		return 7
	}
	row.Style(kui.PaddingLTRB(12, padY, 8, padY))
	// Hover/selected rows show action icons with tighter vertical padding per §5.2.
	row.OnClick(func() {
		if _, open := a.sessions[sid]; open {
			a.activateTabOnUI(sid)
		} else {
			a.ResumeSession(s.ID, false)
		}
	})
	title := s.Title
	if title == "" {
		title = "会话 " + sid
	}
	row.Tooltip(title)
	row.Children(func() {
		t := kui.Text(title).FontSize(a.fs(FontMD)).MaxLines(1, true).Ellipsis("…").Grow(1).MinWidth(30)
		t.Foreground(func() kui.Color {
			if sel() {
				return a.activePaletteOnUI().TextPrimary
			}
			return a.activePaletteOnUI().TextSecondary
		})
		t.OnClick(func() {
			if _, open := a.sessions[sid]; open {
				a.activateTabOnUI(sid)
			} else {
				a.ResumeSession(s.ID, false)
			}
		})
		kui.Show(func() bool { lbl, _ := a.sidebarChipForSession(s); return lbl != "" }, func() {
			a.chip(func() string { lbl, _ := a.sidebarChipForSession(s); return lbl }, func() string { _, tone := a.sidebarChipForSession(s); return tone })
		})
		kui.Show(showActions, func() {
			a.iconBtn("archive", 13, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "archive-"+sid, func() {
				a.ArchiveSession(s.ID, true)
			}).Tooltip("归档会话")
			a.iconBtn("trash", 13, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "delete-session-"+sid, func() {
				a.DeleteConfirmIDSig.Set(sid)
				a.DeleteConfirmTitleSig.Set(title)
			}).Tooltip("删除会话")
		})
	})
}

func (a *DesktopApp) buildMainCard() {
	root := kui.Stack().Fill()
	root.Children(func() {
		base := kui.Column().Fill()
		base.Children(func() {
			// Global app notices/errors that previously wrote to unread signals are surfaced here.
			kui.Show(func() bool {
				return a.AppNoticeSig.Get() != "" && a.AppNoticeSig.Get() != "正在载入会话…" && a.AppNoticeSig.Get() != "正在新建会话…"
			}, func() {
				r := kui.Row().MarginXY(12, 4).PadXY(10, 6).Radius(RadiusItem).Background(func() kui.Color { return a.activePaletteOnUI().BgInput }).Align(kui.AlignCenter)
				r.Children(func() {
					t := kui.Text(func() string { return a.AppNoticeSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					_ = t
				})
			})
			kui.Show(func() bool { return a.AppErrSig.Get() != "" }, func() {
				r := kui.Row().MarginXY(12, 4).PadXY(10, 6).Radius(RadiusItem).Background(func() kui.Color { return a.activePaletteOnUI().BgCard }).Align(kui.AlignCenter)
				r.Children(func() {
					t := kui.Text(func() string { return a.AppErrSig.Get() }).FontSize(a.fs(FontXS)).Foreground(func() kui.Color { return a.activePaletteOnUI().DiffRed })
					_ = t
				})
			})

			kui.Show(func() bool { return a.ActiveIDSig.Get() == "" }, func() {
				kui.Show(func() bool { return a.WorkspacesLoadedSig.Get() && len(a.WorkspacesSig.Get()) == 0 },
					a.buildNoWorkspaceState, a.buildNewChatState)
			})
			kui.Each(func() []string {
				id := a.ActiveIDSig.Get()
				if id == "" {
					return nil
				}
				return []string{id}
			}, func(id string) string { return id }, func(id string) {
				ctrl := a.sessions[id]
				if ctrl == nil {
					return
				}
				buildSessionView(a, ctrl)
			})
		})
		// Docs page overlays the main card while keeping the chat view mounted.
		kui.Show(func() bool { return a.DocsOpenSig.Get() }, a.buildDocsView)
	})
}

// buildDocsView renders the workspace documentation page (README.md / docs).
func (a *DesktopApp) buildDocsView() {
	layer := kui.Column().Fill().Key("docs-page").Background(func() kui.Color { return a.activePaletteOnUI().BgMain })
	layer.Children(func() {
		wrap := kui.Column().Fill().Align(kui.AlignCenter)
		wrap.Style(kui.PaddingLTRB(24, 16, 24, 24))
		wrap.Children(func() {
			col := kui.Column().Width(func() float64 { return a.newChatInputWidth() }).FillHeight().Gap(12)
			col.Children(func() {
				hdr := kui.Row().FillWidth().Height(30).Align(kui.AlignCenter).Gap(8)
				hdr.Children(func() {
					lucideIcon("file-text", 15, func() kui.Color { return a.activePaletteOnUI().Accent })
					title := kui.Text("文档").FontSize(a.fs(FontLG)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
					semibold(title)
					kui.Spacer()
					kui.Show(func() bool { return a.DocsPathSig.Get() != "" }, func() {
						p := kui.Text(func() string { return a.DocsPathSig.Get() }).FontSize(a.fs(FontXS)).Monospace().MaxLines(1, true).Ellipsis("…").
							Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						_ = p
					}, func() {})
					a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, "btn-close-docs", func() { a.CloseDocs() }).Tooltip("关闭文档")
				})
				kui.Show(func() bool { return a.DocsErrSig.Get() != "" }, func() {
					box := kui.Column().FillWidth().PadXY(12, 10).Radius(RadiusItem).Background(func() kui.Color { return a.activePaletteOnUI().BgCard })
					box.Children(func() {
						kui.Wrap(func() string { return a.DocsErrSig.Get() }).FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
					})
				}, func() {
					kui.Show(func() bool { return a.DocsLoadedSig.Get() }, func() {
						sc := kui.Scroll().FillWidth().Grow(1)
						sc.Children(func() {
							body := kui.Column().FillWidth().Gap(10)
							body.Children(func() {
								a.markdownNode(a.DocsContentSig.Get())
							})
						})
					}, func() {
						t := kui.Text("正在读取文档…").FontSize(a.fs(FontSM)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
						_ = t
					})
				})
			})
		})
	})
}

func (a *DesktopApp) buildNoWorkspaceState() {
	center := kui.Column().Fill().Justify(kui.JustifyCenter).Align(kui.AlignCenter)
	center.Style(kui.PaddingLTRB(24, 40, 24, 40))
	center.Children(func() {
		col := kui.Column().Gap(32).Align(kui.AlignCenter)
		col.Children(func() {
			g := kui.Column().Gap(8).Align(kui.AlignCenter)
			g.Children(func() {
				t := kui.Text("先选择一个工作区").FontSize(a.fs(Font2XL)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				medium(t)
				h := kui.Text("选择本机项目目录后，就可以在这里开始任务。").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				regular(h)
			})
			add := a.priBtn(func() string { return "添加工作区" }, "btn-no-workspace-add", func() {
				a.openAddWorkspaceDialog()
			})
			_ = add
			kui.Show(func() bool { return len(a.NewChatDeferredSig.Get()) > 0 }, func() {
				box := kui.Column().Width(func() float64 { return a.newChatInputWidth() }).Align(kui.AlignCenter)
				box.Children(func() {
					buildDeferredAttachmentChips(a)
				})
			})
		})
	})
}

func (a *DesktopApp) newChatInputWidth() float64 {
	vw := a.ViewportWSig.Get()
	sb := 0.0
	if a.SidebarOpenSig.Get() {
		sb = a.SidebarWidthSig.Get() + resizeHandleWidth
	}
	bodyLeft := 8.0
	if a.SidebarOpenSig.Get() {
		bodyLeft = 0
	}
	mainW := vw - bodyLeft - 8 - sb
	w := mainW - 48
	if w > 840 {
		w = 840
	}
	if w < 240 {
		w = 240
	}
	return w
}

func (a *DesktopApp) buildNewChatState() {
	center := kui.Row().Fill().Justify(kui.JustifyCenter).Align(kui.AlignCenter)
	center.Style(kui.PaddingLTRB(24, 40, 24, 40))
	center.Children(func() {
		col := kui.Column().Width(func() float64 { return a.newChatInputWidth() }).Gap(32)
		col.Children(func() {
			gb := kui.Column().FillWidth().Gap(8).Align(kui.AlignCenter)
			gb.Children(func() {
				t := kui.Text("在 gax 中开始新任务").FontSize(a.fs(Font2XL)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
				medium(t)
				h := kui.Text("gax 在当前工作区读代码、改文件、跑命令，每一步都在对话里可见。").FontSize(a.fs(FontMD)).Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
				regular(h)
			})
			ig := kui.Column().FillWidth().Gap(12)
			ig.Children(func() {
				comp := buildNewChatComposer(a)
				_ = comp
				st := kui.Row().FillWidth().Gap(8).Align(kui.AlignCenter)
				st.Flow(true)
				st.Children(func() {
					lbl := kui.Text("试试这样问").FontSize(a.fs(FontXS)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextTertiary })
					_ = lbl
					for _, q := range []string{"说明当前仓库的模块结构", "修复当前失败的测试", "检查没有测试覆盖的改动"} {
						prompt := q
						b := kui.Button(prompt).Height(28).PadXY(10, 5).Radius(RadiusItem).FontSize(a.fs(FontXS)).NoShrink()
						regular(b)
						b.Background(func() kui.Color { return a.activePaletteOnUI().BgInput })
						b.Foreground(func() kui.Color { return a.activePaletteOnUI().TextSecondary })
						b.OnClick(func() { a.NewChatDraftSig.Set(prompt) })
						b.Margin(2)
					}
				})
			})
		})
	})
}

func (a *DesktopApp) applyThemeOnUI(mode string) {
	if a.opts.SetThemeMode != nil {
		a.opts.SetThemeMode(mode)
	}
	dark := mode == "dark" || (mode == "system" && a.SystemDarkSig.Peek())
	scale := float64(a.FontScalePctSig.Peek()) / 100.0
	pal := LightPalette()
	if dark {
		pal = DarkPalette()
	}
	for _, r := range a.rails {
		r.pal = pal
		r.fontSize = FontXS * scale
		if r.gridNode != nil {
			r.gridNode.Repaint()
		}
	}
	a.eng.SetTheme(KiteTheme(dark, scale))
	a.eng.Root().Repaint()
}

func (a *DesktopApp) buildOverlays() {
	a.buildPaletteOverlay()
	a.buildSettingsOverlay()
	a.buildTreeOverlay()
	a.buildCatalogOverlays()
	a.buildConfirmOverlays()
	a.buildSessionDialogs()
	a.buildAttachmentPreviewOverlay()
}
