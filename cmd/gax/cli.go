package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

const (
	exitOK       = 0
	exitTaskFail = 1
	exitBadInput = 2
	exitStopped  = 130
)

func usageText() string {
	return `gax Headless CLI

用法：
  gax print [选项] "任务"          非交互执行一次任务（默认失败关闭审批，不代答）
  gax chat [选项]                  行交互会话（支持 /confirm-target /approve /deny /jobs /cancel /restore 等）
  gax sessions list [选项]         只读列出会话（仅走 Runtime.List）
  gax sessions show <id> [选项]    按 ID 只读展示历史与未决作业（无需原工作目录）
  gax sessions resolve-job <session-id> <job-id> <说明>   离线人工核实未知作业（需交互 yes 确认）
  gax models probe <provider/model> [选项]   只读探测模型能力（上下文窗口 / 最大输出 / 思考档位），stdout 输出 JSON

通用选项：
  --data-dir <路径>        数据根目录（默认 ~/.gax 或 GAX_DATA_DIR）
  --models-file <路径>     models.yml 路径（默认 <DataDir>/models.yml 或 GAX_MODELS_FILE）
  --cwd <路径>             工作目录（默认当前目录；chat --resume 未指定时取保存绑定）
  --enable-workspace       每次打开显式启用当前工作区绑定（不传则不授权工程操作）
  --approval-mode <档位>   yolo | write | always-ask
  --yolo                   仅设置审批档位并打印警告（不授予工作区或外发目标确认）
  --model <provider/id>    显式模型选择（非空时优先）
  --summary-model <provider/id>  显式摘要模型选择（与主模型不同时须单独 /confirm-summary-target 确认）
  --resume <session-id>    按 ID 重开既有会话
  --output-format text|json  仅 print 支持；chat 为交互模式，传入 json 直接报错
`
}

func runHeadless(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usageText())
		return exitBadInput
	}
	switch args[0] {
	case "print":
		return runPrint(args[1:], stdin, stdout, stderr)
	case "chat":
		return runChat(args[1:], stdin, stdout, stderr)
	case "sessions":
		return runSessions(args[1:], stdin, stdout, stderr)
	case "models":
		return runModels(args[1:], stdin, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usageText())
		return exitOK
	default:
		fmt.Fprintf(stderr, "未知子命令 %q\n\n%s", args[0], usageText())
		return exitBadInput
	}
}

func newRandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func envOr(key string) string { return os.Getenv(key) }

type cliCommon struct {
	dataDir       string
	modelsFile    string
	cwd           string
	enableWS      bool
	approvalMode  string
	yolo          bool
	model         string
	summaryModel  string
	resume        string
	confirmTarget string
	outputFormat  string
}

func (c *cliCommon) registerCommon(fs *flag.FlagSet) {
	fs.StringVar(&c.dataDir, "data-dir", envOr("GAX_DATA_DIR"), "")
	fs.StringVar(&c.modelsFile, "models-file", envOr("GAX_MODELS_FILE"), "")
	fs.StringVar(&c.cwd, "cwd", "", "")
	fs.BoolVar(&c.enableWS, "enable-workspace", false, "")
	fs.StringVar(&c.approvalMode, "approval-mode", "", "")
	fs.BoolVar(&c.yolo, "yolo", false, "")
	fs.StringVar(&c.model, "model", "", "")
	fs.StringVar(&c.summaryModel, "summary-model", "", "")
	fs.StringVar(&c.resume, "resume", "", "")
	fs.StringVar(&c.confirmTarget, "confirm-target", "", "")
	fs.StringVar(&c.outputFormat, "output-format", "text", "")
}

