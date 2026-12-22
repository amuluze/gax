package canvas

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"
)

// 渲染器：布局盒 → RGBA 位图（offscreen）。PNG 导出与画布视图共用此原语。
//
// 保真边界（P5c 校准）：fill 走 color token（主题取 dark）/字面 #hex；
// gradient 取首末stop 插值近似；image 画灰底占位；text 画「文字条」占位
//（Go 标准字体无 CJK 字形，字形级渲染待嵌入 CJK 字体）。

// RenderTheme 决定 color token 的取值侧。
type RenderTheme string

const (
	ThemeDark  RenderTheme = "dark"
	ThemeLight RenderTheme = "light"
)

// colorTokens 是主题色 token 表（name → dark/light hex）。
type colorTokens map[string]map[string]string

// BuildColorTokens 从文档 tokens 提取 color 档。
func BuildColorTokens(doc *axObj) colorTokens {
	out := colorTokens{}
	toksV, ok := objGet(doc, "tokens")
	if !ok {
		return out
	}
	toks, ok := toksV.(*axObj)
	if !ok {
		return out
	}
	for _, e := range toks.KVs {
		decl, ok := e.Val.(*axObj)
		if !ok {
			continue
		}
		typV, _ := objGet(decl, "$type")
		if typ, _ := typV.(string); typ != "color" {
			continue
		}
		valV, _ := objGet(decl, "$value")
		vals, ok := valV.(*axObj)
		if !ok {
			continue
		}
		entry := map[string]string{}
		for _, side := range []string{"light", "dark"} {
			if v, ok := objGet(vals, side); ok {
				if s, ok := v.(string); ok {
					entry[side] = s
				}
			}
		}
		out[e.Key] = entry
	}
	return out
}

// resolveColor 把 fill/stroke 值解析成 RGBA：字面 #hex / token 引用。
func (ct colorTokens) resolveColor(v axVal, theme RenderTheme) (color.RGBA, bool) {
	s, ok := v.(string)
	if !ok {
		return color.RGBA{}, false
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "$") {
		entry, ok := ct[strings.TrimPrefix(s, "$")]
		if !ok {
			return color.RGBA{}, false
		}
		if hex, ok := entry[string(theme)]; ok {
			return parseHex(hex)
		}
		if hex, ok := entry["light"]; ok {
			return parseHex(hex)
		}
		return color.RGBA{}, false
	}
	return parseHex(s)
}

// parseHex 解析 #RGB / #RRGGBB / #RRGGBBAA。
func parseHex(s string) (color.RGBA, bool) {
	if !strings.HasPrefix(s, "#") {
		return color.RGBA{}, false
	}
	hex := s[1:]
	switch len(hex) {
	case 3:
		r, ok1 := hexByte(hex[0], hex[0])
		g, ok2 := hexByte(hex[1], hex[1])
		b, ok3 := hexByte(hex[2], hex[2])
		return color.RGBA{R: r, G: g, B: b, A: 255}, ok1 && ok2 && ok3
	case 6, 8:
		if len(hex)%2 != 0 {
			return color.RGBA{}, false
		}
		var vals [4]uint8
		for i := 0; i < len(hex)/2; i++ {
			v, perr := strconv.ParseUint(hex[i*2:i*2+2], 16, 8)
			if perr != nil {
				return color.RGBA{}, false
			}
			vals[i] = uint8(v)
		}
		a := uint8(255)
		if len(hex) == 8 {
			a = vals[3]
		}
		return color.RGBA{R: vals[0], G: vals[1], B: vals[2], A: a}, true
	}
	return color.RGBA{}, false
}

func hexByte(hi, lo byte) (uint8, bool) {
	table := func(c byte) (uint8, bool) {
		switch {
		case c >= '0' && c <= '9':
			return c - '0', true
		case c >= 'a' && c <= 'f':
			return c - 'a' + 10, true
		case c >= 'A' && c <= 'F':
			return c - 'A' + 10, true
		}
		return 0, false
	}
	h, ok1 := table(hi)
	l, ok2 := table(lo)
	return h*16 + l, ok1 && ok2
}

