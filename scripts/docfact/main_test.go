package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/scripts/docgate"
)

const baselineManifest = `{
  "version": 1,
  "entry": "AGENTS.md",
  "entryMapHeading": "文档地图",
  "docs": [
    {"path": "AGENTS.md"},
    {"path": "DESIGN.md"},
    {"path": "docs/x.md"}
  ],
  "facts": {
    "inventory": {
      "roots": ["cmd"],
      "claims": [{"doc": "AGENTS.md", "regex": "cmd/ 下 (\\d+) 个包", "root": "cmd"}]
    },
    "tokens": {
      "doc": "DESIGN.md",
      "source": "design.json",
      "pointer": "/tokens",
      "tables": [
        {"section": "4.3", "kind": "color"},
        {"section": "4.4", "kind": "scalar", "valueColumn": 1},
        {"section": "4.5", "kind": "spacing", "valueColumn": 1},
        {"section": "4.6", "kind": "reserved"}
      ]
    },
    "commands": {"entry": "cmd/app", "scriptsDir": "scripts"},
    "evidence": {
      "roots": ["cmd", "internal", "scripts", "docs"],
      "extensions": ["go", "sh", "md"],
      "ignorePaths": [{"path": "internal/gone", "reason": "未建包示例"}],
      "ignoreNames": [{"name": "lost.go", "reason": "上游文件示例"}]
    },
    "unimplemented": [{"id": "domain", "dir": ".specs/domain", "reason": "未建"}]
  }
}`

const baselineAgents = "# a\n\ncmd/ 下 1 个包。\n"

const baselineDesign = `# d

### 4.3 色彩 token（4 项）

| token | light | dark | 用途 |
|-------|-------|------|------|
| ` + "`bg-sidebar`" + ` | ` + "`#F0EFEA`" + ` | ` + "`#1C1B19`" + ` | 壳 |
| ` + "`traffic-red`" + ` / ` + "`traffic-yellow`" + ` | ` + "`#FF5F57`" + ` / ` + "`#FEBC2E`" + ` | 同左 | 红绿灯 |

### 4.4 排版 token（1 项）

| token | 取值 |
|-------|------|
| ` + "`text-sm`" + ` | ` + "`12`" + ` |

### 4.5 间距（2 项）

| token | 取值 |
|-------|------|
| ` + "`space-1`" + ` / ` + "`space-2`" + ` | ` + "`4`" + ` / ` + "`8`" + ` |

### 4.6 预留

| token | 说明 |
|-------|------|
| ` + "`ghost`" + ` | 预留 |
`

const baselineX = `# x

## 1. 命令

` + "```bash" + `
go run ./cmd/app -prompt "hi"
./scripts/foo.sh
` + "```" + `

引用 ` + "`cmd/app/main.go`" + `、` + "`scripts/foo.sh`" + `、` + "`TestSmoke`" + `；
忽略 ` + "`internal/gone/gen.go`" + `、` + "`lost.go`" + `。
`

const baselineAx = `{
  "tokens": {
    "bg-sidebar": {"$type": "color", "$value": {"light": "#F0EFEA", "dark": "#1C1B19"}},
    "traffic-red": {"$type": "color", "$value": {"light": "#FF5F57", "dark": "#FF5F57"}},
    "traffic-yellow": {"$type": "color", "$value": {"light": "#FEBC2E", "dark": "#FEBC2E"}},
    "text-sm": {"$type": "number", "$value": "12"},
    "space-1": {"$type": "number", "$value": "4px"},
    "space-2": {"$type": "number", "$value": "8px"}
  }
}`

func baseline() map[string]string {
	return map[string]string{
		"MANIFEST.json":       baselineManifest,
		"AGENTS.md":           baselineAgents,
		"DESIGN.md":           baselineDesign,
		"docs/x.md":           baselineX,
		"design.json":         baselineAx,
		"cmd/app/main.go":     "package main\n\nimport \"flag\"\n\nfunc main() { flag.String(\"prompt\", \"\", \"p\") }\n",
		"cmd/app/app_test.go": "package main\n\nimport \"testing\"\n\nfunc TestSmoke(t *testing.T) {}\n",
		"scripts/foo.sh":      "#!/bin/sh\n",
	}
}