func parseFlagSet(fs *flag.FlagSet, args []string, stderr io.Writer) bool {
	fs.SetOutput(io.Discard)
	// Support flags both before and after positional arguments (`gax sessions show <id> --data-dir ...`).
	var flagTokens, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			name := strings.TrimLeft(a, "-")
			hasEq := strings.Contains(name, "=")
			if hasEq {
				name = name[:strings.IndexByte(name, '=')]
			}
			f := fs.Lookup(name)
			if f == nil {
				fmt.Fprintf(stderr, "未知参数 %s\n", a)
				return false
			}
			flagTokens = append(flagTokens, a)
			if !hasEq {
				bf, isBool := f.Value.(interface{ IsBoolFlag() bool })
				if !(isBool && bf.IsBoolFlag()) {
					if i+1 >= len(args) {
						fmt.Fprintf(stderr, "参数 %s 缺少值\n", a)
						return false
					}
					i++
					flagTokens = append(flagTokens, args[i])
				}
			}
			continue
		}
		pos = append(pos, a)
	}
	if err := fs.Parse(append(flagTokens, pos...)); err != nil {
		fmt.Fprintf(stderr, "参数错误: %v\n", err)
		return false
	}
	return true
}

func (c *cliCommon) validApproval() bool {
	switch c.approvalMode {
	case "", string(session.ApprovalYolo), string(session.ApprovalWrite), string(session.ApprovalAlwaysAsk):
		return true
	default:
		return false
	}
}

func (c *cliCommon) newRuntime(ctx context.Context) (sdk.Runtime, error) {
	return sdk.New(ctx, sdk.Options{DataDir: c.dataDir, ModelsFile: c.modelsFile})
}

// resolveOpenCWD applies explicit cwd, saved resume binding, or process cwd.
func resolveOpenCWD(ctx context.Context, r sdk.Runtime, resumeID, flagCWD string) (string, error) {
	if flagCWD != "" {
		abs, err := filepath.Abs(flagCWD)
		return abs, err
	}
	if resumeID != "" {
		rows, err := r.List(ctx, sdk.SessionFilter{IncludeArchived: true})
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			if string(row.ID) == resumeID {
				return row.CWD, nil
			}
		}
		return "", fmt.Errorf("找不到指定会话 %s", resumeID)
	}
	return os.Getwd()
}

func openCLISession(ctx context.Context, r sdk.Runtime, c *cliCommon, interactive bool, cwd string) (session.Session, error) {
	return r.Open(ctx, sdk.OpenOptions{
		CWD: cwd, Resume: message.SessionID(c.resume), Interactive: interactive, Model: c.model,
		SummaryModel: c.summaryModel,
	})
}

// applyPerInvocationAuth applies explicit workspace enablement for THIS open and
// optional approval mode. Saved workspace preferences never auto-authorize.
func applyPerInvocationAuth(ctx context.Context, s session.Session, c *cliCommon, stderr io.Writer) error {
	snap, err := s.Observer().Snapshot(ctx)
	if err != nil {
		return err
	}
	if _, err := s.Config().SetWorkspaceEnabled(ctx, snap.WorkspaceID, c.enableWS && !snap.ReadOnly); err != nil {
		return fmt.Errorf("设置工作区授权失败: %w", err)
	}
	if !c.enableWS {
		fmt.Fprintln(stderr, "提示：未传 --enable-workspace，本次打开不启用工作区工程授权。")
	}
	mode := c.approvalMode
	if c.yolo {
		mode = string(session.ApprovalYolo)
		fmt.Fprintln(stderr, "警告：--yolo 仅放宽审批询问，不授予工作区、外发目标或服务授权。")
	}
	if mode != "" {
		if _, err := s.Config().SetApprovalMode(ctx, session.ApprovalMode(mode)); err != nil {
			return fmt.Errorf("设置审批档位失败: %w", err)
		}
	}
	return nil
}

func printTargetSummary(w io.Writer, snap session.Snapshot) {
	fmt.Fprintf(w, "目标：Provider=%s Model=%s TargetID=%s TargetConfirmed=%v\n", snap.Model.Provider, snap.Model.Model, snap.TargetID, snap.TargetConfirmed)
}

func cancelOrAbortOnSignal(ctx context.Context, s session.Session, promptID message.PromptID, runID message.RunID, accepted bool) {
	if !accepted {
		_ = s.Control().CancelAdmission(ctx, promptID)
		return
	}
	if lr, lerr := s.Control().LookupInput(ctx, promptID); lerr == nil && lr.Run != "" {
		runID = lr.Run
	}
	if runID != "" {
		_, _ = s.Control().Abort(ctx, runID, session.Interrupt)
	}
}

