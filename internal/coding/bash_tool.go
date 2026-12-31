package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/internal/jobs"
	"github.com/amu/gax/internal/shell"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type bashSession struct {
	s           *Session
	mu          sync.Mutex
	sh          shell.PersistentShell
	shellJobID  message.JobID
	shellLaunch string
	lastCWD     string
	closed      bool
	closeOnce   sync.Once
	closeErr    error
}

type bashTool struct{ b *bashSession }

func newBashSession(s *Session, cwd string) *bashSession {
	return &bashSession{s: s, lastCWD: cwd}
}

func (t *bashTool) Close(ctx context.Context) error {
	return t.b.close(ctx)
}

func (b *bashSession) close(ctx context.Context) error {
	b.closeOnce.Do(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.closed = true
		b.closeErr = b.killShellLocked("session_closed")
	})
	return b.closeErr
}

func (b *bashSession) currentCWD() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lastCWD != "" {
		return b.lastCWD
	}
	return b.s.opts.CWD
}

func (b *bashSession) writeJobPhase(phase string, sum jobs.Summary, proc *shell.ProcessIdentity, exit *int, status string, extraNote string) error {
	rec := jobs.Record{
		Session: b.s.id, Summary: sum, Phase: phase, CommandID: string(sum.ID),
		Process: proc, ExitCode: copyInt(exit), Status: status, Note: extraNote,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return b.s.syncJobRecordFromManager(ctx, rec)
}

func (b *bashSession) shellSummaryLocked(jobID message.JobID, launch string, state jobs.State, ws string) jobs.Summary {
	return jobs.Summary{
		ID: jobID, LaunchID: launch, WorkspaceID: ws,
		Command: "persistent bash shell", Shell: true, State: state, StartedAt: b.s.cfg.Now().UTC(),
	}
}

// killShellLocked terminates the current foreground shell process group and
// Syncs its terminal supervision record (when still owned by this session).
func (b *bashSession) killShellLocked(reason string) error {
	if b.sh == nil {
		return nil
	}
	ps := b.sh
	jobID, launch := b.shellJobID, b.shellLaunch
	pid := ps.Identity()
	b.sh = nil
	b.shellJobID = ""
	b.shellLaunch = ""
	killCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := ps.Kill(killCtx)
	cancel()
	var writeErr error
	if jobID != "" {
		sum := b.shellSummaryLocked(jobID, launch, jobs.StateCanceled, "")
		sum.WorkspaceID = b.metaWS()
		writeErr = b.writeJobPhase("terminal", sum, &pid, nil, "canceled", reason)
	}
	return errors.Join(err, writeErr)
}

func (b *bashSession) metaWS() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _ := call(ctx, b.s, func(c *coordinator) (string, error) { return c.workspaceID, nil })
	return ws
}

func (b *bashSession) ensureShellLocked(ctx context.Context) (shell.PersistentShell, error) {
	if b.closed {
		return nil, session.ErrClosed
	}
	if b.sh != nil && b.sh.Alive() {
		return b.sh, nil
	}
	b.sh = nil
	cwd := b.lastCWD
	if cwd == "" {
		cwd = b.s.opts.CWD
	}
	origin, _ := b.s.jobOrigin(ctx)
	jobID := message.JobID(b.s.cfg.NewID("job"))
	launchID := b.s.cfg.NewID("launch")
	sum := jobs.Summary{
		ID: jobID, LaunchID: launchID, WorkspaceID: origin.ws,
		Command: "persistent bash shell", Shell: true, State: jobs.StateStarting, StartedAt: b.s.cfg.Now().UTC(),
	}
	if err := b.writeJobPhase("starting", sum, nil, nil, "", ""); err != nil {
		return nil, err
	}
	ps, err := shell.StartPersistent(ctx, shell.SpawnOptions{
		CWD: cwd, LaunchID: launchID,
		OnRunning: func(pid shell.ProcessIdentity) error {
			rSum := sum
			rSum.State = jobs.StateRunning
			return b.writeJobPhase("running", rSum, &pid, nil, "running", "")
		},
	})
	if err != nil {
		_ = b.writeJobPhase("resolved", sum, nil, nil, "", "shell launch aborted before gate release")
		return nil, err
	}
	b.sh = ps
	b.shellJobID = jobID
	b.shellLaunch = launchID
	if ps.CWD() != "" {
		b.lastCWD = ps.CWD()
	}
	return ps, nil
}

