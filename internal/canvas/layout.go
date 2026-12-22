package canvas

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 视图盒与布局引擎：ax 节点树 → 绝对坐标盒（gax 自建 flex 语义，
// 对齐 axSchema 的 layout/justify/align/padding/gap/尺寸词表）。
//
// 尺寸语义：数值=px；"$token" 引用经 token 表展开（number 档，"NNpx"）；
// fill_container 分主轴剩余空间；fit_content 由内容决定；文本叶按字体度量
// 估算（fontDefault=14px，字符宽 0.6em，行高 1.4em——布局确定性优先，
// 字形级精度属渲染器）。

// Box 是布局后的绝对坐标盒。
type Box struct {
	X, Y, W, H float64
	Node       *axObj
	Kind       string
	Children   []*Box
	TextSize   float64 // text 叶的解析后字号（px；渲染基线/字形用）
	TextLineH  float64 // 行高倍率（ax lineHeight 字体倍数；缺省 LineHeightRatio）
	Wrap       bool    // textGrowth fixed-width*：按盒宽自动换行
}

// LayoutTokens 是布局期需要的 token 子集（number 档 px 值 + 文本字号引用）。
type LayoutTokens struct {
	px       map[string]float64
	Font     *CanvasFont        // 非空时文本测量按真实 advance（与导出字形同源）
	textSize map[*axObj]float64 // text 叶 → 解析后字号
	textLine map[*axObj]float64 // text 叶 → 行高倍率
}

// DefaultFontSize / DefaultLineHeight / CharWidthRatio 是文本叶的估算常量。
const (
	DefaultFontSize = 14.0
	DefaultIconSize = 16.0
	LineHeightRatio = 1.4
	CharWidthRatio  = 0.6
)

// BuildLayoutTokens 从文档 tokens 提取布局可解析的 px 值
// （number 档 "$type":"number"，"$value":"NNpx" 或数值）。
func BuildLayoutTokens(doc *axObj) *LayoutTokens {
	t := &LayoutTokens{px: map[string]float64{}, textSize: map[*axObj]float64{}, textLine: map[*axObj]float64{}}
	toksV, ok := objGet(doc, "tokens")
	if !ok {
		return t
	}
	toks, ok := toksV.(*axObj)
	if !ok {
		return t
	}
	for _, e := range toks.KVs {
		decl, ok := e.Val.(*axObj)
		if !ok {
			continue
		}
		typV, _ := objGet(decl, "$type")
		if typ, _ := typV.(string); typ != "number" {
			continue
		}
		valV, _ := objGet(decl, "$value")
		if px, ok := parsePx(valV); ok {
			t.px[e.Key] = px
		}
	}
	return t
}

// Resolve 返回 token 的 px 值（未命中 false）。
func (t *LayoutTokens) Resolve(name string) (float64, bool) {
	v, ok := t.px[name]
	return v, ok
}

// parsePx 解析 "NNpx" 字面量或数值。
func parsePx(v axVal) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case string:
		s := strings.TrimSpace(t)
		if strings.HasSuffix(s, "px") {
			if f, err := strconv.ParseFloat(strings.TrimSuffix(s, "px"), 64); err == nil {
				return f, true
			}
		}
	}
	return 0, false
}

// resolveSize 把尺寸值解析成 px（token 引用 / 数值 / 数值字符串）。
func (t *LayoutTokens) resolveSize(v axVal) (float64, bool) {
	switch tv := v.(type) {
	case float64:
		return tv, true
	case string:
		s := strings.TrimSpace(tv)
		if strings.HasPrefix(s, "$") {
			if px, ok := t.Resolve(strings.TrimPrefix(s, "$")); ok {
				return px, true
			}
			return 0, false
		}
		return parsePx(s)
	}
	return 0, false
}

type sizeMode int

const (
	sizeFixed sizeMode = iota
	sizeFill
	sizeFit
)

func sizeModeOf(v axVal, has bool) sizeMode {
	if !has || v == nil {
		return sizeFit
	}
	if s, ok := v.(string); ok {
		switch strings.TrimSpace(s) {
		case "fill_container":
			return sizeFill
		case "fit_content":
			return sizeFit
		}
	}
	return sizeFixed
}