func runPrint(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("print", flag.ContinueOnError)
	var c cliCommon
	c.registerCommon(fs)
	if !parseFlagSet(fs, args, stderr) {
		return exitBadInput
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		fmt.Fprintln(stderr, "用法：gax print [选项] \"任务\"（恰好一个非空任务参数）")
		return exitBadInput
	}
	task := fs.Arg(0)
	if c.outputFormat != "text" && c.outputFormat != "json" {
		fmt.Fprintf(stderr, "未知 --output-format %q（支持 text 或 json）\n", c.outputFormat)
		return exitBadInput
	}
	if !c.validApproval() {
		fmt.Fprintf(stderr, "未知 --approval-mode %q\n", c.approvalMode)
		return exitBadInput
	}

	rootCtx, cancelRoot := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancelRoot()
	r, err := c.newRuntime(rootCtx)
	if err != nil {
		fmt.Fprintf(stderr, "Runtime 初始化失败（配置错误）: %v\n", err)
		return exitBadInput
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = r.Close(cctx)
	}()

	cwd, err := resolveOpenCWD(rootCtx, r, c.resume, c.cwd)
	if err != nil {
		fmt.Fprintf(stderr, "工作目录解析失败: %v\n", err)
		return exitBadInput
	}
	s, err := openCLISession(rootCtx, r, &c, false, cwd)
	if err != nil {
		fmt.Fprintf(stderr, "打开会话失败: %v\n", err)
		return exitBadInput
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Close(cctx)
	}()
	if err := applyPerInvocationAuth(rootCtx, s, &c, stderr); err != nil {
		fmt.Fprintf(stderr, "授权配置失败: %v\n", err)
		return exitBadInput
	}

	snap, err := s.Observer().Snapshot(rootCtx)
	if err != nil {
		fmt.Fprintf(stderr, "读取快照失败: %v\n", err)
		return exitBadInput
	}
	if c.confirmTarget != "" {
		if c.confirmTarget != snap.TargetID {
			fmt.Fprintf(stderr, "--confirm-target 与当前目标 TargetID 不匹配（旧 ID 不能复用）：\n")
			printTargetSummary(stderr, snap)
			return exitBadInput
		}
		if _, err := s.Config().ConfirmTarget(rootCtx, snap.TargetID); err != nil {
			fmt.Fprintf(stderr, "确认目标失败: %v\n", err)
			return exitBadInput
		}
	}
	snap, _ = s.Observer().Snapshot(rootCtx)
	if !snap.TargetConfirmed {
		fmt.Fprintln(stderr, "目标未确认，非交互模式拒绝发送（不授予网络外发许可）：")
		printTargetSummary(stderr, snap)
		fmt.Fprintln(stderr, "核对无误后用 --confirm-target <上面所示 TargetID> 重新执行（只接受精确匹配）。")
		return exitBadInput
	}

	// Stream assistant text to stdout and tool summaries to stderr via subscription.
	subCtx, cancelSub := context.WithCancel(context.Background())
	defer cancelSub()
	sub, err := s.Observer().Subscribe(subCtx, snap.Stamp.At)
	if err != nil {
		fmt.Fprintf(stderr, "订阅事件失败: %v\n", err)
		return exitTaskFail
	}
	defer sub.Close()

	var outMu sync.Mutex
	var streamed strings.Builder
	var wroteText bool
	jsonMode := c.outputFormat == "json"
	runDoneEvent := make(chan struct{})
	var runDoneOnce sync.Once

	go func() {
		for {
			ev, err := sub.Next(subCtx)
			if err != nil {
				return
			}
			switch p := ev.Payload.(type) {
			case session.MessageEvent:
				if p.Kind == "text" && p.Fragment != "" {
					outMu.Lock()
					streamed.WriteString(p.Fragment)
					if !jsonMode {
						io.WriteString(stdout, p.Fragment)
						wroteText = true
					}
					outMu.Unlock()
				}
			case session.ToolEvent:
				if p.Result != nil {
					outMu.Lock()
					txt := p.Result.Text
					if len([]rune(txt)) > 120 {
						txt = string([]rune(txt)[:120]) + "…"
					}
					fmt.Fprintf(stderr, "\n[工具 %s] status=%s %s\n", p.Card.Key, p.Result.Status, strings.ReplaceAll(txt, "\n", " "))
					outMu.Unlock()
				}
			case session.InteractionEvent:
				if !p.Resolved {
					outMu.Lock()
					fmt.Fprintf(stderr, "\n[审批请求 %s] %s（非交互 print 不代答，需要审批的工具将被拒绝）\n", p.Interaction.ID, p.Interaction.Body)
					outMu.Unlock()
				}
			case session.RunEvent:
				if p.Result != nil {
					runDoneOnce.Do(func() { close(runDoneEvent) })
				}
			}
		}
	}()

	promptID := message.PromptID("print-" + newRandHex(8))
	runCtx, cancelRun := context.WithCancel(rootCtx)
	defer cancelRun()
	var stopRequested atomic.Bool
	var accMu sync.Mutex
	acceptedRun := message.RunID("")
	isAccepted := false

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGINT)
	defer signal.Stop(sigCh)
	go func() {
		for {
			select {
			case <-subCtx.Done():
				return
			case <-sigCh:
				stopRequested.Store(true)
				// Bounded fallback so an uncooperative run cannot trap CLI forever.
				time.AfterFunc(5*time.Second, func() { cancelRun() })
				accMu.Lock()
				rid, ok := acceptedRun, isAccepted
				accMu.Unlock()
				bg, cancelBg := context.WithTimeout(context.Background(), 3*time.Second)
				cancelOrAbortOnSignal(bg, s, promptID, rid, ok)
				cancelBg()
			}
		}
	}()

	rec, err := s.Control().Submit(runCtx, session.Input{ID: promptID, Route: session.Prompt, Text: task})
	if err != nil {
		cancelSub()
		if stopRequested.Load() || errors.Is(err, context.Canceled) {
			return exitStopped
		}
		fmt.Fprintf(stderr, "提交失败: %v\n", err)
		return exitTaskFail
	}
	accMu.Lock()
	acceptedRun, isAccepted = rec.Run, rec.Run != ""
	accMu.Unlock()
	if rec.Disposition == session.Rejected {
		cancelSub()
		if stopRequested.Load() || rec.Reason == "admission_canceled" {
			return exitStopped
		}
		fmt.Fprintf(stderr, "输入被拒绝: %s\n", rec.Reason)
		return exitBadInput
	}

	res, werr := s.Control().WaitRun(runCtx, rec.Run)
	// Drain pump up to its terminal Run event so streamed stdout is complete.
	select {
	case <-runDoneEvent:
	case <-time.After(2 * time.Second):
	case <-subCtx.Done():
	}
	cancelSub()

	if jsonMode {
		outMu.Lock()
		obj := map[string]any{
			"session_id": string(s.ID()), "run_id": string(rec.Run),
			"outcome": res.Outcome, "reason": res.Reason, "text": streamed.String(),
		}
		_ = json.NewEncoder(stdout).Encode(obj)
		outMu.Unlock()
	} else if wroteText {
		outMu.Lock()
		fmt.Fprintln(stdout)
		outMu.Unlock()
	}

	if stopRequested.Load() && res.Outcome != session.RunCompleted {
		fmt.Fprintln(stderr, "已停止（用户中断）。")
		return exitStopped
	}
	if werr != nil {
		if errors.Is(werr, context.Canceled) || errors.Is(werr, context.DeadlineExceeded) {
			return exitStopped
		}
		fmt.Fprintf(stderr, "等待运行失败: %v\n", werr)
		return exitTaskFail
	}
	switch res.Outcome {
	case session.RunCompleted:
		return exitOK
	case session.RunStopped:
		return exitStopped
	default:
		fmt.Fprintf(stderr, "任务失败: reason=%s outcome=%s\n", res.Reason, res.Outcome)
		return exitTaskFail
	}
}
