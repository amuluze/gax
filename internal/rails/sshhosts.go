package rails

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ErrRegistryCorrupt 是主机注册表损坏的统一错误（fail-closed：拒读不回退空集）。
var ErrRegistryCorrupt = errors.New("rails: ssh host registry corrupt")

// SSHHost 是注册表中的一台主机。
type SSHHost struct {
	Name         string `json:"name"` // 显示名（唯一）
	User         string `json:"user,omitempty"`
	Host         string `json:"host"`
	Port         int    `json:"port,omitempty"` // 0 = 默认 22
	IdentityFile string `json:"identityFile,omitempty"`
	// ExtraArgs 原样追加到 ssh 命令尾（ProxyJump/-J、-A 等高级选项；
	// 用户自担语义——注册表不做选项白名单）。
	ExtraArgs []string `json:"extraArgs,omitempty"`
}

// HostRegistry 是 ~/.gax 下的 SSH 主机注册表（JSON，原子写）。
type HostRegistry struct {
	path string
}

// NewHostRegistry 打开注册表（路径不存在时惰性创建）。
// 已有文件损坏 → 拒读（fail-closed），调用方不得回退空集。
func NewHostRegistry(path string) (*HostRegistry, error) {
	r := &HostRegistry{path: path}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return r, nil // 空注册表
		}
		return nil, fmt.Errorf("rails: stat registry: %w", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("rails: read registry: %w", err)
	}
	var hosts []SSHHost
	if err := json.Unmarshal(raw, &hosts); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRegistryCorrupt, err)
	}
	for i, h := range hosts {
		if err := h.Validate(); err != nil {
			return nil, fmt.Errorf("%w: entry %d: %v", ErrRegistryCorrupt, i, err)
		}
	}
	if dup := findDupName(hosts); dup != "" {
		return nil, fmt.Errorf("%w: duplicate name %q", ErrRegistryCorrupt, dup)
	}
	return r, nil
}

// DefaultRegistryPath 是 ~/.gax/ssh-hosts.json。
func DefaultRegistryPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "ssh-hosts.json"
	}
	return filepath.Join(home, ".gax", "ssh-hosts.json")
}

// List 返回按名字排序的全部主机。
func (r *HostRegistry) List() ([]SSHHost, error) {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("rails: read registry: %w", err)
	}
	var hosts []SSHHost
	if err := json.Unmarshal(raw, &hosts); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRegistryCorrupt, err)
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Name < hosts[j].Name })
	return hosts, nil
}

// Save 覆写注册表（原子写：临时文件 + rename）。
func (r *HostRegistry) Save(hosts []SSHHost) error {
	for i, h := range hosts {
		if err := h.Validate(); err != nil {
			return fmt.Errorf("rails: entry %d: %w", i, err)
		}
	}
	if dup := findDupName(hosts); dup != "" {
		return fmt.Errorf("rails: duplicate name %q", dup)
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Name < hosts[j].Name })
	raw, err := json.MarshalIndent(hosts, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return fmt.Errorf("rails: mkdir: %w", err)
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("rails: write tmp: %w", err)
	}
	if err := os.Rename(tmp, r.path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rails: rename: %w", err)
	}
	return nil
}

// Add 新增主机（重名拒绝）。
func (r *HostRegistry) Add(h SSHHost) error {
	hosts, err := r.List()
	if err != nil {
		return err
	}
	for _, e := range hosts {
		if e.Name == h.Name {
			return fmt.Errorf("rails: duplicate name %q", h.Name)
		}
	}
	return r.Save(append(hosts, h))
}

// Remove 按名字删除；不存在报错。
func (r *HostRegistry) Remove(name string) error {
	hosts, err := r.List()
	if err != nil {
		return err
	}
	out := hosts[:0]
	found := false
	for _, e := range hosts {
		if e.Name == name {
			found = true
			continue
		}
		out = append(out, e)
	}
	if !found {
		return fmt.Errorf("rails: host %q not found", name)
	}
	return r.Save(out)
}

// Validate 校验单条主机记录。
func (h SSHHost) Validate() error {
	if strings.TrimSpace(h.Name) == "" {
		return errors.New("empty name")
	}
	if strings.TrimSpace(h.Host) == "" {
		return errors.New("empty host")
	}
	if h.Port < 0 || h.Port > 65535 {
		return fmt.Errorf("port %d out of range", h.Port)
	}
	return nil
}

// Target 是 user@host:port 展示串。
func (h SSHHost) Target() string {
	t := ""
	if h.User != "" {
		t = h.User + "@"
	}
	t += h.Host
	if h.Port != 0 && h.Port != 22 {
		t += ":" + strconv.Itoa(h.Port)
	}
	return t
}

func findDupName(hosts []SSHHost) string {
	seen := map[string]bool{}
	for _, h := range hosts {
		if seen[h.Name] {
			return h.Name
		}
		seen[h.Name] = true
	}
	return ""
}
