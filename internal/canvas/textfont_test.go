// 画布字体语义：advance、度量、字形墨水（权重）、clip、覆盖链。
package canvas

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

// TestFontAdvanceMetrics：CJK 满宽 1em、metrics 为正、家族名隔离系统字体。
func TestFontAdvanceMetrics(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	if got := f.RuneAdvance('中', 14); got != 14 {
		t.Fatalf("CJK advance = %v, 满宽应为 1em=14", got)
	}
	if got := f.TextAdvance("中中", 14); got != 28 {
		t.Fatalf("串 advance = %v", got)
	}
	if f.RuneAdvance('A', 14) <= 0 || f.RuneAdvance('A', 14) >= 14 {
		t.Fatalf("ASCII advance 越界: %v", f.RuneAdvance('A', 14))
	}
	if f.Family() == "Noto Sans SC" {
		t.Fatalf("家族名与系统字体冲突: %s", f.Family())
	}
	asc, desc := f.Metrics(14)
	if asc <= 0 || desc < 0 || asc+desc < 14*0.9 {
		t.Fatalf("metrics 异常: asc=%v desc=%v", asc, desc)
	}
}

// TestFontMissingGlyphFallback：嵌入子集不含的字符回退满宽/0.6em，不 panic。
func TestFontMissingGlyphFallback(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	// 韩文不在子集（语料无），CJK 区块 → 满宽。
	if got := f.RuneAdvance('한', 14); got != 14 {
		t.Fatalf("缺字形 CJK 回退 = %v, 应满宽 14", got)
	}
	// 非常生僻的西文区字符 → 0.6em。
	if got := f.RuneAdvance('۝', 14); got != 14*0.6 {
		t.Fatalf("缺字形其他回退 = %v, 应 0.6em", got)
	}
	// 无效 UTF-8 字节 → 0.6em。
	if got := f.TextAdvance(string([]byte{0xFF}), 14); got != 14*0.6 {
		t.Fatalf("无效字节回退 = %v", got)
	}
}

// TestFontInkWeight：'中' 的墨水占比在 regular 区间（排除 Thin 轮廓混入）。
func TestFontInkWeight(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	f.DrawString(img, "中", 8, 48, 48, color.RGBA{R: 255, A: 255}, image.Rectangle{})
	ink := 0
	for y := range 64 {
		for x := range 64 {
			if img.RGBAAt(x, y).R > 0 {
				ink++
			}
		}
	}
	ratio := float64(ink) / (64 * 64)
	if ratio < 0.10 || ratio > 0.30 {
		t.Fatalf("墨水占比 %.3f 越界（thin 混入或整块填充）", ratio)
	}
}

// TestFontDrawAdvancesSeparateGlyphs 回归：子集字体部分 rune 只有 cmap/轮廓
// 而 hmtx advance 缺失，DrawString 必须按回退宽度推进，否则整串字符叠绘在
// 同一位置。按 1em 槽位断言：第 2、3 字的槽位必须落墨（advance=0 时全部
// 墨水只会出现在第 1 字槽位内）。
func TestFontDrawAdvancesSeparateGlyphs(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	const size = 13.0
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	f.DrawString(img, "运行中", 4, 24, size, color.RGBA{R: 255, A: 255}, image.Rectangle{})
	slotInk := func(x0, x1 int) bool {
		for x := x0; x < x1; x++ {
			for y := range 32 {
				if img.RGBAAt(x, y).R > 0 {
					return true
				}
			}
		}
		return false
	}
	// 槽位起点 4 + n×13（CJK 回退 advance = 1em）；边界各留 1px 容差。
	slots := [][2]int{{5, 16}, {18, 29}, {31, 42}}
	for i, slot := range slots {
		if !slotInk(slot[0], slot[1]) {
			t.Fatalf("第 %d 字槽位 [%d,%d) 无墨水：rune 未按回退宽度推进", i+1, slot[0], slot[1])
		}
	}
}

// TestFontDrawClip：clip 外不落墨。
func TestFontDrawClip(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	f.DrawString(img, "中中", 0, 30, 24, color.RGBA{R: 255, A: 255}, image.Rect(20, 0, 40, 40))
	for y := range 40 {
		for x := range 20 {
			if img.RGBAAt(x, y).R != 0 {
				t.Fatalf("clip 左区有墨水 @(%d,%d)", x, y)
			}
		}
	}
}