// expandPadding 把 1/2/4 项 padding 展开为 top/right/bottom/left。
func (t *LayoutTokens) expandPadding(v axVal) (top, right, bottom, left float64, ok bool) {
	arr, isArr := v.(axArr)
	if !isArr {
		return 0, 0, 0, 0, false
	}
	switch len(arr) {
	case 1:
		p, ok2 := t.resolveSize(arr[0])
		return p, p, p, p, ok2
	case 2:
		v1, ok1 := t.resolveSize(arr[0])
		v2, ok2 := t.resolveSize(arr[1])
		return v1, v2, v1, v2, ok1 && ok2
	case 4:
		var vals [4]float64
		for i := range 4 {
			p, ok2 := t.resolveSize(arr[i])
			if !ok2 {
				return 0, 0, 0, 0, false
			}
			vals[i] = p
		}
		return vals[0], vals[1], vals[2], vals[3], true
	}
	return 0, 0, 0, 0, false
}

func asStringVal(v axVal) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asFloatVal(v axVal) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

// LayoutPage 对单页布局：返回根盒（page 容器）与错误。
// pageW/pageH 为页显式尺寸（缺省 fit 内容）。
func (t *LayoutTokens) LayoutPage(page *axObj) (*Box, error) {
	pageW, pageH := 0.0, 0.0
	if v, ok := objGet(page, "width"); ok {
		pageW, _ = t.resolveSize(v)
	}
	if v, ok := objGet(page, "height"); ok {
		pageH, _ = t.resolveSize(v)
	}
	treeV, ok := objGet(page, "tree")
	if !ok {
		return nil, fmt.Errorf("页缺 tree")
	}
	tree, ok := treeV.(axArr)
	if !ok {
		return nil, fmt.Errorf("页 tree 必须是数组")
	}
	container := &Box{Node: page, Kind: "page"}
	if pageW > 0 {
		container.W = pageW
	}
	if pageH > 0 {
		container.H = pageH
	}
	if err := t.layoutChildren(container, tree, t.pageLayoutOpts(page)); err != nil {
		return nil, err
	}
	return container, nil
}

// pageLayoutOpts 提取页容器布局参数。
func (t *LayoutTokens) pageLayoutOpts(page *axObj) layoutOpts {
	opts := layoutOpts{}
	if v, ok := objGet(page, "layout"); ok {
		s, _ := asStringVal(v)
		opts.vertical = s == "vertical"
	}
	if v, ok := objGet(page, "gap"); ok {
		opts.gap = t.nodeSpacing(v)
	}
	if v, ok := objGet(page, "padding"); ok {
		opts.padTop, opts.padRight, opts.padBottom, opts.padLeft, _ = t.expandPadding(v)
	}
	if v, ok := objGet(page, "justifyContent"); ok {
		opts.justify, _ = asStringVal(v)
	}
	if v, ok := objGet(page, "alignItems"); ok {
		opts.align, _ = asStringVal(v)
	}
	return opts
}

type layoutOpts struct {
	vertical                             bool
	gap                                  float64
	padTop, padRight, padBottom, padLeft float64
	justify, align                       string
	crossW, crossH                       float64 // 容器内容区尺寸（若容器定宽/高）
	mainFixed                            bool    // 容器主轴定长
}

// Layout 返回文档全部页的布局。
func (t *LayoutTokens) LayoutDocument(doc *axObj) ([]*Box, error) {
	pagesV, ok := objGet(doc, "pages")
	if !ok {
		return nil, fmt.Errorf("缺 pages")
	}
	pages, ok := pagesV.(axArr)
	if !ok {
		return nil, fmt.Errorf("pages 必须是数组")
	}
	out := make([]*Box, 0, len(pages))
	for i, pv := range pages {
		page, ok := pv.(*axObj)
		if !ok {
			return nil, fmt.Errorf("pages[%d] 非对象", i)
		}
		b, err := t.LayoutPage(page)
		if err != nil {
			return nil, fmt.Errorf("pages[%d]: %w", i, err)
		}
		out = append(out, b)
	}
	return out, nil
}

// nodeSpacing 解析 gap/padding 一类的间距值。
func (t *LayoutTokens) nodeSpacing(v axVal) float64 {
	if px, ok := t.resolveSize(v); ok {
		return px
	}
	return 0
}

