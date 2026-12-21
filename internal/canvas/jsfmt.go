package canvas

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// jsNumber 按 ECMAScript Number::toString(x, 10) 渲染 float64
// （JSON.stringify 的数字输出就是它）。整数段直接展开，指数只在
// |n-1| ≥ 21 或 ≤ -7 时出现——与 Go 'g' 的切换点不同，须自渲染。
func jsNumber(f float64) string {
	if f == 0 {
		return "0" // 0 与 -0（JSON.parse 输入 0；负零返回 "0"）
	}
	neg := f < 0
	if neg {
		f = -f
	}
	// 最短有效数字：'e' 格式 -1 精度给出 d.ddddde±dd（一位整数部分）。
	mant := strconv.FormatFloat(f, 'e', -1, 64)
	eIdx := strings.IndexByte(mant, 'e')
	digitsPart := mant[:eIdx]
	exp, _ := strconv.Atoi(mant[eIdx+1:])
	digits := strings.Replace(digitsPart, ".", "", 1)
	digits = strings.TrimRight(digits, "0")
	if digits == "" {
		digits = "0"
	}
	k := len(digits) // 位数
	n := exp + 1     // 小数点位置（value = 0.digits × 10^n）

	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	switch {
	case k <= n && n <= 21:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", n-k))
	case 0 < n && n <= 21:
		b.WriteString(digits[:n])
		b.WriteByte('.')
		b.WriteString(digits[n:])
	case -6 < n && n <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -n))
		b.WriteString(digits)
	default:
		b.WriteByte(digits[0])
		if k > 1 {
			b.WriteByte('.')
			b.WriteString(digits[1:])
		}
		b.WriteByte('e')
		e := n - 1
		if e >= 0 {
			b.WriteByte('+')
		} else {
			b.WriteByte('-')
			e = -e
		}
		b.WriteString(strconv.Itoa(e))
	}
	return b.String()
}

// jsString 按 JSON.stringify 的字符串转义渲染：只转义 " \ 与 <0x20 控制
// 字符（\b\t\n\f\r 有短形式），其余 UTF-8 原样透传——不转义 < > & /
// （Go encoding/json 的 HTML 转义差异由此抹平），U+2028/2029 原样输出
// （ES2019 后 JSON.stringify 合法）。孤立代理项以 \uXXXX 转义（well-formed）。
func jsString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			b.WriteString(`\"`)
			i++
		case c == '\\':
			b.WriteString(`\\`)
			i++
		case c == '\b':
			b.WriteString(`\b`)
			i++
		case c == '\t':
			b.WriteString(`\t`)
			i++
		case c == '\n':
			b.WriteString(`\n`)
			i++
		case c == '\f':
			b.WriteString(`\f`)
			i++
		case c == '\r':
			b.WriteString(`\r`)
			i++
		case c < 0x20:
			const hex = "0123456789abcdef"
			b.WriteString(`\u00`)
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
			i++
		case c < 0x80:
			b.WriteByte(c)
			i++
		default:
			// 非ASCII：合法 UTF-8 原样透传；encoding/json 解码已把孤立代理
			// 替换为 U+FFFD，不产生需要补转义的输出。
			size := runeLenAt(s, i)
			b.WriteString(s[i : i+size])
			i += size
		}
	}
	b.WriteByte('"')
	return b.String()
}

// runeLenAt 返回 s[i:] 首个 UTF-8 字符的长度（非法字节按 1 处理）。
func runeLenAt(s string, i int) int {
	r := rune(s[i])
	if r < 0x80 || r < 0xC0 {
		return 1
	}
	_, n := utf8.DecodeRuneInString(s[i:])
	if n <= 0 {
		return 1
	}
	return n
}