type bashArgs struct {
	Command   string  `json:"command"`
	Mode      string  `json:"mode"`
	Timeout   float64 `json:"timeout"`
	OnTimeout string  `json:"onTimeout"`
}

func decodeBashArgs(raw string) (bashArgs, error) {
	var a bashArgs
	dec := json.NewDecoder(bytes.NewBufferString(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return a, err
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return a, errors.New("trailing JSON")
	}
	if strings.TrimSpace(a.Command) == "" {
		return a, errors.New("command is required")
	}
	switch a.Mode {
	case "", "foreground", "background", "service":
	default:
		return a, errors.New("mode must be foreground, background or service")
	}
	if a.Timeout < 0 {
		return a, errors.New("timeout must be non-negative seconds")
	}
	switch a.OnTimeout {
	case "", "background", "terminate":
	default:
		return a, errors.New("onTimeout must be background or terminate")
	}
	return a, nil
}

type bashOrigin struct {
	run  message.RunID
	leaf message.EntryID
	cwd  string
	ws   string
}

func (s *Session) jobOrigin(ctx context.Context) (bashOrigin, error) {
	return call(ctx, s, func(c *coordinator) (bashOrigin, error) {
		o := bashOrigin{leaf: c.stamp.View.Leaf, cwd: c.meta.CWD, ws: c.workspaceID}
		if c.active != nil {
			o.run = c.active.id
		}
		return o, nil
	})
}

func (t *bashTool) Execute(ctx context.Context, inv tool.Invocation, progress func(tool.Progress) error) (message.Result, error) {
	a, err := decodeBashArgs(inv.Call.Arguments)
	if err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "invalid_arguments: " + err.Error()}, nil
	}
	if progress == nil {
		progress = func(tool.Progress) error { return nil }
	}
	switch a.Mode {
	case "background":
		return t.executeJob(ctx, inv, a, false, progress)
	case "service":
		return t.executeJob(ctx, inv, a, true, progress)
	default:
		return t.executeForeground(ctx, inv, a, progress)
	}
}

func (t *bashTool) executeJob(ctx context.Context, inv tool.Invocation, a bashArgs, service bool, progress func(tool.Progress) error) (message.Result, error) {
	s := t.b.s
	if s.jobsSvc == nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "jobs unavailable"}, nil
	}
	origin, err := s.jobOrigin(ctx)
	if err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultCanceled, Text: "run_canceled"}, nil
	}
	cwd := t.b.currentCWD()
	hold := s.getToolHold(inv.Batch, inv.Ordinal)
	var releaseGate func()
	if !service && hold != nil {
		releaseGate = hold.release
	}
	sum, err := s.jobsSvc.StartBackground(ctx, jobs.StartSpec{
		SessionID: s.id, CWD: cwd, WorkspaceID: origin.ws,
		Command: a.Command, OriginRun: origin.run, OriginLeaf: origin.leaf,
		Service: service, ReleaseGate: releaseGate,
	})
	if err != nil {
		if errors.Is(err, jobs.ErrQuota) {
			return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "job_quota_exhausted: 后台作业名额已满，未启动进程"}, nil
		}
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "background launch failed before execution: " + err.Error()}, nil
	}
	if hold != nil {
		hold.transferred.Store(true)
	}
	_ = progress(tool.Progress{SideEffectStarted: true, Summary: "job started " + string(sum.ID)})
	kindLabel := "后台作业"
	if service {
		kindLabel = "常驻服务"
	}
	return message.Result{
		For: inv.Call.ID, Status: message.ResultOK,
		Text: fmt.Sprintf("已启动%s（JobID=%s）。该回执仅证明已启动，不代表命令就绪或成功。", kindLabel, sum.ID),
	}, nil
}

