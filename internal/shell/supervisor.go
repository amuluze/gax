package shell

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Supervisor ExtraFiles layout in the re-exec helper (child fd = index + 3):
//   fd 3  (idx 0): config JSON pipe read end (helper reads helperConfig, EOF)
//   fd 4  (idx 1): liveness pipe read end (gax parent holds write end exclusively; EOF => kill group)
//   fd 5  (idx 2): status event pipe write end (helper -> parent newline-delimited JSON events)
//   fd 6  (idx 3): command pipe read end (parent -> helper: "KILL\n" requests verified group kill)
//   fd 7  (idx 4): startup gate pipe read end (helper passes as target child fd 4)
//   fd 8  (idx 5): target stdout pipe write end (helper assigns target fd 1, then closes its copy)
//   fd 9  (idx 6): target stderr pipe write end (helper assigns target fd 2, then closes its copy)
//   fd 10 (idx 7): target stdin pipe read end (helper assigns target fd 0, then closes its copy)
//   fd 11 (idx 8): persistent-only target control pipe write end (helper passes as target fd 3)
//
// Target child FD layout (both modes):
//   fd 0/1/2: stdin/stdout/stderr pipes from parent
//   fd 3: persistent = control write pipe (END frames); one-shot = /dev/null
//   fd 4: startup gate read end (closed by wrapper after reading the go line)

const (
	helperEnvFlag = "GAX_SHELL_SUPERVISOR"
	supervisorCmd = "KILL\n"

	fdCfgR    = 3
	fdLiveR   = 4
	fdStatusW = 5
	fdCmdR    = 6
	fdGateR   = 7
	fdOutW    = 8
	fdErrW    = 9
	fdStdinR  = 10
	fdCtlW    = 11
)

type helperConfig struct {
	Mode     string   `json:"mode"` // "persistent" or "oneshot"
	CWD      string   `json:"cwd"`
	Env      []string `json:"env"`
	Command  string   `json:"command"` // one-shot user command
	LaunchID string   `json:"launchId"`
}

type helperEvent struct {
	Type          string `json:"type"` // spawned / exit / error
	PID           int    `json:"pid,omitempty"`
	PGID          int    `json:"pgid,omitempty"`
	BirthTime     string `json:"birthTime,omitempty"`
	BootID        string `json:"bootId,omitempty"`
	LaunchID      string `json:"launchId,omitempty"`
	SupervisorPID int    `json:"supervisorPid,omitempty"`
	ExitCode      int    `json:"exitCode,omitempty"`
	Reaped        bool   `json:"reaped,omitempty"`
	Error         string `json:"error,omitempty"`
}

