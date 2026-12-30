package agent

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

type generateFunc func(context.Context, model.Request, func(model.Delta) error) (model.Final, error)

func (f generateFunc) Generate(ctx context.Context, r model.Request, emit func(model.Delta) error) (model.Final, error) {
	return f(ctx, r, emit)
}

func loopWith(f generateFunc) Loop {
	return Loop{Provider: f, MaxTurns: 1, MaxGenerates: 1, MaxTokens: 5, Slots: make(chan struct{}, 1)}
}
func history() []message.Message {
	return []message.Message{
		{Role: "assistant", Parts: []message.Part{message.Text("好")}},
		{Role: "user", Parts: []message.Part{message.Text("你好")}},
	}
}
func answer() model.Final {
	return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("回复")}}}
}

func TestLoopReservesBeforeGenerate(t *testing.T) {
	calls := 0
	loop := loopWith(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		calls++
		return answer(), nil
	})
	for _, configure := range []func(*Loop){func(l *Loop) { l.MaxTurns = 0 }, func(l *Loop) { l.MaxGenerates = 0 }, func(l *Loop) { l.MaxTokens = 3 }} {
		limited := loop
		configure(&limited)
		_, err := limited.Run(t.Context(), history(), nil)
		if Reason(err) != "run_budget" {
			t.Fatalf("unexpected result %v", err)
		}
	}
	if calls != 0 {
		t.Fatalf("dispatched %d times without a reservation", calls)
	}
}

func TestLoopSingleAttempt(t *testing.T) {
	calls := 0
	loop := loopWith(func(_ context.Context, r model.Request, emit func(model.Delta) error) (model.Final, error) {
		calls++
		if r.MaxOutput != 2 || r.Model != "offline" || r.Attempt != 1 || r.MaxAttempts != 1 || r.ToolChoice.Mode != "none" || len(r.History) != 2 {
			t.Fatalf("request: %+v", r)
		}
		return answer(), emit(model.Delta{Kind: "text", Fragment: "回复"})
	})
	var stream string
	final, err := loop.Run(t.Context(), history(), func(d model.Delta) error { stream += d.Fragment; return nil })
	if err != nil || calls != 1 || stream != "回复" || final.Assistant.Parts[0] != message.Text(stream) || final.Usage.Input != nil || final.Usage.Output != nil {
		t.Fatalf("final=%+v calls=%d stream=%q err=%v", final, calls, stream, err)
	}
}

func TestLoopSettlesUnknownAndReportedUsage(t *testing.T) {
	for _, tc := range []struct {
		usage  model.Usage
		reason string
	}{
		{model.Usage{Input: new(int64(3)), Output: new(int64(2))}, ""},
		{model.Usage{Input: new(int64(4))}, "run_budget"},
		{model.Usage{Output: new(int64(3))}, "run_budget"},
	} {
		loop := loopWith(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			f := answer()
			f.Usage = tc.usage
			return f, nil
		})
		f, err := loop.Run(t.Context(), history(), nil)
		if Reason(err) != tc.reason || !reflect.DeepEqual(f.Usage, tc.usage) {
			t.Fatalf("usage=%+v reason=%q, want %q", f.Usage, Reason(err), tc.reason)
		}
	}
}

func TestLoopClassifiesFailuresAndReleasesSlot(t *testing.T) {
	for _, tc := range []struct {
		stop   model.StopReason
		err    error
		reason string
	}{
		{model.StopLength, nil, "output_truncated"},
		{model.StopCanceled, nil, "canceled"},
		{model.StopError, nil, "provider_error"},
		{model.StopToolCalls, nil, "provider_error"},
		{model.StopEnd, errors.New("private details"), "provider_error"},
		{model.StopEnd, &model.Error{Category: "secret", Cause: errors.New("secret")}, "provider_error"},
	} {
		calls := 0
		loop := loopWith(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			calls++
			f := answer()
			f.Stop = tc.stop
			return f, tc.err
		})
		_, err := loop.Run(t.Context(), history(), nil)
		if calls != 1 || Reason(err) != tc.reason || len(loop.Slots) != 0 {
			t.Fatalf("calls=%d err=%v reason=%q slots=%d", calls, err, Reason(err), len(loop.Slots))
		}
	}
}

func TestLoopCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	loop := loopWith(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		calls++
		cancel()
		return answer(), &model.Error{Category: model.ErrorUnsafeReplay, Cause: ctx.Err()}
	})
	_, err := loop.Run(ctx, history(), nil)
	if !errors.Is(err, context.Canceled) || len(loop.Slots) != 0 {
		t.Fatalf("err=%v slots=%d", err, len(loop.Slots))
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
}

func TestLoopCancelWaitingForSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		loop := loopWith(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
			t.Error("dispatched without a slot")
			return answer(), nil
		})
		loop.Slots <- struct{}{}
		done := make(chan error, 1)
		go func() { _, err := loop.Run(ctx, history(), nil); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || len(loop.Slots) != 1 {
			t.Fatalf("err=%v slots=%d", err, len(loop.Slots))
		}
	})
}
