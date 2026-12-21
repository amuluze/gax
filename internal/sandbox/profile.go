//go:build darwin

// Package sandbox 实现 macOS seatbelt（sandbox-exec）执行面：profile 生成、
// 参数化注入、deny 日志归因。对齐 axiom sandbox.rs 的 profile 形状与
// fail-closed 原则：沙箱不可用即拒绝执行，不回退宿主直跑。
package sandbox

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Tier 是命令网络分档（对齐 axiom CommandTier）。
type Tier int

const (
	// TierSandboxSafe 仅回环出站。
	TierSandboxSafe Tier = iota
	// TierNetworkRequired 放开出站（仍在沙箱内：写仍限工作区、凭据仍 deny）。
	TierNetworkRequired
)

// ValidateProfilePath 校验 -D 注入路径：必须绝对且 canonical 可解析。
func ValidateProfilePath(value, label string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("sandbox: empty %s", label)
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("sandbox: %s must be absolute", label)
	}
	real, err := filepath.EvalSymlinks(value)
	if err != nil {
		return "", fmt.Errorf("sandbox: %s resolve: %w", label, err)
	}
	return real, nil
}

// ProfileParams 是 -D 注入的参数集。
type ProfileParams struct {
	Workspace string
	Home      string
	TmpDir    string
	Tier      Tier
}

// GenerateProfile 生成 seatbelt profile 文本。last-match-wins：
// deny default 在前，具体 allow 在后，针对性 deny 在 allow 之后。
// 路径一律经 -D (param) 注入，不嵌入 profile 源码（免疫源码注入）。
func GenerateProfile(p ProfileParams) (string, error) {
	for _, v := range []struct{ val, label string }{
		{p.Workspace, "workspace"},
		{p.Home, "home"},
		{p.TmpDir, "tmpdir"},
	} {
		if _, err := ValidateProfilePath(v.val, v.label); err != nil {
			return "", err
		}
	}
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n\n")
	b.WriteString(";; gax seatbelt profile（docs/plans/001-mvp-rewrite.md §5.3）\n")
	b.WriteString(";; last-match-wins：deny default 在前，具体 allow 在后；针对性 deny 在 allow 之后。\n\n")

	// ---- 读：根目录字面量（dyld/bash 遍历需要）、工作区、系统、工具链 ----
	b.WriteString(";; 文件读：/ 字面量 + 工作区/临时目录/系统与工具链（home 允许读，凭据在后面针对性 deny）\n")
	b.WriteString("(allow file-read* (literal \"/\"))\n")
	fmt.Fprintf(&b, "(allow file-read* (subpath (param \"WORKSPACE\")))\n")
	fmt.Fprintf(&b, "(allow file-read* (subpath (param \"TMPDIR\")))\n")
	fmt.Fprintf(&b, "(allow file-read* (subpath (param \"HOME\")))\n")
	b.WriteString("(allow file-read*\n" +
		"  (subpath \"/usr\") (subpath \"/bin\") (subpath \"/sbin\") (subpath \"/private/var/db\")\n" +
		"  (subpath \"/System\") (subpath \"/Library\") (subpath \"/opt/homebrew\")\n" +
		"  (subpath \"/usr/local\") (subpath \"/private/etc\") (subpath \"/dev\"))\n\n")

	// ---- 写：工作区 + 临时目录；.git 写保护；工作区外一律 deny default ----
	b.WriteString(";; 文件写：工作区（.git 除外）+ 临时目录\n")
	fmt.Fprintf(&b, "(deny file-write* (subpath (param \"WORKSPACE\") \"/.git\"))\n")
	fmt.Fprintf(&b, "(allow file-write* (subpath (param \"WORKSPACE\")))\n")
	fmt.Fprintf(&b, "(allow file-write* (subpath (param \"TMPDIR\")))\n\n")

	// ---- 针对性凭据 deny（在 home 读 allow 之后，last-match-wins 生效）----
	b.WriteString(";; 凭据 deny（allow 之后的针对性 deny）\n")
	for _, d := range []string{".ssh", ".aws", ".gnupg", ".config/gcloud"} {
		fmt.Fprintf(&b, "(deny file-read* (subpath (param \"HOME\") \"/%s\"))\n", d)
	}
	for _, f := range []string{".netrc", ".git-credentials"} {
		fmt.Fprintf(&b, "(deny file-read* (subpath (param \"HOME\") \"/%s\"))\n", f)
	}
	// seatbelt regex 无参数拼接：按字面量逐个 deny 常见凭据扩展名（简单可靠）。
	fmt.Fprintf(&b, "(deny file-read* (subpath (param \"HOME\") \"/.config/gx-credentials\"))\n\n")

	// ---- 进程 ----
	b.WriteString(";; 进程执行与派生\n")
	b.WriteString("(allow process-exec*\n" +
		"  (subpath \"/bin\") (subpath \"/usr/bin\") (subpath \"/sbin\")\n" +
		"  (subpath \"/opt/homebrew/bin\") (subpath \"/usr/local/bin\")\n" +
		"  (subpath (param \"WORKSPACE\")))\n")
	b.WriteString("(allow process-fork)\n")
	b.WriteString("(allow ipc-posix-shm)\n")
	b.WriteString("(allow ipc-posix-sem)\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString("(allow mach-lookup)\n\n")

	// ---- 网络：分档 ----
	switch p.Tier {
	case TierSandboxSafe:
		b.WriteString(";; 网络：仅回环出站（deny default 兜住其余网络；seatbelt host 仅允许 * 与 localhost）\n")
		b.WriteString("(allow network-outbound (remote ip \"localhost:*\"))\n")
	case TierNetworkRequired:
		// 注意：云元数据 IP（169.254.169.254）阻断在 seatbelt 层无法按 IP 字面量表达，
		// 属宿主 egress 策略层职责（对齐 axiom network_policy），Phase 4 补齐。
		b.WriteString(";; 网络：放开出站（工作区外写/凭据读已被上面规则挡住）\n")
		b.WriteString("(allow network-outbound)\n")
	}
	return b.String(), nil
}
