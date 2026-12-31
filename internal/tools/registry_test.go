package tools_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

type noopTool struct{ closed *atomic.Int32 }

func (n noopTool) Execute(context.Context, tool.Invocation, func(tool.Progress) error) (message.Result, error) {
	return message.Result{Status: message.ResultOK}, nil
}
func (n noopTool) Close(context.Context) error {
	if n.closed != nil {
		n.closed.Add(1)
	}
	return nil
}

func TestRegistrySelectionValidationAndClose(t *testing.T) {
	var closes atomic.Int32
	regs := []tool.Registration{
		{Name: "b", Schema: "{}", Source: "test", New: func(message.SessionID) (tool.Tool, error) { return noopTool{}, nil }},
		{Name: "a", Schema: "{}", Source: "test", New: func(message.SessionID) (tool.Tool, error) { return noopTool{closed: &closes}, nil }},
	}
	if _, err := tools.New(t.Context(), append(regs, regs[0]), nil, "s", false); err == nil {
		t.Fatal("accepted duplicate registration")
	}
	if _, err := tools.New(t.Context(), regs, []string{"missing"}, "s", false); err == nil {
		t.Fatal("accepted unknown selected tool")
	}
	r, err := tools.New(t.Context(), regs, nil, "s", false)
	if err != nil {
		t.Fatal(err)
	}
	specs := r.Specs()
	if len(specs) != 2 || specs[0].Name != "a" || specs[1].Name != "b" {
		t.Fatal(specs)
	}
	if err := r.Close(t.Context()); err != nil || closes.Load() != 1 {
		t.Fatal(err, closes.Load())
	}
	disabled, err := tools.New(t.Context(), regs, []string{}, "s", false)
	if err != nil || len(disabled.Specs()) != 0 {
		t.Fatal(err, disabled)
	}
}

func TestDecodeArgumentsExactJSON(t *testing.T) {
	for _, bad := range []string{"", "null", "[]", `{"a":1} {}`, `{"a":`} {
		if _, err := tools.DecodeArguments(bad); err == nil {
			t.Fatalf("accepted invalid args %q", bad)
		}
	}
	obj, err := tools.DecodeArguments(`{"path":"a","n":9007199254740993}`)
	if err != nil || obj["path"] != "a" {
		t.Fatal(obj, err)
	}
	n := obj["n"]
	if s, ok := n.(interface{ String() string }); !ok || s.String() != "9007199254740993" {
		t.Fatalf("integer was not preserved as json.Number: %#v", n)
	}
}

func TestSensitiveDefaultDenylist(t *testing.T) {
	call := func(p string) message.Call { return message.Call{Name: "write", Arguments: `{"path":"` + p + `"}`} }
	for _, p := range []string{"/tmp/project/.env", "/tmp/project/.env.local", "/home/u/.ssh/id_rsa", "/home/u/.aws/credentials"} {
		if !tools.SensitivePaths(call(p), "/tmp/project", []tool.Resource{{Kind: "path", Key: p}}) {
			t.Fatal("allowed sensitive path", p)
		}
	}
	if tools.SensitivePaths(call("/tmp/project/main.go"), "/tmp/project", []tool.Resource{{Kind: "path", Key: "/tmp/project/main.go"}}) {
		t.Fatal("blocked benign path")
	}
	// Unknown or malformed arguments must not turn into a false negative.
	if !tools.SensitivePaths(message.Call{Name: "write", Arguments: `{"path":"../.env"}`}, "/tmp/project", nil) {
		t.Fatal("missed relative .env")
	}
}

func TestProjectDenyPathPatterns(t *testing.T) {
	patterns := []string{"private/secrets", "*.secret", "assets/**/*.pem"}
	call := func(p string) message.Call { return message.Call{Name: "read", Arguments: `{"path":"` + p + `"}`} }
	for _, p := range []string{"private/secrets/a.txt", "top.secret", "assets/a.pem", "assets/nested/a.pem"} {
		if !tools.SensitivePaths(call(p), "/workspace", nil, patterns...) {
			t.Fatal("missed project deny", p)
		}
	}
	for _, p := range []string{"private/other.txt", "nested/top.secret", "public/readme.md"} {
		if tools.SensitivePaths(call(p), "/workspace", nil, patterns...) {
			t.Fatal("over-matched project deny", p)
		}
	}
}
