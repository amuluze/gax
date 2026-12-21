package tool

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/amu/gax/internal/agent"
)

// CLIApprovalGate 在终端逐次询问（headless 模式的审批门）。
type CLIApprovalGate struct {
	In  io.Reader
	Out io.Writer
}

// Approve 实现 agent.ApprovalGate：读一行，y/yes = 批准，其余拒绝。
func (g *CLIApprovalGate) Approve(ctx context.Context, req agent.ApprovalRequest) (agent.ApprovalDecision, string, error) {
	detail := req.Detail
	if len(detail) > 1600 {
		detail = detail[:1600] + "…"
	}
	fmt.Fprintf(g.Out, "\n[审批] %s\n%s\n允许? (y/N) ", req.Title, detail)
	ansCh := make(chan string, 1)
	go func() {
		r := bufio.NewReader(g.In)
		line, _ := r.ReadString('\n')
		ansCh <- strings.TrimSpace(strings.ToLower(line))
	}()
	select {
	case ans := <-ansCh:
		if ans == "y" || ans == "yes" {
			fmt.Fprintln(g.Out, "-> 允许一次")
			return agent.ApprovalApproved, "cli-lease", nil
		}
		fmt.Fprintln(g.Out, "-> 拒绝")
		return agent.ApprovalDenied, "", nil
	case <-ctx.Done():
		return agent.ApprovalDenied, "", ctx.Err()
	}
}

// AllowAllGate 是完全访问模式的自动审批（自动签发租约）。
type AllowAllGate struct{}

func (AllowAllGate) Approve(context.Context, agent.ApprovalRequest) (agent.ApprovalDecision, string, error) {
	return agent.ApprovalApproved, "auto-lease", nil
}

// DenyAllGate 拒绝一切（测试/受控环境用）。
type DenyAllGate struct{}

func (DenyAllGate) Approve(context.Context, agent.ApprovalRequest) (agent.ApprovalDecision, string, error) {
	return agent.ApprovalDenied, "", nil
}

var (
	_ agent.ApprovalGate = (*CLIApprovalGate)(nil)
	_ agent.ApprovalGate = AllowAllGate{}
	_ agent.ApprovalGate = DenyAllGate{}
)