func formatBashResult(res shell.CommandResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "exit_code=%d\ncwd=%s\n", res.ExitCode, res.PWD)
	if res.Stdout != "" {
		sb.WriteString("stdout:\n")
		sb.WriteString(res.Stdout)
		if !strings.HasSuffix(res.Stdout, "\n") {
			sb.WriteByte('\n')
		}
	}
	if res.Stderr != "" {
		sb.WriteString("stderr:\n")
		sb.WriteString(res.Stderr)
		if !strings.HasSuffix(res.Stderr, "\n") {
			sb.WriteByte('\n')
		}
	}
	if res.Truncated {
		sb.WriteString("[output truncated]\n")
	}
	if res.Stdout == "" && res.Stderr == "" {
		sb.WriteString("(no output)\n")
	}
	return sb.String()
}

func (b *bashSession) terminateForegroundLocked(inv tool.Invocation, sum jobs.Summary, procID shell.ProcessIdentity, resCh <-chan shell.CommandResult, reason string) message.Result {
	// Shell is killed and reaped before recording terminal.
	_ = b.killShellLocked(reason)
	var exit *int
	select {
	case res, ok := <-resCh:
		if ok {
			exit = &res.ExitCode
		}
	default:
	}
	// Give helper-exit driven foreground failure a brief chance to publish result.
	if exit == nil {
		t := time.NewTimer(500 * time.Millisecond)
		defer t.Stop()
		select {
		case res, ok := <-resCh:
			if ok {
				exit = &res.ExitCode
			}
		case <-t.C:
		}
	}
	if err := b.writeJobPhase("terminal", sum, &procID, exit, "canceled", reason); err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultUnknown, Text: "process termination exit not durably recorded: " + err.Error()}
	}
	return message.Result{For: inv.Call.ID, Status: message.ResultCanceled, Text: reason + "：已终止并回收进程组，旧 Shell 内的目录/变量状态已重置，绝不重发命令。"}
}

