package rails

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/creack/pty"
)

// 本文件对齐 axiom 终端 rail 的 SSH 语义：不做内嵌 SSH 栈，复用系统 ssh
// 与 ControlMaster 多路复用；交互会话 -tt 强制 PTY；主机键确认留给系统
// known_hosts（用户在 PTY 内逐次确认，避免 accept-new 的 MITM 信号弱化）。

// controlPath 是 ControlMaster 套接字目录。
func controlPath(dataDir string) string {
	return dataDir
}

// unixSocketPathMax 是 darwin 本地套接字路径上限（104 字节）。
const unixSocketPathMax = 100

// prepareControlDir 建 ControlMaster 套接字目录（0700）；
// 目录 + 套接字名超长时显式报错（ssh 只会在远端报模糊错误）。
func prepareControlDir(dataDir string) error {
	if dataDir == "" {
		return nil
	}
	if len(dataDir)+len("/cm-user@host:65535.qQaiEbkKmEsN2LQP") > unixSocketPathMax {
		return fmt.Errorf("rails: control path too long (>%d), use a shorter data dir: %s",
			unixSocketPathMax, dataDir)
	}
	return os.MkdirAll(dataDir, 0o700)
}

// SSHCommand 为一台主机构造 ssh 命令（纯函数，测试可断言）。
// dataDir 为空则不启用 ControlMaster（仅一次性连接）。
func SSHCommand(h SSHHost, dataDir string) *exec.Cmd {
	args := []string{"-tt"} // 强制 PTY：交互 shell 必需
	if dataDir != "" {
		socket := controlSocket(dataDir, h)
		args = append(args,
			"-o", "ControlMaster=auto",
			"-o", "ControlPath="+socket,
			"-o", "ControlPersist=600",
		)
	}
	if h.Port != 0 && h.Port != 22 {
		args = append(args, "-p", fmt.Sprint(h.Port))
	}
	if h.IdentityFile != "" {
		args = append(args, "-i", h.IdentityFile)
	}
	args = append(args, h.ExtraArgs...)
	target := h.Host
	if h.User != "" {
		target = h.User + "@" + h.Host
	}
	args = append(args, target)
	cmd := exec.Command("ssh", args...)
	cmd.Env = terminalEnv(os.Environ())
	return cmd
}

// controlSocket 是 ControlMaster 套接字路径（对 target 做安全转义）。
func controlSocket(dataDir string, h SSHHost) string {
	target := h.Target()
	var b strings.Builder
	for _, r := range target {
		// OpenSSH ControlPath 中 % 需转义为 %%; 其余安全字符保留。
		if r == '%' {
			b.WriteString("%%")
		} else {
			b.WriteRune(r)
		}
	}
	return dataDir + "/cm-" + b.String()
}

// StartSSH 启动到一台主机的交互 SSH 会话（终端 rail 同构：PTY + 引擎）。
// dataDir 非空时启用 ControlMaster（为后续 SFTP/scp 复用连接）。
func StartSSH(h SSHHost, dataDir string, cols, rows int) (*Session, error) {
	return StartSSHWithArgs(h, dataDir, cols, rows, nil)
}

// StartSSHWithArgs 追加命令行覆盖（测试专用：隔离 known_hosts 等）。
func StartSSHWithArgs(h SSHHost, dataDir string, cols, rows int, extra []string) (*Session, error) {
	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}
	if err := prepareControlDir(dataDir); err != nil {
		return nil, err
	}
	cmd := SSHCommand(h, dataDir)
	cmd.Args = append(cmd.Args[:2], append(extra, cmd.Args[2:]...)...) // 保留 ssh 程序名
	t := newSessionTerminal(cols, rows)
	size := &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
	ptmx, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return nil, fmt.Errorf("rails: start ssh pty: %w", err)
	}
	s := newSession(t, ptmx, cmd, cols, rows)
	go s.pump()
	return s, nil
}

// EnsureMaster 对已注册主机预热 ControlMaster 连接（BatchMode：仅密钥认证，
// 失败不阻塞交互路径）。SFTP/scp 等后续通道复用此主连接。
func EnsureMaster(h SSHHost, dataDir string) error {
	if dataDir == "" {
		return fmt.Errorf("rails: control master disabled")
	}
	if err := prepareControlDir(dataDir); err != nil {
		return err
	}
	socket := controlSocket(dataDir, h)
	cmd := exec.Command("ssh",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath="+socket,
		"-o", "ControlPersist=600",
		"-o", "BatchMode=yes",
		"-N", "-f", h.Target())
	cmd.Env = terminalEnv(os.Environ())
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("rails: master to %s: %w", h.Target(), err)
	}
	return nil
}

// MasterAlive 探测 ControlMaster 套接字是否可用。
func MasterAlive(h SSHHost, dataDir string) bool {
	if dataDir == "" {
		return false
	}
	socket := controlSocket(dataDir, h)
	cmd := exec.Command("ssh",
		"-o", "ControlPath="+socket,
		"-O", "check", h.Target())
	return cmd.Run() == nil
}

// unused 防误删。
var (
	_ = syscall.SIGKILL
	_ = os.Environ
)
