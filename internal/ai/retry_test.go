package ai

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

type fakeProvider struct {
	fn func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error)
}

func (f fakeProvider) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	return f.fn(ctx, req, emit)
}

func i64p(v int64) *int64 { return new(v) }

func TestNewDefaults(t *testing.T) {
	c := New(Config{})
	if c.cfg.MaxAttempts != 3 || c.cfg.Window != 120*time.Second || c.cfg.BackoffBase != 100*time.Millisecond || c.cfg.BackoffMax != 2*time.Second {
		t.Fatalf("unexpected defaults: %+v", c.cfg)
	}
}

func TestK36RetryAfterAndUsage(t *testing.T) {
	var calls int
	var attempts []int
	var maxAttemptsSeen []int
	var usageCalls []model.Usage
	var usageAttemptIdx []int

	p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		calls++
		attempts = append(attempts, req.Attempt)
		maxAttemptsSeen = append(maxAttemptsSeen, req.MaxAttempts)
		if calls == 1 {
			return model.Final{}, &model.Error{Category: model.ErrorRateLimited, Replayable: true, Attempts: 1, RetryAfter: time.Millisecond}
		}
		return model.Final{Usage: model.Usage{Input: i64p(100), Output: i64p(20)}, Attempts: 1}, nil
	}}

	req := model.Request{MaxAttempts: 1}
	caller := New(Config{MaxAttempts: 3, BackoffBase: time.Millisecond})
	out := caller.Send(context.Background(), p, req, nil, CallHooks{
		OnAttemptUsage: func(attempt int, u model.Usage) {
			usageAttemptIdx = append(usageAttemptIdx, attempt)
			usageCalls = append(usageCalls, u)
		},
	})

	if out.Err != nil {
		t.Fatalf("unexpected error: %v", out.Err)
	}
	if calls != 2 || out.Attempts != 2 || !out.Retried {
		t.Fatalf("calls=%d out.Attempts=%d Retried=%v", calls, out.Attempts, out.Retried)
	}
	if len(attempts) != 2 || attempts[0] != 1 || attempts[1] != 2 {
		t.Fatalf("attempt sequence: %v", attempts)
	}
	for i, ma := range maxAttemptsSeen {
		if ma != 1 {
			t.Fatalf("call %d saw MaxAttempts=%d, want 1", i+1, ma)
		}
	}
	if req.MaxAttempts != 1 {
		t.Fatalf("caller req mutated: %+v", req)
	}
	if out.Usage.Input == nil || *out.Usage.Input != 100 || out.Usage.Output == nil || *out.Usage.Output != 20 {
		t.Fatalf("unexpected usage: %+v", out.Usage)
	}
	if out.Usage.CacheRead != nil || out.Usage.CacheWrite != nil {
		t.Fatalf("nil usage fields must stay nil: %+v", out.Usage)
	}
	if len(usageCalls) != 2 || usageAttemptIdx[0] != 1 || usageAttemptIdx[1] != 2 {
		t.Fatalf("OnAttemptUsage calls: %v %v", usageAttemptIdx, usageCalls)
	}
	if usageCalls[0].Input != nil || usageCalls[0].Output != nil {
		t.Fatalf("first attempt usage must have nil fields: %+v", usageCalls[0])
	}
	if usageCalls[1].Input == nil || *usageCalls[1].Input != 100 {
		t.Fatalf("second attempt usage: %+v", usageCalls[1])
	}
}

func TestRetryCategoriesAndReplayableFlag(t *testing.T) {
	t.Run("connection 529 retried", func(t *testing.T) {
		calls := 0
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			if calls == 1 {
				return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1}
			}
			return model.Final{Attempts: 1}, nil
		}}
		out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{})
		if out.Err != nil || calls != 2 || out.Attempts != 2 {
			t.Fatalf("err=%v calls=%d attempts=%d", out.Err, calls, out.Attempts)
		}
	})

	for _, cat := range []model.ErrorCategory{model.ErrorRateLimited, model.ErrorConnection} {
		t.Run("not replayable "+string(cat), func(t *testing.T) {
			calls := 0
			p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
				calls++
				return model.Final{}, &model.Error{Category: cat, Replayable: false, Attempts: 1}
			}}
			out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{})
			var pe *model.Error
			if !errors.As(out.Err, &pe) || pe.Replayable {
				t.Fatalf("Replayable flag changed: %v", out.Err)
			}
			if calls != 1 || out.Attempts != 1 || out.Retried {
				t.Fatalf("calls=%d attempts=%d retried=%v", calls, out.Attempts, out.Retried)
			}
		})
	}

	t.Run("MaxAttempts=1 keeps Replayable true", func(t *testing.T) {
		calls := 0
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			return model.Final{}, &model.Error{Category: model.ErrorRateLimited, Replayable: true, Attempts: 1}
		}}
		out := New(Config{MaxAttempts: 1, BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{})
		var pe *model.Error
		if !errors.As(out.Err, &pe) || !pe.Replayable {
			t.Fatalf("expected Replayable=true, got %v", out.Err)
		}
		if calls != 1 || out.Attempts != 1 || out.Retried {
			t.Fatalf("calls=%d attempts=%d", calls, out.Attempts)
		}
	})

	t.Run("ErrorContextOverflow not retried", func(t *testing.T) {
		calls := 0
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			return model.Final{}, &model.Error{Category: model.ErrorContextOverflow, Replayable: true, Attempts: 1}
		}}
		out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{})
		if calls != 1 || out.Err == nil {
			t.Fatalf("calls=%d err=%v", calls, out.Err)
		}
	})
}

