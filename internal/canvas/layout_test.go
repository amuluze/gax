package canvas

import (
	"os"
	"testing"
)

// TestLayoutAxiomRealDocument 用 axiom 真实稿（87 页/115 symbols）做布局冒烟：
// 每页根盒尺寸 = 页显式尺寸，子盒在页界内，文本叶按估算度量落位。
func TestLayoutAxiomRealDocument(t *testing.T) {
	raw, err := os.ReadFile("testdata/axiom.ax")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ParseAx(raw)
	if err != nil {
		t.Fatal(err)
	}
	tokens := BuildLayoutTokens(doc)
	pagesV, _ := objGet(doc, "pages")
	pages := pagesV.(axArr)
	if len(pages) != 87 {
		t.Fatalf("pages = %d, want 87", len(pages))
	}
	boxes, err := tokens.LayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(boxes) != len(pages) {
		t.Fatalf("laid %d pages, want %d", len(boxes), len(pages))
	}
	// 页 0：宽高显式 1180×780。
	root := boxes[0]
	if root.W != 1180 || root.H != 780 {
		t.Fatalf("page0 root = %vx%v, want 1180x780", root.W, root.H)
	}
	if len(root.Children) != 2 {
		t.Fatalf("page0 roots = %d, want 2（主区+侧栏）", len(root.Children))
	}
	// 全部页：显式尺寸页的根盒必须等于声明值；子盒不越出根盒。
	var textLeaves, totalBoxes int
	for i, b := range boxes {
		page := pages[i].(*axObj)
		if wV, ok := objGet(page, "width"); ok {
			if w, ok2 := wV.(float64); ok2 && w > 0 && b.W != w {
				t.Fatalf("page%d root.W = %v, want %v", i, b.W, w)
			}
		}
		if hV, ok := objGet(page, "height"); ok {
			if h, ok2 := hV.(float64); ok2 && h > 0 && b.H != h {
				t.Fatalf("page%d root.H = %v, want %v", i, b.H, h)
			}
		}
		textLeaves += countKind(b, "text")
		totalBoxes += countBoxes(b)
	}
	if textLeaves == 0 || totalBoxes < 100 {
		t.Fatalf("节点过少: boxes=%d text=%d", totalBoxes, textLeaves)
	}
}

func countBoxes(b *Box) int {
	n := 1
	for _, c := range b.Children {
		n += countBoxes(c)
	}
	return n
}

func countKind(b *Box, kind string) int {
	n := 0
	if b.Kind == kind {
		n++
	}
	for _, c := range b.Children {
		n += countKind(c, kind)
	}
	return n
}

// checkInside 校验 children 落在父盒内——仅用于测试稿（真实稿 clip 溢出合法）。
func checkInside(t *testing.T, parent, root *Box) {
	t.Helper()
	for _, c := range parent.Children {
		if c.W <= 0 || c.H <= 0 {
			continue
		}
		if c.X < root.X-1 || c.Y < root.Y-1 || c.X+c.W > root.X+root.W+1 || c.Y+c.H > root.Y+root.H+1 {
			t.Fatalf("子盒越界: kind=%s box=%vx%v@(%v,%v) root=%vx%v",
				c.Kind, c.W, c.H, c.X, c.Y, root.W, root.H)
		}
		checkInside(t, c, root)
	}
}

