package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func runChat(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("chat", flag.ContinueOnError)
	var c cliCommon
	c.registerCommon(fs)
	if !parseFlagSet(fs, args, stderr) {
		return exitBadInput
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "用法：gax chat [选项]（chat 不接受位置参数，请通过 stdin 输入）")
		return exitBadInput
	}
	// chat is a line-oriented interactive session: JSON output exists only for
	// print. A non-default value here is a usage error, never a silent no-op.
	if c.outputFormat != "" && c.outputFormat != "text" {
		fmt.Fprintf(stderr, "chat 不支持 --output-format %q（JSON 输出仅 print 支持：gax print --output-format json）\n", c.outputFormat)
		return exitBadInput
	}
	if !c.validApproval() {
		fmt.Fprintf(stderr, "未知 --approval-mode %q\n", c.approvalMode)
		return exitBadInput
	}
	rootCtx, cancelRoot := context.WithCancel(context.Background())
	defer cancelRoot()

	r, err := c.newRuntime(rootCtx)
	if err != nil {
		fmt.Fprintf(stderr, "Runtime 初始化失败: %v\n", err)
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
	s, err := openCLISession(rootCtx, r, &c, true, cwd)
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
		return exitTaskFail
	}
	fmt.Fprintf(stderr, "会话 %s  CWD=%s  审批=%s\n", s.ID(), snap.CWD, snap.ApprovalMode)
	printTargetSummary(stderr, snap)
	if snap.SummaryTargetID != "" {
		fmt.Fprintf(stderr, "摘要目标：TargetID=%s TargetConfirmed=%v\n", snap.SummaryTargetID, snap.SummaryTargetConfirmed)
		if !snap.SummaryTargetConfirmed {
			fmt.Fprintln(stderr, "独立摘要目标尚未确认（不会自动发送）。核对后输入 /confirm-summary-target <TargetID>。")
		}
	}
	fmt.Fprintf(stderr, "待领取/在途输入=%d  暂存=%d  待取回批次=%d  后台作业=%d\n", len(snap.Pending)+len(snap.Admitting), len(snap.Staged), len(snap.Restores), len(snap.Jobs))
	if !snap.TargetConfirmed {
		fmt.Fprintln(stderr, "目标尚未确认（不会自动发送）。核对上面 TargetID 后输入 /confirm-target <TargetID>。")
	}
	fmt.Fprintln(stderr, "输入普通文本与模型对话（运行中输入将作为 Steer），输入 /help-chat 查看行控制命令，/exit 退出。")

	subCtx, cancelSub := context.WithCancel(context.Background())
	defer cancelSub()
	sub, err := s.Observer().Subscribe(subCtx, snap.Stamp.At)
	if err != nil {
		fmt.Fprintf(stderr, "订阅失败: %v\n", err)
		return exitTaskFail
	}
	defer sub.Close()

	var outMu sync.Mutex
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
					io.WriteString(stdout, p.Fragment)
					outMu.Unlock()
				}
			case session.ToolEvent:
				if p.Result != nil {
					outMu.Lock()
					txt := strings.ReplaceAll(p.Result.Text, "\n", " ")
					if len([]rune(txt)) > 100 {
						txt = string([]rune(txt)[:100]) + "…"
					}
					fmt.Fprintf(stderr, "\n[工具 %s] %s %s\n", p.Card.Key, p.Result.Status, txt)
					outMu.Unlock()
				}
			case session.InteractionEvent:
				if !p.Resolved {
					outMu.Lock()
					fmt.Fprintf(stderr, "\n[审批请求] ID=%s %s\n  输入 /approve %s 或 /deny %s\n", p.Interaction.ID, p.Interaction.Body, p.Interaction.ID, p.Interaction.ID)
					outMu.Unlock()
				}
			case session.RunEvent:
				if p.Result != nil {
					outMu.Lock()
					fmt.Fprintf(stdout, "\n")
					fmt.Fprintf(stderr, "[Run 结束] outcome=%s reason=%s\n", p.Result.Outcome, p.Result.Reason)
					outMu.Unlock()
				}
			}
		}
	}()

	lineCh := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdin)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			select {
			case lineCh <- sc.Text():
			case <-rootCtx.Done():
				return
			}
		}
		close(lineCh)
	}()

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGINT)
	defer signal.Stop(sigCh)

	// Submit any model text without blocking the line loop on WaitRun.
	submitText := func(line string) {
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		sn, err := s.Observer().Snapshot(sctx)
		if err != nil {
			fmt.Fprintf(stderr, "读取状态失败: %v\n", err)
			return
		}
		in := session.Input{ID: message.PromptID("chat-" + newRandHex(8)), Text: line}
		if sn.State == session.StateRunning || sn.State == session.StateWaiting {
			in.Route = session.Steer
			in.Target = sn.Stamp.Run
			fmt.Fprintln(stderr, "[运行中] 作为 Steer 提交。")
		} else {
			in.Route = session.Prompt
		}
		rec, err := s.Control().Submit(sctx, in)
		if err != nil {
			fmt.Fprintf(stderr, "提交失败: %v\n", err)
			return
		}
		if rec.Disposition == session.Rejected {
			fmt.Fprintf(stderr, "输入被拒绝: %s\n", rec.Reason)
			return
		}
		if rec.Disposition == session.Handled {
			fmt.Fprintf(stderr, "[命令已本地处理] outcome=%s followUp=%s\n", rec.Outcome, rec.FollowUp)
		}
	}

	for {
		select {
		case <-sigCh:
			handleChatInterrupt(rootCtx, s, stderr)
			continue
		case line, ok := <-lineCh:
			if !ok {
				outMu.Lock()
				fmt.Fprintln(stderr, "[输入结束，保存并退出 chat]")
				outMu.Unlock()
				return exitOK
			}
			trim := strings.TrimSpace(line)
			if trim == "" {
				continue
			}
			if strings.HasPrefix(trim, "/") {
				done, handled, code := runChatSlash(rootCtx, s, trim, lineCh, stdout, stderr, &outMu)
				if done {
					return code
				}
				if handled {
					continue
				}
			}
			submitText(line)
		}
	}
}

