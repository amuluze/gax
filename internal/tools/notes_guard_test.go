package tools

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReservedToolNamesCoverBuiltinsAndBash(t *testing.T) {
	reserved := ReservedToolNames()
	for _, reg := range BuiltinRegistrations(BuiltinConfig{}) {
		if !slices.Contains(reserved, reg.Name) {
			t.Fatalf("builtin tool %q missing from ReservedToolNames %v", reg.Name, reserved)
		}
	}
	if !slices.Contains(reserved, "bash") {
		t.Fatalf("Agent bash tool missing from ReservedToolNames %v", reserved)
	}
}

func TestDeniedPathMatchesSensitiveSymlinkAndProjectDeny(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "notes.md"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(cwd, ".env"), filepath.Join(cwd, "AGENTS.md")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if !DeniedPath(filepath.Join(cwd, ".env"), cwd, nil) {
		t.Fatal(".env must be denied")
	}
	if !DeniedPath(filepath.Join(cwd, "AGENTS.md"), cwd, nil) {
		t.Fatal("symlink to .env must be denied")
	}
	if DeniedPath(filepath.Join(cwd, "notes.md"), cwd, nil) {
		t.Fatal("plain file must not be denied")
	}
	if !DeniedPath(filepath.Join(cwd, "notes.md"), cwd, []string{"notes.md"}) {
		t.Fatal("project deny pattern must deny the file")
	}
	if DeniedPath(filepath.Join(cwd, "other.md"), cwd, []string{"notes.md"}) {
		t.Fatal("project deny pattern must not deny unrelated files")
	}
}
