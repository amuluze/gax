package coding

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type approvalDecision struct {
	allow    bool
	canceled bool
	reason   string
}

type question struct {
	id          string
	interaction session.Interaction
	resp        chan approvalDecision
	resolved    bool
	run         *run
	callID      message.CallID
}

type toolGate struct {
	allow      bool
	askAgain   bool
	questionID string
	question   *question
	status     message.ResultStatus
	reason     string
	cwd        string
}

func approvalModeName(m session.ApprovalMode) session.ApprovalMode {
	if m == "" {
		return session.ApprovalWrite
	}
	return m
}

var secretValue = regexp.MustCompile(`(?i)((?:authorization\s*[:=]\s*(?:bearer\s+)?|(?:token|password|passwd|secret|api[_-]?key)\s*[:=]\s*|bearer\s+))[^\s"']+`)
var urlUserInfo = regexp.MustCompile(`://[^/@\s]+@`)

func safeApprovalValue(s string, limit int) string {
	s = strings.TrimSpace(secretValue.ReplaceAllString(s, "${1}[redacted]"))
	s = urlUserInfo.ReplaceAllString(s, "://[redacted]@")
	r := []rune(s)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

func approvalBody(call message.Call, reg tool.Registration, effect tool.Effect) string {
	action := "executes a process"
	switch effect {
	case tool.Read:
		action = "reads data"
	case tool.Write:
		action = "changes files"
	}
	var fields []string
	if args, err := tools.DecodeArguments(call.Arguments); err == nil {
		for _, key := range []string{"command", "cmd", "path", "pattern", "query", "description"} {
			if value, ok := args[key].(string); ok && value != "" {
				fields = append(fields, key+"="+safeApprovalValue(value, 160))
			}
		}
	}
	body := fmt.Sprintf("%s wants to %s", call.Name, action)
	if len(fields) > 0 {
		body += ": " + strings.Join(fields, ", ")
	}
	if reg.Source != "" {
		body += " (source: " + reg.Source + ")"
	}
	return body
}

func (c *coordinator) createQuestion(r *run, call message.Call, reg tool.Registration, effect tool.Effect) *question {
	c.questionSeq++
	id := fmt.Sprintf("approval-%d", c.questionSeq)
	now := c.s.cfg.Now()
	body := approvalBody(call, reg, effect)
	if isBashServiceCall(call) {
		body += "\n风险：常驻服务将与后续写操作并发，可能修改同一文件；此服务不占用工作区门。"
	}
	q := &question{
		id: id,
		interaction: session.Interaction{
			Source: reg.Source, Mode: approvalModeName(c.approvalMode), ID: id, Kind: "approval", Body: body,
			ExpiresAt: now.Add(c.s.cfg.ApprovalTimeout),
		},
		resp: make(chan approvalDecision, 1), run: r, callID: call.ID,
	}
	c.questions[id] = q
	c.publish(session.EventInteraction, session.InteractionEvent{Interaction: q.interaction})
	return q
}

func (c *coordinator) resolveQuestion(id string, decision approvalDecision) {
	q, ok := c.questions[id]
	if !ok || q.resolved {
		return
	}
	q.resolved = true
	delete(c.questions, id)
	select {
	case q.resp <- decision:
	default:
	}
	c.publish(session.EventInteraction, session.InteractionEvent{Interaction: q.interaction, Resolved: true})
}

func (c *coordinator) invalidateQuestions(reason string) {
	if len(c.questions) == 0 {
		return
	}
	ids := make([]string, 0, len(c.questions))
	for id := range c.questions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c.resolveQuestion(id, approvalDecision{canceled: true, reason: reason})
	}
}

func modeRequiresConfirm(mode session.ApprovalMode, effect tool.Effect, forced bool) bool {
	if forced {
		return true
	}
	switch effect {
	case tool.Read:
		return false
	case tool.Write:
		return mode == session.ApprovalAlwaysAsk
	case tool.Exec:
		return mode != session.ApprovalYolo
	default:
		return true
	}
}

func (c *coordinator) prepareToolGate(r *run, call message.Call, resources []tool.Resource, effect tool.Effect, reg *tool.Registration) toolGate {
	if c.active != r || r.ending || r.policy != 0 || c.s.Disposed() || c.saveErr != nil {
		status := message.ResultCanceled
		if c.saveErr != nil {
			status = message.ResultDenied
		}
		return toolGate{status: status, reason: "run_canceled", cwd: c.meta.CWD}
	}
	cwd := c.meta.CWD
	gate := toolGate{cwd: cwd, status: message.ResultDenied}
	if tools.SensitivePaths(call, cwd, resources, c.configDeny...) {
		gate.reason = "sensitive_path"
		return gate
	}
	if effect == 0 {
		effect = tool.Exec
	}
	if effect != tool.Read {
		if !c.workspaceEnabled || c.revocationPending || c.manifest.DenyExecution {
			gate.reason = "workspace_disabled"
			return gate
		}
		if !c.verifyWorkspace() {
			c.workspaceEnabled = false
			c.revocationPending = true
			c.workspaceEpoch++
			c.invalidateQuestions("workspace_disabled")
			c.enqueueWorkspaceWrite(nil, func(m *journal.Meta) { m.WorkspaceEnabled = false }, func(m *journal.Manifest) { m.DenyExecution = true }, true, func(c *coordinator, err error) {
				if err != nil {
					c.saveErr = err
				}
				c.publish(session.EventView, session.ViewEvent{Reason: "workspace_changed"})
			})
			gate.reason = "workspace_changed"
			return gate
		}
		if c.hasUnresolvedJobs() {
			gate.reason = "job_unknown"
			return gate
		}
	}
	effectiveMode := stricterApproval(c.approvalMode, c.approvalFloor)
	needs := modeRequiresConfirm(effectiveMode, effect, reg.Approval.NeedsConfirm || isBashServiceCall(call))
	if !needs {
		gate.allow = true
		return gate
	}
	if !c.opts.Interactive {
		gate.reason = "interactive_required"
		return gate
	}
	q := c.createQuestion(r, call, *reg, effect)
	gate.allow = true
	gate.questionID = q.id
	gate.question = q
	return gate
}

