package canvas

import (
	"fmt"
	"strings"
)

// ax 版本与键序契约（axiom axSchema.ts 1.6）。
const (
	AXFormatVersion    = "1.6"
	AXSupportedMajor   = 1
	identifierMaxBytes = 128
)

var axNodeKinds = map[string]bool{
	"component": true, "part": true, "frame": true, "text": true, "icon": true,
	"rect": true, "ellipse": true, "path": true, "image": true, "overlay": true,
}

// axKeyOrder 是幂等序列化的节点键序（axSerialize.ts KEY_ORDER）：
// slot/children 由 orderedNode 递归挪到末位，不在此列重复。
var axKeyOrder = []string{
	"id", "kind", "name", "part", "variant", "props", "fixture", "slot", "label", "supporting", "icon", "size",
	"count", "selected", "state", "text", "layout", "gap", "padding", "group", "width", "height", "background",
	"justifyContent", "alignItems", "clip", "theme", "fontSize", "fontWeight", "fontFamily",
	"lineHeight", "letterSpacing", "textAlign", "wrap", "fill", "stroke", "strokeWidth",
	"cornerRadius", "innerRadius", "shadow", "geometry", "viewBox", "asset", "mode", "anchor", "offset",
	"scrim", "children", "tree", "body",
}

// axPageKeys 是页字段顺序（axSchema AX_PAGE_KEYS；tree 恒在末位）。
var axPageKeys = []string{
	"id", "name", "layout", "gap", "padding", "group", "state",
	"width", "height", "background", "tree",
}

var axDocKeys = []string{"ax", "name", "tokens", "components", "symbols", "pages"}

// ParseAx 解析 .ax 字节：保序 JSON + 轻校验（版本头/顶层键/页键/节点 kind）。
// 完整九条硬规则诊断随画布视图阶段补齐（axiom axParser.ts 1432 行）。
func ParseAx(data []byte) (*axObj, error) {
	rootV, err := parseOrdered(data)
	if err != nil {
		return nil, fmt.Errorf("JSON 解析失败：%v", err)
	}
	root, ok := rootV.(*axObj)
	if !ok {
		return nil, fmt.Errorf("不是有效的 .ax 文档（顶层必须是对象）")
	}
	versionV, ok := objGet(root, "ax")
	if !ok {
		return nil, fmt.Errorf("缺少格式版本头 `ax`（例如 \"ax\": \"1.0\"）")
	}
	version, ok := versionV.(string)
	if !ok || version == "" {
		return nil, fmt.Errorf("缺少格式版本头 `ax`（例如 \"ax\": \"1.0\"）")
	}
	dot := strings.IndexByte(version, '.')
	if dot <= 0 {
		return nil, fmt.Errorf("无法解析格式版本 `%s`", version)
	}
	major, ok := atoiASCII(version[:dot])
	if !ok {
		return nil, fmt.Errorf("无法解析格式版本 `%s`", version)
	}
	if major > AXSupportedMajor {
		return nil, fmt.Errorf("设计稿格式 v%s 高于本版本支持的 %s，拒绝加载", version, AXFormatVersion)
	}
	if err := checkExactKeys(root, axDocKeys, "(root)"); err != nil {
		return nil, err
	}
	// 页键 + 节点 kind 轻校验（fail-closed 到与 axiom 同类错误）。
	pagesV, ok := objGet(root, "pages")
	if !ok {
		return nil, fmt.Errorf("缺少 pages")
	}
	pages, ok := pagesV.(axArr)
	if !ok || len(pages) == 0 {
		return nil, fmt.Errorf("`pages` 必须是非空数组")
	}
	for pi, pv := range pages {
		page, ok := pv.(*axObj)
		if !ok {
			return nil, fmt.Errorf("pages[%d] 必须是对象", pi)
		}
		if err := checkExactKeys(page, axPageKeys, fmt.Sprintf("pages[%d]", pi)); err != nil {
			return nil, err
		}
		treeV, ok := objGet(page, "tree")
		if !ok {
			return nil, fmt.Errorf("pages[%d] 缺少 tree", pi)
		}
		if _, ok := treeV.(axArr); !ok {
			return nil, fmt.Errorf("pages[%d].tree 必须是数组", pi)
		}
		treeArr, _ := treeV.(axArr)
		if err := checkNodeKinds(treeArr, fmt.Sprintf("pages[%d].tree", pi)); err != nil {
			return nil, err
		}
	}
	return root, nil
}

