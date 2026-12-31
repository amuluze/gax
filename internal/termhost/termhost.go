// Package termhost manages user terminal PTY processes backed by the pure-Go
// internal/term screen model. It is independent from Agent sessions and Agent
// background jobs: terminating a user terminal never signals Agent processes.
package termhost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"

	"github.com/amu/gax/internal/term"
	"github.com/creack/pty"
)

// ErrAlreadyRunning is returned by Restart while the shell process is still alive.
var ErrAlreadyRunning = errors.New("termhost: shell is still running")

// DefaultScrollback matches .docs/design/desktop.md §5.4 (General → Terminal card, 10000 lines).
const DefaultScrollback = 10000

// Config configures one user terminal session for a workspace directory.
type Config struct {
	CWD        string
	Shell      string // default $SHELL, then /bin/zsh, /bin/bash, /bin/sh
	Cols       int
	Rows       int
	Scrollback int
}

// RowSnapshot is an owned copy of one visible row (Cells slice is a copy).
type RowSnapshot struct {
	Cells   []term.Cell
	ID      uint64
	Version uint32
	Used    int
	Wrapped bool
}

// Snapshot is a point-in-time, owned view of a terminal's visible grid.
type Snapshot struct {
	Cols       int
	Rows       int
	Lines      []RowSnapshot
	Cursor     term.Cursor
	Title      string
	Version    uint64
	Revision   uint64 // monotonic across Write/Resize/Scroll/Marked/exit/restart, unlike per-emulator Version
	Exited     bool
	ExitCode   int
	ViewOffset int
	Scrollback int
	Marked     string
}

// Session is one workspace's login-shell PTY and its screen model. The PTY is
// read continuously in a background goroutine regardless of UI visibility.
type Session struct {
	mu      sync.Mutex
	writeMu sync.Mutex

	cfg    Config
	shell  string
	term   *term.Terminal
	ptmx   *os.File
	cmd    *exec.Cmd
	pgpid  int
	gen    uint64
	exited bool
	code   int
	closed bool

	// marked holds uncommitted IME preedit text for display only (never in PTY).
	marked string

	rev       uint64
	doneCh    chan struct{}
	notifyCh  chan struct{}
	closeOnce sync.Once
	exitedCh  chan struct{}
}

// New creates a terminal session and starts its login shell.
func New(cfg Config) (*Session, error) {
	if cfg.Cols <= 0 {
		cfg.Cols = 80
	}
	if cfg.Rows <= 0 {
		cfg.Rows = 24
	}
	if cfg.Scrollback <= 0 {
		cfg.Scrollback = DefaultScrollback
	}
	sh := resolveShell(cfg.Shell)
	s := &Session{
		cfg:      cfg,
		shell:    sh,
		notifyCh: make(chan struct{}, 1),
		doneCh:   make(chan struct{}),
		exitedCh: make(chan struct{}),
	}
	s.term = s.newEmulator()
	if err := s.startShell(); err != nil {
		return nil, err
	}
	return s, nil
}

func resolveShell(preferred string) string {
	candidates := []string{preferred, os.Getenv("SHELL"), "/bin/zsh", "/bin/bash", "/bin/sh"}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return "/bin/sh"
}

func (s *Session) newEmulator() *term.Terminal {
	t := term.New(s.cfg.Cols, s.cfg.Rows, s.cfg.Scrollback)
	t.SetReply(func(p []byte) {
		// VT query replies go straight back to this terminal's PTY.
		_ = s.writePTY(p)
	})
	return t
}

func cleanTermEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+3)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "TERM=") || strings.HasPrefix(kv, "COLORTERM=") || strings.HasPrefix(kv, "TERM_PROGRAM=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TERM=xterm-256color", "COLORTERM=truecolor", "TERM_PROGRAM=gax")
}

func (s *Session) startShell() error {
	cmd := exec.Command(s.shell, "-l")
	cmd.Dir = s.cfg.CWD
	cmd.Env = cleanTermEnv(os.Environ())
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(s.cfg.Cols), Rows: uint16(s.cfg.Rows)})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.cmd = cmd
	s.ptmx = f
	s.pgpid = cmd.Process.Pid
	s.gen++
	s.rev++
	gen := s.gen
	s.exited = false
	s.code = 0
	exitedCh := make(chan struct{})
	s.exitedCh = exitedCh
	done := make(chan struct{})
	s.doneCh = done
	s.mu.Unlock()

	go s.readLoop(f, cmd, gen, done, exitedCh)
	return nil
}

func (s *Session) readLoop(f *os.File, cmd *exec.Cmd, gen uint64, done chan struct{}, exitedCh chan struct{}) {
	defer close(done)
	buf := make([]byte, 32*1024)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.term.Write(buf[:n])
			s.rev++
			s.mu.Unlock()
			s.signalChange()
		}
		if err != nil {
			break
		}
	}
	s.mu.Lock()
	_ = f.Close()
	s.mu.Unlock()
	code := 0
	if err := cmd.Wait(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = 1
		}
	}
	s.mu.Lock()
	if s.gen == gen {
		s.exited = true
		s.code = code
		s.rev++
	}
	s.mu.Unlock()
	s.signalChange()
	close(exitedCh)
}

func (s *Session) signalChange() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

// Notify returns a channel that receives a token when the grid or exit state changes.
func (s *Session) Notify() <-chan struct{} { return s.notifyCh }

// ExitedCh closes when the current shell process exits.
func (s *Session) ExitedCh() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitedCh
}