// layoutChildren 在 container 内布局 children 数组（决定 container 自身
// fit 尺寸，随后放置子盒）。
func (t *LayoutTokens) layoutChildren(container *Box, children axArr, opts layoutOpts) error {
	mainIsX := !opts.vertical
	padMain1, padMain2 := opts.padTop, opts.padBottom
	padCross1, padCross2 := opts.padLeft, opts.padRight
	if mainIsX {
		padMain1, padMain2 = opts.padLeft, opts.padRight
		padCross1, padCross2 = opts.padTop, opts.padBottom
	}
	contentMainFixed := false
	if mainIsX {
		contentMainFixed = container.W > 0
	} else {
		contentMainFixed = container.H > 0
	}
	contentMain := 0.0
	if contentMainFixed {
		if mainIsX {
			contentMain = container.W - opts.padLeft - opts.padRight
		} else {
			contentMain = container.H - opts.padTop - opts.padBottom
		}
		if contentMain < 0 {
			contentMain = 0
		}
	}
	contentCross := opts.crossW
	if mainIsX {
		if container.H > 0 {
			contentCross = container.H - opts.padTop - opts.padBottom
		}
	} else {
		if container.W > 0 {
			contentCross = container.W - opts.padLeft - opts.padRight
		}
	}

	// 第一遍：量出每个孩子的固定/拟合尺寸。
	boxes := make([]*Box, 0, len(children))
	mainSizes := make([]float64, 0, len(children))
	crossSizes := make([]float64, 0, len(children))
	fitMain := 0.0
	fillIdx := []int{}
	crossFillIdx := []int{}
	gap := opts.gap
	for _, cv := range children {
		node, ok := cv.(*axObj)
		if !ok {
			continue
		}
		child := &Box{Node: node, Kind: nodeKind(node)}
		wMode := sizeModeOf(mustOpt(node, "width"))
		hMode := sizeModeOf(mustOpt(node, "height"))
		wPx, hasW := t.resolveSizeOpt(node, "width")
		hPx, hasH := t.resolveSizeOpt(node, "height")
		if hasW && wMode == sizeFixed {
			child.W = wPx
		}
		if hasH && hMode == sizeFixed {
			child.H = hPx
		}
		if child.Kind == "text" && (wMode == sizeFit || (wMode == sizeFixed && !hasW)) {
			tw, th := t.measureText(node)
			if wMode == sizeFit || !hasW {
				child.W = tw
			}
			if hMode == sizeFit || !hasH {
				child.H = th
			}
		}
		if child.Kind == "text" {
			// 字号在 measureText 里解析（token 展开后）；显式尺寸路径也要补上。
			if t.textSize[node] > 0 {
				child.TextSize = t.textSize[node]
			} else {
				fontSize := DefaultFontSize
				if v, ok := objGet(node, "fontSize"); ok {
					if px, ok2 := t.resolveSize(v); ok2 {
						fontSize = px
					}
				}
				child.TextSize = fontSize
				t.textSize[node] = fontSize
			}
			child.TextLineH = t.textLine[node]
			if child.TextLineH <= 0 {
				child.TextLineH = textLineRatio(node)
			}
			// textGrowth fixed-width*：按声明宽度换行（axiom PenNodeView 语义）。
			if g, ok := objGet(node, "textGrowth"); ok {
				if s, ok2 := g.(string); ok2 && (s == "fixed-width" || s == "fixed-width-height") {
					if child.W > 0 && (wMode == sizeFixed || child.W == wPx) {
						child.Wrap = true
						wrapped := wrapText(t.Font, textOf(node), child.W, child.TextSize)
						if hMode == sizeFit || !hasH || child.H < float64(len(wrapped))*child.TextSize*child.TextLineH {
							child.H = float64(len(wrapped)) * child.TextSize * child.TextLineH
						}
					}
				}
			}
		}
		if child.Kind == "icon" && !hasH && child.W > 0 {
			child.H = child.W
		}
		if child.Kind == "icon" && !hasW && child.H > 0 {
			child.W = child.H
		}
		if child.Kind == "icon" && child.W == 0 && child.H == 0 {
			child.W, child.H = DefaultIconSize, DefaultIconSize
		}
		if err := t.measureIntrinsic(child, wMode, hMode); err != nil {
			return err
		}
		main := child.W
		cross := child.H
		if !mainIsX {
			main, cross = child.H, child.W
		}
		mode := wMode
		if !mainIsX {
			mode = hMode
		}
		if mode == sizeFill {
			fillIdx = append(fillIdx, len(boxes))
			main = 0
		} else {
			fitMain += main
		}
		if len(boxes) > 0 {
			fitMain += gap
		}
		boxes = append(boxes, child)
		mainSizes = append(mainSizes, main)
		crossSizes = append(crossSizes, cross)
		crossMode := hMode
		if !mainIsX {
			crossMode = wMode
		}
		if crossMode == sizeFill {
			crossFillIdx = append(crossFillIdx, len(boxes)-1)
			crossSizes[len(boxes)-1] = 0
			if mainIsX {
				child.H = 0
			} else {
				child.W = 0
			}
		}
	}

	// 主轴定长 + fill 子 → 分配剩余空间。
	free := contentMain - fitMain
	if contentMainFixed && len(fillIdx) > 0 && free > 0 {
		share := free / float64(len(fillIdx))
		for _, i := range fillIdx {
			mainSizes[i] = share
			if mainIsX {
				boxes[i].W = share
			} else {
				boxes[i].H = share
			}
		}
	}
	// 交叉轴 fill → 吃满内容区。
	if contentCross > 0 {
		for _, i := range crossFillIdx {
			crossSizes[i] = contentCross
			if mainIsX {
				boxes[i].H = contentCross
			} else {
				boxes[i].W = contentCross
			}
		}
	}

	totalMain := fitMain
	if contentMainFixed && len(fillIdx) > 0 {
		totalMain = contentMain
	}
	totalCross := 0.0
	for _, c := range crossSizes {
		if c > totalCross {
			totalCross = c
		}
	}

	// 容器 fit 尺寸回填。
	if mainIsX {
		if container.W == 0 {
			container.W = totalMain + padMain1 + padMain2
		}
		if container.H == 0 {
			container.H = totalCross + padCross1 + padCross2
		}
	} else {
		if container.H == 0 {
			container.H = totalMain + padMain1 + padMain2
		}
		if container.W == 0 {
			container.W = totalCross + padCross1 + padCross2
		}
	}
	if contentCross == 0 && totalCross > 0 {
		contentCross = totalCross
	}

	// 主轴分布：justify start/center/end/space_between/space_around。
	cursor := padMain1
	freeMain := (containerMain(container, mainIsX)) - padMain1 - padMain2 - totalMain
	switch opts.justify {
	case "center":
		cursor += freeMain / 2
	case "end":
		cursor += freeMain
	case "space_between":
		if len(boxes) > 1 {
			gap = freeMain / float64(len(boxes)-1)
			cursor = padMain1
		}
	case "space_around":
		if len(boxes) > 0 {
			space := freeMain / float64(len(boxes))
			cursor = padMain1 + space/2
			gap = space
		}
	}
	for i, child := range boxes {
		if i > 0 {
			cursor += gap
		}
		mainPos := cursor
		cursor += mainSizes[i]
		crossPos := padCross1
		// 交叉轴对齐。
		switch opts.align {
		case "center":
			crossPos += (contentCross - crossSizes[i]) / 2
		case "end":
			crossPos += contentCross - crossSizes[i]
		}
		if mainIsX {
			child.X = container.X + mainPos
			child.Y = container.Y + crossPos
		} else {
			child.X = container.X + crossPos
			child.Y = container.Y + mainPos
		}
		// 递归布局子树（frame 容器）。
		if err := t.layoutSubtree(child); err != nil {
			return err
		}
	}
	container.Children = boxes
	return nil
}

