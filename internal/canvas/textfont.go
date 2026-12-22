// 画布字形：嵌入 Noto Sans SC 子集（OFL）+ GAX_CANVAS_FONT 运行时覆盖。
// Viva 文本引擎只在原生窗口线程可用，离屏导出走 x/image 自渲染，
// 与布局测量共用同一份 advance（确定性、离线可测）。
package canvas

import (
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"os"
	"sync"
	"unicode/utf8"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

//go:embed assets/NotoSansSC-Regular-subset.ttf
var notoSansSC []byte

// CanvasFont 是一份解析好的字体：advance 查询 + 光栅化上屏。
// face 按 size 惰性缓存（opentype face 有游标状态，互斥保护）。
type CanvasFont struct {
	mu     sync.Mutex
	otf    *opentype.Font
	faces  map[float64]font.Face
	family string
}

// FontFor 返回画布字体：GAX_CANVAS_FONT 指向的 ttf/ttc/otf 优先（真全覆盖，
// macOS 可指 PingFang.ttc），失败回退嵌入子集，再失败回退 Go Regular
// （纯 ASCII 兜底，保证永不 panic）。
func FontFor() (*CanvasFont, error) {
	load := func(data []byte) *CanvasFont {
		otf, err := opentype.Parse(data)
		if err != nil {
			return nil
		}
		return &CanvasFont{otf: otf, faces: map[float64]font.Face{}, family: familyName(otf)}
	}
	if p := os.Getenv("GAX_CANVAS_FONT"); p != "" {
		if data, err := os.ReadFile(p); err == nil {
			if c := load(data); c != nil {
				return c, nil
			}
		}
	}
	if c := load(notoSansSC); c != nil {
		return c, nil
	}
	if c := load(goregular.TTF); c != nil {
		return c, nil
	}
	return nil, errFontUnavailable
}

var errFontUnavailable = errorString("所有画布字体候选均不可解析")

type errorString string

func (e errorString) Error() string { return string(e) }

// familyName 读家族名（失败给占位名）。
func familyName(f *opentype.Font) string {
	var buf sfnt.Buffer
	name, err := f.Name(&buf, sfnt.NameIDFamily)
	if err != nil || name == "" {
		return "canvas-font"
	}
	return name
}

// faceAt 返回 size 对应的光栅 face（内部加锁）。
func (f *CanvasFont) faceAt(size float64) font.Face {
	f.mu.Lock()
	defer f.mu.Unlock()
	if face, ok := f.faces[size]; ok {
		return face
	}
	face, err := opentype.NewFace(f.otf, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingNone, // 确定性优先
	})
	if err != nil {
		return nil
	}
	f.faces[size] = face
	return face
}

// RuneAdvance 返回单个 rune 在 size（px）下的 advance 宽度。
// 缺字形回退：CJK 区块按 1em 满宽，其余 0.6em。
func (f *CanvasFont) RuneAdvance(r rune, size float64) float64 {
	if f == nil {
		return size * 0.6
	}
	face := f.faceAt(size)
	if face == nil {
		return size * 0.6
	}
	f.mu.Lock()
	w, ok := face.GlyphAdvance(r)
	f.mu.Unlock()
	if !ok || w <= 0 {
		if isWideRune(r) {
			return size
		}
		return size * 0.6
	}
	return float64(w) / 64.0
}

// TextAdvance 求整串宽度（UTF-8 遍历，无效字节按 0.6em）。
func (f *CanvasFont) TextAdvance(s string, size float64) float64 {
	total := 0.0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			total += size * 0.6
		} else {
			total += f.RuneAdvance(r, size)
		}
		i += n
	}
	return total
}

func isWideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // Hangul Jamo
		r >= 0x2E80 && r <= 0xA4CF, // CJK 部首~Yi
		r >= 0xAC00 && r <= 0xD7A3, // Hangul 音节
		r >= 0xF900 && r <= 0xFAFF, // CJK 兼容
		r >= 0xFE30 && r <= 0xFE4F, // CJK 兼容形式
		r >= 0xFF00 && r <= 0xFF60, // 全角形式
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x20000 && r <= 0x3FFFD: // CJK 扩展
		return true
	}
	return false
}

