package coding

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

// TestK42RetryBudgetCountsFailedAttemptUsage pins K42: usage reported by a
// failed attempt counts against the Run token budget before the next retry
// decision, not only when the turn commits. Two failed attempts that each
// report 120 tokens exhaust a 200-token budget, so no third attempt starts.
func TestK42RetryBudgetCountsFailedAttemptUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		var calls atomic.Int32
		sixty := int64(60)
		p := providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			if calls.Add(1) <= 3 {
				return model.Final{}, &model.Error{Category: model.ErrorRateLimited, Replayable: true, Attempts: 1, Usage: &model.Usage{Input: &sixty, Output: &sixty}}
			}
			return textFinal("done"), nil
		})
		cfg := scriptedConfig(journal.NewMemory(), p, nil)
		cfg.Loop.MaxTokens = 200
		s := openWith(t, cfg, OpenOptions{CWD: "/demo"})
		defer s.Close(context.Background())

		rec, err := s.Submit(ctx, session.Input{ID: "p-budget", Route: session.Prompt, Text: "hello"})
		if err != nil || rec.Run == "" {
			t.Fatal(rec, err)
		}
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome == session.RunCompleted {
			t.Fatalf("run must not complete: %+v", res)
		}
		if n := calls.Load(); n != 2 {
			t.Fatalf("provider attempts = %d, want 2 (third attempt must be refused by the Run budget)", n)
		}
	})
}

// TestK42RetryBudgetStillAllowsRetriesWithinBudget is the control: the same
// provider and a budget that fits the failed attempts still retries through
// to success, and the committed usage covers every attempt.
func TestK42RetryBudgetStillAllowsRetriesWithinBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		var calls atomic.Int32
		sixty := int64(60)
		p := providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			if calls.Add(1) <= 2 {
				return model.Final{}, &model.Error{Category: model.ErrorRateLimited, Replayable: true, Attempts: 1, Usage: &model.Usage{Input: &sixty, Output: &sixty}}
			}
			return model.Final{
				Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("done")}},
				Stop:      model.StopEnd, Attempts: 1, Usage: model.Usage{Input: &sixty, Output: &sixty},
			}, nil
		})
		cfg := scriptedConfig(journal.NewMemory(), p, nil)
		cfg.Loop.MaxTokens = 1000
		s := openWith(t, cfg, OpenOptions{CWD: "/demo"})
		defer s.Close(context.Background())

		rec, err := s.Submit(ctx, session.Input{ID: "p-budget-ok", Route: session.Prompt, Text: "hello"})
		if err != nil || rec.Run == "" {
			t.Fatal(rec, err)
		}
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run: %+v %v", res, err)
		}
		if n := calls.Load(); n != 3 {
			t.Fatalf("provider attempts = %d, want 3", n)
		}
		snap, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Every attempt's usage (2 failed + 1 final, 60 each) is committed.
		if !snap.Context.Known || snap.Context.InputTokens != 180 || snap.Context.OutputTokens != 180 {
			t.Fatalf("context usage after commit = %+v", snap.Context)
		}
	})
}
