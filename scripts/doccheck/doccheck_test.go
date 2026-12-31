package main

import (
	"path/filepath"
	"runtime"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// TestRepositoryDocumentation runs the full doc gate as a Go test so any
// `go test ./...` run also catches documentation drift.
func TestRepositoryDocumentation(t *testing.T) {
	c := newChecker(repoRoot(t))
	c.run()
	for _, f := range c.failures {
		t.Error(f)
	}
	if c.checks < 2000 {
		t.Fatalf("doccheck ran only %d checks; checker is likely broken", c.checks)
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"3.3 输入模型：Prompt、Steer 与停止取回": "33-输入模型promptsteer-与停止取回",
		"2.3 Runtime 会话管理入口":          "23-runtime-会话管理入口",
		"6.5 桌面用户终端（终端 rail）":         "65-桌面用户终端终端-rail",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAttachedOwner(t *testing.T) {
	c := newChecker(repoRoot(t))
	c.loadDocs()
	cases := []struct {
		path, prefix, want string
		ok                 bool
	}{
		{"README.md", "见 DESIGN.md ", "DESIGN.md", true},
		{"README.md", "见 `desktop.md` ", ".docs/design/desktop.md", true},
		{"README.md", "见 架构 v4.10 ", ".docs/architecture.md", true},
		{"README.md", "见 [设计](.docs/design/desktop.md) ", ".docs/design/desktop.md", true},
		{"DOCUMENT.md", "见 本文件 ", "DOCUMENT.md", true},
		{"README.md", "见 ", "", false},
	}
	for _, tc := range cases {
		got, ok := c.attachedOwner(tc.path, tc.prefix)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("attachedOwner(%q, %q) = (%q, %v), want (%q, %v)",
				tc.path, tc.prefix, got, ok, tc.want, tc.ok)
		}
	}
}
