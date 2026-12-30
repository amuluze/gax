package coding

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/amu/gax/internal/gate"
	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

func (s *Session) setupRuntimeServices(cfg *Config) {
	if cfg.Gate == nil {
		cfg.Gate = gate.New()
	}
	if cfg.ToolRuntimeSlots == nil {
		cfg.ToolRuntimeSlots = make(chan struct{}, 32)
	}
	limit := cfg.MaxToolConcurrencyPerSession
	if limit <= 0 {
		limit = 4
	}
	s.toolSlots = make(chan struct{}, limit)
	s.holds = make(map[string]*toolHold)
	s.toolSems = make(map[string]chan struct{})
	if cfg.Jobs != nil {
		s.jobsSvc = cfg.Jobs
	}
}

func (s *Session) sessionToolRegistrations(cfg Config, projectDeny []string) ([]tool.Registration, error) {
	custom := append([]tool.Registration(nil), cfg.Tools...)
	if !cfg.EnableBuiltins || cfg.Offline || s.opts.ReadOnly {
		return custom, nil
	}
	s.bash = newBashSession(s, s.opts.CWD)
	regs := make([]tool.Registration, 0, len(custom)+6)
	regs = append(regs, custom...)
	builtins := tools.BuiltinRegistrations(tools.BuiltinConfig{
		PublishBlob: func(ctx context.Context, _ message.SessionID, mediaType string, r io.Reader) (message.Blob, error) {
			return s.putToolBlob(ctx, mediaType, r)
		},
		EditMode:    cfg.BuiltinEditMode,
		ProjectDeny: func(string) []string { return projectDeny },
		ReadVirtual: s.readSkillVirtual,
	})
	regs = append(regs, builtins...)
	regs = append(regs, tool.Registration{
		Name: "bash", Version: "1", Source: "builtin", Effect: tool.Exec,
		Description: "在 Agent 持久 bash 执行命令；mode=foreground(默认)/background/service；支持 timeout 秒与 onTimeout=background|terminate。",
		Schema:      `{"type":"object","properties":{"command":{"type":"string"},"mode":{"type":"string","enum":["foreground","background","service"]},"timeout":{"type":"number"},"onTimeout":{"type":"string","enum":["background","terminate"]}},"required":["command"]}`,
		Resources: func(message.Call) ([]tool.Resource, error) {
			return nil, errors.New("bash execution scope is workspace")
		},
		New: func(message.SessionID) (tool.Tool, error) { return &bashTool{b: s.bash}, nil },
	})
	seen := map[string]string{}
	for _, r := range regs {
		if prev, ok := seen[r.Name]; ok {
			return nil, fmt.Errorf("tools: duplicate tool %q between Source %q and Source %q", r.Name, prev, r.Source)
		}
		seen[r.Name] = r.Source
	}
	return regs, nil
}

func (s *Session) buildToolRegistry(ctx context.Context, cfg Config, projectDeny []string) (*tools.Registry, error) {
	regs, err := s.sessionToolRegistrations(cfg, projectDeny)
	if err != nil {
		return nil, err
	}
	allowed := firstAllowed(cfg.AllowedTools, s.opts.AllowedTools)
	if s.opts.ReadOnly {
		allowed = []string{}
	}
	return tools.New(ctx, regs, allowed, s.id, s.opts.Interactive)
}

func (s *Session) cleanupJobsAndShell() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if s.bash != nil {
		_ = s.bash.close(ctx)
	}
	if s.jobsSvc != nil {
		_ = s.jobsSvc.CancelSession(ctx, s.id)
	}
}