func checkNodeKinds(arr axArr, path string) error {
	for i, nv := range arr {
		node, ok := nv.(*axObj)
		if !ok {
			return fmt.Errorf("%s[%d] 必须是对象", path, i)
		}
		kindV, ok := objGet(node, "kind")
		if !ok {
			return fmt.Errorf("%s[%d] 缺少 kind", path, i)
		}
		kind, ok := kindV.(string)
		if !ok || !axNodeKinds[kind] {
			return fmt.Errorf("%s[%d] 未知节点类型 %v", path, i, kindV)
		}
		if childrenV, ok := objGet(node, "children"); ok {
			children, ok := childrenV.(axArr)
			if !ok {
				return fmt.Errorf("%s[%d].children 必须是数组", path, i)
			}
			if err := checkNodeKinds(children, fmt.Sprintf("%s[%d].children", path, i)); err != nil {
				return err
			}
		}
		if slotV, ok := objGet(node, "slot"); ok {
			slot, ok := slotV.(axArr)
			if !ok {
				return fmt.Errorf("%s[%d].slot 必须是数组", path, i)
			}
			if err := checkNodeKinds(slot, fmt.Sprintf("%s[%d].slot", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkExactKeys(o *axObj, allowed []string, label string) error {
	set := map[string]bool{}
	for _, k := range allowed {
		set[k] = true
	}
	for _, e := range o.KVs {
		if !set[e.Key] {
			return fmt.Errorf("%s 包含未知字段：%s", label, e.Key)
		}
	}
	return nil
}

func atoiASCII(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// SerializeAx 幂等序列化（axSerialize.ts 同构）：
// 顶层 ax/name/tokens/components/symbols(空省)/pages；token 与组件声明值走
// orderedRecord；节点走 orderedNode（slot/children 递归挪末位）；页走
// AX_PAGE_KEYS（tree 恒在末位）。2 空格缩进 + 尾换行。
func SerializeAx(doc *axObj) string {
	var b strings.Builder
	b.WriteString("{\n")
	emitKV(&b, 1, "ax", mustGet(doc, "ax"))
	if nameV, ok := objGet(doc, "name"); ok {
		emitSep(&b)
		emitKV(&b, 1, "name", nameV)
	}
	emitSep(&b)
	emitKV(&b, 1, "tokens", orderedMapValues(mustGetObj(doc, "tokens")))
	emitSep(&b)
	emitKV(&b, 1, "components", orderedMapValues(mustGetObj(doc, "components")))
	if symV, ok := objGet(doc, "symbols"); ok {
		if sym, ok := symV.(*axObj); ok && len(sym.KVs) > 0 {
			emitSep(&b)
			emitKV(&b, 1, "symbols", orderedSymbols(sym))
		}
	}
	emitSep(&b)
	emitKV(&b, 1, "pages", orderedPages(mustGetArr(doc, "pages")))
	b.WriteString("\n}\n")
	return b.String()
}

func mustGet(doc *axObj, key string) axVal {
	v, ok := objGet(doc, key)
	if !ok {
		panic("serialize: missing " + key)
	}
	return v
}

func mustGetObj(doc *axObj, key string) *axObj {
	v, _ := mustGet(doc, key).(*axObj)
	if v == nil {
		v = &axObj{}
	}
	return v
}

func mustGetArr(doc *axObj, key string) axArr {
	v, _ := mustGet(doc, key).(axArr)
	if v == nil {
		v = axArr{}
	}
	return v
}

func emitSep(b *strings.Builder) { b.WriteString(",\n") }

// orderedRecord 按 axKeyOrder 重排对象键（未列出的键保持文件顺序殿后）。
func orderedRecord(o *axObj) *axObj {
	seen := map[string]kv{}
	var rest []kv
	for _, e := range o.KVs {
		if _, dup := seen[e.Key]; dup {
			continue // 重复键以最后出现为准（JSON.parse 语义）
		}
		seen[e.Key] = e
		_ = rest
	}
	out := &axObj{}
	added := map[string]bool{}
	for _, key := range axKeyOrder {
		if e, ok := seen[key]; ok && key != "slot" && key != "children" && key != "tree" && key != "body" {
			out.KVs = append(out.KVs, kv{key, e.Val})
			added[key] = true
		}
	}
	_ = added
	// KEY_ORDER 未列出的键：文件顺序殿后，**值原样**（TS orderedRecord 只重排一层，
	// props/gradient/shadow 等嵌套对象保持文件序——.pen 实测字节依赖此行为）。
	for _, e := range o.KVs {
		if _, listed := seen[e.Key]; listed && !added[e.Key] {
			out.KVs = append(out.KVs, e)
			added[e.Key] = true
		}
	}
	return out
}

// orderedNode 对齐 axSerialize orderedNode：rest 按 KEY_ORDER，slot/children 递归殿后。
func orderedNode(o *axObj) *axObj {
	out := &axObj{}
	added := map[string]bool{}
	get := func(key string) (axVal, bool) {
		for i := len(o.KVs) - 1; i >= 0; i-- {
			if o.KVs[i].Key == key {
				return o.KVs[i].Val, true
			}
		}
		return nil, false
	}
	for _, key := range axKeyOrder {
		if key == "slot" || key == "children" {
			continue
		}
		if v, ok := get(key); ok {
			out.KVs = append(out.KVs, kv{key, v})
			added[key] = true
		}
	}
	// KEY_ORDER 未覆盖的其余键（文件顺序）。
	// 其余键：文件顺序殿后，值原样（只重排一层）。
	for _, e := range o.KVs {
		if e.Key == "slot" || e.Key == "children" || added[e.Key] || containsKey(out, e.Key) {
			continue
		}
		out.KVs = append(out.KVs, e)
		added[e.Key] = true
	}
	if v, ok := get("slot"); ok {
		if arr, ok := v.(axArr); ok {
			out.KVs = append(out.KVs, kv{"slot", orderedNodes(arr)})
		}
	}
	if v, ok := get("children"); ok {
		if arr, ok := v.(axArr); ok {
			out.KVs = append(out.KVs, kv{"children", orderedNodes(arr)})
		}
	}
	return out
}

func containsKey(o *axObj, key string) bool {
	for _, e := range o.KVs {
		if e.Key == key {
			return true
		}
	}
	return false
}

// orderedValue 递归：对象重排，数组逐项，标量原样。
func orderedValue(v axVal) axVal {
	switch t := v.(type) {
	case *axObj:
		return orderedRecord(t)
	case axArr:
		out := make(axArr, len(t))
		for i, e := range t {
			out[i] = orderedValue(e)
		}
		return out
	default:
		return v
	}
}

func orderedNodes(arr axArr) axArr {
	out := make(axArr, len(arr))
	for i, e := range arr {
		if obj, ok := e.(*axObj); ok {
			out[i] = orderedNode(obj)
		}
	}
	return out
}

// orderedMapValues 对 tokens/components：条目顺序保持文件序，值走 orderedRecord。
func orderedMapValues(o *axObj) *axObj {
	out := &axObj{KVs: make([]kv, len(o.KVs))}
	for i, e := range o.KVs {
		if obj, ok := e.Val.(*axObj); ok {
			out.KVs[i] = kv{e.Key, orderedRecord(obj)}
		} else {
			out.KVs[i] = e
		}
	}
	return out
}

// orderedSymbols 对齐 symbols 序列化：{props?, body(orderedNode)}，键序固定。
func orderedSymbols(o *axObj) *axObj {
	out := &axObj{KVs: make([]kv, len(o.KVs))}
	for i, e := range o.KVs {
		def, ok := e.Val.(*axObj)
		if !ok {
			out.KVs[i] = e
			continue
		}
		sym := &axObj{}
		if propsV, ok := objGet(def, "props"); ok {
			if props, ok := propsV.(*axObj); ok {
				sym.KVs = append(sym.KVs, kv{"props", orderedRecord(props)})
			} else {
				sym.KVs = append(sym.KVs, kv{"props", propsV})
			}
		}
		if bodyV, ok := objGet(def, "body"); ok {
			if arr, ok := bodyV.(axArr); ok {
				sym.KVs = append(sym.KVs, kv{"body", orderedNodes(arr)})
			} else {
				sym.KVs = append(sym.KVs, kv{"body", bodyV})
			}
		}
		out.KVs[i] = kv{e.Key, sym}
	}
	return out
}

// orderedPages 对齐页序列化：AX_PAGE_KEYS（除 tree）按序出现过的才写，tree 殿后。
func orderedPages(arr axArr) axArr {
	out := make(axArr, len(arr))
	for i, pv := range arr {
		page, ok := pv.(*axObj)
		if !ok {
			out[i] = pv
			continue
		}
		op := &axObj{}
		for _, key := range axPageKeys {
			if key == "tree" {
				continue
			}
			if v, ok := objGet(page, key); ok {
				op.KVs = append(op.KVs, kv{key, v})
			}
		}
		if treeV, ok := objGet(page, "tree"); ok {
			if tree, ok := treeV.(axArr); ok {
				op.KVs = append(op.KVs, kv{"tree", orderedNodes(tree)})
			} else {
				op.KVs = append(op.KVs, kv{"tree", treeV})
			}
		}
		out[i] = op
	}
	return out
}
