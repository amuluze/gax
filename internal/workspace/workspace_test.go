package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveAndPolicy(t *testing.T) {
	dir := t.TempDir()
	// macOS t.TempDir 在 /var → /private/var，需 canonical 化后再建 Root。
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	root := &Root{Path: real}

	// 相对路径解析。
	got, err := root.Resolve("a/b.txt", ModeRead)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(real, "a/b.txt") {
		t.Fatalf("resolve = %s", got)
	}

	// 绝对路径在工作区内。
	if _, err := root.Resolve(filepath.Join(real, "x.txt"), ModeWrite); err != nil {
		t.Fatal(err)
	}

	// 出根拒绝。
	if _, err := root.Resolve("/etc/hosts", ModeRead); !errors.Is(err, ErrOutside) {
		t.Fatalf("outside err = %v", err)
	}
	parent := filepath.Dir(real)
	if _, err := root.Resolve(filepath.Join(parent, "sibling.txt"), ModeRead); !errors.Is(err, ErrOutside) {
		t.Fatalf("sibling err = %v", err)
	}

	// 根自身：读允许、写拒绝。
	if _, err := root.Resolve(real, ModeRead); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Resolve(real, ModeWrite); err == nil {
		t.Fatal("write to root should deny")
	}

	// 敏感路径：读写都拒。
	for _, p := range []string{".env", ".ssh/id_rsa", ".aws/credentials", "cert.pem", "deploy/.env.production"} {
		if _, err := root.Resolve(p, ModeRead); !errors.Is(err, ErrDenied) {
			t.Fatalf("%s read err = %v, want denied", p, err)
		}
		if _, err := root.Resolve(p, ModeWrite); !errors.Is(err, ErrDenied) {
			t.Fatalf("%s write err = %v, want denied", p, err)
		}
	}

	// 写保护：.git 写拒、读允许。
	if err := os.MkdirAll(filepath.Join(real, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Resolve(".git/config", ModeRead); err != nil {
		t.Fatalf(".git read should pass: %v", err)
	}
	if _, err := root.Resolve(".git/config", ModeWrite); !errors.Is(err, ErrDenied) {
		t.Fatalf(".git write err = %v, want denied", err)
	}
}

func TestSymlinkEscape(t *testing.T) {
	real := t.TempDir()
	root := &Root{Path: real}
	link := filepath.Join(real, "escape")
	if err := os.Symlink("/etc", link); err != nil {
		t.Fatal(err)
	}
	// 指向工作区外的链接：读操作被 EvalSymlinks 解析后出根拒绝。
	if _, err := root.Resolve("escape/hosts", ModeRead); !errors.Is(err, ErrOutside) {
		t.Fatalf("symlink escape err = %v, want outside", err)
	}
}

func TestRegistryPersistAndCorrupt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "workspaces.json")
	reg, err := OpenRegistry(file)
	if err != nil {
		t.Fatal(err)
	}
	real := t.TempDir()
	if _, err := reg.Authorize(real); err != nil {
		t.Fatal(err)
	}
	// 重新打开：已登记。
	reg2, err := OpenRegistry(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(reg2.Roots()) != 1 {
		t.Fatalf("roots = %d, want 1", len(reg2.Roots()))
	}
	if _, ok := reg2.Get(real); !ok {
		t.Fatal("authorized root not found after reload")
	}
	// 未登记目录不可用。
	other := t.TempDir()
	if _, ok := reg2.Get(other); ok {
		t.Fatal("unregistered dir must not resolve")
	}
	// 损坏 fail-closed。
	if err := os.WriteFile(file, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRegistry(file); err == nil {
		t.Fatal("corrupt registry must fail-closed")
	}
}