func (s *Session) writePTY(p []byte) error {
	if len(p) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	f, closed, exited := s.ptmx, s.closed, s.exited
	s.mu.Unlock()
	if f == nil || closed || exited {
		return errors.New("termhost: terminal shell is not running")
	}
	_, err := f.Write(p)
	return err
}

// WriteKey encodes a non-IME key event according to current terminal modes and sends it to the PTY.
func (s *Session) WriteKey(ev term.KeyEvent) error {
	s.mu.Lock()
	flags := s.term.KeyboardFlags()
	mok := s.term.ModifyOtherKeys()
	appCursor := s.term.Modes().AppCursorKeys
	s.mu.Unlock()
	var b []byte
	if ev.Release {
		// Release events only matter when kitty keyboard enhancement is active;
		// EncodeKeyEvent handles press events on macOS user shells.
		return nil
	}
	b = term.EncodeKeyEventWithModifyOtherKeys(ev, flags, mok, appCursor, '\x7f')
	return s.writePTY(b)
}

// CommitText writes committed IME or typed text directly to the PTY. Uncommitted
// preedit text is never passed to CommitText.
func (s *Session) CommitText(text string) error {
	if text == "" {
		return nil
	}
	return s.writePTY([]byte(text))
}

// PasteText writes clipboard text to the PTY, honoring bracketed-paste mode.
func (s *Session) PasteText(text string) error {
	if text == "" {
		return nil
	}
	s.mu.Lock()
	bp := s.term.Modes().BracketedPaste
	s.mu.Unlock()
	// Normalize newlines to carriage return as terminals deliver pasted lines.
	b := make([]byte, 0, len(text)+16)
	for i := 0; i < len(text); i++ {
		if text[i] == '\r' {
			continue
		}
		if text[i] == '\n' {
			b = append(b, '\r')
		} else {
			b = append(b, text[i])
		}
	}
	if bp {
		out := make([]byte, 0, len(b)+12)
		out = append(out, "\x1b[200~"...)
		out = append(out, b...)
		out = append(out, "\x1b[201~"...)
		b = out
	}
	return s.writePTY(b)
}

// Resize updates both the emulator grid and the kernel PTY window size.
func (s *Session) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	s.mu.Lock()
	oldCols, oldRows := s.term.Size()
	s.cfg.Cols, s.cfg.Rows = cols, rows
	s.term.Resize(cols, rows)
	if oldCols != cols || oldRows != rows {
		s.rev++
	}
	f := s.ptmx
	exited := s.exited || s.closed
	if f != nil && !exited {
		// Serialize with readLoop/killShell closing the PTY file descriptor.
		_ = pty.Setsize(f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	}
	s.mu.Unlock()
	s.signalChange()
}

// Scroll scrolls the view by lines (positive toward older output).
func (s *Session) Scroll(lines int) {
	s.mu.Lock()
	if s.term.Scroll(lines) {
		s.rev++
	}
	s.mu.Unlock()
	s.signalChange()
}

// SetMarked records the uncommitted IME preedit for local overlay drawing only.
func (s *Session) SetMarked(marked string) {
	s.mu.Lock()
	if s.marked != marked {
		s.marked = marked
		s.rev++
	}
	s.mu.Unlock()
	s.signalChange()
}

// Snapshot returns an owned copy of the visible grid and state.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.term
	cols, rows := t.Size()
	vrows := t.ViewRows()
	lines := make([]RowSnapshot, vrows)
	for i := 0; i < vrows; i++ {
		r := t.Row(i)
		cells := make([]term.Cell, len(r.Cells))
		copy(cells, r.Cells)
		lines[i] = RowSnapshot{Cells: cells, ID: r.ID, Version: r.Version, Used: r.Used, Wrapped: r.Wrapped}
	}
	return Snapshot{
		Cols:       cols,
		Rows:       rows,
		Lines:      lines,
		Cursor:     t.Cursor(),
		Title:      t.Title(),
		Version:    t.Version(),
		Revision:   s.rev,
		Exited:     s.exited,
		ExitCode:   s.code,
		ViewOffset: t.ViewOffset(),
		Scrollback: t.Scrollback(),
		Marked:     s.marked,
	}
}

// Restart starts a fresh login shell after an exit. It refuses while running
// and never overwrites an active shell.
func (s *Session) Restart() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("termhost: terminal session is closed")
	}
	if !s.exited {
		s.mu.Unlock()
		return ErrAlreadyRunning
	}
	s.term = s.newEmulator()
	s.marked = ""
	s.rev++
	s.mu.Unlock()
	return s.startShell()
}

// Terminate kills only this user shell's process group and waits for the PTY
// reader to reap it. It never signals Agent processes. Restart remains allowed.
func (s *Session) Terminate(ctx context.Context) error {
	return s.killShell(ctx)
}

func (s *Session) killShell(ctx context.Context) error {
	s.mu.Lock()
	pgpid, f, done := s.pgpid, s.ptmx, s.doneCh
	alreadyExited := s.exited
	s.mu.Unlock()
	if alreadyExited {
		return nil
	}
	if pgpid > 0 {
		_ = syscall.Kill(-pgpid, syscall.SIGKILL)
	}
	if f != nil {
		s.mu.Lock()
		_ = f.Close()
		s.mu.Unlock()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Close terminates the shell (if still running) and marks the session closed.
// Safe to call multiple times.
func (s *Session) Close(ctx context.Context) error {
	var err error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		err = s.killShell(ctx)
	})
	return err
}

// WaitExit blocks until the current shell exits or ctx expires.
func (s *Session) WaitExit(ctx context.Context) error {
	ch := s.ExitedCh()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