func handleChatInterrupt(ctx context.Context, s session.Session, stderr io.Writer) {
	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	snap, err := s.Observer().Snapshot(cctx)
	if err != nil {
		return
	}
	if len(snap.Admitting) > 0 {
		pid := snap.Admitting[0]
		if err := s.Control().CancelAdmission(cctx, pid); err != nil {
			fmt.Fprintf(stderr, "[Ctrl+C 取消接纳 %s] %v\n", pid, err)
		} else {
			fmt.Fprintf(stderr, "[Ctrl+C 已按 PromptID=%s 取消尚未接纳的提交]\n", pid)
		}
		return
	}
	if snap.State == session.StateRunning || snap.State == session.StateWaiting || snap.State == session.StateStopping {
		rid := snap.Stamp.Run
		if rid != "" {
			_, _ = s.Control().Abort(cctx, rid, session.Interrupt)
			fmt.Fprintf(stderr, "[Ctrl+C 已向 Run=%s 发送 Interrupt]\n", rid)
		}
	}
}

func chatUsage(w io.Writer) {
	fmt.Fprintln(w, `行控制命令（直达窄接口，不作提示词发送）：
  /confirm-target <id>            确认所示外发目标 TargetID
  /confirm-summary-target <id>    单独确认摘要目标
  /approve <id> | /deny <id>      批准或拒绝待答审批请求
  /restore <id> staged|merge      把待取回批次转暂存，或确认后合并为草稿（冲突保留批次）
  /jobs                           列出作业、服务与未知项
  /cancel <job-id>                终止可控作业
  /resolve-job <id> <说明>        人工核实未知作业（不发信号）
  /flush                          主动 Flush 持久保存
  /cancel-compact <id>            定向取消指定压缩
  /continue                       提交显式 Continue=true 续跑
  /withdraw                       对当前活动 Run 执行 Abort(Withdraw) 取回未提交输入
  /help-chat                      显示本帮助
  /exit                           保存关闭并退出`)
}