func containerMain(b *Box, mainIsX bool) float64 {
	if mainIsX {
		return b.W
	}
	return b.H
}

// layoutSubtree 对容器型孩子继续向下布局。
func (t *LayoutTokens) layoutSubtree(box *Box) error {
	if box.Node == nil {
		return nil
	}
	kind := nodeKind(box.Node)
	if kind != "frame" && kind != "page" && kind != "component" && kind != "part" && kind != "overlay" {
		return nil
	}
	childrenV, ok := objGet(box.Node, "children")
	if !ok {
		return nil
	}
	children, ok := childrenV.(axArr)
	if !ok {
		return nil
	}
	opts := layoutOpts{}
	if v, ok := objGet(box.Node, "layout"); ok {
		s, _ := asStringVal(v)
		opts.vertical = s == "vertical"
	}
	if v, ok := objGet(box.Node, "gap"); ok {
		opts.gap = t.nodeSpacing(v)
	}
	if v, ok := objGet(box.Node, "padding"); ok {
		opts.padTop, opts.padRight, opts.padBottom, opts.padLeft, _ = t.expandPadding(v)
	}
	if v, ok := objGet(box.Node, "justifyContent"); ok {
		opts.justify, _ = asStringVal(v)
	}
	if v, ok := objGet(box.Node, "alignItems"); ok {
		opts.align, _ = asStringVal(v)
	}
	return t.layoutChildren(box, children, opts)
}

