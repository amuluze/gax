package shell

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxCaptureBytes = 8 << 20 // 8 MiB per stream per command / one-shot buffer
	endWindow       = 25 * time.Millisecond
)

// nonblockFIFO wraps an O_RDWR|O_NONBLOCK FIFO fd. Holding O_RDWR in the parent makes
// open non-blocking and keeps writers from seeing SIGPIPE while we drain; completion
// never relies on FIFO EOF. Raw syscall.Read is guarded by mu against close/reuse.
type nonblockFIFO struct {
	mu     sync.Mutex
	fd     int
	closed bool
	stop   chan struct{}
	once   sync.Once
}

func mkFIFO(path string) (*nonblockFIFO, error) {
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return &nonblockFIFO{fd: fd, stop: make(chan struct{})}, nil
}

func (p *nonblockFIFO) close() {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		_ = syscall.Close(p.fd)
		p.mu.Unlock()
		close(p.stop)
	})
}

type fgCommand struct {
	id         string
	outPath    string
	errPath    string
	scriptPath string
	outPipe    *nonblockFIFO
	errPipe    *nonblockFIFO
	start      time.Time
	wg         sync.WaitGroup

	mu        sync.Mutex
	stdout    []byte
	stderr    []byte
	truncated bool

	resultCh     chan CommandResult
	done         chan struct{}
	completeOnce sync.Once
}

type foregroundRun struct{ c *fgCommand }

func (f *foregroundRun) Result() <-chan CommandResult { return f.c.resultCh }

func (f *foregroundRun) Output() (string, string, bool) {
	f.c.mu.Lock()
	defer f.c.mu.Unlock()
	return string(f.c.stdout), string(f.c.stderr), f.c.truncated
}

func (c *fgCommand) append(data []byte, isOut bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	buf := &c.stdout
	if !isOut {
		buf = &c.stderr
	}
	remaining := maxCaptureBytes - len(*buf)
	if remaining <= 0 {
		c.truncated = true
		return
	}
	if len(data) > remaining {
		*buf = append(*buf, data[:remaining]...)
		c.truncated = true
		return
	}
	*buf = append(*buf, data...)
}

func (c *fgCommand) closePipes() {
	if c.outPipe != nil {
		c.outPipe.close()
	}
	if c.errPipe != nil {
		c.errPipe.close()
	}
}

func (c *fgCommand) closeAndDrain() {
	c.closePipes()
	c.wg.Wait()
}

type persistentShell struct {
	sup   *supervisor
	ident ProcessIdentity
	token string
	dir   string

	mu      sync.Mutex
	cwd     string
	alive   bool
	killed  bool
	active  *fgCommand
	cmds    map[string]*fgCommand
	usedIDs map[string]bool

	wmu sync.Mutex // serializes writes to bash stdin

	goneOnce  sync.Once
	killOnce  sync.Once
	killDone  chan struct{}
	killErrMu sync.Mutex
	killErr   error
}

func StartPersistent(ctx context.Context, opts SpawnOptions) (PersistentShell, error) {
	sup, err := spawnAndGate(ctx, opts, helperConfig{}, true)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "gax-shell-")
	if err != nil {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = sup.kill(cctx)
		cancel()
		sup.closeParentFiles()
		return nil, err
	}
	_ = os.Chmod(dir, 0o700)

	cwd := opts.CWD
	if cwd == "" {
		if wd, wErr := os.Getwd(); wErr == nil {
			cwd = wd
		}
	}
	s := &persistentShell{
		sup:      sup,
		ident:    sup.ident,
		token:    randHex(16), // 128-bit channel token, never exposed in command-line args
		dir:      dir,
		cwd:      cwd,
		alive:    true,
		cmds:     make(map[string]*fgCommand),
		usedIDs:  make(map[string]bool),
		killDone: make(chan struct{}),
	}

	// Initialization executes in the target main bash before any user command line.
	initLine := "set +o history; shopt -s expand_aliases; PS1=''; PROMPT_COMMAND=''\n"
	if _, err := io.WriteString(sup.stdinW, initLine); err != nil {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = sup.kill(cctx)
		cancel()
		sup.closeParentFiles()
		_ = os.RemoveAll(dir)
		return nil, err
	}

	go s.readControl()
	go func() {
		<-sup.exited
		s.handleShellGone()
	}()
	return s, nil
}

