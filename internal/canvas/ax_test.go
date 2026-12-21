package canvas

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestAxRoundTripByteParity 对拍 axiom 的幂等序列化契约：
// canonical 文档（axiom 保存路径写盘的 .pen/*.ax）parse → serialize 输出
// 与原文件逐字节一致（KEY_ORDER + 2 空格 + 尾换行）。
func TestAxRoundTripByteParity(t *testing.T) {
	// parity 语料仅含 axiom.ax：现版写盘器（AX_PAGE_KEYS 页键序）的产物。
	// axiom-website.ax 是更早写盘器存的（页键序 group 在 layout 前），
	// 归一化输出必然改键序——归入稳定性语料。
	for _, name := range []string{"axiom.ax"} {
		name := name
		t.Run(name, func(t *testing.T) {
			original, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			doc, err := ParseAx(original)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			out := SerializeAx(doc)
			if out != string(original) {
				t.Fatalf("round-trip 字节不一致（out %d B vs original %d B）", len(out), len(original))
			}
			// 幂等：serialize(parse(serialize(parse(x)))) 稳定。
			doc2, err := ParseAx([]byte(out))
			if err != nil {
				t.Fatalf("re-parse: %v", err)
			}
			if again := SerializeAx(doc2); again != out {
				t.Fatalf("二次序列化漂移（%d B vs %d B）", len(again), len(out))
			}
		})
	}
}

// TestPatternsParseAndStabilize 断言非现版 canonical 存储形态（手写模式夹具、
// 旧写盘器的 website 稿）parse→serialize 幂等稳定，且二次输出是 canonical 形态。
func TestPatternsParseAndStabilize(t *testing.T) {
	corpus := append([]string{}, "testdata/axiom-website.ax")
	patterns, err := filepath.Glob("testdata/patterns/*.ax")
	if err != nil || len(patterns) == 0 {
		t.Fatalf("模式夹具缺失: %v", err)
	}
	corpus = append(corpus, patterns...)
	for _, name := range corpus {
		name := name
		t.Run(filepath.Base(name), func(t *testing.T) {
			original, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := ParseAx(original)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			out := SerializeAx(doc)
			doc2, err := ParseAx([]byte(out))
			if err != nil {
				t.Fatalf("re-parse: %v", err)
			}
			if again := SerializeAx(doc2); again != out {
				t.Fatalf("二次序列化漂移（%d B vs %d B）", len(again), len(out))
			}
			if !strings.Contains(out, ": ") || strings.Contains(out, "{ \"") {
				t.Fatalf("输出非 canonical 形态")
			}
			_ = original
		})
	}
}

// TestJsNumber 是 Number::toString 的语义锚点（与 node 侧互查值）。
func TestJsNumber(t *testing.T) {
	cases := map[float64]string{
		0: "0", 1: "1", -1: "-1", 2.5: "2.5", -0.5: "-0.5",
		100: "100", 1e21: "1e+21", 1e20: "100000000000000000000",
		0.000001: "0.000001", 0.0000001: "1e-7",
		123.456: "123.456", 1.5e-8: "1.5e-8", 6.02e23: "6.02e+23",
	}
	for in, want := range cases {
		if got := jsNumber(in); got != want {
			t.Fatalf("jsNumber(%v) = %q, want %q", in, got, want)
		}
	}
}

// TestJsString 转义语义锚点：控制字符短形式、不转义 ASCII 可见/非 ASCII、引号反斜杠。
func TestJsString(t *testing.T) {
	cases := map[string]string{
		"a\"b":            `"a\"b"`,
		"a\\b":            `"a\\b"`,
		"tab\there":       `"tab\there"`,
		"nl\nhere":        `"nl\nhere"`,
		"\x01":            `"\u0001"`,
		"中文<>&/":          `"中文<>&/"`,
		"emoji\U0001F600": "\"emoji\U0001F600\"",
	}
	for in, want := range cases {
		if got := jsString(in); got != want {
			t.Fatalf("jsString(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestParseAxRejects 有害输入 fail-closed。
func TestParseAxRejects(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"顶层非对象", `[]`, "顶层必须是对象"},
		{"缺版本头", `{"pages":[]}`, "缺少格式版本头"},
		{"版本过高", `{"ax":"2.0","pages":[{"id":"p","tree":[]}]}`, "高于本版本支持"},
		{"空 pages", `{"ax":"1.6","pages":[]}`, "非空数组"},
		{"页未知字段", `{"ax":"1.6","pages":[{"id":"p","zzz":1,"tree":[]}]}`, "未知字段"},
		{"未知 kind", `{"ax":"1.6","pages":[{"id":"p","tree":[{"id":"a","kind":"woot"}]}]}`, "未知节点类型"},
	}
	for _, c := range cases {
		_, err := ParseAx([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: err = %v, want 含 %q", c.name, err, c.want)
		}
	}
}