// RenderOptions 控制渲染。
type RenderOptions struct {
	Theme RenderTheme
	Scale float64     // 位图像素 / 布局 px
	Font  *CanvasFont // 非空时 text 叶画真实字形（nil = 占位灰条）
}

// RenderPage 把布局盒渲染成 RGBA 位图（内容边界 = 页根盒，clip 溢出）。
func (ct colorTokens) RenderPage(root *Box, opts RenderOptions) *image.RGBA {
	scale := opts.Scale
	if scale <= 0 {
		scale = 1
	}
	w := int(math.Ceil(root.W * scale))
	h := int(math.Ceil(root.H * scale))
	if w <= 0 || h <= 0 {
		w, h = 1, 1
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// 页背景（background 字段或画布底色）。
	base := color.RGBA{R: 22, G: 22, B: 26, A: 255}
	if root.Node != nil {
		if v, ok := objGet(root.Node, "background"); ok {
			if c, ok2 := ct.resolveColor(v, opts.Theme); ok2 {
				base = c
			}
		}
	}
	draw.Draw(img, img.Bounds(), &image.Uniform{base}, image.Point{}, draw.Src)
	ct.renderBox(img, root, opts, base)
	return img
}

func (ct colorTokens) renderBox(img *image.RGBA, box *Box, opts RenderOptions, fallback color.RGBA) {
	scale := opts.Scale
	kind := box.Kind
	if box.Node != nil && kind != "page" {
		fillV, hasFill := objGet(box.Node, "fill")
		fill := fallback
		hasColor := false
		if hasFill {
			// gradient/image：取近似（gradient 首stop；image 灰占位）。
			if _, isObj := fillV.(*axObj); isObj {
				if grad, ok := fillV.(*axObj); ok {
					if stopsV, ok := objGet(grad, "stops"); ok {
						if stops, ok := stopsV.(axArr); ok && len(stops) > 0 {
							if stop, ok := stops[0].(*axObj); ok {
								if colorV, ok := objGet(stop, "color"); ok {
									if c, ok2 := ct.resolveColor(colorV, opts.Theme); ok2 {
										fill, hasColor = c, true
									}
								}
							}
						}
					}
				}
			} else if c, ok2 := ct.resolveColor(fillV, opts.Theme); ok2 {
				fill, hasColor = c, true
			}
		}
		textColor, hasTextColor := color.RGBA{}, false
		if kind == "text" {
			// text 叶的 fill 是文字色（语料：$text/$text-secondary/渐变），不是盒底色。
			if hasColor {
				textColor, hasTextColor = fill, true
			} else if c, ok := themeHex(opts.Theme, "#1F1F23", "#F5F5F0"); ok {
				textColor, hasTextColor = c, true // 主题墨色缺省
			}
			if opts.Font == nil {
				// 占位模式：半透明灰条替代字形。
				fill = color.RGBA{R: 120, G: 118, B: 110, A: 90}
				hasColor = true
			} else {
				hasColor = false // 有字体：不画盒底，直接上字形
			}
		}
		if !hasColor {
			switch kind {
			case "image":
				fill = color.RGBA{R: 60, G: 60, B: 66, A: 255}
			default:
				fill = fallback
			}
		}
		x0 := int(math.Round(box.X * scale))
		y0 := int(math.Round(box.Y * scale))
		x1 := int(math.Round((box.X + box.W) * scale))
		y1 := int(math.Round((box.Y + box.H) * scale))
		// clip 到画布边界（页根内）。
		if x0 < 0 {
			x0 = 0
		}
		if y0 < 0 {
			y0 = 0
		}
		if x1 > img.Bounds().Dx() {
			x1 = img.Bounds().Dx()
		}
		if y1 > img.Bounds().Dy() {
			y1 = img.Bounds().Dy()
		}
		if x1 > x0 && y1 > y0 {
			// 圆角：cornerRadius 数值 → 半径像素，角部留空近似（fill 走 scanline）。
			radius := 0.0
			if cv, ok := objGet(box.Node, "cornerRadius"); ok {
				if f, ok2 := cv.(float64); ok2 {
					radius = f * scale
				}
			}
			if hasColor {
				if radius > 0 {
					drawRounded(img, image.Rect(x0, y0, x1, y1), radius, fill)
				} else if fill.A < 255 {
					blendRect(img, image.Rect(x0, y0, x1, y1), fill)
				} else {
					draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{fill}, image.Point{}, draw.Src)
				}
			}
		}
		// text 叶 + 字体就位：盒内画真实字形（基线 = 盒顶 + 升部，clip 到盒）。
		if kind == "text" && opts.Font != nil && x1 > x0 && y1 > y0 {
			if v, ok := objGet(box.Node, "text"); ok {
				if s, ok2 := v.(string); ok2 && s != "" && hasTextColor {
					fontSize := box.TextSize
					if fontSize <= 0 {
						fontSize = DefaultFontSize
					}
					pixSize := fontSize * scale
					asc, _ := opts.Font.Metrics(pixSize)
					ratio := box.TextLineH
					if ratio <= 0 {
						ratio = LineHeightRatio
					}
					lineH := pixSize * ratio
					clip := image.Rect(x0, y0, x1, y1)
					// 行集：Wrap 按盒宽重排（与布局同函数同参，确定性一致），
					// 否则显式 \n。
					lines := strings.Split(s, "\n")
					if box.Wrap {
						lines = wrapText(opts.Font, s, float64(x1-x0)/scale, fontSize)
					}
					// 逐行上屏：基线 = 盒顶 + 升部 + i × 行高。
					for i, ln := range lines {
						baseline := float64(y0) + asc + float64(i)*lineH
						if baseline >= float64(y1) {
							break
						}
						opts.Font.DrawString(img, ln, float64(x0), baseline, pixSize, textColor, clip)
					}
				}
			}
		}
	}
	for _, c := range box.Children {
		ct.renderBox(img, c, opts, fallback)
	}
}

