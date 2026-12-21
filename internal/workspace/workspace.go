// Package workspace 实现工作区授权注册表与路径策略：canonicalize、
// 敏感路径 deny、出根拒绝。对齐 axiom 的安全工作区 harness 语义（fail-closed）。
package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Mode 决定路径策略档位。
type Mode int

const (
	ModeRead Mode = iota
	ModeWrite
)

// 敏感路径：读写都 deny（凭据类）。相对工作区根或 home。
var sensitiveSuffixes = []string{
	".env", ".env.local", ".env.development", ".env.production",
	".pem", ".p12", ".pfx", ".pkey", ".key",
	"id_rsa", "id_ed25519", "id_ecdsa", "identity",
	".netrc", ".git-credentials", ".htpasswd",
}

var sensitiveDirs = []string{".ssh", ".aws", ".gnupg", ".config/gcloud", ".docker"}

// 写保护：任何模式下拒绝写入。
var writeProtectedDirs = []string{".git"}

// ErrDenied 是策略拒绝的统一错误。
var ErrDenied = errors.New("workspace: path denied by policy")

// ErrOutside 是出根错误。
var ErrOutside = errors.New("workspace: path outside workspace root")

// Root 是一个已授权工作区。
type Root struct {
	Path         string    `json:"path"` // canonical
	RegisteredAt time.Time `json:"registeredAt"`
}

// Resolve 把用户路径（绝对或相对工作区根）解析为 canonical 绝对路径并校验策略。
func (r *Root) Resolve(p string, mode Mode) (string, error) {
	if p == "" {
		return "", fmt.Errorf("%w: empty path", ErrDenied)
	}
	var abs string
	if filepath.IsAbs(p) {
		abs = filepath.Clean(p)
	} else {
		abs = filepath.Clean(filepath.Join(r.Path, p))
	}
	// 符号链接解析；不存在（或父目录不存在）时向上找最深存在祖先，
	// 解析该祖先的符号链接后拼回（新建文件/目录场景）。
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return "", fmt.Errorf("workspace: resolve %s: %w", p, err)
		}
		ancestor := abs
		tail := []string{filepath.Base(abs)}
		for {
			ancestor = filepath.Dir(ancestor)
			if ancestor == "/" || ancestor == "." {
				return "", fmt.Errorf("workspace: resolve %s: %w", p, err)
			}
			realAncestor, aerr := filepath.EvalSymlinks(ancestor)
			if aerr == nil {
				real = filepath.Join(append([]string{realAncestor}, reverse(tail)...)...)
				break
			}
			tail = append(tail, filepath.Base(ancestor))
		}
	}
	// 根自身与出根检查。
	if real == r.Path {
		if mode == ModeWrite {
			return "", fmt.Errorf("%w: workspace root itself", ErrDenied)
		}
		return real, nil
	}
	rel, err := filepath.Rel(r.Path, real)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %s", ErrOutside, p)
	}
	if err := CheckPolicy(rel, mode); err != nil {
		return "", err
	}
	return real, nil
}

// reverse 反转尾段（append 顺序为自底向上）。
func reverse(s []string) []string {
	out := make([]string, len(s))
	for i := range s {
		out[len(s)-1-i] = s[i]
	}
	return out
}

// CheckPolicy 对工作区相对路径执行敏感/写保护策略（canonical 相对路径）。
func CheckPolicy(rel string, mode Mode) error {
	rel = filepath.ToSlash(rel)
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		if mode == ModeWrite {
			for _, d := range writeProtectedDirs {
				if part == d {
					return fmt.Errorf("%w: %s is write-protected", ErrDenied, prefix)
				}
			}
		}
		for _, d := range sensitiveDirs {
			if part == d || strings.HasPrefix(part, d+".") {
				return fmt.Errorf("%w: %s is a sensitive path", ErrDenied, prefix)
			}
		}
		base := strings.ToLower(part)
		for _, suf := range sensitiveSuffixes {
			if base == suf || strings.HasSuffix(base, suf) {
				return fmt.Errorf("%w: %s is a sensitive path", ErrDenied, prefix)
			}
		}
	}
	return nil
}

// Registry 是已授权工作区注册表（进程内 + JSON 落盘，损坏 fail-closed）。
type Registry struct {
	mu    sync.RWMutex
	roots map[string]*Root
	file  string // 可空：不落盘
}

// OpenRegistry 从 file 读取注册表；文件损坏返回错误（不回退空集）。
func OpenRegistry(file string) (*Registry, error) {
	r := &Registry{roots: map[string]*Root{}, file: file}
	raw, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return r, nil
		}
		return nil, fmt.Errorf("workspace: read registry: %w", err)
	}
	var roots []*Root
	if err := json.Unmarshal(raw, &roots); err != nil {
		return nil, fmt.Errorf("workspace: registry corrupt (remove %s to reset): %w", file, err)
	}
	for _, root := range roots {
		r.roots[root.Path] = root
	}
	return r, nil
}

// Authorize canonicalize 并登记一个工作区根。
func (r *Registry) Authorize(path string) (*Root, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("workspace: authorize %s: %w", path, err)
	}
	st, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("workspace: authorize %s: %w", path, err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("workspace: %s is not a directory", path)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	root, ok := r.roots[real]
	if !ok {
		root = &Root{Path: real, RegisteredAt: time.Now()}
		r.roots[real] = root
		if err := r.saveLocked(); err != nil {
			delete(r.roots, real)
			return nil, err
		}
	}
	return root, nil
}

// Roots 返回全部已授权工作区。
func (r *Registry) Roots() []*Root {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Root, 0, len(r.roots))
	for _, root := range r.roots {
		out = append(out, root)
	}
	return out
}

// Get 返回已登记的工作区；未登记即拒绝（重启后仅恢复已登记工作区）。
func (r *Registry) Get(path string) (*Root, bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	root, ok := r.roots[real]
	return root, ok
}

func (r *Registry) saveLocked() error {
	if r.file == "" {
		return nil
	}
	roots := make([]*Root, 0, len(r.roots))
	for _, root := range r.roots {
		roots = append(roots, root)
	}
	raw, err := json.MarshalIndent(roots, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.file), 0o700); err != nil {
		return err
	}
	tmp := r.file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.file) // 原子替换
}
