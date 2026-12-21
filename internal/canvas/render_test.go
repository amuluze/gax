package canvas

import (
	"image/color"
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
	// 文字条：第二子项（10+20+5=35 起，高 14*1.4≈19.6）取中心。
	barY := 35 + 9
	found := false
	for x := 10; x < 90; x++ {
		c := img.RGBAAt(x, barY)
		if c.R == 120 && c.G == 118 && c.B == 110 {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("文字条占位缺失")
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