// TestFontOverrideChain：GAX_CANVAS_FONT 坏路径/坏文件 → 回退嵌入子集不崩。
func TestFontOverrideChain(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.ttf")
	os.WriteFile(bad, []byte("not a font"), 0o644)
	t.Setenv("GAX_CANVAS_FONT", bad)
	f, err := FontFor()
	if err != nil {
		t.Fatalf("坏覆盖应回退嵌入子集: %v", err)
	}
	if f.Family() == "" {
		t.Fatal("回退字体无家族名")
	}
	// 指向自身（合法字体）→ 覆盖生效。
	t.Setenv("GAX_CANVAS_FONT", "internal/canvas/assets/NotoSansSC-Regular-subset.ttf")
	if f2, err := FontFor(); err != nil || f2.Family() != f.Family() {
		t.Fatalf("合法覆盖未生效: %v %v", err, f2.Family())
	}
}

// TestLayoutTextAdvance：LayoutTokens.Font 非空时文本叶宽度按 advance。
func TestLayoutTextAdvance(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":200,"height":60,
		"tree":[{"id":"t","kind":"text","text":"中文","fontSize":20}]}]}`)
	page := firstPage(t, doc)
	toks := BuildLayoutTokens(doc)
	toks.Font = f
	root, err := toks.LayoutPage(page)
	if err != nil {
		t.Fatal(err)
	}
	var textBox *Box
	var walk func(b *Box)
	walk = func(b *Box) {
		if b.Kind == "text" {
			textBox = b
		}
		for _, c := range b.Children {
			walk(c)
		}
	}
	walk(root)
	if textBox == nil {
		t.Fatal("未找到文本叶")
	}
	// 中文 20px × 2 字 = 40px（满宽），显著大于 0.6em 估算的 24px。
	if textBox.W != 40 {
		t.Fatalf("文本叶宽 = %v, 应为 advance 40", textBox.W)
	}
	if textBox.TextSize != 20 {
		t.Fatalf("TextSize = %v", textBox.TextSize)
	}
}

// TestPlaceholderWhenNoFont：Font=nil 渲染 text 叶退回灰条（原语义不丢）。
func TestPlaceholderWhenNoFont(t *testing.T) {
	doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":100,"height":60,"background":"#101010",
		"tree":[{"id":"t","kind":"text","text":"你好","x":10,"y":10}]}]}`)
	page := firstPage(t, doc)
	root, err := BuildLayoutTokens(doc).LayoutPage(page)
	if err != nil {
		t.Fatal(err)
	}
	img := BuildColorTokens(doc).RenderPage(root, RenderOptions{Theme: ThemeDark, Scale: 1})
	// 半透明灰条（120,118,110,90）与页底 #101010 合成 = (52,52,49)。
	found := false
	for y := range 60 {
		for x := range 100 {
			if c := img.RGBAAt(x, y); c.R == 52 && c.G == 52 && c.B == 49 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("无字体时应退回灰条占位")
	}
}

func firstPage(t *testing.T, doc *axObj) *axObj {
	t.Helper()
	pagesV, ok := objGet(doc, "pages")
	if !ok {
		t.Fatal("无 pages")
	}
	pages := pagesV.(axArr)
	page, ok := pages[0].(*axObj)
	if !ok {
		t.Fatal("页类型异常")
	}
	return page
}

