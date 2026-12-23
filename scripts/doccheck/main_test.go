package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const baselineManifest = `{
  "version": 1,
  "entry": "AGENTS.md",
  "entryMapHeading": "文档地图",
  "entryCopies": [],
  "knownCopyNames": ["CLAUDE.md"],
  "moduleRoots": ["cmd"],
  "scanDirs": ["docs"],
  "skillRoots": [".omp/skills"],
  "docs": [
    {"path": "AGENTS.md", "requiredHeadings": ["摘要", "文档地图"]},
    {"path": "docs/x.md", "requiredHeadings": ["1. 概述"]}
  ],
  "counts": [
    {"id": "pages", "source": {"json": "design.ax", "pointer": "/pages", "count": "array"},
     "claims": [{"doc": "docs/x.md", "regex": "（(\\d+) 页）"}]}
  ],
  "idSets": [
    {"id": "page-ids", "doc": "docs/x.md", "regex": "` + "`(pg-[a-z-]+)`" + `",
     "source": {"json": "design.ax", "pointer": "/pages", "field": "id"}}
  ]
}`

const baselineEntry = `# demo

## 摘要

demo 项目，唯一模块是 ` + "`cmd/app`" + `。

## 文档地图

| 文档 | 说明 |
|------|------|
| [AGENTS.md](AGENTS.md) | 协作入口 |
| [docs/x.md](docs/x.md) | 实现文档 |

## 1. 约束

一条约束。
`

const baselineDoc = `# x

## 1. 概述

稿（2 页）：` + "`pg-a`" + `、` + "`pg-b`" + `。

链接到 [AGENTS.md](../AGENTS.md)。
`

func baseline() map[string]string {
	return map[string]string{
		"MANIFEST.json":   baselineManifest,
		"AGENTS.md":       baselineEntry,
		"docs/x.md":       baselineDoc,
		"design.ax":       `{"pages":[{"id":"pg-a"},{"id":"pg-b"}]}`,
		"cmd/app/main.go": "package main\n",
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
	return root
}

func runFixture(t *testing.T, files map[string]string) []result {
	t.Helper()
	rep, err := run(fixture(t, files), "MANIFEST.json")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	return rep.Results
}

func statusOf(rs []result, check, id string) string {
	for _, r := range rs {
		if r.Check == check && r.ID == id {
			return r.Status
		}
	}
	return ""
}

// mustFail 断言存在一条指定检查项的失败，且详情含期望文本（路径 + 期望值）。
func mustFail(t *testing.T, rs []result, check, id, want string) {
	t.Helper()
	for _, r := range rs {
		if r.Check == check && r.ID == id && r.Status == statusFail {
			if !strings.Contains(r.Detail, want) {
				t.Fatalf("%s/%s 失败详情 %q 不含期望文本 %q", check, id, r.Detail, want)
			}
			return
		}
	}
	t.Fatalf("缺少 %s/%s 的失败；实际结果：%s", check, id, dump(rs))
}

func dump(rs []result) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString("[" + r.Status + "] " + r.Check + " " + r.ID + "：" + r.Detail + "\n")
	}
	return b.String()
}

func TestBaselineNoFailures(t *testing.T) {
	rs := runFixture(t, baseline())
	for _, r := range rs {
		if r.Status == statusFail {
			t.Fatalf("基线夹具不应有失败：%s", dump(rs))
		}
	}
	if got := statusOf(rs, "entryCopy", "AGENTS.md"); got != statusNA {
		t.Fatalf("未声明副本时应为不适用，实际 %q", got)
	}
	if got := statusOf(rs, "idSets", "page-ids"); got != statusPass {
		t.Fatalf("id 集合应通过，实际 %q", got)
	}
}

func TestBrokenLinkFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 [缺口](nope.md)。\n"
	mustFail(t, runFixture(t, files), "links", "docs/x.md", "docs/nope.md")
}

func TestNoSummaryPassWhenCheckFailed(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 [缺口](nope.md)。\n"
	for _, r := range runFixture(t, files) {
		if r.Check == "links" && r.Status == statusPass {
			t.Fatalf("有失败时不应出现汇总通过行：%s", dump([]result{r}))
		}
	}
}

func TestFencedLinkIgnored(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n```markdown\n[示例](nope.md)\n```\n"
	for _, r := range runFixture(t, files) {
		if r.Status == statusFail {
			t.Fatalf("围栏内的示例链接不应判失败：%s", dump([]result{r}))
		}
	}
}

func TestUnregisteredDocOnDiskFails(t *testing.T) {
	files := baseline()
	files["docs/y.md"] = "# y\n"
	mustFail(t, runFixture(t, files), "registry", "docs/y.md", "未登记进清单")
}

func TestMapEntryNotRegisteredFails(t *testing.T) {
	files := baseline()
	files["docs/y.md"] = "# y\n"
	files["AGENTS.md"] = strings.Replace(baselineEntry,
		"| [docs/x.md](docs/x.md) | 实现文档 |",
		"| [docs/x.md](docs/x.md) | 实现文档 |\n| [docs/y.md](docs/y.md) | 漏登记 |", 1)
	mustFail(t, runFixture(t, files), "registry", "docs/y.md", "未登记进清单")
}