func (s *persistentShell) Identity() ProcessIdentity { return s.ident }

func (s *persistentShell) CWD() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd
}

func (s *persistentShell) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive && !s.killed
}

func (s *persistentShell) drainFIFO(c *fgCommand, p *nonblockFIFO, isOut bool) {
	defer c.wg.Done()
	buf := make([]byte, 16384)
	for {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return
		}
		n, err := syscall.Read(p.fd, buf)
		p.mu.Unlock()

		if n > 0 {
			c.append(buf[:n], isOut)
			continue
		}
		if err != nil && !errors.Is(err, syscall.EINTR) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EWOULDBLOCK) {
			return
		}
		t := time.NewTimer(2 * time.Millisecond)
		select {
		case <-p.stop:
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (s *persistentShell) StartCommand(cmdID, command string, beforeSend func() error) (ForegroundRun, error) {
	if cmdID == "" {
		cmdID = "cmd-" + randHex(8)
	}
	s.mu.Lock()
	if !s.alive || s.killed {
		s.mu.Unlock()
		return nil, errors.New("shell: persistent shell is not alive")
	}
	if s.active != nil {
		s.mu.Unlock()
		return nil, errors.New("shell: another foreground command is still running")
	}
	if s.usedIDs[cmdID] {
		s.mu.Unlock()
		return nil, fmt.Errorf("shell: cmdID %q already used on this shell", cmdID)
	}
	c := &fgCommand{
		id:       cmdID,
		outPath:  s.dir + "/out-" + randHex(8) + ".fifo",
		errPath:  s.dir + "/err-" + randHex(8) + ".fifo",
		start:    time.Now(),
		resultCh: make(chan CommandResult, 1),
		done:     make(chan struct{}),
	}
	s.active = c // reserve foreground ownership during setup
	s.mu.Unlock()

	cleanupSetup := func() {
		c.closePipes()
		_ = os.Remove(c.outPath)
		_ = os.Remove(c.errPath)
		if c.scriptPath != "" {
			_ = os.Remove(c.scriptPath)
		}
		s.mu.Lock()
		if s.active == c {
			s.active = nil
		}
		delete(s.cmds, cmdID)
		s.mu.Unlock()
	}

	var err error
	c.outPipe, err = mkFIFO(c.outPath)
	if err != nil {
		cleanupSetup()
		return nil, err
	}
	c.errPipe, err = mkFIFO(c.errPath)
	if err != nil {
		cleanupSetup()
		return nil, err
	}
	c.wg.Add(2)
	go s.drainFIFO(c, c.outPipe, true)
	go s.drainFIFO(c, c.errPipe, false)

	b64 := base64.StdEncoding.EncodeToString([]byte(command))
	script := "{ eval \"$(printf %s " + shQuote(b64) + " | base64 -d)\"; } >" + shQuote(c.outPath) + " 2>" + shQuote(c.errPath) + "\n" +
		"_rc=$?\n" +
		"_pwd=$(pwd -P | base64 | tr -d '\\n')\n" +
		"printf '%s:END:%s:%d:%s\\n' " + shQuote(s.token) + " " + shQuote(cmdID) + " \"$_rc\" \"$_pwd\" >&3\n"
	c.scriptPath = s.dir + "/cmd-" + randHex(8) + ".sh"
	if err := os.WriteFile(c.scriptPath, []byte(script), 0o600); err != nil {
		c.closeAndDrain()
		cleanupSetup()
		return nil, err
	}
	_ = os.Chmod(c.scriptPath, 0o600)

	// beforeSend MUST run before any user command bytes are written to shell stdin.
	if beforeSend != nil {
		if err := beforeSend(); err != nil {
			c.closeAndDrain()
			cleanupSetup()
			return nil, err
		}
	}

	s.mu.Lock()
	if !s.alive || s.killed {
		s.mu.Unlock()
		c.closeAndDrain()
		cleanupSetup()
		return nil, errors.New("shell: persistent shell exited before command send")
	}
	s.cmds[cmdID] = c
	s.usedIDs[cmdID] = true
	s.mu.Unlock()

	s.wmu.Lock()
	_, wErr := io.WriteString(s.sup.stdinW, ". "+shQuote(c.scriptPath)+"\n")
	s.wmu.Unlock()
	if wErr != nil {
		s.handleShellGone()
		return nil, wErr
	}
	return &foregroundRun{c: c}, nil
}

func (s *persistentShell) readControl() {
	defer s.sup.ctlR.Close()
	sc := bufio.NewScanner(s.sup.ctlR)
	sc.Buffer(make([]byte, 4096), 1024*1024)
	prefix := s.token + ":END:"
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		rest := line[len(prefix):]
		i := strings.LastIndexByte(rest, ':')
		if i < 0 {
			continue
		}
		pwdB64 := rest[i+1:]
		beforePwd := rest[:i]
		j := strings.LastIndexByte(beforePwd, ':')
		if j < 0 {
			continue
		}
		cmdID := beforePwd[:j]
		rc, cErr := strconv.Atoi(beforePwd[j+1:])
		if cErr != nil {
			continue
		}
		pwdBytes, dErr := base64.StdEncoding.DecodeString(pwdB64)
		if dErr != nil {
			continue
		}
		pwd := strings.TrimRight(string(pwdBytes), "\n")

		s.mu.Lock()
		c := s.cmds[cmdID]
		s.mu.Unlock()
		if c != nil {
			go s.finishCommand(c, rc, pwd, true)
		}
	}
	s.handleShellGone()
}