func (t *bashTool) executeForeground(ctx context.Context, inv tool.Invocation, a bashArgs, progress func(tool.Progress) error) (message.Result, error) {
	b := t.b
	s := b.s
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "session shell closed"}, nil
	}
	ps, err := b.ensureShellLocked(ctx)
	if err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "shell start failed: " + err.Error()}, nil
	}
	origin, err := s.jobOrigin(ctx)
	if err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultCanceled, Text: "run_canceled"}, nil
	}
	cmdJobID := message.JobID(s.cfg.NewID("job"))
	cmdLaunch := s.cfg.NewID("launch")
	startedAt := s.cfg.Now().UTC()
	cmdSummary := func(state jobs.State) jobs.Summary {
		return jobs.Summary{
			ID: cmdJobID, LaunchID: cmdLaunch, WorkspaceID: origin.ws,
			OriginRun: origin.run, OriginLeaf: origin.leaf,
			Command: a.Command, State: state, StartedAt: startedAt,
		}
	}
	if err := b.writeJobPhase("starting", cmdSummary(jobs.StateStarting), nil, nil, "", ""); err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "job starting record failed to sync: " + err.Error()}, nil
	}
	procID := ps.Identity()
	fg, err := ps.StartCommand(string(cmdJobID), a.Command, func() error {
		return b.writeJobPhase("running", cmdSummary(jobs.StateRunning), &procID, nil, "running", "")
	})
	if err != nil {
		_ = b.writeJobPhase("resolved", cmdSummary(jobs.StateResolved), &procID, nil, "", "command was not dispatched to shell")
		return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: "command not dispatched: " + err.Error()}, nil
	}
	timeout := 120 * time.Second
	if a.Timeout > 0 {
		timeout = time.Duration(a.Timeout * float64(time.Second))
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	resCh := fg.Result()
	select {
	case res := <-resCh:
		if res.PWD != "" {
			b.lastCWD = res.PWD
		}
		status := "completed"
		rStatus := message.ResultOK
		st := jobs.StateCompleted
		if res.ExitCode != 0 {
			status = "failed"
			rStatus = message.ResultError
			st = jobs.StateFailed
		}
		sSum := cmdSummary(st)
		if err := b.writeJobPhase("terminal", sSum, &procID, &res.ExitCode, status, ""); err != nil {
			return message.Result{For: inv.Call.ID, Status: message.ResultUnknown, Text: "command finished but terminal record failed to sync: " + err.Error()}, nil
		}
		_ = progress(tool.Progress{SideEffectStarted: true, Summary: "command completed"})
		return message.Result{For: inv.Call.ID, Status: rStatus, Text: formatBashResult(res)}, nil
	case <-ctx.Done():
		return b.terminateForegroundLocked(inv, cmdSummary(jobs.StateCanceled), procID, resCh, "run_canceled"), nil
	case <-timer.C:
		onTimeout := a.OnTimeout
		if onTimeout == "" {
			onTimeout = "background"
		}
		if onTimeout == "terminate" {
			out := b.terminateForegroundLocked(inv, cmdSummary(jobs.StateCanceled), procID, resCh, "timeout_terminate")
			out.Text = "命令超时已终止（terminate）并回收进程组，未重发。\n" + out.Text
			if out.Status != message.ResultUnknown {
				out.Status = message.ResultError
			}
			return out, nil
		}
		// Hand old shell and command over to jobs; workspace gate hold transfers
		// with them until old process group exits and terminal record Syncs.
		lastCWD := ps.CWD()
		hold := s.getToolHold(inv.Batch, inv.Ordinal)
		releaseGate := func() {
			if hold != nil {
				hold.release()
			}
		}
		sum, adErr := s.jobsSvc.AdoptForeground(context.Background(), jobs.AdoptSpec{
			SessionID: s.id, WorkspaceID: origin.ws, Command: a.Command,
			JobID: cmdJobID, LaunchID: cmdLaunch, OriginRun: origin.run, OriginLeaf: origin.leaf,
			Process: procID, StartedAt: startedAt, ShellProc: ps, Run: fg, ReleaseGate: releaseGate,
		})
		if adErr != nil {
			out := b.terminateForegroundLocked(inv, cmdSummary(jobs.StateCanceled), procID, resCh, "handoff_failed")
			if errors.Is(adErr, jobs.ErrQuota) {
				out.Text = "命令超时，但后台作业名额已满，已按 terminate 终止并回收（未重发，未返回 JobID）。"
			} else {
				out.Status = message.ResultUnknown
				out.Text = "命令超时且移交后台记录未确认保存，已终止进程组并标待核实（未重发）：" + adErr.Error()
			}
			return out, nil
		}
		if hold != nil {
			hold.transferred.Store(true)
		}
		// Old shell now belongs to jobs; clear local pointer before spawning new shell.
		b.sh = nil
		b.shellJobID = ""
		b.shellLaunch = ""
		b.lastCWD = lastCWD
		newShellReady := true
		if _, spErr := b.ensureShellLocked(context.Background()); spErr != nil {
			newShellReady = false
		}
		_ = progress(tool.Progress{SideEffectStarted: true, Summary: "handed off to job " + string(sum.ID)})
		shellState := "新持久 Shell 已就绪（执行仍须等资源门）"
		if !newShellReady {
			shellState = "新前台命令将按需建立干净持久 Shell（本次建立失败）"
		}
		text := fmt.Sprintf("命令已转后台（JobID=%s）；%s，目录已恢复为 %s，原 Shell 内的环境变量/函数/别名未迁移（需要时请重新 export）。",
			sum.ID, shellState, lastCWD)
		return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: text}, nil
	}
}
