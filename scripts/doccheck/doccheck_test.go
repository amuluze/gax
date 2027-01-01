package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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

func TestTestCodesInName(t *testing.T) {
	valid := map[string]bool{
		"K06": true, "K25": true, "K43": true, "K52": true, "K55": true,
		"K56": true, "S5a": true, "S10": true,
	}
	cases := map[string]string{
		"TestFileK06NavigateTimeoutFailureAndCloseRace":          "K06",
		"TestImagesK25K56BothAdapters":                           "K25,K56",
		"TestK43EnvScrubAndK52WriteIntentEvidenceSurviveCollect": "K43,K52",
		"TestK55K83CumulativeSummaryProjectionAndReload":         "K55",
		"TestS10DesktopWorkspaceRepairReopenAndRebind":           "S10",
		"TestS5aThing":   "S5a",
		"TestK123NoCode": "",
	}
	for name, want := range cases {
		if got := strings.Join(testCodesInName(name, valid), ","); got != want {
			t.Errorf("testCodesInName(%q) = %q, want %q", name, got, want)
		}
	}
}

type matrixRowFixture struct {
	state    string
	evidence string
	note     string
}

func buildMatrixFixture(t *testing.T, testSrc string, over map[string]matrixRowFixture) *checker {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "x_test.go"), []byte("package x\n\n"+testSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	want := append(seq("K", 1, 63), "S1", "S2", "S3", "S4", "S5a", "S5b", "S6", "S7", "S8", "S9", "S10", "S11", "S12")
	counts := map[string]int{}
	rows := make([]string, 0, len(want))
	for _, id := range want {
		st, ev, note := "未登记", "—", "fixture"
		if o, ok := over[id]; ok {
			if o.state != "" {
				st = o.state
			}
			if o.evidence != "" {
				ev = o.evidence
			}
			if o.note != "" {
				note = o.note
			}
		}
		counts[st]++
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |", id, st, ev, note))
	}
	text := "# fixture\n\n" + fmt.Sprintf(
		"汇总：通过 %d / 部分 %d / 未执行 %d / 不可验证 %d / 未登记 %d\n\n",
		counts["通过"], counts["部分"], counts["未执行"], counts["不可验证"], counts["未登记"],
	) + "| 编号 | 状态 | 证据 | 说明 |\n|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n"
	c := newChecker(root)
	c.docs = map[string]string{".docs/acceptance-matrix.md": text}
	c.checkAcceptanceMatrix()
	return c
}

func matrixFailureContains(c *checker, want string) bool {
	for _, f := range c.failures {
		if strings.Contains(f, want) {
			return true
		}
	}
	return false
}

func TestAcceptanceMatrixCoverageGuard(t *testing.T) {
	src := "func TestK01Alpha(t *testing.T) {\n\t_ = t\n}\n"
	matched := map[string]matrixRowFixture{
		"K01": {state: "部分", evidence: "`TestK01Alpha`（`x_test.go`）"},
	}
	if c := buildMatrixFixture(t, src, matched); len(c.failures) != 0 {
		t.Fatalf("matched partial row should pass, failures=%v", c.failures)
	}
	for _, state := range []string{"未登记", "未执行"} {
		c := buildMatrixFixture(t, src, map[string]matrixRowFixture{"K01": {state: state}})
		if !matrixFailureContains(c, "ignores numbered test TestK01Alpha") {
			t.Fatalf("%s row must reject an existing numbered test, failures=%v", state, c.failures)
		}
		if !matrixFailureContains(c, "omits numbered test TestK01Alpha") {
			t.Fatalf("%s row must require the numbered citation, failures=%v", state, c.failures)
		}
	}
	src = "func TestK01Alpha(t *testing.T) {\n\t_ = t\n}\n\nfunc TestOther(t *testing.T) {\n\t_ = t\n}\n"
	c := buildMatrixFixture(t, src, map[string]matrixRowFixture{
		"K01": {state: "部分", evidence: "`TestOther`（`x_test.go`）"},
	})
	if !matrixFailureContains(c, "omits numbered test TestK01Alpha") {
		t.Fatalf("partial row must include the matching test, failures=%v", c.failures)
	}
	if !matrixFailureContains(c, "cites no Test* named with K01") {
		t.Fatalf("partial row must cite a matching test, failures=%v", c.failures)
	}
}