func TestRegisteredDocMissingFromMapFails(t *testing.T) {
	files := baseline()
	files["AGENTS.md"] = strings.Replace(baselineEntry,
		"| [docs/x.md](docs/x.md) | 实现文档 |\n", "", 1)
	mustFail(t, runFixture(t, files), "registry", "docs/x.md", "未出现在")
}

func TestMissingManifestDocFails(t *testing.T) {
	files := baseline()
	delete(files, "docs/x.md")
	mustFail(t, runFixture(t, files), "registry", "docs/x.md", "不存在")
}

func TestEntryCopyMismatchFails(t *testing.T) {
	files := baseline()
	files["MANIFEST.json"] = strings.Replace(baselineManifest, `"entryCopies": []`, `"entryCopies": ["CLAUDE.md"]`, 1)
	files["CLAUDE.md"] = baselineEntry + "\n多出来的一行。\n"
	mustFail(t, runFixture(t, files), "entryCopy", "CLAUDE.md", "逐字一致")
}

func TestEntryCopyIdenticalPasses(t *testing.T) {
	files := baseline()
	files["MANIFEST.json"] = strings.Replace(baselineManifest, `"entryCopies": []`, `"entryCopies": ["CLAUDE.md"]`, 1)
	files["CLAUDE.md"] = baselineEntry
	if got := statusOf(runFixture(t, files), "entryCopy", "AGENTS.md"); got != statusPass {
		t.Fatalf("逐字一致的副本应通过，实际 %q", got)
	}
}

func TestUndeclaredCopyFails(t *testing.T) {
	files := baseline()
	files["CLAUDE.md"] = baselineEntry
	mustFail(t, runFixture(t, files), "entryCopy", "CLAUDE.md", "未登记进清单 entryCopies")
}

func TestModuleMissingFromEntryFails(t *testing.T) {
	files := baseline()
	files["AGENTS.md"] = strings.Replace(baselineEntry, "`cmd/app`", "某个模块", 1)
	mustFail(t, runFixture(t, files), "moduleEntry", "cmd/app", "`cmd/app`")
}

func TestMissingHeadingFails(t *testing.T) {
	files := baseline()
	files["MANIFEST.json"] = strings.Replace(baselineManifest,
		`"requiredHeadings": ["1. 概述"]`, `"requiredHeadings": ["1. 概述", "2. 附录"]`, 1)
	mustFail(t, runFixture(t, files), "headings", "docs/x.md", "2. 附录")
}

func TestHeadingPrefixMatches(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n## 2. 附录（2026-12-23 增补）\n"
	files["MANIFEST.json"] = strings.Replace(baselineManifest,
		`"requiredHeadings": ["1. 概述"]`, `"requiredHeadings": ["1. 概述", "2. 附录*"]`, 1)
	for _, r := range runFixture(t, files) {
		if r.Status == statusFail {
			t.Fatalf("前缀匹配标题不应判失败：%s", dump([]result{r}))
		}
	}
}

func TestSectionRefMissingFileFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 `nope.md` §1。\n"
	mustFail(t, runFixture(t, files), "sectionRefs", "docs/x.md", "nope.md")
}

func TestSectionRefMissingSectionFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 `AGENTS.md` §9。\n"
	mustFail(t, runFixture(t, files), "sectionRefs", "docs/x.md", "没有编号为 9 的标题")
}

func TestSectionRefResolves(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 `AGENTS.md` §1。\n"
	for _, r := range runFixture(t, files) {
		if r.Status == statusFail {
			t.Fatalf("存在的章节引用不应判失败：%s", dump([]result{r}))
		}
	}
}

func TestSkillRefWithoutSkillsIsNA(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 `references/design-spec.md` §8.3。\n"
	rs := runFixture(t, files)
	if got := statusOf(rs, "sectionRefs", "docs/x.md"); got != statusNA {
		t.Fatalf("技能未安装时应为不适用，实际 %q\n%s", got, dump(rs))
	}
}

func TestSkillRefResolvesWhenInstalled(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n见 `references/design-spec.md` §8.3。\n"
	files[".omp/skills/design/references/design-spec.md"] = "# 设计规则\n\n## 8. 变更治理\n\n### 8.3 设计缺口台账\n"
	for _, r := range runFixture(t, files) {
		if r.Status == statusFail {
			t.Fatalf("技能已安装且章节存在时不应判失败：%s", dump([]result{r}))
		}
	}
}

func TestCountMismatchFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(baselineDoc, "稿（2 页）", "稿（3 页）", 1)
	mustFail(t, runFixture(t, files), "counts", "pages", "声明 3，事实来源为 2")
}

func TestCountClaimAmbiguousFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = baselineDoc + "\n另有（2 页）草稿。\n"
	mustFail(t, runFixture(t, files), "counts", "pages", "命中 2 处")
}