func (c *coordinator) recheckTool(r *run, call message.Call, resources []tool.Resource, effect tool.Effect, reg *tool.Registration, approved bool) toolGate {
	if c.active != r || r.ending || r.policy != 0 || c.s.Disposed() || c.saveErr != nil {
		status := message.ResultCanceled
		if c.saveErr != nil {
			status = message.ResultDenied
		}
		return toolGate{allow: false, status: status, reason: "run_canceled", cwd: c.meta.CWD}
	}
	cwd := c.meta.CWD
	gate := toolGate{cwd: cwd, status: message.ResultDenied}
	if tools.SensitivePaths(call, cwd, resources, c.configDeny...) {
		gate.reason = "sensitive_path"
		return gate
	}
	if effect != tool.Read {
		if !c.workspaceEnabled || c.revocationPending || c.manifest.DenyExecution {
			gate.reason = "workspace_disabled"
			return gate
		}
		if !c.verifyWorkspace() {
			c.workspaceEnabled = false
			c.revocationPending = true
			c.workspaceEpoch++
			c.invalidateQuestions("workspace_disabled")
			c.enqueueWorkspaceWrite(nil, func(m *journal.Meta) { m.WorkspaceEnabled = false }, func(m *journal.Manifest) { m.DenyExecution = true }, true, func(c *coordinator, err error) {
				if err != nil {
					c.saveErr = err
				}
				c.publish(session.EventView, session.ViewEvent{Reason: "workspace_changed"})
			})
			gate.reason = "workspace_changed"
			return gate
		}
	}
	if effect != tool.Read && c.hasUnresolvedJobs() {
		gate.reason = "job_unknown"
		return gate
	}
	if approved {
		gate.allow = true
		return gate
	}
	effectiveMode := stricterApproval(c.approvalMode, c.approvalFloor)
	needs := modeRequiresConfirm(effectiveMode, effect, reg.Approval.NeedsConfirm || isBashServiceCall(call))
	if !needs {
		gate.allow = true
		return gate
	}
	if !c.opts.Interactive {
		gate.reason = "interactive_required"
		return gate
	}
	gate.askAgain = true
	gate.allow = false
	return gate
}

func (c *coordinator) waitApproval(r *run, gate toolGate) (bool, message.ResultStatus, string) {
	q := gate.question
	if q == nil {
		return false, message.ResultDenied, "interactive_required"
	}
	var timerC <-chan time.Time
	var timer *time.Timer
	if c.s.cfg.NewTimer != nil {
		timerC = c.s.cfg.NewTimer(c.s.cfg.ApprovalTimeout)
	} else {
		timer = time.NewTimer(c.s.cfg.ApprovalTimeout)
		timerC = timer.C
		defer timer.Stop()
	}
	select {
	case d := <-q.resp:
		if d.allow {
			return true, "", ""
		}
		if d.canceled {
			return false, message.ResultCanceled, d.reason
		}
		return false, message.ResultDenied, d.reason
	case <-r.ctx.Done():
		c.submitBackground(func(c *coordinator) {
			c.resolveQuestion(q.id, approvalDecision{canceled: true, reason: "run_canceled"})
		})
		d := <-q.resp
		return d.allow, message.ResultCanceled, d.reason
	case <-timerC:
		c.submitBackground(func(c *coordinator) {
			if _, ok := c.questions[q.id]; ok {
				c.resolveQuestion(q.id, approvalDecision{reason: "approval_expired"})
			}
		})
		d := <-q.resp
		if d.allow {
			return true, "", ""
		}
		if d.canceled {
			return false, message.ResultCanceled, d.reason
		}
		reason := d.reason
		if reason == "" {
			reason = "approval_expired"
		}
		return false, message.ResultDenied, reason
	}
}

func (s *Session) Respond(ctx context.Context, response session.Response) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	if response.Decision != "allow" && response.Decision != "deny" {
		return session.ErrConflict
	}
	_, err := call(ctx, s, func(c *coordinator) (struct{}, error) {
		q, ok := c.questions[response.RequestID]
		if !ok || q.resolved || q.run == nil || c.active != q.run {
			return struct{}{}, session.ErrStale
		}
		now := c.s.cfg.Now()
		if !now.Before(q.interaction.ExpiresAt) {
			c.resolveQuestion(q.id, approvalDecision{reason: "approval_expired"})
			return struct{}{}, session.ErrStale
		}
		decision := approvalDecision{allow: response.Decision == "allow"}
		if !decision.allow {
			decision.reason = "approval_denied"
		}
		c.resolveQuestion(q.id, decision)
		return struct{}{}, nil
	})
	return err
}
