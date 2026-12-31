package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// ToolStatusInfo maps kernel result/card status to DESIGN chip text and tone tag.
func ToolStatusInfo(status string) (label, tone string) {
	switch status {
	case "running", "pending", "starting":
		return "运行中", "run"
	case "ok", "completed":
		return "完成", "ok"
	case "error", "failed":
		return "失败", "err"
	case string(message.ResultDenied):
		return "未获许可", "warn"
	case string(message.ResultCanceled), "cancelled":
		return "已取消", "muted"
	case string(message.ResultSkipped):
		return "已跳过", "muted"
	case string(message.ResultUnknown):
		return "执行结果待核实", "warn"
	default:
		return status, "muted"
	}
}

// formatElapsed renders a short elapsed duration for status lines.
func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	s := int(d / time.Second)
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	return fmt.Sprintf("%dm%ds", s/60, s%60)
}

// RunChipLabel computes the sidebar/tab/session status chip label.
func RunChipLabel(snap session.Snapshot) string {
	if snap.ReadOnly {
		return "只读"
	}
	switch snap.State {
	case session.StateRunning:
		if len(snap.Questions) > 0 {
			return "等待确认" // pg-waiting = running && len(Questions)>0
		}
		return "运行中"
	case session.StateWaiting:
		return "等待后台命令"
	case session.StateStopping:
		return "正在停止"
	case session.StateClosed:
		return "已关闭"
	default:
		if snap.LastRun != nil {
			switch snap.LastRun.Outcome {
			case session.RunCompleted:
				// 完成态侧栏行不显示 chip（完成由消息末尾「已完成」提示行表达）。
				return ""
			case session.RunStopped:
				// 主动停止（user_abort/canceled）为已停止；应用退出/保存失败中断为已中断（§3.3）。
				if snap.LastRun.Reason == "user_abort" || snap.LastRun.Reason == "canceled" {
					return "已停止"
				}
				return "已中断"
			case session.RunFailed:
				return "失败"
			}
		}
		return ""
	}
}

func JobStatusLabel(j session.JobSummary) string {
	if j.State == session.JobUnknown || j.NeedsReview {
		return "作业状态未知"
	}
	switch j.State {
	case session.JobResolved:
		return "已核实"
	case session.JobRunning:
		return "运行中"
	case session.JobStarting:
		return "启动中"
	case session.JobCompleted:
		return "完成"
	case session.JobFailed:
		return "失败"
	case session.JobCanceled:
		return "已取消"
	default:
		return string(j.State)
	}
}

// ContextPercentText returns "—" when unknown (never 0%), marks estimated values.
func ContextPercentText(u session.ContextUsage) string {
	if !u.Known || u.WindowTokens <= 0 {
		return "—"
	}
	pct := u.InputTokens * 100 / u.WindowTokens
	s := fmt.Sprintf("%d%%", pct)
	if u.Estimated {
		return s + " · 估算"
	}
	return s
}

// ContextPercentLabel returns fixed-width percentage text ("N%" or "—") for the 28px slot.
func ContextPercentLabel(u session.ContextUsage) string {
	if !u.Known || u.WindowTokens <= 0 {
		return "—"
	}
	return fmt.Sprintf("%d%%", u.InputTokens*100/u.WindowTokens)
}

// ContextBarTone returns context track fill color name (presentation-only bands).
func ContextBarTone(u session.ContextUsage) string {
	if !u.Known || u.WindowTokens <= 0 {
		return ""
	}
	pct := u.InputTokens * 100 / u.WindowTokens
	if pct >= 100 {
		return "diff-red"
	}
	if pct >= 80 {
		return "warn"
	}
	return "accent"
}

func ContextSummaryLines(u session.ContextUsage) []string {
	if !u.Known || u.WindowTokens <= 0 {
		return []string{"上下文用量未知"}
	}
	pct := u.InputTokens * 100 / u.WindowTokens
	line1 := fmt.Sprintf("上下文 %d%% 已用", pct)
	if u.Estimated {
		line1 += "（估算）"
	}
	out := []string{
		line1,
		fmt.Sprintf("%d / %d tokens", u.InputTokens, u.WindowTokens),
	}
	// TC-09: omit 3rd line when no usage recorded.
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		out = append(out, fmt.Sprintf("输入 %d · 输出 %d", u.InputTokens, u.OutputTokens))
	}
	return out
}

// SafeContinue reports whether the error/failure card shows "继续请求"
// (Submit(Continue=true)), distinguishing safe backoff, non-retryable failure,
// run budget exhaustion, no-progress and save failures (K36 / K42 / TC-13).
func SafeContinue(snap session.Snapshot, unknownCount int) (bool, string) {
	if snap.State != session.StateIdle || snap.ReadOnly || snap.Compacting {
		return false, ""
	}
	if snap.LastRun == nil || snap.LastRun.Outcome != session.RunFailed {
		return false, ""
	}
	if snap.SaveErr != "" {
		return false, "save_failed" // only 重试保存
	}
	if !snap.TargetConfirmed {
		return false, "target_unconfirmed"
	}
	if unknownCount > 0 {
		return false, "tool_unknown" // must record verification first
	}
	reason := snap.LastRun.Reason
	switch reason {
	case "run_budget", "no_progress":
		// 达到运行预算与工具重复无进展：只在安全时提供显式继续，不自动重启。
		return true, reason
	case "context_overflow":
		return false, "compact_first"
	case "provider_error", "deadline_exceeded", "overloaded", "rate_limited":
		return true, "backoff"
	case "output_truncated":
		return true, "truncated"
	}
	lr := strings.ToLower(reason)
	if strings.Contains(lr, "overloaded") || strings.Contains(lr, "529") || strings.Contains(lr, "429") || strings.Contains(lr, "timeout") {
		return true, "backoff"
	}
	return false, reason // 不可重试 / 认证 / 参数错误：不显示继续请求
}

func KeyStateLabel(ks string) string {
	switch ks {
	case "set":
		return "已设置"
	case "missing":
		return "缺密钥"
	default:
		return "无需密钥"
	}
}

// ApprovalOptionLabels are the fixed three approval dropdown options (§5.4, TC-03).
var ApprovalOptionLabels = []string{"读写自动", "写与执行都询问", "全部自动"}

// ApprovalModeForLabel maps an option label back to its canonical ApprovalMode.
func ApprovalModeForLabel(label string) session.ApprovalMode {
	switch label {
	case "读写自动":
		return session.ApprovalWrite
	case "写与执行都询问":
		return session.ApprovalAlwaysAsk
	case "全部自动":
		return session.ApprovalYolo
	default:
		return ""
	}
}

// ApprovalLabel maps the three canonical ApprovalMode values (no always-ask-cached).
func ApprovalLabel(m session.ApprovalMode) string {
	switch m {
	case session.ApprovalWrite:
		return "读写自动"
	case session.ApprovalAlwaysAsk:
		return "写与执行都询问"
	case session.ApprovalYolo:
		return "全部自动"
	default:
		return string(m)
	}
}