func TestCountOptionalSourceIsNA(t *testing.T) {
	files := baseline()
	files["MANIFEST.json"] = strings.Replace(baselineManifest,
		`{"id": "pages", "source": {"json": "design.ax", "pointer": "/pages", "count": "array"},`,
		`{"id": "pages", "source": {"json": "design.ax", "pointer": "/pages", "count": "array", "optional": true},`, 1)
	delete(files, "design.ax")
	if got := statusOf(runFixture(t, files), "counts", "pages"); got != statusNA {
		t.Fatalf("可选来源缺失应为不适用，实际 %q", got)
	}
}

func TestCountRequiredSourceMissingFails(t *testing.T) {
	files := baseline()
	delete(files, "design.ax")
	mustFail(t, runFixture(t, files), "counts", "pages", "事实来源不可用")
}

// TestCountWhereSemantics 钉住 where 的语义：matcher 内 AND、where 数组内 OR。
// text- 前缀同时命中颜色 token，只有同时约束 $type 才得到排版 token 的 2 项。
func TestCountWhereSemantics(t *testing.T) {
	files := baseline()
	files["design.ax"] = `{"tokens":{
		"bg-card":{"$type":"color"},
		"text-primary":{"$type":"color"},
		"text-md":{"$type":"number"},
		"space-8":{"$type":"number"}
	}}`
	files["MANIFEST.json"] = `{
  "version": 1,
  "entry": "AGENTS.md",
  "entryMapHeading": "文档地图",
  "moduleRoots": ["cmd"],
  "scanDirs": ["docs"],
  "docs": [
    {"path": "AGENTS.md", "requiredHeadings": ["摘要", "文档地图"]},
    {"path": "docs/x.md", "requiredHeadings": ["1. 概述"]}
  ],
  "counts": [
    {"id": "type-tokens", "source": {"json": "design.ax", "pointer": "/tokens", "count": "keys",
      "where": [{"$type": "fontFamily"}, {"$type": "number", "namePrefix": "text-"}]},
     "claims": [{"doc": "docs/x.md", "regex": "排版（(\\d+) 项）"}]},
    {"id": "color-tokens", "source": {"json": "design.ax", "pointer": "/tokens", "count": "keys",
      "where": [{"$type": "color"}]},
     "claims": [{"doc": "docs/x.md", "regex": "色彩（(\\d+) 项）"}]}
  ]
}`
	files["docs/x.md"] = "# x\n\n## 1. 概述\n\n排版（1 项）、色彩（2 项）。\n"
	for _, r := range runFixture(t, files) {
		if r.Status == statusFail {
			t.Fatalf("where 语义应通过：%s", dump([]result{r}))
		}
	}
	files["docs/x.md"] = "# x\n\n## 1. 概述\n\n排版（2 项）、色彩（2 项）。\n"
	mustFail(t, runFixture(t, files), "counts", "type-tokens", "声明 2，事实来源为 1")
}

func TestIDSetExtraIDFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(baselineDoc, "`pg-b`", "`pg-b`、`pg-ghost`", 1)
	mustFail(t, runFixture(t, files), "idSets", "page-ids", "pg-ghost")
}

func TestIDSetMissingIDFails(t *testing.T) {
	files := baseline()
	files["docs/x.md"] = strings.Replace(baselineDoc, "`pg-a`、`pg-b`", "`pg-a`", 1)
	mustFail(t, runFixture(t, files), "idSets", "page-ids", "pg-b")
}

func TestManifestErrors(t *testing.T) {
	cases := map[string]struct{ manifest, want string }{
		"未知字段":   {strings.Replace(baselineManifest, `"version": 1`, `"version": 1, "bogus": true`, 1), "bogus"},
		"版本不支持":  {strings.Replace(baselineManifest, `"version": 1`, `"version": 2`, 1), "version=2"},
		"入口未登记":  {strings.Replace(baselineManifest, `"entry": "AGENTS.md"`, `"entry": "NOPE.md"`, 1), "未登记在 docs"},
		"文档路径重复": {strings.Replace(baselineManifest, `{"path": "docs/x.md", "requiredHeadings": ["1. 概述"]}`, `{"path": "docs/x.md", "requiredHeadings": ["1. 概述"]}, {"path": "docs/x.md", "requiredHeadings": []}`, 1), "重复"},
		"计数没有声明": {strings.Replace(baselineManifest, `"claims": [{"doc": "docs/x.md", "regex": "（(\\d+) 页）"}]`, `"claims": []`, 1), "没有 claims"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			files := baseline()
			files["MANIFEST.json"] = tc.manifest
			_, err := run(fixture(t, files), "MANIFEST.json")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("期望清单错误含 %q，实际 %v", tc.want, err)
			}
		})
	}
}

func TestMissingManifestErrors(t *testing.T) {
	if _, err := run(t.TempDir(), "MANIFEST.json"); err == nil {
		t.Fatal("清单缺失必须报错，不得视为通过")
	}
}