func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := files["scripts/foo.sh"]; ok {
		if err := os.Chmod(filepath.Join(root, "scripts/foo.sh"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runFixture(t *testing.T, files map[string]string) []docgate.Result {
	t.Helper()
	rep, err := run(fixture(t, files), "MANIFEST.json")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	return rep.Results
}

func statusOf(rs []docgate.Result, check, id string) string {
	for _, r := range rs {
		if r.Check == check && r.ID == id {
			return r.Status
		}
	}
	return ""
}

// mustFail 断言存在一条指定检查项的失败，且详情含期望文本（路径 + 期望值）。
func mustFail(t *testing.T, rs []docgate.Result, check, id, want string) {
	t.Helper()
	for _, r := range rs {
		if r.Check == check && r.ID == id && r.Status == docgate.StatusFail {
			if !strings.Contains(r.Detail, want) {
				t.Fatalf("%s/%s 失败详情 %q 不含期望文本 %q", check, id, r.Detail, want)
			}
			return
		}
	}
	t.Fatalf("缺少 %s/%s 的失败结果，详情 %q；实际结果：\n%s", check, id, want, dump(rs))
}

func dump(rs []docgate.Result) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString(r.Status + " " + r.Check + " " + r.ID + "：" + r.Detail + "\n")
	}
	return b.String()
}

func TestBaselineNoFailures(t *testing.T) {
	for _, r := range runFixture(t, baseline()) {
		if r.Status == docgate.StatusFail {
			t.Fatalf("基线夹具不应失败：%s/%s：%s", r.Check, r.ID, r.Detail)
		}
	}
}

func TestInventoryCountMismatchFails(t *testing.T) {
	files := baseline()
	files["AGENTS.md"] = "# a\n\ncmd/ 下 2 个包。\n"
	mustFail(t, runFixture(t, files), "inventory", "AGENTS.md", "声明 2 个包")
}

func TestModuleDirWithoutGoFilesFails(t *testing.T) {
	files := baseline()
	files["cmd/empty/readme.txt"] = "x"
	mustFail(t, runFixture(t, files), "inventory", "cmd/empty", "没有 .go 文件")
}

func TestColorValueMismatchFails(t *testing.T) {
	files := baseline()
	files["DESIGN.md"] = strings.Replace(files["DESIGN.md"], "#F0EFEA", "#FFFFFF", 1)
	mustFail(t, runFixture(t, files), "tokens", "bg-sidebar", "写 #FFFFFF")
}

func TestColorMultiTokenRowMismatchFails(t *testing.T) {
	files := baseline()
	files["DESIGN.md"] = strings.Replace(files["DESIGN.md"], "#FEBC2E", "#000000", 1)
	rs := runFixture(t, files)
	if s := statusOf(rs, "tokens", "traffic-yellow"); s != docgate.StatusFail {
		t.Fatalf("traffic-yellow 期望失败，实际 %q", s)
	}
	if s := statusOf(rs, "tokens", "traffic-red"); s == docgate.StatusFail {
		t.Fatalf("同行的 traffic-red 不应受牵连")
	}
}

func TestColorSameAsLeftAllowed(t *testing.T) {
	files := baseline()
	files["DESIGN.md"] = strings.Replace(files["DESIGN.md"], "`#F0EFEA` | `#1C1B19`", "`#F0EFEA` | 同左", 1)
	mustFail(t, runFixture(t, files), "tokens", "bg-sidebar", "dark 写 #F0EFEA")
}

func TestTokenMissingAndExtraFail(t *testing.T) {
	files := baseline()
	files["design.json"] = strings.Replace(files["design.json"], `"space-2": {"$type": "number", "$value": "8px"}`, `"space-3": {"$type": "number", "$value": "12px"}`, 1)
	rs := runFixture(t, files)
	mustFail(t, rs, "tokens", "names-missing", "未声明")
	mustFail(t, rs, "tokens", "names-extra", "里没有的 token")
}

func TestReservedTokenRegisteredFails(t *testing.T) {
	files := baseline()
	files["design.json"] = strings.Replace(files["design.json"], `"space-2"`, `"ghost": {"$type": "number", "$value": "1px"}, "space-2"`, 1)
	mustFail(t, runFixture(t, files), "tokens", "ghost", "已登记同名 token")
}

func TestSpacingValueMismatchFails(t *testing.T) {
	files := baseline()
	files["DESIGN.md"] = strings.Replace(files["DESIGN.md"], "`4` / `8`", "`4` / `9`", 1)
	mustFail(t, runFixture(t, files), "tokens", "space-2", "写 9px")
}

func TestCommandMissingScriptFails(t *testing.T) {
	files := baseline()
	delete(files, "scripts/foo.sh")
	mustFail(t, runFixture(t, files), "commands", "docs/x.md", "./scripts/foo.sh")
}

func TestCommandUnknownFlagFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(files["docs/x.md"], "-prompt", "-nope", 1)
	mustFail(t, runFixture(t, files), "commands", "docs/x.md", "-nope")
}

func TestEvidenceMissingPathFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(files["docs/x.md"], "`cmd/app/main.go`", "`cmd/app/gone.go`", 1)
	mustFail(t, runFixture(t, files), "evidence", "docs/x.md", "cmd/app/gone.go")
}

func TestEvidenceIgnoredNameAllowsAbsent(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(files["docs/x.md"], "`lost.go`", "`elsewhere.go`", 1)
	mustFail(t, runFixture(t, files), "evidence", "docs/x.md", "elsewhere.go")
}

func TestEvidenceMissingTestFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(files["docs/x.md"], "TestSmoke", "TestGone", 1)
	mustFail(t, runFixture(t, files), "evidence", "docs/x.md", "TestGone")
}

func TestUnimplementedDirExistsFails(t *testing.T) {
	files := baseline()
	files[".specs/domain/a.md"] = "# a\n"
	mustFail(t, runFixture(t, files), "unimplemented", "domain", ".specs/domain")
}

func TestMissingFactsSectionErrors(t *testing.T) {
	files := baseline()
	files["MANIFEST.json"] = `{"version":1,"entry":"AGENTS.md","entryMapHeading":"文档地图","docs":[{"path":"AGENTS.md"}]}`
	if _, err := run(fixture(t, files), "MANIFEST.json"); err == nil {
		t.Fatal("缺少 facts 段期望返回错误")
	}
}

func TestUnknownFactsFieldErrors(t *testing.T) {
	files := baseline()
	files["MANIFEST.json"] = strings.Replace(files["MANIFEST.json"], `"inventory": {`, `"inventory": {"bogus": 1,`, 1)
	if _, err := run(fixture(t, files), "MANIFEST.json"); err == nil {
		t.Fatal("未知字段期望返回错误")
	}
}
