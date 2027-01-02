package ui

import (
	kui "github.com/amuluze/kite/ui"
)

// fontScaleOnUI returns the current interface font scale factor (1.0 = 13px body;
// default 108% = 14px body).
func (a *DesktopApp) fontScaleOnUI() float64 {
	pct := a.FontScalePctSig.Get()
	if pct <= 0 {
		return 1.0
	}
	return float64(pct) / 100.0
}

// fs returns a reactive scaled font size binding for use in FontSize(any).
func (a *DesktopApp) fs(base float64) func() float64 {
	return func() float64 { return base * a.fontScaleOnUI() }
}

// weight applies a Kite font weight without forcing 700 bold.
func weight(n *kui.Node, w kui.FontWeight) *kui.Node {
	return n.Style(kui.FontWeightOf(w))
}

func semibold(n *kui.Node) *kui.Node { return weight(n, kui.WeightSemibold) } // 600
func medium(n *kui.Node) *kui.Node   { return weight(n, kui.WeightMedium) }   // 500
func regular(n *kui.Node) *kui.Node  { return weight(n, kui.WeightRegular) }  // 400

func tokenChipColors(tone string, p Palette) (fg, bg kui.Color) {
	switch tone {
	case "run":
		return p.Accent, p.AccentSoft
	case "ok":
		return p.DiffGreen, p.SuccessSoft
	case "err":
		return p.DiffRed, p.DangerSoft
	case "warn":
		return p.Warn, p.WarnSoft
	case "info": // 运行中 / 待处理 info 使用 accent；无底色说明 chip 用 plain
		return p.TextSecondary, p.BgInput
	case "plain":
		return p.TextTertiary, p.BgInput
	default: // muted: 已取消 / 已跳过 / 等待后台 / 等待确认
		return p.TextSecondary, p.BgInput
	}
}

// chip builds a non-interactive status pill (pad 2/8, r999, text-2xs semibold, UI font).
func (a *DesktopApp) chip(label func() string, tone func() string) *kui.Node {
	r := kui.Row().PadXY(8, 2).Radius(RadiusPill).NoShrink().Align(kui.AlignCenter)
	r.Background(func() kui.Color {
		_, bg := tokenChipColors(tone(), a.activePaletteOnUI())
		return bg
	})
	r.Children(func() {
		t := kui.Text(label).FontSize(a.fs(Font2XS)).NoShrink()
		weight(t, kui.WeightSemibold)
		t.Foreground(func() kui.Color {
			fg, _ := tokenChipColors(tone(), a.activePaletteOnUI())
			return fg
		})
	})
	return r
}

func (a *DesktopApp) staticChip(label, tone string) *kui.Node {
	return a.chip(func() string { return label }, func() string { return tone })
}

// iconBtn builds a 28x28 r8 transparent icon button with 16/15pt icon and keyboard activation.
func (a *DesktopApp) iconBtn(icon string, size float64, fg func() kui.Color, key string, onClick func()) *kui.Node {
	if size <= 0 {
		size = 16
	}
	b := kui.Column().Width(28).Height(28).NoShrink().Pad(0).Radius(RadiusItem).
		Align(kui.AlignCenter).Justify(kui.JustifyCenter).
		Background(kui.ColorClear).Focusable(true).Key(key)
	b.OnClick(onClick)
	b.OnKey(func(ev kui.KeyEvent) bool {
		if ev.Repeat {
			return false
		}
		if ev.Key == "Enter" || (ev.Key == "" && ev.Text == " ") {
			onClick()
			return true
		}
		return false
	})
	b.Children(func() {
		lucideIcon(icon, size, fg)
	})
	return b
}

func (a *DesktopApp) modalHeader(title string, onClose func(), closeKey string) *kui.Node {
	r := kui.Row().FillWidth().NoShrink().Align(kui.AlignCenter).Gap(8)
	r.Children(func() {
		t := kui.Text(title).FontSize(a.fs(FontLG)).NoShrink().Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
		semibold(t)
		kui.Spacer()
		a.iconBtn("x", 16, func() kui.Color { return a.activePaletteOnUI().TextSecondary }, closeKey, onClose)
	})
	return r
}

func (a *DesktopApp) secBtn(label func() string, key string, onClick func()) *kui.Node {
	b := kui.Button(label).Height(28).PadXY(14, 0).Radius(RadiusItem).
		FontSize(a.fs(FontSM)).Key(key).OnClick(onClick)
	b.Background(func() kui.Color { return a.activePaletteOnUI().BgInput })
	b.Foreground(func() kui.Color { return a.activePaletteOnUI().TextPrimary })
	regular(b)
	return b
}

func (a *DesktopApp) priBtn(label func() string, key string, onClick func()) *kui.Node {
	b := kui.Button(label).Height(28).PadXY(14, 0).Radius(RadiusItem).
		FontSize(a.fs(FontSM)).Key(key).OnClick(onClick)
	b.Background(func() kui.Color { return a.activePaletteOnUI().Accent })
	b.Foreground(func() kui.Color { return a.activePaletteOnUI().TextInverse })
	medium(b)
	return b
}

// iconActionBtn builds a 28px action button with an optional leading icon.
// primary uses accent; disabled uses the muted input treatment.
func (a *DesktopApp) iconActionBtn(label, icon string, primary bool, disabled func() bool, key string, onClick func()) *kui.Node {
	isDisabled := func() bool { return disabled != nil && disabled() }
	fg := func() kui.Color {
		if isDisabled() {
			return a.activePaletteOnUI().TextTertiary
		}
		if primary {
			return a.activePaletteOnUI().TextInverse
		}
		return a.activePaletteOnUI().TextPrimary
	}
	b := kui.ButtonBase().Height(28).NoShrink().PadXY(14, 0).Radius(RadiusItem).Gap(6).Key(key)
	b.Style(kui.Disabled(isDisabled))
	b.Background(func() kui.Color {
		if isDisabled() || !primary {
			return a.activePaletteOnUI().BgInput
		}
		return a.activePaletteOnUI().Accent
	})
	b.OnClick(func() {
		if !isDisabled() {
			onClick()
		}
	})
	b.Children(func() {
		if icon != "" {
			lucideIcon(icon, 13, fg)
		}
		t := kui.Text(label).FontSize(a.fs(FontSM)).Foreground(fg)
		if primary {
			medium(t)
		} else {
			regular(t)
		}
	})
	return b
}

func (a *DesktopApp) dangerBtn(label string, key string, onClick func()) *kui.Node {
	b := kui.Button(label).Height(28).PadXY(14, 0).Radius(RadiusItem).
		FontSize(a.fs(FontSM)).Key(key).OnClick(onClick)
	b.Background(func() kui.Color { return a.activePaletteOnUI().DiffRed })
	b.Foreground(func() kui.Color { return a.activePaletteOnUI().TextInverse })
	medium(b)
	return b
}

// dialogBoolBridge bridges a non-bool open source (or getter) to a bool signal for
// Node.Dialog. close is invoked for the dialog's OnClose and by custom close buttons.
func dialogBoolBridge(read func() bool, write func(bool)) (*kui.Signal[bool], func(kui.DialogCloseReason)) {
	sig := kui.NewSignal(read())
	kui.Watch(read, func(v bool, _ bool) {
		if sig.Peek() != v {
			sig.Set(v)
		}
	})
	onClose := func(_ kui.DialogCloseReason) {
		if read() {
			write(false)
		}
	}
	return sig, onClose
}
