package coding

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

func budgetWindowProvider(calls *atomic.Int32, finalAt int32) model.Provider {
	return providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		n := calls.Add(1)
		if finalAt > 0 && n >= finalAt {
			return textFinal("done"), nil
		}
		call := message.Call{
			ID:        message.CallID(fmt.Sprintf("c%d", n)),
			Name:      "noop",
			Arguments: fmt.Sprintf(`{"path":"f%d"}`, n),
		}
		return model.Final{
			Stop:      model.StopToolCalls,
			Assistant: message.Message{Role: "assistant", Parts: []message.Part{call}},
		}, nil
	})
}

func TestRunBudgetAutoRenewsAfterProgress(t *testing.T) {
	var calls atomic.Int32
	cfg := scriptedConfig(journal.NewMemory(), budgetWindowProvider(&calls, 3),
		[]tool.Registration{toolRegistration(&countingTool{name: "noop"}, tool.Read)})
	cfg.Loop.MaxTurns = 1 // force a window boundary after every productive tool turn
	s := openWith(t, cfg, OpenOptions{CWD: "/demo"})

	rec, err := s.Submit(t.Context(), session.Input{ID: "auto-budget", Route: session.Prompt, Text: "go"})
	if err != nil || rec.Run == "" {
		t.Fatal(rec, err)
	}
	res, err := s.WaitRun(t.Context(), rec.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("productive run should auto-renew instead of failing: %+v %v", res, err)
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("provider calls = %d, want 3 across auto-renewed windows", n)
	}
}

func TestRunBudgetAutoRenewStopsAtCapAndFallsBackToFailure(t *testing.T) {
	var calls atomic.Int32
	cfg := scriptedConfig(journal.NewMemory(), budgetWindowProvider(&calls, 0),
		[]tool.Registration{toolRegistration(&countingTool{name: "noop"}, tool.Read)})
	cfg.Loop.MaxTurns = 1
	s := openWith(t, cfg, OpenOptions{CWD: "/demo"})

	rec, err := s.Submit(t.Context(), session.Input{ID: "auto-cap", Route: session.Prompt, Text: "go"})
	if err != nil || rec.Run == "" {
		t.Fatal(rec, err)
	}
	res, err := s.WaitRun(t.Context(), rec.Run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != session.RunFailed || res.Reason != "run_budget" {
		t.Fatalf("cap exhaustion result = %+v, want failed(run_budget)", res)
	}
	if n := calls.Load(); n != maxAutoBudgetRenewals+1 {
		t.Fatalf("provider calls = %d, want %d (initial window + %d automatic renewals)", n, maxAutoBudgetRenewals+1, maxAutoBudgetRenewals)
	}
}

// Guard: provider failures alone make no progress and must not auto-renew the
// token budget; the existing retry budget remains authoritative.
func TestRunBudgetNoAutoRenewWithoutProgress(t *testing.T) {
	var calls atomic.Int32
	sixty := int64(60)
	p := providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		calls.Add(1)
		return model.Final{}, &model.Error{
			Category: model.ErrorRateLimited, Replayable: true, Attempts: 1,
			Usage: &model.Usage{Input: &sixty, Output: &sixty},
		}
	})
	cfg := scriptedConfig(journal.NewMemory(), p, nil)
	cfg.Loop.MaxTokens = 200
	s := openWith(t, cfg, OpenOptions{CWD: "/demo"})
	rec, err := s.Submit(t.Context(), session.Input{ID: "auto-noprogress", Route: session.Prompt, Text: "hello"})
	if err != nil || rec.Run == "" {
		t.Fatal(rec, err)
	}
	res, err := s.WaitRun(t.Context(), rec.Run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome == session.RunCompleted {
		t.Fatalf("failure-only run must not auto-renew to completion: %+v", res)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("provider attempts = %d, want 2 (no auto-renewal on failed attempts)", n)
	}
}