// Metrics 返回 size（px）下的升部/降部。画布文本基线 = 盒顶 + 升部。
func (f *CanvasFont) Metrics(size float64) (ascent, descent float64) {
	if f == nil {
		return size * 0.8, size * 0.2
	}
	face := f.faceAt(size)
	if face == nil {
		return size * 0.8, size * 0.2
	}
	f.mu.Lock()
	m := face.Metrics()
	f.mu.Unlock()
	return float64(m.Ascent) / 64.0, float64(m.Descent) / 64.0
}

// DrawString 把 s 光栅化进 dst：x 为左缘，y 为基线，逐 rune 推进。
// clip 限定可写区域（通常为文本盒；越界字形被裁掉）。clip 为零值时取 dst 全域。
// mask 与像素边界用逐像素 alpha 混合（避免 draw.Draw 的直接覆盖语义）。
func (f *CanvasFont) DrawString(dst *image.RGBA, s string, x, y float64, size float64, c color.RGBA, clip image.Rectangle) {
	if f == nil || s == "" {
		return
	}
	if clip == (image.Rectangle{}) {
		clip = dst.Bounds()
	}
	face := f.faceAt(size)
	if face == nil {
		return
	}
	dot := fixed.P(int(x), int(y)) // 整像素起点（导出确定性）
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		if r == utf8.RuneError && n == 1 {
			continue
		}
		dr, mask, maskp, adv, ok := face.Glyph(dot, r)
		// 子集字体可能缺字形或缺 hmtx advance（cmap 在而 metrics 缺）：
		// 两种情况都按 RuneAdvance 的回退宽度推进（已持锁，直接查 face），
		// 否则后续 rune 全部叠在前一位置上。
		if !ok || adv <= 0 {
			w, advOK := face.GlyphAdvance(r)
			fallback := fixed.Int26_6(size * 64)
			if advOK && w > 0 {
				fallback = w
			} else if isWideRune(r) {
				fallback = fixed.Int26_6(size * 64)
			} else {
				fallback = fixed.Int26_6(size * 0.6 * 64)
			}
			if ok {
				blendGlyph(dst, dr, mask, maskp, c, clip)
			}
			dot.X += fallback
			continue
		}
		blendGlyph(dst, dr, mask, maskp, c, clip)
		dot.X += adv
	}
}

// blendGlyph 按 mask alpha 把纯色混进 dst 的 dr 区域（clip 内）。
func blendGlyph(dst *image.RGBA, dr image.Rectangle, mask image.Image, maskp image.Point, c color.RGBA, clip image.Rectangle) {
	b := dst.Bounds()
	for py := dr.Min.Y; py < dr.Max.Y; py++ {
		for px := dr.Min.X; px < dr.Max.X; px++ {
			if !image.Pt(px, py).In(b) || !image.Pt(px, py).In(clip) {
				continue
			}
			a := alphaAt(mask, maskp.X+px-dr.Min.X, maskp.Y+py-dr.Min.Y)
			if a == 0 {
				continue
			}
			off := dst.PixOffset(px, py)
			blendPixel(dst.Pix[off:off+4], c, uint32(a))
		}
	}
}

func alphaAt(mask image.Image, x, y int) uint8 {
	switch m := mask.(type) {
	case *image.Alpha:
		return m.AlphaAt(x, y).A
	case *image.RGBA:
		return m.RGBAAt(x, y).A
	default:
		r, _, _, a := mask.At(x, y).RGBA()
		_ = r
		return uint8(a >> 8)
	}
}

func blendPixel(p []byte, c color.RGBA, a uint32) {
	// src-over：out = src*a + dst*(1-a)，8 位内近似
	na := 255 - a
	p[0] = uint8((uint32(c.R)*a + uint32(p[0])*na) / 255)
	p[1] = uint8((uint32(c.G)*a + uint32(p[1])*na) / 255)
	p[2] = uint8((uint32(c.B)*a + uint32(p[2])*na) / 255)
	p[3] = uint8(255) // 画布底不透明
}

var _ = draw.Src // 保留 draw 导入（位图混合语义备查）

// Family 是字体家族名（诊断用）。
func (f *CanvasFont) Family() string { return f.family }