func TestPartialOutputPreventsRetry(t *testing.T) {
	t.Run("visible text delta", func(t *testing.T) {
		calls := 0
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			_ = emit(model.Delta{Kind: "text", Fragment: "hello"})
			return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1}
		}}
		out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, func(d model.Delta) error { return nil }, CallHooks{})
		if calls != 1 || out.Err == nil {
			t.Fatalf("calls=%d err=%v", calls, out.Err)
		}
	})

	t.Run("pe.Partial set", func(t *testing.T) {
		calls := 0
		msg := message.Message{Role: "assistant"}
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1, Partial: &msg}
		}}
		out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{})
		if calls != 1 || out.Err == nil {
			t.Fatalf("calls=%d err=%v", calls, out.Err)
		}
	})
}

func TestHooksStopRetry(t *testing.T) {
	t.Run("CheckRoute fails before second attempt", func(t *testing.T) {
		calls := 0
		checks := 0
		wantErr := errors.New("route switched")
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			return model.Final{}, &model.Error{Category: model.ErrorRateLimited, Replayable: true, Attempts: 1, RetryAfter: time.Millisecond}
		}}
		out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{
			CheckRoute: func() error {
				checks++
				if checks >= 2 {
					return wantErr
				}
				return nil
			},
		})
		if calls != 1 || !errors.Is(out.Err, wantErr) || out.Attempts != 1 {
			t.Fatalf("calls=%d err=%v attempts=%d", calls, out.Err, out.Attempts)
		}
	})

	t.Run("CheckRoute fails before first attempt", func(t *testing.T) {
		calls := 0
		wantErr := errors.New("bad route")
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			return model.Final{}, nil
		}}
		out := New(Config{}).Send(context.Background(), p, model.Request{}, nil, CallHooks{
			CheckRoute: func() error { return wantErr },
		})
		if calls != 0 || out.Attempts != 0 || !errors.Is(out.Err, wantErr) {
			t.Fatalf("calls=%d attempts=%d err=%v", calls, out.Attempts, out.Err)
		}
	})

	t.Run("BudgetOK false after first attempt", func(t *testing.T) {
		calls := 0
		budgetCalls := 0
		p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
			calls++
			return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true, Attempts: 1, RetryAfter: time.Millisecond}
		}}
		out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{
			BudgetOK: func() bool {
				budgetCalls++
				return budgetCalls == 1
			},
		})
		if calls != 1 || out.Err == nil {
			t.Fatalf("calls=%d err=%v", calls, out.Err)
		}
	})
}

func TestCtxCancelDuringBackoffS5a(t *testing.T) {
	var calls atomic.Int32
	firstDone := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		n := calls.Add(1)
		if n == 1 {
			close(firstDone)
		}
		return model.Final{}, &model.Error{Category: model.ErrorRateLimited, Replayable: true, Attempts: 1, RetryAfter: 10 * time.Second}
	}}

	go func() {
		<-firstDone
		cancel()
	}()

	start := time.Now()
	out := New(Config{}).Send(ctx, p, model.Request{}, nil, CallHooks{})
	elapsed := time.Since(start)
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("Send took too long after cancel: %v", elapsed)
	}
	if !errors.Is(out.Err, context.Canceled) || calls.Load() != 1 {
		t.Fatalf("err=%v calls=%d", out.Err, calls.Load())
	}
}

func TestUsageSummedAcrossAttempts(t *testing.T) {
	calls := 0
	var mu sync.Mutex
	var gotUsage []model.Usage
	p := fakeProvider{fn: func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		calls++
		if calls == 1 {
			return model.Final{}, &model.Error{
				Category:   model.ErrorRateLimited,
				Replayable: true,
				Attempts:   1,
				RetryAfter: time.Millisecond,
				Usage:      &model.Usage{Input: i64p(10), Output: i64p(4)},
			}
		}
		return model.Final{Attempts: 1, Usage: model.Usage{Input: i64p(20), Output: i64p(5)}}, nil
	}}
	out := New(Config{BackoffBase: time.Millisecond}).Send(context.Background(), p, model.Request{}, nil, CallHooks{
		OnAttemptUsage: func(attempt int, u model.Usage) {
			mu.Lock()
			gotUsage = append(gotUsage, u)
			mu.Unlock()
		},
	})
	if out.Err != nil || calls != 2 {
		t.Fatalf("err=%v calls=%d", out.Err, calls)
	}
	if out.Usage.Input == nil || *out.Usage.Input != 30 || out.Usage.Output == nil || *out.Usage.Output != 9 {
		t.Fatalf("summed usage = %+v (in=%v out=%v)", out.Usage, out.Usage.Input, out.Usage.Output)
	}
	if len(gotUsage) != 2 {
		t.Fatalf("expected 2 OnAttemptUsage calls, got %d", len(gotUsage))
	}
}