// measureIntrinsic 对 fit 尺寸的容器型节点做内容测量（递归求和）。
func (t *LayoutTokens) measureIntrinsic(box *Box, wMode, hMode sizeMode) error {
	if box.Node == nil {
		return nil
	}
	kind := nodeKind(box.Node)
	if kind != "frame" && kind != "component" && kind != "part" && kind != "overlay" {
		return nil
	}
	childrenV, ok := objGet(box.Node, "children")
	if !ok {
		return nil
	}
	children, ok := childrenV.(axArr)
	if !ok {
		return nil
	}
	vertical := false
	if v, ok := objGet(box.Node, "layout"); ok {
		s, _ := asStringVal(v)
		vertical = s == "vertical"
	}
	gap := 0.0
	if v, ok := objGet(box.Node, "gap"); ok {
		gap = t.nodeSpacing(v)
	}
	padT, padR, padB, padL, _ := t.expandPaddingOpt(box.Node)
	main, cross := 0.0, 0.0
	if !vertical {
		main, cross = padL+padR, 0
	} else {
		main, cross = padT+padB, 0
	}
	first := true
	for _, cv := range children {
		node, ok := cv.(*axObj)
		if !ok {
			continue
		}
		cw, ch := 0.0, 0.0
		cw, hasW := t.resolveSizeOpt(node, "width")
		ch, hasH := t.resolveSizeOpt(node, "height")
		wModeC := sizeModeOf(mustOpt(node, "width"))
		hModeC := sizeModeOf(mustOpt(node, "height"))
		if nodeKind(node) == "text" {
			tw, th := t.measureText(node)
			if !hasW || wModeC == sizeFit {
				cw = tw
			}
			if !hasH || hModeC == sizeFit {
				ch = th
			}
			// 定宽换行（textGrowth fixed-width*）：内在高度 = 行数 × 行高，
			// 与 layoutChildren 首遍语义一致；否则嵌套容器按单行计高，
			// 换行描述会与兄弟节点重叠。
			if g, ok := objGet(node, "textGrowth"); ok {
				if s, ok2 := g.(string); ok2 && (s == "fixed-width" || s == "fixed-width-height") {
					if cw > 0 && wModeC == sizeFixed {
						size := t.TextSizeOf(node)
						wrapped := wrapText(t.Font, textOf(node), cw, size)
						ch = float64(len(wrapped)) * size * textLineRatio(node)
					}
				}
			}
		}
		if nodeKind(node) == "icon" && !hasW && !hasH {
			cw, ch = DefaultIconSize, DefaultIconSize
		}
		// 容器孩子：递归求内在尺寸（fit 维度回填到子盒），否则包裹
		// 内容的行/列在上层按 0×0 计，兄弟节点会互相重叠。
		switch nodeKind(node) {
		case "frame", "overlay", "part", "component":
			if !hasW || !hasH {
				sub := &Box{Node: node, Kind: nodeKind(node)}
				_ = t.measureIntrinsic(sub, wModeC, hModeC)
				if !hasW {
					cw = sub.W
				}
				if !hasH {
					ch = sub.H
				}
			}
		}
		if !vertical {
			if !first {
				main += gap
			}
			main += cw
			if ch > cross {
				cross = ch
			}
		} else {
			if !first {
				main += gap
			}
			main += ch
			if cw > cross {
				cross = cw
			}
		}
		first = false
	}
	if !vertical {
		cross += padT + padB
	} else {
		cross += padL + padR
	}
	// fit 回填：main 沿主轴、cross 沿交叉轴——横排容器 main 是宽、cross 是高；
	// 竖排反之。（此前横排分支把宽高写反，水平 fit 容器的高度被算成子宽之和。）
	if wMode == sizeFit && box.W == 0 {
		if !vertical {
			box.W = main
		} else {
			box.W = cross
		}
	}
	if hMode == sizeFit && box.H == 0 {
		if !vertical {
			box.H = cross
		} else {
			box.H = main
		}
	}
	return nil
}

func (t *LayoutTokens) expandPaddingOpt(node *axObj) (top, right, bottom, left float64, ok bool) {
	v, has := objGet(node, "padding")
	if !has {
		return 0, 0, 0, 0, false
	}
	return t.expandPadding(v)
}

