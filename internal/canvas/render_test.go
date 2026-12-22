package canvas

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"testing"
)

// TestRenderPixelSemantics 合成稿渲染的像素断言：
// 红帧 @ (20,10) 50×20、圆角空帧、文字条、token 背景页。
func TestRenderPixelSemantics(t *testing.T) {
	doc := parseOrDie(t, `{"ax":"1.6","tokens":{"bg-page":{"$type":"color","$value":{"light":"#101010","dark":"#202024"}}},
		"pages":[{"id":"p","width":100,"height":80,"background":"$bg-page","layout":"vertical","padding":[10],"gap":5,
		"tree":[
			{"id":"red","kind":"rect","width":50,"height":20,"fill":"#FF0000"},
			{"id":"bar","kind":"text","text":"你好世界"}
		]}]}`)
	tokens := BuildLayoutTokens(doc)
	colors := BuildColorTokens(doc)
	boxes, err := tokens.LayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	root := boxes[0]
	img := colors.RenderPage(root, RenderOptions{Theme: ThemeDark, Scale: 1})

	// 页背景 token（dark #202024）。
	if got := img.RGBAAt(2, 2); got.R != 0x20 || got.G != 0x20 || got.B != 0x24 {
		t.Fatalf("背景 = %v", got)
	}
	// 红 rect：页 padding[10] → 像素 (15,15) 应为纯红。
	if got := img.RGBAAt(15, 15); got.R != 255 || got.G != 0 || got.B != 0 {
		t.Fatalf("红帧 = %v", got)
	}
	// 红 rect 右缘外 (71,15)（10+50+1=61 起 gap 区）应非红。
	if got := img.RGBAAt(62, 15); got.R == 255 && got.G == 0 && got.B == 0 {
		t.Fatalf("红帧溢出: %v", got)
	}
	// 占位模式（无字体）：文字条灰带仍在（半透明灰与 #202024 合成 = (63,62,62)）。
	barY := 35 + 9
	found := false
	for x := 10; x < 90; x++ {
		c := img.RGBAAt(x, barY)
		if c.R == 63 && c.G == 62 && c.B == 62 {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("文字条占位缺失")
	}
}

// TestRenderSoftFillBlend 半透明 soft 填充必须与底色 alpha 合成：
// 圆角与非圆角路径一致，不允许 SetRGBA/Src 直写导致透底。
func TestRenderSoftFillBlend(t *testing.T) {
	doc := parseOrDie(t, `{"ax":"1.6","tokens":{"bg-page":{"$type":"color","$value":{"light":"#161514","dark":"#161514"}},
		"soft":{"$type":"color","$value":{"light":"#14B8A624","dark":"#14B8A624"}}},
		"pages":[{"id":"p","width":60,"height":40,"background":"$bg-page",
		"tree":[
			{"id":"flat","kind":"rect","width":30,"height":20,"fill":"$soft"},
			{"id":"rounded","kind":"rect","x":30,"y":0,"width":30,"height":20,"fill":"$soft","cornerRadius":4}
		]}]}`)
	tokens := BuildLayoutTokens(doc)
	colors := BuildColorTokens(doc)
	boxes, err := tokens.LayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	img := colors.RenderPage(boxes[0], RenderOptions{Theme: ThemeDark, Scale: 1})

	// #14B8A624 over #161514：a=36 → (21,44,40)（向下取整合成）。
	for _, pt := range []struct{ x, y int }{{5, 5}, {45, 5}} {
		got := img.RGBAAt(pt.x, pt.y)
		want := color.RGBA{R: 21, G: 44, B: 40, A: 255}
		if got != want {
			t.Fatalf("soft 填充 (%d,%d) = %v, 期望 %v", pt.x, pt.y, got, want)
		}
	}
}

func TestRenderRealGlyphs(t *testing.T) {
	font, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	doc := parseOrDie(t, `{"ax":"1.6","tokens":{"ink":{"$type":"color","$value":{"light":"#FFFFFF","dark":"#F5F5F0"}}},
		"pages":[{"id":"p","width":120,"height":60,"background":"#101010",
		"tree":[{"id":"t","kind":"text","text":"中A","x":10,"y":10,"fontSize":24,"fill":"$ink"}]}]}`)
	pagesV, _ := objGet(doc, "pages")
	page := pagesV.(axArr)[0].(*axObj)
	toks := BuildLayoutTokens(doc)
	root, err := toks.LayoutPage(page)
	if err != nil {
		t.Fatal(err)
	}
	img := BuildColorTokens(doc).RenderPage(root, RenderOptions{Theme: ThemeDark, Scale: 1, Font: font})

	// 字形墨水像素：盒内应有大量接近 #F5F5F0 的像素（笔画），且非整盒填充。
	ink, total := 0, 0
	for y := 10; y < 45; y++ {
		for x := 10; x < 60; x++ {
			c := img.RGBAAt(x, y)
			total++
			if c.R > 0xE0 && c.G > 0xE0 && c.B > 0xD0 {
				ink++
			}
		}
	}
	if ink == 0 {
		t.Fatalf("无字形墨水像素")
	}
	if ratio := float64(ink) / float64(total); ratio > 0.5 {
		t.Fatalf("墨水占比 %.2f 过高（整盒被填？）", ratio)
	}
}

func TestParseHexColors(t *testing.T) {
	cases := []struct {
		in   string
		want color.RGBA
		ok   bool
	}{
		{"#FF0000", color.RGBA{R: 255, A: 255}, true},
		{"#f00", color.RGBA{R: 255, A: 255}, true},
		{"#24231F", color.RGBA{R: 0x24, G: 0x23, B: 0x1F, A: 255}, true},
		{"#11223344", color.RGBA{R: 0x11, G: 0x22, B: 0x33, A: 0x44}, true},
		{"nothex", color.RGBA{}, false},
		{"#12345", color.RGBA{}, false},
	}
	for _, c := range cases {
		got, ok := parseHex(c.in)
		if ok != c.ok || got != c.want {
			t.Fatalf("parseHex(%q) = %v,%v want %v,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// TestEncodePNGStraightAlpha 回归：半透明 fill 先在画布内与底色 over 合成
// （不透底），PNG 仍按直通 alpha 字节重解释编码（不按预乘换算通道）。
func TestEncodePNGStraightAlpha(t *testing.T) {
	doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":8,"height":8,"background":"#000000",
		"tree":[{"id":"soft","kind":"rect","width":8,"height":8,"fill":"#14B8A624"}]}]}`)
	tokens := BuildLayoutTokens(doc)
	colors := BuildColorTokens(doc)
	boxes, err := tokens.LayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	data, err := colors.ExportPNG(boxes[0], RenderOptions{Theme: ThemeDark, Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// #14B8A624 over #000000：(2,25,23,255)，不透明合成结果。
	const (
		wantR = 2
		wantG = 25
		wantB = 23
		wantA = 255
	)
	// Color.RGBA() 按约定返回预乘值；文件里的直通 alpha 走 NRGBAModel 取。
	n := color.NRGBAModel.Convert(decoded.At(4, 4)).(color.NRGBA)
	if n.R != wantR || n.G != wantG || n.B != wantB || n.A != wantA {
		t.Fatalf("px = (%d,%d,%d,%d), want (%d,%d,%d,%d)", n.R, n.G, n.B, n.A, wantR, wantG, wantB, wantA)
	}
}

func TestExportPNGBytes(t *testing.T) {
	doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":40,"height":40,
		"tree":[{"id":"a","kind":"rect","width":10,"height":10,"fill":"#00FF00"}]}]}`)
	tokens := BuildLayoutTokens(doc)
	colors := BuildColorTokens(doc)
	boxes, _ := tokens.LayoutDocument(doc)
	pngBytes, err := colors.ExportPNG(boxes[0], RenderOptions{Theme: ThemeDark, Scale: 2})
	if err != nil {
		t.Fatal(err)
	}
	// PNG 魔数。
	if len(pngBytes) < 8 || pngBytes[0] != 0x89 || pngBytes[1] != 'P' || pngBytes[2] != 'N' || pngBytes[3] != 'G' {
		t.Fatalf("PNG 魔数缺失: % x", pngBytes[:min(8, len(pngBytes))])
	}
}

// TestRenderAxiomRealPage 真实稿页 0 渲染冒烟：位图尺寸与页声明一致，
// 非底色像素占比 > 1%（内容确实画上去了）。
func TestRenderAxiomRealPage(t *testing.T) {
	raw, err := os.ReadFile("testdata/axiom.ax")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseAx(raw)
	if err != nil {
		t.Fatal(err)
	}
	tokens := BuildLayoutTokens(doc)
	colors := BuildColorTokens(doc)
	boxes, err := tokens.LayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	img := colors.RenderPage(boxes[0], RenderOptions{Theme: ThemeDark, Scale: 0.5})
	if img.Bounds().Dx() != 590 || img.Bounds().Dy() != 390 {
		t.Fatalf("位图 = %vx%v, want 590x390", img.Bounds().Dx(), img.Bounds().Dy())
	}
	nonBase := 0
	base := img.RGBAAt(1, 1)
	total := img.Bounds().Dx() * img.Bounds().Dy()
	for y := 0; y < img.Bounds().Dy(); y += 3 {
		for x := 0; x < img.Bounds().Dx(); x += 3 {
			if img.RGBAAt(x, y) != base {
				nonBase++
			}
		}
	}
	if float64(nonBase)/float64(total/9) < 0.01 {
		t.Fatalf("内容像素占比过低: %d/%d", nonBase, total/9)
	}
}
