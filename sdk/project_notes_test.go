package sdk_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func lastSystemBlocks(m *scriptModel) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.seen) == 0 {
		return nil
	}
	return append([]string(nil), m.seen[len(m.seen)-1].System...)
}

func openNotesSession(t *testing.T, cwd string, m *scriptModel, hooks extension.Hooks) session.Session {
	t.Helper()
	_, s := open1F(t, sdk.Options{
		DataDir: filepath.Join(t.TempDir(), "data"),
		Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		},
		Hooks: hooks,
	}, sdk.OpenOptions{CWD: cwd, Model: "fake/model", Interactive: true})
	return s
}

func blockIndex(blocks []string, sub string) int {
	for i, b := range blocks {
		if strings.Contains(b, sub) {
			return i
		}
	}
	return -1
}

func TestSystemBlocksOrderBaseProjectSkillsHookTail(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "AGENTS.md"), []byte("项目约定：先跑测试。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
	var hookSaw []string
	hooks := extension.Hooks{BeforeRequest: []extension.BeforeRequestHook{{
		Name: "extra",
		Run: func(_ context.Context, info extension.RequestInfo) (extension.RequestPatch, error) {
			hookSaw = append([]string(nil), info.System...)
			return extension.RequestPatch{ExtraSystem: []string{"HOOK-EXTRA"}}, nil
		},
	}}}
	s := openNotesSession(t, cwd, m, hooks)
	if res := submitAndWait(t, s, "p-order", "hi"); res.Outcome != session.RunCompleted {
		t.Fatalf("run outcome = %+v", res)
	}
	blocks := lastSystemBlocks(m)
	base, notes, skills := blockIndex(blocks, "[基础指令]"), blockIndex(blocks, "来源 AGENTS.md"), blockIndex(blocks, "skill://")
	hook, tail := blockIndex(blocks, "HOOK-EXTRA"), blockIndex(blocks, "[会话尾部指令]")
	if base != 0 || notes <= base || skills <= notes || hook <= skills || tail <= hook {
		t.Fatalf("system block order wrong: base=%d notes=%d skills=%d hook=%d tail=%d blocks=%d", base, notes, skills, hook, tail, len(blocks))
	}
	if !strings.Contains(blocks[notes], "项目约定：先跑测试。") {
		t.Fatalf("project note content missing: %q", blocks[notes])
	}
	if !strings.Contains(blocks[tail], cwd) {
		t.Fatalf("tail block must carry the workspace root: %q", blocks[tail])
	}
	if blockIndex(hookSaw, "[会话尾部指令]") >= 0 || blockIndex(hookSaw, "[基础指令]") != 0 {
		t.Fatalf("BeforeRequest must see the stable prefix without the tail: %v", hookSaw)
	}
}

func TestProjectNotesTruncationAndReadmeFallback(t *testing.T) {
	t.Run("agents-truncated", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "AGENTS.md"), []byte(strings.Repeat("约定行\n", 2000)), 0o600); err != nil {
			t.Fatal(err)
		}
		m := &scriptModel{}
		m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
		s := openNotesSession(t, cwd, m, extension.Hooks{})
		submitAndWait(t, s, "p-trunc", "hi")
		blocks := lastSystemBlocks(m)
		notes := blockIndex(blocks, "来源 AGENTS.md")
		if notes < 0 || !strings.Contains(blocks[notes], "已截断") {
			t.Fatalf("oversized AGENTS.md must be annotated as truncated: %v", blocks)
		}
		if len(blocks[notes]) > 32<<10+512 {
			t.Fatalf("truncated project block too large: %d bytes", len(blocks[notes]))
		}
	})
	t.Run("readme-fallback", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("README 补充内容\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		m := &scriptModel{}
		m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
		s := openNotesSession(t, cwd, m, extension.Hooks{})
		submitAndWait(t, s, "p-readme", "hi")
		blocks := lastSystemBlocks(m)
		notes := blockIndex(blocks, "来源 README.md")
		if notes < 0 || !strings.Contains(blocks[notes], "README 补充内容") {
			t.Fatalf("README supplement missing: %v", blocks)
		}
		if blockIndex(blocks, "AGENTS.md") >= 0 {
			t.Fatalf("README fallback must not claim AGENTS.md: %v", blocks)
		}
	})
}