func init() {
	if os.Getenv(helperEnvFlag) == "1" {
		os.Exit(runSupervisor())
	}
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// runSupervisor is executed inside the short-lived re-exec helper process.
// It never runs the test harness or host main (init exits immediately with its code).
func runSupervisor() int {
	cfgFile := os.NewFile(fdCfgR, "cfg")
	var cfg helperConfig
	if cfgFile == nil {
		return 2
	}
	err := json.NewDecoder(cfgFile).Decode(&cfg)
	cfgFile.Close()

	statusW := os.NewFile(fdStatusW, "status")
	if statusW == nil {
		return 2
	}
	defer statusW.Close()
	var evMu sync.Mutex
	sendEvent := func(ev helperEvent) {
		b, mErr := json.Marshal(ev)
		if mErr != nil {
			return
		}
		b = append(b, '\n')
		evMu.Lock()
		_, _ = statusW.Write(b)
		evMu.Unlock()
	}
	if err != nil {
		sendEvent(helperEvent{Type: "error", Error: "config decode: " + err.Error()})
		return 2
	}

	liveR := os.NewFile(fdLiveR, "live")
	cmdR := os.NewFile(fdCmdR, "cmd")
	gateR := os.NewFile(fdGateR, "gate")
	outW := os.NewFile(fdOutW, "outw")
	errW := os.NewFile(fdErrW, "errw")
	stdinR := os.NewFile(fdStdinR, "stdinr")
	if liveR == nil || cmdR == nil || gateR == nil || outW == nil || errW == nil || stdinR == nil {
		sendEvent(helperEvent{Type: "error", Error: "missing helper pipe descriptors"})
		return 2
	}
	defer liveR.Close()
	defer cmdR.Close()

	killCh := make(chan struct{}, 1)
	signalKill := func() {
		select {
		case killCh <- struct{}{}:
		default:
		}
	}
	// Liveness pipe EOF means parent died or requested Kill. The liveness read fd is
	// never passed to the target child; only gax parent holds its write end.
	go func() {
		buf := make([]byte, 16)
		for {
			if _, rErr := liveR.Read(buf); rErr != nil {
				signalKill()
				return
			}
		}
	}()
	go func() {
		buf := make([]byte, 64)
		for {
			n, rErr := cmdR.Read(buf)
			if n > 0 && strings.Contains(string(buf[:n]), "KILL") {
				signalKill()
				return
			}
			if rErr != nil {
				return
			}
		}
	}()

	var targetArgs []string
	var ctlWFile *os.File
	if cfg.Mode == "persistent" {
		ctlWFile = os.NewFile(fdCtlW, "ctlw")
		if ctlWFile == nil {
			sendEvent(helperEvent{Type: "error", Error: "missing control write fd"})
			return 2
		}
		// Gate checked before bash reads any command from stdin; options applied via first stdin line.
		wrapper := "IFS= read -r _gax_gate <&4 || exit 125; exec 4<&-; exec /bin/bash --noprofile --norc"
		targetArgs = []string{"/bin/bash", "--noprofile", "--norc", "-c", wrapper}
	} else {
		b64 := base64.StdEncoding.EncodeToString([]byte(cfg.Command))
		wrapper := "IFS= read -r _gax_gate <&4 || exit 125; exec 4<&-; eval \"$(printf %s " + shQuote(b64) + " | base64 -d)\""
		targetArgs = []string{"/bin/bash", "--noprofile", "--norc", "-c", wrapper}
	}

	target := exec.Command(targetArgs[0], targetArgs[1:]...)
	target.Dir = cfg.CWD
	target.Env = cfg.Env
	target.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	target.Stdin = stdinR
	target.Stdout = outW
	target.Stderr = errW
	var devNull *os.File
	if cfg.Mode == "persistent" {
		target.ExtraFiles = []*os.File{ctlWFile, gateR} // child fd 3 = ctlW, fd 4 = gateR
	} else {
		devNull, _ = os.Open("/dev/null")
		if devNull == nil {
			sendEvent(helperEvent{Type: "error", Error: "cannot open /dev/null"})
			return 2
		}
		target.ExtraFiles = []*os.File{devNull, gateR} // child fd 3 = /dev/null, fd 4 = gateR
	}

	if err := target.Start(); err != nil {
		if ctlWFile != nil {
			ctlWFile.Close()
		}
		if devNull != nil {
			devNull.Close()
		}
		sendEvent(helperEvent{Type: "error", Error: "spawn bash: " + err.Error()})
		return 1
	}
	// Target holds its own dup'd descriptors; drop helper's copies immediately so
	// target exit / pipe EOF semantics are not distorted by helper-held handles.
	gateR.Close()
	stdinR.Close()
	outW.Close()
	errW.Close()
	if ctlWFile != nil {
		ctlWFile.Close()
	}
	if devNull != nil {
		devNull.Close()
	}

	pid := target.Process.Pid
	pgid := pid
	if p, gErr := syscall.Getpgid(pid); gErr == nil && p > 0 {
		pgid = p
	}
	sendEvent(helperEvent{
		Type:          "spawned",
		PID:           pid,
		PGID:          pgid,
		BirthTime:     processBirthTime(pid),
		BootID:        bootID(),
		LaunchID:      cfg.LaunchID,
		SupervisorPID: os.Getpid(),
	})

	stateMu := sync.Mutex{}
	reaped := false
	killGroup := func() {
		stateMu.Lock()
		defer stateMu.Unlock()
		if !reaped {
			// Negative pgid signals only the verified live child's process group, never a bare PID.
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}

	waitCh := make(chan int, 1)
	go func() {
		st, wErr := target.Process.Wait()
		code := -1
		if wErr == nil && st != nil {
			code = st.ExitCode()
		}
		stateMu.Lock()
		reaped = true
		stateMu.Unlock()
		waitCh <- code
	}()

	select {
	case <-killCh:
		killGroup()
		code := <-waitCh
		// Mop up remaining group descendants after main child was reaped.
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		sendEvent(helperEvent{Type: "exit", ExitCode: code, Reaped: true})
		return 0
	case code := <-waitCh:
		// Reap background group descendants (e.g. `sleep 30 & exit 3`) without altering real exit code.
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		sendEvent(helperEvent{Type: "exit", ExitCode: code, Reaped: true})
		return 0
	}
}

// supervisor is the gax parent's handle on one re-exec helper and its managed child.
type supervisor struct {
	cmd   *exec.Cmd
	ident ProcessIdentity

	liveW *os.File
	cmdW  *os.File
	gateW *os.File

	stdinW *os.File // persistent command input (parent-owned)
	outR   *os.File // target stdout read end
	errR   *os.File // target stderr read end
	ctlR   *os.File // persistent control read end (nil for one-shot)

	spawnedCh  chan helperEvent
	exited     chan struct{}
	helperDone chan struct{}

	exitOnce sync.Once
	exitMu   sync.Mutex
	exitCode int
	reaped   bool
	lastErr  string

	gateMu    sync.Mutex
	gateClose sync.Once
	killOnce  sync.Once
}

func (s *supervisor) setExit(ev helperEvent) {
	s.exitMu.Lock()
	s.exitCode = ev.ExitCode
	s.reaped = ev.Reaped
	if ev.Error != "" {
		s.lastErr = ev.Error
	}
	s.exitMu.Unlock()
}

func (s *supervisor) signalExited() {
	s.exitOnce.Do(func() { close(s.exited) })
}

func (s *supervisor) exitStatus() (code int, reaped bool, lastErr string) {
	s.exitMu.Lock()
	defer s.exitMu.Unlock()
	return s.exitCode, s.reaped, s.lastErr
}

func (s *supervisor) closeGate() {
	s.gateMu.Lock()
	s.gateClose.Do(func() { _ = s.gateW.Close() })
	s.gateMu.Unlock()
}

func (s *supervisor) openGate() error {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	defer s.gateClose.Do(func() { _ = s.gateW.Close() })
	if _, err := s.gateW.Write([]byte("go\n")); err != nil {
		return err
	}
	return nil
}

// kill asks the helper to SIGKILL the verified process group and waits for helper
// reap evidence (bounded by ctx). Never signals a bare PID directly.
func (s *supervisor) kill(ctx context.Context) error {
	s.killOnce.Do(func() {
		s.closeGate()
		_, _ = s.cmdW.Write([]byte(supervisorCmd))
		_ = s.liveW.Close() // liveness EOF also triggers helper group kill
	})
	select {
	case <-s.exited:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.helperDone:
		_ = s.cmdW.Close()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *supervisor) closeParentFiles() {
	if s.stdinW != nil {
		_ = s.stdinW.Close()
	}
	if s.ctlR != nil {
		_ = s.ctlR.Close()
	}
	if s.outR != nil {
		_ = s.outR.Close()
	}
	if s.errR != nil {
		_ = s.errR.Close()
	}
	_ = s.liveW.Close()
	_ = s.cmdW.Close()
	s.closeGate()
}

// spawnSupervised starts the re-exec helper (NOT bash directly) and wires pipes.
// Target bash is spawned only by the helper and stays blocked at its fd 4 startup gate.
func spawnSupervised(cfg helperConfig) (*supervisor, error) {
	if cfg.LaunchID == "" {
		cfg.LaunchID = randHex(16)
	}
	persistent := cfg.Mode == "persistent"

	cfgR, cfgW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	liveR, liveW, err := os.Pipe()
	if err != nil {
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	statusR, statusW, err := os.Pipe()
	if err != nil {
		liveR.Close()
		liveW.Close()
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	cmdR, cmdW, err := os.Pipe()
	if err != nil {
		statusR.Close()
		statusW.Close()
		liveR.Close()
		liveW.Close()
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	gateR, gateW, err := os.Pipe()
	if err != nil {
		cmdR.Close()
		cmdW.Close()
		statusR.Close()
		statusW.Close()
		liveR.Close()
		liveW.Close()
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		gateR.Close()
		gateW.Close()
		cmdR.Close()
		cmdW.Close()
		statusR.Close()
		statusW.Close()
		liveR.Close()
		liveW.Close()
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		gateR.Close()
		gateW.Close()
		cmdR.Close()
		cmdW.Close()
		statusR.Close()
		statusW.Close()
		liveR.Close()
		liveW.Close()
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		errR.Close()
		errW.Close()
		outR.Close()
		outW.Close()
		gateR.Close()
		gateW.Close()
		cmdR.Close()
		cmdW.Close()
		statusR.Close()
		statusW.Close()
		liveR.Close()
		liveW.Close()
		cfgR.Close()
		cfgW.Close()
		return nil, err
	}
	var ctlR, ctlW *os.File
	if persistent {
		ctlR, ctlW, err = os.Pipe()
		if err != nil {
			stdinR.Close()
			stdinW.Close()
			errR.Close()
			errW.Close()
			outR.Close()
			outW.Close()
			gateR.Close()
			gateW.Close()
			cmdR.Close()
			cmdW.Close()
			statusR.Close()
			statusW.Close()
			liveR.Close()
			liveW.Close()
			cfgR.Close()
			cfgW.Close()
			return nil, err
		}
	}

	extra := []*os.File{cfgR, liveR, statusW, cmdR, gateR, outW, errW, stdinR}
	if persistent {
		extra = append(extra, ctlW)
	}
	exe, err := os.Executable()
	if err != nil {
		closePipeList(extra)
		closePipeList([]*os.File{cfgW, liveW, statusR, cmdW, gateW, outR, errR, stdinW, ctlR, ctlW})
		return nil, err
	}
	// Plain exec.Command (no CommandContext): helper lifecycle is managed via liveness/KILL
	// so cancelling caller ctx never SIGKILLs the supervisor before it cleans the target group.
	cmd := exec.Command(exe)
	cmd.ExtraFiles = extra
	cmd.Env = []string{helperEnvFlag + "=1"}

	s := &supervisor{
		cmd:        cmd,
		liveW:      liveW,
		cmdW:       cmdW,
		gateW:      gateW,
		stdinW:     stdinW,
		outR:       outR,
		errR:       errR,
		ctlR:       ctlR,
		spawnedCh:  make(chan helperEvent, 1),
		exited:     make(chan struct{}),
		helperDone: make(chan struct{}),
	}

	if err := cmd.Start(); err != nil {
		closePipeList(extra)
		closePipeList([]*os.File{cfgW, liveW, statusR, cmdW, gateW, outR, errR, stdinW, ctlR, ctlW})
		return nil, fmt.Errorf("start shell supervisor: %w", err)
	}

	// Parent must drop its copies of helper/target endpoints it does not use.
	closePipeList(extra)
	// Close helper stdin pipe's parent write end copy only for one-shot (no stdin use).
	if !persistent {
		_ = stdinW.Close()
		s.stdinW = nil
	}

	// Send config JSON then close write end (helper decodes until EOF).
	cfgBytes, mErr := json.Marshal(cfg)
	if mErr != nil {
		_ = cfgW.Close()
		_ = s.kill(context.Background())
		s.closeParentFiles()
		return nil, mErr
	}
	cfgBytes = append(cfgBytes, '\n')
	if _, wErr := cfgW.Write(cfgBytes); wErr != nil {
		_ = cfgW.Close()
		_ = s.kill(context.Background())
		s.closeParentFiles()
		return nil, wErr
	}
	_ = cfgW.Close()

	go func() {
		_ = cmd.Wait() // reaps helper process
		close(s.helperDone)
	}()

	go func() {
		sc := bufio.NewScanner(statusR)
		sc.Buffer(make([]byte, 4096), 64*1024)
		defer func() {
			s.signalExited()
			_ = statusR.Close()
		}()
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			var ev helperEvent
			if jErr := json.Unmarshal(line, &ev); jErr != nil {
				continue
			}
			switch ev.Type {
			case "spawned":
				select {
				case s.spawnedCh <- ev:
				default:
				}
			case "exit":
				s.setExit(ev)
				s.signalExited()
			case "error":
				s.setExit(helperEvent{ExitCode: -1, Error: ev.Error})
				s.signalExited()
			}
		}
	}()

	return s, nil
}

func closePipeList(files []*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

// spawnAndGate runs the shared BeforeSpawn -> helper spawn -> spawned event -> OnRunning
// -> gate release state machine. Any failure before gate release guarantees user command
// never executes and the process group is killed & reaped by the helper before returning.
func spawnAndGate(ctx context.Context, opts SpawnOptions, cfg helperConfig, persistent bool) (*supervisor, error) {
	if opts.BeforeSpawn != nil {
		if err := opts.BeforeSpawn(); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg.Mode = "oneshot"
	if persistent {
		cfg.Mode = "persistent"
	}
	cfg.LaunchID = opts.LaunchID
	cfg.Env = CleanEnv(opts.Env)
	cfg.CWD = opts.CWD

	sup, err := spawnSupervised(cfg)
	if err != nil {
		return nil, err
	}

	cleanupErr := func(cause error) (*supervisor, error) {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = sup.kill(cctx)
		sup.closeParentFiles()
		return nil, cause
	}

	var spawned helperEvent
	select {
	case spawned = <-sup.spawnedCh:
	case <-sup.exited:
		_, _, msg := sup.exitStatus()
		if msg == "" {
			msg = "supervisor exited before reporting child spawn"
		}
		return cleanupErr(errors.New(msg))
	case <-ctx.Done():
		return cleanupErr(ctx.Err())
	}

	sup.ident = ProcessIdentity{
		PID:           spawned.PID,
		PGID:          spawned.PGID,
		BirthTime:     spawned.BirthTime,
		BootID:        spawned.BootID,
		LaunchID:      spawned.LaunchID,
		SupervisorPID: spawned.SupervisorPID,
	}

	if opts.OnRunning != nil {
		if err := opts.OnRunning(sup.ident); err != nil {
			return cleanupErr(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return cleanupErr(err)
	}
	select {
	case <-sup.exited:
		_, _, msg := sup.exitStatus()
		if msg == "" {
			msg = "target exited before gate release"
		}
		return cleanupErr(errors.New(msg))
	default:
	}
	if err := sup.openGate(); err != nil {
		return cleanupErr(fmt.Errorf("open startup gate: %w", err))
	}
	return sup, nil
}
