package agent

import (
	"strings"
	"testing"
)

// ---- prompt 管线 ----

func TestBuildSystemPromptDeterministic(t *testing.T) {
	in := PromptInput{
		Workspace: "/tmp/proj", Mode: "standard", Sandbox: "seatbelt",
		Tools: []ToolSpec{
			{Name: "bash", Description: "沙箱执行命令"},
			{Name: "read", Description: "读文件"},
			{Name: "apply_changes", Description: "批量写"},
		},
		Limits: DefaultLimits(),
	}
	a := BuildSystemPrompt(in)
	b := BuildSystemPrompt(in)
	if a != b {
		t.Fatal("prompt must be deterministic")
	}
	for _, want := range []string{"/tmp/proj", "apply_changes", "read", "bash", "逐次审批", "Artifact"} {
		if !strings.Contains(a, want) {
			t.Fatalf("prompt missing %q:\n%s", want, a)
		}
	}
	// 工具按名字排序（apply_changes < bash < read）。
	if strings.Index(a, "apply_changes：") > strings.Index(a, "read：") {
		t.Fatal("tools must be sorted by name")
	}
}

// ---- deferred tools ----

func reg() []ToolSpec {
	return []ToolSpec{
		{Name: "read"},
		{Name: "search_web", RecoveryPolicy: "idempotent", IdempotencyKey: "search_web/v1"},
		{Name: "bash"},
	}
}

func TestValidateRegistry(t *testing.T) {
	if err := ValidateRegistry(reg()); err != nil {
		t.Fatal(err)
	}
	dup := append(reg(), ToolSpec{Name: "read"})
	if err := ValidateRegistry(dup); err == nil {
		t.Fatal("dup must fail")
	}
	empty := append(reg(), ToolSpec{Name: "  "})
	if err := ValidateRegistry(empty); err == nil {
		t.Fatal("empty name must fail")
	}
	noKey := []ToolSpec{{Name: "x", RecoveryPolicy: "idempotent"}}
	if err := ValidateRegistry(noKey); err == nil {
		t.Fatal("idempotent without key must fail")
	}
	keyOnly := []ToolSpec{{Name: "x", IdempotencyKey: "k"}}
	if err := ValidateRegistry(keyOnly); err == nil {
		t.Fatal("key without idempotent must fail")
	}
}

func TestResolveActiveToolNames(t *testing.T) {
	registry := reg()
	// 初始为空 = 全量。
	all, err := ResolveActiveToolNames(registry, nil, nil)
	if err != nil || len(all) != 3 {
		t.Fatalf("all: %v %v", all, err)
	}
	// 初始限定 + 历史追加激活。
	ok := NewToolResultMessage("bash", "c1", "done")
	ok.AddedToolNames = []string{"search_web"}
	active, err := ResolveActiveToolNames(registry, []Message{ok}, []string{"read", "bash"})
	if err != nil {
		t.Fatal(err)
	}
	// 输出保持注册表顺序（对齐 axiom flatMap 顺序），非字母序。
	if len(active) != 3 || active[0] != "read" || active[1] != "search_web" || active[2] != "bash" {
		t.Fatalf("active: %v", active)
	}
	// 失败的工具结果不追加激活。
	fail := NewToolResultMessage("bash", "c2", "error: boom")
	fail.AddedToolNames = []string{"search_web"}
	active2, err := ResolveActiveToolNames(registry, []Message{fail}, []string{"read"})
	if err != nil || len(active2) != 1 {
		t.Fatalf("failed result must not activate: %v %v", active2, err)
	}
	// 未知初始名报错。
	if _, err := ResolveActiveToolNames(registry, nil, []string{"nope"}); err == nil {
		t.Fatal("unknown initial must error")
	}
	// 未注册追加名被忽略。
	ghost := NewToolResultMessage("bash", "c3", "ok")
	ghost.AddedToolNames = []string{"ghost"}
	active3, _ := ResolveActiveToolNames(registry, []Message{ghost}, []string{"read"})
	if len(active3) != 1 {
		t.Fatalf("unregistered addition ignored: %v", active3)
	}
}
