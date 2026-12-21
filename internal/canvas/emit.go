package canvas

import (
	"fmt"
	"strings"
)

// emitJSON 以 JSON.stringify(value, null, 2) 的字节形态渲染保序值模型：
// `"key": value`、空对象 `{}`、空数组 `[]`、嵌套缩进 2 空格、无 HTML 转义、
// 数字走 Number::toString。
func emitJSON(b *strings.Builder, depth int, v axVal) {
	switch t := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case float64:
		b.WriteString(jsNumber(t))
	case string:
		b.WriteString(jsString(t))
	case *axObj:
		if len(t.KVs) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, e := range t.KVs {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(strings.Repeat(" ", 2*(depth+1)))
			b.WriteString(jsString(e.Key))
			b.WriteString(": ")
			emitJSON(b, depth+1, e.Val)
		}
		b.WriteString("\n")
		b.WriteString(strings.Repeat(" ", 2*depth))
		b.WriteString("}")
	case axArr:
		if len(t) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, e := range t {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(strings.Repeat(" ", 2*(depth+1)))
			emitJSON(b, depth+1, e)
		}
		b.WriteString("\n")
		b.WriteString(strings.Repeat(" ", 2*depth))
		b.WriteString("]")
	default:
		panic(fmt.Sprintf("emitJSON: 意外类型 %T", v))
	}
}

func emitKV(b *strings.Builder, depth int, key string, v axVal) {
	b.WriteString(strings.Repeat(" ", 2*depth))
	b.WriteString(jsString(key))
	b.WriteString(": ")
	emitJSON(b, depth, v)
}
