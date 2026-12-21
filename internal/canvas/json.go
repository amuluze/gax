// Package canvas 的 .ax 文档模型：**保序 JSON 值模型**（axObj/axArr + 标量）。
//
// .ax 是 JSON 设计稿（axiom axSchema/axSerialize 契约）：幂等序列化要求
// 「同样输入必得同样字节」——键序固定、2 空格缩进、尾换行。Go 的 map 会丢
// JSON 键序，encoding/json 默认 HTML 转义且数字格式与 JS 不同，所以这里
// 自带：①保序解析（decoder token walk）；②JS 兼容的 Number::toString 与
// JSON.stringify 字符串转义；③canonical 序列化。
package canvas

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// axVal 是保序 JSON 值：*axObj / axArr / string / float64 / bool / nil。
type axVal any

type kv struct {
	Key string
	Val axVal
}

type axObj struct {
	KVs []kv // 文件顺序
}

type axArr []axVal

// parseOrdered 把 JSON 字节解析成保序值模型。数字统一 float64（与
// JS JSON.parse 语义一致，"1.50" → 1.5，序列化时按 JS 规则重新格式化）。
func parseOrdered(data []byte) (axVal, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	// 确保没有尾随内容。
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("JSON 尾随内容")
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (axVal, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeFrom(dec, tok)
}

func decodeFrom(dec *json.Decoder, tok json.Token) (axVal, error) {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := &axObj{}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("JSON 对象键必须是字符串")
				}
				val, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				obj.KVs = append(obj.KVs, kv{Key: key, Val: val})
			}
			if _, err := dec.Token(); err != nil { // '}'
				return nil, err
			}
			return obj, nil
		case '[':
			arr := axArr{}
			for dec.More() {
				val, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			if _, err := dec.Token(); err != nil { // ']'
				return nil, err
			}
			return arr, nil
		default:
			return nil, fmt.Errorf("意外定界符 %v", t)
		}
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return nil, err
		}
		return f, nil
	case string:
		return t, nil
	case bool:
		return t, nil
	case nil:
		return nil, nil
	default:
		return nil, fmt.Errorf("意外 token %T", tok)
	}
}

// objGet 按键取值（不存在返回 nil, false）。
func objGet(o *axObj, key string) (axVal, bool) {
	for _, e := range o.KVs {
		if e.Key == key {
			return e.Val, true
		}
	}
	return nil, false
}
