package ui

import (
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

func TestSessionMarkdownTableAndDividerRender(t *testing.T) {
	env := newChatViewTestEnv(t, &uiScriptProvider{}, nil)
	defer env.ctrl.CloseOnUI()
	msg := "gax 是一个四层单向依赖结构：\n\n" +
		"| 层 | 包 | 生产 LOC | 允许依赖 |\n" +
		"|---|:---:|---:|---|\n" +
		"| 宿主 | `cmd/gax` | 1,873 | `sdk` |\n" +
		"| 内核 | internal/* | ~17,000 | 仅 `sdk` 端口 |\n\n" +
		"---\n\n" +
		"结尾：`internal/store` 与 `arch_gate_test.go`。"
	env.ctrl.HistSig.Set([]session.HistoryItem{
		{ID: "a1", Type: "message", OnPath: true, Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text(msg)}}},
	})
	env.tester.Pump()
	for _, want := range []string{"gax 是一个四层单向依赖结构", "层", "包", "生产 LOC", "允许依赖", "宿主", "cmd/gax", "1,873", "内核", "internal/*", "~17,000", "仅", "sdk", "端口", "结尾："} {
		if !env.tester.HasTextContaining(want) {
			t.Fatalf("markdown table text %q missing", want)
		}
	}
	for _, bad := range []string{"|---", ":---", "|---|", "---:"} {
		if env.tester.HasTextContaining(bad) {
			t.Fatalf("raw table delimiter %q rendered as text", bad)
		}
	}
	// Inline code inside table cells and paragraphs emits monospace text ops.
	foundMono := false
	for _, op := range env.tester.Scene().Ops {
		if op.Kind == kui.OpTextMono && (op.Text == "cmd/gax" || op.Text == "internal/store") {
			foundMono = true
			break
		}
	}
	if !foundMono {
		t.Fatal("inline code in table/paragraph was not rendered monospace")
	}
	// Thematic break paints a divider rect, not a literal "---" text paragraph.
	if env.tester.HasText("---") {
		t.Fatal("thematic break rendered as literal --- text")
	}
}