func (s *persistentShell) finishCommand(c *fgCommand, rc int, pwd string, converge bool) {
	c.completeOnce.Do(func() {
		// Unlink FIFO paths first so no new opener can attach to old command endpoints.
		_ = os.Remove(c.outPath)
		_ = os.Remove(c.errPath)
		if converge {
			t := time.NewTimer(endWindow)
			<-t.C
		}
		c.closeAndDrain()
		if c.scriptPath != "" {
			_ = os.Remove(c.scriptPath)
		}

		c.mu.Lock()
		out := string(c.stdout)
		errS := string(c.stderr)
		trunc := c.truncated
		c.mu.Unlock()

		s.mu.Lock()
		if s.active == c {
			s.active = nil
		}
		delete(s.cmds, c.id)
		if pwd != "" {
			s.cwd = pwd
		}
		resPWD := pwd
		if resPWD == "" {
			resPWD = s.cwd
		}
		s.mu.Unlock()

		res := CommandResult{
			ExitCode:  rc,
			PWD:       resPWD,
			Stdout:    out,
			Stderr:    errS,
			Truncated: trunc,
			Duration:  time.Since(c.start),
		}
		c.resultCh <- res
		close(c.resultCh)
		close(c.done)
	})
}

func (s *persistentShell) handleShellGone() {
	s.goneOnce.Do(func() {
		// Prefer helper Process.Wait() exit code; bounded wait if control EOF won the race.
		select {
		case <-s.sup.exited:
		case <-time.After(2 * time.Second):
		}
		code, _, _ := s.sup.exitStatus()
		s.mu.Lock()
		s.alive = false
		c := s.active
		s.mu.Unlock()
		if c != nil {
			s.finishCommand(c, code, "", false)
		}
	})
}

func (s *persistentShell) Kill(ctx context.Context) error {
	s.killOnce.Do(func() {
		go func() {
			s.mu.Lock()
			s.killed = true
			s.alive = false
			s.mu.Unlock()

			cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := s.sup.kill(cctx)
			cancel()

			s.handleShellGone() // fail any active command once; sup.exited already closed

			s.sup.closeParentFiles()
			_ = os.RemoveAll(s.dir)

			s.killErrMu.Lock()
			s.killErr = err
			s.killErrMu.Unlock()
			close(s.killDone)
		}()
	})
	select {
	case <-s.killDone:
		s.killErrMu.Lock()
		defer s.killErrMu.Unlock()
		return s.killErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