func TestProjectNotesRespectDenyPathsAndSensitiveSymlink(t *testing.T) {
	t.Run("project-deny", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, "AGENTS.md"), []byte("被拒绝的说明\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(cwd, ".gax"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cwd, ".gax", "config.yml"), []byte("deny_paths:\n  - AGENTS.md\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		m := &scriptModel{}
		m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
		s := openNotesSession(t, cwd, m, extension.Hooks{})
		submitAndWait(t, s, "p-deny", "hi")
		blocks := lastSystemBlocks(m)
		if blockIndex(blocks, "[项目说明 · 来源") >= 0 {
			t.Fatalf("denied AGENTS.md must not be injected: %v", blocks)
		}
		if blockIndex(blocks, "[基础指令]") != 0 {
			t.Fatalf("base instructions must remain: %v", blocks)
		}
	})
	t.Run("sensitive-symlink", func(t *testing.T) {
		cwd := t.TempDir()
		if err := os.WriteFile(filepath.Join(cwd, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(cwd, ".env"), filepath.Join(cwd, "AGENTS.md")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		m := &scriptModel{}
		m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
		s := openNotesSession(t, cwd, m, extension.Hooks{})
		submitAndWait(t, s, "p-symlink", "hi")
		if blockIndex(lastSystemBlocks(m), "[项目说明 · 来源") >= 0 {
			t.Fatalf("symlink to .env must not be injected: %v", lastSystemBlocks(m))
		}
	})
}

func TestReloadConfigRereadsProjectNotes(t *testing.T) {
	cwd := t.TempDir()
	agents := filepath.Join(cwd, "AGENTS.md")
	if err := os.WriteFile(agents, []byte("第一版约定\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
	m.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("ok"), nil })
	s := openNotesSession(t, cwd, m, extension.Hooks{})
	submitAndWait(t, s, "p-reload-1", "hi")
	if blockIndex(lastSystemBlocks(m), "第一版约定") < 0 {
		t.Fatalf("first prompt missing project notes: %v", lastSystemBlocks(m))
	}
	if err := os.WriteFile(agents, []byte("第二版约定\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().Reload(t.Context(), session.ReloadConfig); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	submitAndWait(t, s, "p-reload-2", "hi again")
	blocks := lastSystemBlocks(m)
	if blockIndex(blocks, "第二版约定") < 0 || blockIndex(blocks, "第一版约定") >= 0 {
		t.Fatalf("ReloadConfig must re-read project notes: %v", blocks)
	}
}

func TestSkillDiagnosticsSurfaceOnSnapshotAndConfigEvent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cwd := t.TempDir()
	skillDir := filepath.Join(cwd, ".gax", "skills", "broken")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("没有 frontmatter 的技能\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{}
	s := openNotesSession(t, cwd, m, extension.Hooks{})
	snap, err := s.Observer().Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.SkillDiagnostics) != 1 || !strings.Contains(snap.SkillDiagnostics[0], skillFile) {
		t.Fatalf("snapshot must expose the parse diagnostic: %v", snap.SkillDiagnostics)
	}
	sub, err := s.Observer().Subscribe(t.Context(), snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err := os.WriteFile(skillFile, []byte("---\nname: broken\ndescription: 修复后的技能\n---\n正文\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().Reload(t.Context(), session.ReloadSkills); err != nil {
		t.Fatalf("ReloadSkills: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	sawEvent := false
	for time.Now().Before(deadline) && !sawEvent {
		evCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		ev, err := sub.Next(evCtx)
		cancel()
		if err != nil {
			continue
		}
		if ev.Kind != session.EventConfig {
			continue
		}
		payload, ok := ev.Payload.(session.ConfigEvent)
		if !ok {
			t.Fatalf("EventConfig payload type = %T", ev.Payload)
		}
		if len(payload.SkillDiagnostics) != 0 {
			t.Fatalf("reloaded ConfigEvent must clear diagnostics: %v", payload.SkillDiagnostics)
		}
		sawEvent = true
	}
	if !sawEvent {
		t.Fatal("no EventConfig after ReloadSkills")
	}
	snap, err = s.Observer().Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.SkillDiagnostics) != 0 {
		t.Fatalf("snapshot must clear diagnostics after reload: %v", snap.SkillDiagnostics)
	}
}
