package ui

import (
	"context"

	"github.com/amu/gax/internal/agent"
)

// uiGate 把 agent 审批请求桥到窗口线程的 AlertDialog；流 goroutine 阻塞等待
// 用户在窗口线程的作答。
type uiGate struct{ m *Model }

func (g *uiGate) Approve(ctx context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, string, error) {
	ch := make(chan approvalAnswer, 1)
	text := req.Title + "\n\n" + req.Detail
	if req.Command != "" {
		text = req.Command
	}
	if len(text) > 4000 {
		text = text[:4000] + "…"
	}
	g.m.post(func() {
		g.m.approvalText = text
		g.m.approvalCh = ch
		g.m.approvalOpen = true
	})
	select {
	case a := <-ch:
		if a == answerAllow {
			return agent.ApprovalApproved, "ui-lease", nil
		}
		return agent.ApprovalDenied, "", nil
	case <-ctx.Done():
		// run 被取消：清掉弹窗并按拒绝收口。
		g.m.post(func() {
			if g.m.approvalCh == ch {
				g.m.approvalCh = nil
				g.m.approvalOpen = false
			}
		})
		return agent.ApprovalDenied, "", ctx.Err()
	}
}

var _ agent.ApprovalGate = (*uiGate)(nil)