func runChatSlash(ctx context.Context, s session.Session, cmd string, lineCh <-chan string, stdout, stderr io.Writer, outMu *sync.Mutex) (done, handled bool, code int) {
	parts := strings.Fields(cmd)
	head := parts[0]
	callCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	switch head {
	case "/exit":
		return true, true, exitOK
	case "/help-chat":
		chatUsage(stderr)
		return false, true, exitOK
	case "/confirm-target":
		if len(parts) != 2 {
			fmt.Fprintln(stderr, "用法: /confirm-target <TargetID>")
			return false, true, exitOK
		}
		if _, err := s.Config().ConfirmTarget(callCtx, parts[1]); err != nil {
			fmt.Fprintf(stderr, "确认失败（旧 ID 或目标已变化不代签）: %v\n", err)
			return false, true, exitOK
		}
		snap, _ := s.Observer().Snapshot(callCtx)
		fmt.Fprintf(stderr, "已确认目标 TargetID=%s\n", snap.TargetID)
		return false, true, exitOK
	case "/confirm-summary-target":
		if len(parts) != 2 {
			fmt.Fprintln(stderr, "用法: /confirm-summary-target <TargetID>")
			return false, true, exitOK
		}
		if _, err := s.Config().ConfirmSummaryTarget(callCtx, parts[1]); err != nil {
			fmt.Fprintf(stderr, "确认摘要目标失败: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintln(stderr, "已确认独立摘要目标。")
		return false, true, exitOK
	case "/approve", "/deny":
		if len(parts) != 2 {
			fmt.Fprintf(stderr, "用法: %s <id>\n", head)
			return false, true, exitOK
		}
		dec := "allow"
		if head == "/deny" {
			dec = "deny"
		}
		if err := s.Control().Respond(callCtx, session.Response{RequestID: parts[1], Decision: dec}); err != nil {
			fmt.Fprintf(stderr, "审批应答失败: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintf(stderr, "已提交审批应答 %s -> %s\n", parts[1], dec)
		return false, true, exitOK
	case "/jobs":
		list, err := s.Jobs().List(callCtx)
		if err != nil {
			fmt.Fprintf(stderr, "读取作业失败: %v\n", err)
			return false, true, exitOK
		}
		outMu.Lock()
		for _, j := range list {
			exitStr := "-"
			if j.ExitCode != nil {
				exitStr = fmt.Sprint(*j.ExitCode)
			}
			fmt.Fprintf(stderr, "%s state=%s service=%v exit=%s %s\n", j.ID, j.State, j.Service, exitStr, j.Command)
		}
		if len(list) == 0 {
			fmt.Fprintln(stderr, "(无作业)")
		}
		outMu.Unlock()
		return false, true, exitOK
	case "/cancel":
		if len(parts) != 2 {
			fmt.Fprintln(stderr, "用法: /cancel <job-id>")
			return false, true, exitOK
		}
		js, err := s.Jobs().Cancel(callCtx, message.JobID(parts[1]))
		if err != nil {
			fmt.Fprintf(stderr, "终止作业失败（未知/不可控项请走人工核实）: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintf(stderr, "作业 %s 当前状态 %s\n", js.ID, js.State)
		return false, true, exitOK
	case "/resolve-job":
		if len(parts) < 3 {
			fmt.Fprintln(stderr, "用法: /resolve-job <job-id> <非空说明>")
			return false, true, exitOK
		}
		note := strings.TrimSpace(strings.TrimPrefix(cmd, parts[0]))
		note = strings.TrimSpace(strings.TrimPrefix(note, parts[1]))
		if note == "" {
			fmt.Fprintln(stderr, "人工核实说明不能为空")
			return false, true, exitOK
		}
		if err := s.Jobs().ResolveUnknown(callCtx, message.JobID(parts[1]), note); err != nil {
			fmt.Fprintf(stderr, "作业核实失败: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintf(stderr, "已记录人工核实并解除作业 %s 未知状态。\n", parts[1])
		return false, true, exitOK
	case "/flush":
		sp, err := s.Flush(callCtx)
		if err != nil {
			fmt.Fprintf(stderr, "Flush 失败: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintf(stderr, "Flush 完成 Synced=%d MetaCASRevision=%d\n", sp.Synced, sp.MetaCASRevision)
		return false, true, exitOK
	case "/cancel-compact":
		if len(parts) != 2 {
			fmt.Fprintln(stderr, "用法: /cancel-compact <id>")
			return false, true, exitOK
		}
		if err := s.History().CancelCompact(callCtx, parts[1]); err != nil {
			fmt.Fprintf(stderr, "取消压缩失败: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintf(stderr, "已请求取消压缩 %s（若当前存在该 ID）。\n", parts[1])
		return false, true, exitOK
	case "/continue":
		rec, err := s.Control().Submit(callCtx, session.Input{ID: message.PromptID("cont-" + newRandHex(8)), Continue: true})
		if err != nil {
			fmt.Fprintf(stderr, "Continue 失败: %v\n", err)
			return false, true, exitOK
		}
		if rec.Disposition == session.Rejected {
			fmt.Fprintf(stderr, "Continue 被拒绝: %s\n", rec.Reason)
		} else {
			fmt.Fprintf(stderr, "已提交显式 Continue，Run=%s\n", rec.Run)
		}
		return false, true, exitOK
	case "/withdraw":
		snap, err := s.Observer().Snapshot(callCtx)
		if err != nil || snap.Stamp.Run == "" {
			fmt.Fprintln(stderr, "当前无可撤回的 Run。")
			return false, true, exitOK
		}
		sr, err := s.Control().Abort(callCtx, snap.Stamp.Run, session.Withdraw)
		if err != nil {
			fmt.Fprintf(stderr, "Withdraw 失败: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintf(stderr, "Withdraw 完成 RestoreID=%s 取回项=%d\n", sr.RestoreID, len(sr.Restored))
		return false, true, exitOK
	case "/restore":
		if len(parts) != 3 || (parts[2] != "staged" && parts[2] != "merge") {
			fmt.Fprintln(stderr, "用法: /restore <RestoreID> staged|merge")
			return false, true, exitOK
		}
		snap, _ := s.Observer().Snapshot(callCtx)
		var batch *message.RestoreBatch
		for i := range snap.Restores {
			if snap.Restores[i].ID == parts[1] {
				b := snap.Restores[i]
				batch = &b
				break
			}
		}
		if batch == nil {
			fmt.Fprintf(stderr, "未找到待取回批次 %s（不能重复消费）。\n", parts[1])
			return false, true, exitOK
		}
		if parts[2] == "staged" {
			if err := s.Inbox().ResolveRestore(callCtx, parts[1], session.RestoreResolution{ToStaged: true}); err != nil {
				fmt.Fprintf(stderr, "转暂存失败: %v\n", err)
				return false, true, exitOK
			}
			fmt.Fprintf(stderr, "批次 %s 已转暂存。\n", parts[1])
			return false, true, exitOK
		}
		// merge: show candidate draft and require explicit confirmation.
		var texts []string
		for _, it := range batch.Items {
			texts = append(texts, it.Text)
		}
		merged := strings.Join(texts, "\n\n")
		fmt.Fprintf(stderr, "候选合并草稿（原草稿版本 %d）：\n---\n%s\n---\n确认合并覆盖为草稿？输入 y 确认，其他任意输入取消（批次保留）：\n", snap.Draft.Revision, merged)
		select {
		case ans, ok := <-lineCh:
			if !ok || (strings.TrimSpace(ans) != "y" && strings.TrimSpace(ans) != "yes") {
				fmt.Fprintln(stderr, "已取消合并，原批次保留。")
				return false, true, exitOK
			}
		case <-time.After(30 * time.Second):
			fmt.Fprintln(stderr, "确认超时，原批次保留。")
			return false, true, exitOK
		}
		err := s.Inbox().ResolveRestore(callCtx, parts[1], session.RestoreResolution{
			ToStaged: false,
			Draft:    message.DraftState{Text: merged, Revision: snap.Draft.Revision},
		})
		if err != nil {
			fmt.Fprintf(stderr, "合并写入失败（版本冲突或写失败，批次仍保留）: %v\n", err)
			return false, true, exitOK
		}
		fmt.Fprintln(stderr, "已确认合并为会话草稿。")
		return false, true, exitOK
	}
	return false, false, exitOK
}
