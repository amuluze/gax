package main

import (
	"os"
	"path/filepath"
	"testing"
)

// New print sessions default to approval yolo with no explicit authorization
// step: the first send reaches the provider and a workspace write executes
// without flags. Explicit --approval-mode outranks the configured default,
// and a user-layer approval_mode applies to new sessions.
func TestCLIPrintApprovalDefaults(t *testing.T) {
	ss := newScriptServer(t)
	dataDir, cwd := t.TempDir(), t.TempDir()
	_, _ = writeModelsYAML(t, dataDir, ss.srv.URL)

	// Default: yolo — write executes with no flags.
	ss.push(
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("w1", "write", `{"path":"default.txt","content":"from default yolo\n"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("已写入") },
	)
	code, _, stderr := runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "写文件")
	if code != exitOK {
		t.Fatalf("default run exit=%d stderr=%s", code, stderr)
	}
	if b, err := os.ReadFile(filepath.Join(cwd, "default.txt")); err != nil || string(b) != "from default yolo\n" {
		t.Fatalf("default yolo write did not happen: %q %v", b, err)
	}

	// Explicit always-ask outranks the default; non-interactive write is denied.
	ss.push(
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("w2", "write", `{"path":"flag.txt","content":"no\n"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("已停止") },
	)
	code, _, stderr = runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--approval-mode", "always-ask", "再写")
	if code != exitOK {
		t.Fatalf("always-ask run exit=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(cwd, "flag.txt")); !os.IsNotExist(err) {
		t.Fatal("explicit always-ask did not block the write")
	}

	// User-layer approval_mode applies to new sessions...
	if err := os.WriteFile(filepath.Join(dataDir, "config.yml"), []byte("approval_mode: always-ask\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ss.push(
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("w3", "write", `{"path":"cfg.txt","content":"no\n"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("已停止") },
	)
	code, _, stderr = runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "配置默认")
	if code != exitOK {
		t.Fatalf("config default run exit=%d stderr=%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(cwd, "cfg.txt")); !os.IsNotExist(err) {
		t.Fatal("configured always-ask did not block the write")
	}

	// ...and --approval-mode yolo outranks the configured default.
	ss.push(
		func(map[string]any) (int, string) {
			return 200, sseToolChunk("w4", "write", `{"path":"override.txt","content":"yes\n"}`)
		},
		func(map[string]any) (int, string) { return 200, sseTextChunk("已写入") },
	)
	code, _, stderr = runBin(t, "", "print", "--data-dir", dataDir, "--cwd", cwd, "--approval-mode", "yolo", "覆盖默认")
	if code != exitOK {
		t.Fatalf("override run exit=%d stderr=%s", code, stderr)
	}
	if b, err := os.ReadFile(filepath.Join(cwd, "override.txt")); err != nil || string(b) != "yes\n" {
		t.Fatalf("override yolo write did not happen: %q %v", b, err)
	}
}