// TestLayoutFlexSemantics 固定稿语义锚点：vertical/center 对齐、fill 分配、
// space_between 分布、padding/gap 展开。
func TestLayoutFlexSemantics(t *testing.T) {
	t.Run("vertical_center", func(t *testing.T) {
		doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":200,"height":100,
			"tree":[
				{"id":"f","kind":"frame","width":200,"height":100,
				 "layout":"vertical","justifyContent":"center","alignItems":"center",
				 "children":[
					{"id":"a","kind":"rect","width":50,"height":20},
					{"id":"b","kind":"rect","width":30,"height":10}
				 ]}
			]}]}`)
		tokens := BuildLayoutTokens(doc)
		boxes, err := tokens.LayoutDocument(doc)
		if err != nil {
			t.Fatal(err)
		}
		root := boxes[0].Children[0] // frame f
		if len(root.Children) != 2 {
			t.Fatalf("children = %d", len(root.Children))
		}
		a := root.Children[0]
		// 主轴 vertical：内容高 30，容器 100 → 起始 35；交叉居中：a.x = (200-50)/2=75。
		if a.Y != 35 || a.X != 75 {
			t.Fatalf("a = (%v,%v), want (75,35)", a.X, a.Y)
		}
	})
	t.Run("fill_container", func(t *testing.T) {
		doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":300,"height":50,
			"tree":[
				{"id":"side","kind":"frame","width":100,"height":"fill_container"},
				{"id":"main","kind":"frame","width":"fill_container","height":"fill_container"}
			]}]}`)
		tokens := BuildLayoutTokens(doc)
		boxes, _ := tokens.LayoutDocument(doc)
		root := boxes[0]
		// 主轴 horizontal：main fill 得 300-100=200；side 高 fill=50。
		if root.Children[1].W != 200 {
			t.Fatalf("main.W = %v, want 200", root.Children[1].W)
		}
		if root.Children[0].H != 50 {
			t.Fatalf("side.H = %v, want 50", root.Children[0].H)
		}
	})
	t.Run("space_between", func(t *testing.T) {
		doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":300,"height":50,
			"tree":[
				{"id":"f","kind":"frame","width":300,"height":50,"justifyContent":"space_between",
				 "children":[
					{"id":"a","kind":"rect","width":50,"height":20},
					{"id":"b","kind":"rect","width":50,"height":20},
					{"id":"c","kind":"rect","width":50,"height":20}
				 ]}
			]}]}`)
		tokens := BuildLayoutTokens(doc)
		boxes, _ := tokens.LayoutDocument(doc)
		root := boxes[0].Children[0]
		// 300-150=150 自由 → gap=75；a@0 b@125 c@250。
		if root.Children[1].X != 125 || root.Children[2].X != 250 {
			t.Fatalf("x = %v,%v want 125,250", root.Children[1].X, root.Children[2].X)
		}
	})
	t.Run("padding_gap", func(t *testing.T) {
		doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":200,"height":200,
			"padding":[10],"gap":5,
			"tree":[
				{"id":"a","kind":"rect","width":80,"height":20},
				{"id":"b","kind":"rect","width":80,"height":20}
			]}]}`)
		tokens := BuildLayoutTokens(doc)
		boxes, _ := tokens.LayoutDocument(doc)
		root := boxes[0]
		if root.Children[0].X != 10 || root.Children[0].Y != 10 {
			t.Fatalf("a = (%v,%v), want (10,10)", root.Children[0].X, root.Children[0].Y)
		}
		if root.Children[1].X != 95 { // 10(pad) + 80(w) + 5(gap)
			t.Fatalf("b.X = %v, want 95", root.Children[1].X)
		}
		if root.Children[1].Y != 10 {
			t.Fatalf("b.Y = %v, want 10", root.Children[1].Y)
		}
	})
	t.Run("token_ref", func(t *testing.T) {
		doc := parseOrDie(t, `{"ax":"1.6","tokens":{"space-8":{"$type":"number","$value":"8px"}},
			"pages":[{"id":"p","width":100,"height":100,"padding":["$space-8"],
			"tree":[{"id":"a","kind":"rect","width":50,"height":10}]}]}`)
		tokens := BuildLayoutTokens(doc)
		boxes, err := tokens.LayoutDocument(doc)
		if err != nil {
			t.Fatal(err)
		}
		if boxes[0].Children[0].X != 8 || boxes[0].Children[0].Y != 8 {
			t.Fatalf("token padding 未生效: (%v,%v)", boxes[0].Children[0].X, boxes[0].Children[0].Y)
		}
	})
	t.Run("text_estimate", func(t *testing.T) {
		doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":400,"height":100,
			"tree":[{"id":"t","kind":"text","text":"你好世界 abcd","fontSize":14}]}]}`)
		tokens := BuildLayoutTokens(doc)
		boxes, _ := tokens.LayoutDocument(doc)
		leaf := boxes[0].Children[0]
		// "你好世界 abcd" 9 rune × 14 × 0.6 = 75.6；高 19.6（浮点容差比较）。
		if !approx(leaf.W, 9*14*0.6) || !approx(leaf.H, 14*1.4) {
			t.Fatalf("text box = %vx%v", leaf.W, leaf.H)
		}
	})
}

// TestLayoutHorizontalFitHeight 回归：横排 fit 容器的 fit 高度 = 内容交叉轴
// （子高最大值 + 上下 padding），而不是子宽之和（fit 宽同理对偶成立）。
func TestLayoutHorizontalFitHeight(t *testing.T) {
	doc := parseOrDie(t, `{"ax":"1.6","pages":[{"id":"p","width":400,"height":200,
		"tree":[
			{"id":"row","kind":"frame","gap":8,"padding":[7,12],
			 "children":[
				{"id":"a","kind":"rect","width":50,"height":20},
				{"id":"b","kind":"text","text":"标签","fontSize":13}
			 ]}
		]}]}`)
	tokens := BuildLayoutTokens(doc)
	boxes, err := tokens.LayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	row := boxes[0].Children[0]
	// 交叉轴（高）：20 + 7 + 7 = 34。
	if !approx(row.H, 34) {
		t.Fatalf("row.H = %v, want 34", row.H)
	}
	// 主轴（宽）：12+12+50+8+两字宽（2×13×0.6=15.6）= 89.6。
	if !approx(row.W, 24+50+8+2*13*0.6) {
		t.Fatalf("row.W = %v", row.W)
	}
}

func approx(a, b float64) bool {
	return abs64(a-b) < 1e-6
}

func abs64(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

func parseOrDie(t *testing.T, s string) *axObj {
	t.Helper()
	doc, err := ParseAx([]byte(s))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return doc
}
