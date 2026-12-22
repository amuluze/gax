// Package rails 实现用户通道 rails（终端等）：直连 PTY，不审批、
// 不沙箱、login shell（对齐 axiom 终端 rail 语义与 motty localshell）。
package rails

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/amu/gax/internal/term"
	"github.com/creack/pty"
)

// Session 是一个终端 rail 会话：PTY + 终端仿真引擎。
type Session struct {
	Term *term.Terminal

	mu     sync.Mutex
	pty    *os.File
	cmd    *exec.Cmd
	cols   int
	rows   int
	dead   bool
	deadCh chan struct{}
	wake   chan struct{}
	once   sync.Once
}

// defaultShell 取用户登录 shell，兜底 /bin/sh。
func defaultShell() string {
	if program := os.Getenv("SHELL"); program != "" {
		return program
	}
	return "/bin/sh"
}

// terminalEnv 构造子进程环境：TERM/COLORTERM 强制（终端必须用自己认识的
// 类型，对齐 motty）；UTF-8 locale 仅缺省补齐，尊重用户既有设置。
func terminalEnv(base []string) []string {
	env := append([]string{}, base...)
	force := func(k, v string) {
		for i, kv := range env {
			if len(kv) > len(k)+1 && kv[:len(k)] == k && kv[len(k)] == '=' {
				env[i] = k + "=" + v
				return
			}
		}
		env = append(env, k+"="+v)
	}
	defaultIfUnset := func(k, v string) {
		for _, kv := range env {
			if len(kv) > len(k)+1 && kv[:len(k)] == k && kv[len(k)] == '=' {
				return
			}
		}
		env = append(env, k+"="+v)
	}
	force("TERM", "xterm-256color")
	force("COLORTERM", "truecolor")
	defaultIfUnset("LANG", "en_US.UTF-8")
	defaultIfUnset("LC_ALL", "en_US.UTF-8")
	return env
}

// Start 以 login shell 启动终端会话（cwd = dir，默认用户 home）。
func Start(dir string, cols, rows int) (*Session, error) {
	if cols < 2 {
		cols = 80
	}
	if rows < 2 {
		rows = 24
	}
	program := defaultShell()
	cmd := exec.Command(program, "-l")
	if dir != "" {
		cmd.Dir = dir
	} else if home, err := os.UserHomeDir(); err == nil {
		cmd.Dir = home
	}
	cmd.Env = terminalEnv(os.Environ())
	return StartCustom(cmd, cols, rows)
}

// StartCustom 以自定义命令启动 PTY 会话（SSH/测试共用装配路径）。
func StartCustom(cmd *exec.Cmd, cols, rows int) (*Session, error) {
	t := newSessionTerminal(cols, rows)
	size := &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
	ptmx, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return nil, fmt.Errorf("rails: start pty: %w", err)
	}
	s := newSession(t, ptmx, cmd, cols, rows)
	go s.pump()
	return s, nil
}

// newSessionTerminal 构造仿真引擎（scrollback 10k 行）。
func newSessionTerminal(cols, rows int) *term.Terminal {
	return term.New(cols, rows, 10_000)
}

// newSession 装配会话状态。
func newSession(t *term.Terminal, ptmx *os.File, cmd *exec.Cmd, cols, rows int) *Session {
	return &Session{
		Term:   t,
		pty:    ptmx,
		cmd:    cmd,
		cols:   cols,
		rows:   rows,
		deadCh: make(chan struct{}),
		wake:   make(chan struct{}, 1),
	}
}

// pump 把 PTY 输出喂进仿真引擎；唤醒渲染。
func (s *Session) pump() {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.Term.Write(buf[:n])
			s.mu.Unlock()
			s.signalWake()
		}
		if err != nil {
			s.mu.Lock()
			s.dead = true
			s.mu.Unlock()
			close(s.deadCh)
			s.signalWake()
			return
		}
	}
}

func (s *Session) signalWake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Wake 返回重绘信号通道（PTY 有新输出时非阻塞投递）。
func (s *Session) Wake() <-chan struct{} { return s.wake }

// Dead 返回会话结束信号。
func (s *Session) Dead() <-chan struct{} { return s.deadCh }

// IsDead 报告会话是否已结束。
func (s *Session) IsDead() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dead
}

// Write 把键盘字节写入 PTY。
func (s *Session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead {
		return 0, syscall.EIO
	}
	return s.pty.Write(p)
}

// View 在会话锁内执行 fn：引擎的全部读访问（渲染、状态、测试）必须经此
// 串行化（引擎非并发安全；motty 同为单线程访问模型）。
// fn 内不得再调用会话的其他加锁方法。
func (s *Session) View(fn func(t *term.Terminal)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.Term)
}

// Resize 同步仿真引擎与 PTY 窗口尺寸。
func (s *Session) Resize(cols, rows int) {
	if cols < 2 || rows < 2 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cols == cols && s.rows == rows {
		return
	}
	s.Term.Resize(cols, rows)
	s.cols, s.rows = cols, rows
	if !s.dead {
		size := &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}
		if control, err := s.pty.SyscallConn(); err == nil {
			_ = control.Control(func(fd uintptr) {
				_ = pty.Setsize(os.NewFile(fd, ""), size)
			})
		}
	}
}

// Close 结束会话：杀进程组并等退出（超时兜底）。
func (s *Session) Close() {
	s.once.Do(func() {
		s.mu.Lock()
		dead := s.dead
		var cmd *exec.Cmd
		if s.cmd != nil && s.cmd.Process != nil {
			cmd = s.cmd
		}
		s.mu.Unlock()
		if !dead && cmd != nil {
			// 负进程组：登录 shell 的子进程一并退场。
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		if !dead {
			<-s.deadCh
		}
		s.mu.Lock()
		ptyFile := s.pty
		s.mu.Unlock()
		if ptyFile != nil {
			_ = ptyFile.Close()
		}
	})
}

// ShellPath 返回会话使用的 shell 程序名（诊断用）。
func (s *Session) ShellPath() string {
	if s.cmd == nil {
		return ""
	}
	return filepath.Base(s.cmd.Path)
}