func (t *LayoutTokens) resolveSizeOpt(node *axObj, key string) (float64, bool) {
	v, has := objGet(node, key)
	if !has {
		return 0, false
	}
	if s, isStr := asStringVal(v); isStr {
		if s == "fill_container" || s == "fit_content" {
			return 0, false
		}
	}
	return t.resolveSize(v)
}

func mustOpt(node *axObj, key string) (axVal, bool) {
	return objGet(node, key)
}

// measureText 测量文本叶：有 Font 时按真实 advance（与导出字形同源），
// 否则 0.6em 估算；高 = fontSize × 1.4。
// fontSize：显式数值 / token 引用展开 / 默认 14。
func (t *LayoutTokens) measureText(node *axObj) (float64, float64) {
	fontSize := DefaultFontSize
	if v, ok := objGet(node, "fontSize"); ok {
		if px, ok2 := t.resolveSize(v); ok2 {
			fontSize = px
		}
	}
	var text string
	if v, ok := objGet(node, "text"); ok {
		if s, ok2 := asStringVal(v); ok2 {
			text = s
		}
	}
	ratio := textLineRatio(node)
	lines := strings.Split(text, "\n")
	var w float64
	if t.Font != nil {
		// 多行：宽 = 最宽行 advance；高 = 行数 × 行高。
		for _, ln := range lines {
			if lw := t.Font.TextAdvance(ln, fontSize); lw > w {
				w = lw
			}
		}
	} else {
		w = math.Max(float64(len([]rune(text)))*fontSize*CharWidthRatio, fontSize) // 空文本给一个字宽
	}
	h := float64(len(lines)) * fontSize * ratio
	t.textSize[node] = fontSize
	t.textLine[node] = ratio
	return w, h
}

// textLineRatio 读 lineHeight（ax 语义：数值 = 字体倍数；缺省 1.4）。
func textLineRatio(node *axObj) float64 {
	if v, ok := objGet(node, "lineHeight"); ok {
		if f, ok2 := v.(float64); ok2 && f > 0 {
			return f
		}
	}
	return LineHeightRatio
}

// wrapText 贪心换行：空格与 CJK 字符都是断点；超长单词按字符硬切。
// 与 axiom PenNodeView 的 fixed-width（pre-wrap）语义对齐。
func wrapText(f *CanvasFont, s string, maxWidth, size float64) []string {
	if maxWidth <= 0 || f == nil {
		return strings.Split(s, "\n")
	}
	var out []string
	for _, raw := range strings.Split(s, "\n") {
		if f.TextAdvance(raw, size) <= maxWidth {
			out = append(out, raw)
			continue
		}
		var line strings.Builder
		lineW := 0.0
		flush := func() {
			out = append(out, line.String())
			line.Reset()
			lineW = 0
		}
		for _, tok := range tokenizeWrap(raw) {
			tw := f.TextAdvance(tok, size)
			if lineW > 0 && lineW+tw > maxWidth {
				flush()
			}
			// 单 token 超行宽（长 URL）：按字符硬切。
			for tw > maxWidth {
				var cut strings.Builder
				cutW := 0.0
				for _, r := range tok {
					rw := f.RuneAdvance(r, size)
					if cutW+rw > maxWidth {
						break
					}
					cut.WriteRune(r)
					cutW += rw
				}
				if cut.Len() == 0 {
					break
				}
				if line.Len() > 0 {
					flush()
				}
				out = append(out, cut.String())
				tok = strings.TrimPrefix(tok, cut.String())
				tw = f.TextAdvance(tok, size)
			}
			line.WriteString(tok)
			lineW += tw
		}
		if line.Len() > 0 || len(out) == 0 {
			out = append(out, line.String())
		}
	}
	return out
}

// tokenizeWrap 切断点：连续非空格为一个 token（拉丁词），CJK 每字一个。
func tokenizeWrap(s string) []string {
	var toks []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == ' ':
			flush()
			toks = append(toks, " ")
		case isWideRune(r):
			flush()
			toks = append(toks, string(r))
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return toks
}

// TextSizeOf 返回布局期解析的文本叶字号（未文本叶/未布局给 0）。
func (t *LayoutTokens) TextSizeOf(node *axObj) float64 { return t.textSize[node] }

// textOf 读 text 叶的文本值。
func textOf(node *axObj) string {
	if v, ok := objGet(node, "text"); ok {
		if s, ok2 := v.(string); ok2 {
			return s
		}
	}
	return ""
}

func nodeKind(node *axObj) string {
	if v, ok := objGet(node, "kind"); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