// TestMultilineText：显式 \n 多行——宽=最宽行 advance，高=行数×行高，渲染两行墨水。
func TestMultilineText(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	doc := parseOrDie(t, `{"ax":"1.6","tokens":{"ink":{"$type":"color","$value":{"light":"#FFFFFF","dark":"#F5F5F0"}}},
		"pages":[{"id":"p","width":200,"height":120,"background":"#101010",
		"tree":[{"id":"t","kind":"text","text":"第一行\n第二行更","x":10,"y":10,"fontSize":20,"fill":"$ink"}]}]}`)
	page := firstPage(t, doc)
	toks := BuildLayoutTokens(doc)
	toks.Font = f
	root, err := toks.LayoutPage(page)
	if err != nil {
		t.Fatal(err)
	}
	var textBox *Box
	var walk func(b *Box)
	walk = func(b *Box) {
		if b.Kind == "text" {
			textBox = b
		}
		for _, c := range b.Children {
			walk(c)
		}
	}
	walk(root)
	if textBox == nil {
		t.Fatal("未找到文本叶")
	}
	if h := textBox.H; h != 2*20*LineHeightRatio {
		t.Fatalf("多行高 = %v, 应 2 行 × 行高", h)
	}
	adv1 := f.TextAdvance("第一行", 20)
	adv2 := f.TextAdvance("第二行更", 20)
	want := adv1
	if adv2 > adv1 {
		want = adv2
	}
	if textBox.W != want {
		t.Fatalf("多行宽 = %v, 应最宽行 %v", textBox.W, want)
	}
	// 渲染：两行都应有墨水（第二行 y 区间与第一行分离）。
	img := BuildColorTokens(doc).RenderPage(root, RenderOptions{Theme: ThemeDark, Scale: 1, Font: f})
	inkRow := func(yLo, yHi int) bool {
		for y := yLo; y < yHi; y++ {
			for x := 10; x < 120; x++ {
				if c := img.RGBAAt(x, y); c.R > 0xE0 {
					return true
				}
			}
		}
		return false
	}
	if !inkRow(12, 36) {
		t.Fatal("第一行无墨水")
	}
	if !inkRow(40, 64) {
		t.Fatal("第二行无墨水")
	}
}

// TestFixedWidthWrap：textGrowth fixed-width 按声明宽换行（axiom PenNodeView 语义）。
func TestFixedWidthWrap(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	// 中文每字 20px；盒宽 60px → 每行 3 字。
	doc := parseOrDie(t, `{"ax":"1.6","tokens":{"ink":{"$type":"color","$value":{"light":"#FFFFFF","dark":"#F5F5F0"}}},
		"pages":[{"id":"p","width":200,"height":120,"background":"#101010",
		"tree":[{"id":"t","kind":"text","text":"六字内容测试行","width":60,"fontSize":20,"textGrowth":"fixed-width","fill":"$ink"}]}]}`)
	page := firstPage(t, doc)
	toks := BuildLayoutTokens(doc)
	toks.Font = f
	root, err := toks.LayoutPage(page)
	if err != nil {
		t.Fatal(err)
	}
	var textBox *Box
	var walk func(b *Box)
	walk = func(b *Box) {
		if b.Kind == "text" {
			textBox = b
		}
		for _, c := range b.Children {
			walk(c)
		}
	}
	walk(root)
	if textBox == nil {
		t.Fatal("未找到文本叶")
	}
	if !textBox.Wrap {
		t.Fatal("fixed-width 未标记 Wrap")
	}
	// 7 字 / 每行 3 → 3 行。
	if lines := wrapText(f, "六字内容测试行", 60, 20); len(lines) != 3 {
		t.Fatalf("换行数 = %d, 应 3: %q", len(lines), lines)
	}
	wantH := 3 * 20 * LineHeightRatio
	if textBox.H < wantH-0.01 || textBox.H > wantH+0.01 {
		t.Fatalf("换行后高 = %v, 应 %v", textBox.H, wantH)
	}
}

// TestLineHeightMultiple：ax 数值 lineHeight = 字体倍数（非 px）。
func TestLineHeightMultiple(t *testing.T) {
	f, err := FontFor()
	if err != nil {
		t.Skipf("字体不可用: %v", err)
	}
	doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":200,"height":120,
		"tree":[{"id":"t","kind":"text","text":"上行\n下行","fontSize":20,"lineHeight":2}]}]}`)
	page := firstPage(t, doc)
	toks := BuildLayoutTokens(doc)
	toks.Font = f
	root, err := toks.LayoutPage(page)
	if err != nil {
		t.Fatal(err)
	}
	var textBox *Box
	var walk func(b *Box)
	walk = func(b *Box) {
		if b.Kind == "text" {
			textBox = b
		}
		for _, c := range b.Children {
			walk(c)
		}
	}
	walk(root)
	if textBox == nil {
		t.Fatal("未找到文本叶")
	}
	if h := textBox.H; h != 2*20*2 {
		t.Fatalf("lineHeight 倍数 2 → 高 = %v, 应 %v", h, 2*20*2)
	}
	if textBox.TextLineH != 2 {
		t.Fatalf("TextLineH = %v", textBox.TextLineH)
	}
}
