package coding

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type hookTestProv struct {
	calls atomic.Int32
	last  atomic.Pointer[model.Request]
}

func (p *hookTestProv) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	p.calls.Add(1)
	r := req
	p.last.Store(&r)
	if emit != nil {
		_ = emit(model.Delta{Kind: "text", Fragment: "ok"})
	}
	return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("ok")}}, Attempts: 1}, nil
}

func TestHooksTimeoutIsolationAndStrictVetoK05S9(t *testing.T) {
	ctx := t.Context()
	// 1. Short-timeout non-strict BeforeRequest ignored; normal ExtraSystem applied.
	prov := &hookTestProv{}
	b := journal.NewMemory()
	cfg := scriptedConfig(b, prov, nil)
	cfg.HookBeforeTimeout = 50 * time.Millisecond
	cfg.HookSlots = make(chan struct{}, 8)
	cfg.Hooks = extension.Hooks{
		BeforeRequest: []extension.BeforeRequestHook{
			{Name: "panic-hook", Run: func(context.Context, extension.RequestInfo) (extension.RequestPatch, error) {
				panic("boom-secret-panic")
			}},
			{Name: "slow-hook", Run: func(hctx context.Context, info extension.RequestInfo) (extension.RequestPatch, error) {
				<-hctx.Done() // obeys ctx: returns promptly on timeout
				return extension.RequestPatch{}, hctx.Err()
			}},
			{Name: "good-hook", Run: func(context.Context, extension.RequestInfo) (extension.RequestPatch, error) {
				return extension.RequestPatch{ExtraSystem: []string{"EXT_BLOCK_1"}}, nil
			}},
		},
	}
	s := openWith(t, cfg, OpenOptions{CWD: t.TempDir()})
	t.Run("non-strict", func(t *testing.T) {
		rec, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "hi"})
		if err != nil {
			t.Fatal(err)
		}
		res, _ := s.WaitRun(ctx, rec.Run)
		if res.Outcome != session.RunCompleted {
			t.Fatalf("non-strict timeout/panic should not fail run: %+v", res)
		}
		last := prov.last.Load()
		if last == nil || len(last.System) < 3 {
			t.Fatalf("expected base, hook and tail system blocks, got %v", last)
		}
		sys := last.System
		if !strings.Contains(sys[0], "[基础指令]") {
			t.Fatalf("base instructions must lead the system prompt: %v", sys)
		}
		hookIdx := -1
		for i, blk := range sys {
			if blk == "EXT_BLOCK_1" {
				hookIdx = i
			}
		}
		// 架构 §5.4：基础指令 → 项目说明 → Skill 索引 → BeforeRequest 片段 → 会话尾部指令。
		if hookIdx != len(sys)-2 || !strings.Contains(sys[len(sys)-1], "[会话尾部指令]") {
			t.Fatalf("good-hook block must sit directly before the session tail: %v", sys)
		}
	})

	// 2. Strict BeforeRequest error vetoes request with zero provider calls.
	prov2 := &hookTestProv{}
	cfg2 := scriptedConfig(journal.NewMemory(), prov2, nil)
	cfg2.Hooks = extension.Hooks{
		StrictBeforeRequest: true,
		BeforeRequest: []extension.BeforeRequestHook{
			{Name: "veto", Run: func(context.Context, extension.RequestInfo) (extension.RequestPatch, error) {
				return extension.RequestPatch{}, errors.New("deny")
			}},
		},
	}
	s2 := openWith(t, cfg2, OpenOptions{CWD: t.TempDir()})
	rec2, err := s2.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	res2, _ := s2.WaitRun(ctx, rec2.Run)
	if res2.Outcome != session.RunFailed || res2.Reason != "hook_vetoed" || prov2.calls.Load() != 0 {
		t.Fatalf("strict veto expected zero provider calls and hook_vetoed, got %+v calls=%d", res2, prov2.calls.Load())
	}

	// 3. Uncooperative callbacks holding all 8 isolation slots are NOT refunded on timeout;
	// new hooks fail fast without launching >8 concurrent runaway goroutines.
	var concurrent atomic.Int32
	var peak atomic.Int32
	releaseRunaway := make(chan struct{})
	cfg3 := scriptedConfig(journal.NewMemory(), &hookTestProv{}, nil)
	cfg3.HookBeforeTimeout = 30 * time.Millisecond
	slots := make(chan struct{}, 8)
	cfg3.HookSlots = slots
	cfg3.Hooks = extension.Hooks{
		BeforeRequest: []extension.BeforeRequestHook{
			{Name: "runaway", Run: func(hctx context.Context, info extension.RequestInfo) (extension.RequestPatch, error) {
				n := concurrent.Add(1)
				for {
					old := peak.Load()
					if n <= old || peak.CompareAndSwap(old, n) {
						break
					}
				}
				<-releaseRunaway // ignore ctx until manually released
				concurrent.Add(-1)
				return extension.RequestPatch{}, nil
			}},
		},
	}
	s3 := openWith(t, cfg3, OpenOptions{CWD: t.TempDir()})
	for i := 0; i < 12; i++ {
		// Each non-strict failed hook is ignored so run still calls provider and succeeds.
		rec, err := s3.Submit(ctx, session.Input{ID: message.PromptID("q" + string(rune('a'+i))), Route: session.Prompt, Text: "x"})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = s3.WaitRun(ctx, rec.Run)
	}
	if len(slots) != 8 {
		t.Fatalf("expected 8 isolation slots still held by runaway callbacks, got %d", len(slots))
	}
	if peak.Load() > 8 {
		t.Fatalf("isolation budget exceeded: peak concurrent = %d", peak.Load())
	}
	close(releaseRunaway)
	deadline := time.Now().Add(2 * time.Second)
	for len(slots) != 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(slots) != 0 {
		t.Fatalf("slots not released after callbacks actually exited: %d", len(slots))
	}
}

func TestOnEventQueueOverflowDropsWithoutBlockingCK05S9(t *testing.T) {
	ctx := t.Context()
	release := make(chan struct{})
	entered := make(chan struct{})
	cfg := scriptedConfig(journal.NewMemory(), &hookTestProv{}, nil)
	cfg.Hooks = extension.Hooks{
		OnEvent: []extension.EventHook{
			{Name: "slow", Run: func(context.Context, session.Event) error {
				select {
				case <-entered:
				default:
					close(entered)
				}
				<-release
				return nil
			}},
		},
	}
	s := openWith(t, cfg, OpenOptions{CWD: t.TempDir()})
	// Push one event into queue so dispatcher picks it and blocks.
	_, err := call(ctx, s, func(c *coordinator) (int, error) {
		c.publish(session.EventView, session.ViewEvent{Reason: "first"})
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	// Now flood 300 events on C while consumer stuck: must never block C and must count drops.
	_, err = call(ctx, s, func(c *coordinator) (int, error) {
		for i := 0; i < 300; i++ {
			c.publish(session.EventView, session.ViewEvent{Reason: "flood"})
		}
		return 0, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if s.hookDropped.Load() == 0 {
		t.Fatal("expected OnEvent queue overflow drops to be counted")
	}
	close(release)
}