// themeHex 解析明暗两侧 hex 颜色（内联主题缺省用，不进 token 表）。
func themeHex(theme RenderTheme, light, dark string) (color.RGBA, bool) {
	hex := dark
	if theme == ThemeLight {
		hex = light
	}
	return parseHex(hex)
}

// blendOver 直 alpha（非预乘）颜色与底像素做 over 合成；不透明快速返回。
func blendOver(dst, c color.RGBA) color.RGBA {
	if c.A == 255 {
		return c
	}
	a := uint32(c.A)
	ia := uint32(255) - a
	return color.RGBA{
		R: uint8((uint32(c.R)*a + uint32(dst.R)*ia) / 255),
		G: uint8((uint32(c.G)*a + uint32(dst.G)*ia) / 255),
		B: uint8((uint32(c.B)*a + uint32(dst.B)*ia) / 255),
		A: uint8(uint32(dst.A) + a*(255-uint32(dst.A))/255),
	}
}

// blendRect 直 alpha 半透明纯色矩形：逐像素与底合成（draw.Src 会透底）。
func blendRect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, blendOver(img.RGBAAt(x, y), c))
		}
	}
}

// drawRounded scanline 画圆角矩形（角部按圆方程裁剪）。
func drawRounded(img *image.RGBA, r image.Rectangle, radius float64, c color.RGBA) {
	if radius > float64(r.Dx())/2 {
		radius = float64(r.Dx()) / 2
	}
	if radius > float64(r.Dy())/2 {
		radius = float64(r.Dy()) / 2
	}
	rr := radius * radius
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			// 距最近角的距离。
			dx, dy := 0.0, 0.0
			cx := math.Max(float64(r.Min.X+int(radius))-float64(x), float64(x)-float64(r.Max.X-1-int(radius)))
			cy := math.Max(float64(r.Min.Y+int(radius))-float64(y), float64(y)-float64(r.Max.Y-1-int(radius)))
			if cx > 0 && cy > 0 {
				dx, dy = cx, cy
			}
			if dx*dx+dy*dy <= rr {
				img.SetRGBA(x, y, blendOver(img.RGBAAt(x, y), c))
			}
		}
	}
}

// ExportPNG 是 PNG 导出便捷入口（画布导出/测试共用）。
func (ct colorTokens) ExportPNG(root *Box, opts RenderOptions) ([]byte, error) {
	return encodePNG(ct.RenderPage(root, opts))
}
