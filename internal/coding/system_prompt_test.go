package coding

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadProjectNotesPrefersAgentsOverReadme(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "AGENTS.md"), "项目约定：先跑测试。\n第二行约定。\n")
	writeFile(t, filepath.Join(cwd, "README.md"), "README 补充内容\n")
	block := loadProjectNotes(cwd, nil)
	if !strings.Contains(block, "来源 AGENTS.md") || !strings.Contains(block, "项目约定：先跑测试。") {
		t.Fatalf("AGENTS.md block missing or wrong source: %q", block)
	}
	if strings.Contains(block, "README") {
		t.Fatalf("AGENTS.md present but README content leaked: %q", block)
	}
}

func TestLoadProjectNotesReadmeFallbackIsCapped(t *testing.T) {
	cwd := t.TempDir()
	var b strings.Builder
	for i := range 500 {
		b.WriteString("README 行 ")
		b.WriteString(strings.Repeat("x", 10))
		b.WriteString(string(rune('a' + i%26)))
		b.WriteString("\n")
	}
	writeFile(t, filepath.Join(cwd, "README.md"), b.String())
	block := loadProjectNotes(cwd, nil)
	if !strings.Contains(block, "来源 README.md") || !strings.Contains(block, "已截断") {
		t.Fatalf("README supplement must be capped and annotated: %q", firstRunes(block, 120))
	}
	if strings.Count(block, "\n") > readmeNotesMaxLines+2 {
		t.Fatalf("README supplement exceeded %d lines: %d", readmeNotesMaxLines, strings.Count(block, "\n"))
	}
}

func TestLoadProjectNotesTruncatesAgentsByBytesAndLines(t *testing.T) {
	cwd := t.TempDir()
	big := strings.Repeat("行内容\n", projectNotesMaxLines+50) + strings.Repeat("尾", projectNotesMaxBytes)
	writeFile(t, filepath.Join(cwd, "AGENTS.md"), big)
	block := loadProjectNotes(cwd, nil)
	if !strings.Contains(block, "已截断") {
		t.Fatal("oversized AGENTS.md must be marked truncated")
	}
	if len(block) > projectNotesMaxBytes+512 {
		t.Fatalf("truncated block too large: %d bytes", len(block))
	}
	if strings.Count(block, "\n") > projectNotesMaxLines+2 {
		t.Fatalf("truncated block exceeded %d lines", projectNotesMaxLines)
	}
}

func TestLoadProjectNotesDeniedExistingAgentsNeverFallsBackToReadme(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "AGENTS.md"), "拒绝读取的说明\n")
	writeFile(t, filepath.Join(cwd, "README.md"), "README 补充内容\n")
	if block := loadProjectNotes(cwd, []string{"AGENTS.md"}); block != "" {
		t.Fatalf("project-denied AGENTS.md must not be injected: %q", block)
	}

	sensitive := t.TempDir()
	writeFile(t, filepath.Join(sensitive, ".env"), "SECRET=1\n")
	writeFile(t, filepath.Join(sensitive, "README.md"), "README 补充内容\n")
	if err := os.Symlink(filepath.Join(sensitive, ".env"), filepath.Join(sensitive, "AGENTS.md")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if block := loadProjectNotes(sensitive, nil); block != "" {
		t.Fatalf("symlink to .env must be denied without README fallback: %q", block)
	}
}

func TestLoadProjectNotesRefusesEscapingSymlink(t *testing.T) {
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "secret.md"), "工作区外内容\n")
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "README.md"), "README 补充内容\n")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(cwd, "AGENTS.md")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if block := loadProjectNotes(cwd, nil); block != "" {
		t.Fatalf("escaping symlink must not be read or fall back: %q", block)
	}
}

func TestOfflineSessionNeverLoadsProjectNotes(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "AGENTS.md"), "项目约定\n")
	s := &Session{cfg: Config{Offline: true}}
	s.reloadProjectNotes(cwd, nil)
	if s.projectNotes.Load() != nil {
		t.Fatal("OfflineDemo session must not read project notes")
	}
}

func TestTailSystemBlockCarriesWorkspace(t *testing.T) {
	tail := tailSystemBlock("/work/repo")
	if !strings.Contains(tail, "[会话尾部指令]") || !strings.Contains(tail, "/work/repo") {
		t.Fatalf("tail block missing marker or workspace: %q", tail)
	}
	if strings.Contains(tailSystemBlock(""), "工作区根目录") {
		t.Fatal("empty workspace must not render a workspace clause")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
