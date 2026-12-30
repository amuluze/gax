package providers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
)

func demoRequest() model.Request {
	return model.Request{Model: "offline", MaxAttempts: 1, Attempt: 1, MaxOutput: 1024, History: []message.Message{
		{Role: "user", Parts: []message.Part{message.Text("旧输入")}},
		{Role: "user", Parts: []message.Part{message.Text("[fail]"), message.Text("你好")}},
		{Role: "assistant", Parts: []message.Part{message.Text("历史")}},
	}}
}

func TestDemoStream(t *testing.T) {
	var provider model.Provider = Demo{}
	req := demoRequest()
	req.History[1].Parts = append(req.History[1].Parts, message.Text(strings.Repeat("界", 300)))
	var stream strings.Builder
	chunks := 0
	f, err := provider.Generate(t.Context(), req, func(d model.Delta) error {
		if d.Block != 0 || d.Kind != "text" || d.Fragment == "" || !utf8.ValidString(d.Fragment) {
			t.Fatalf("invalid delta: %+v", d)
		}
		chunks++
		stream.WriteString(d.Fragment)
		return nil
	})
	if err != nil || f.Stop != model.StopEnd || f.Attempts != 0 || chunks < 2 {
		t.Fatalf("final=%+v chunks=%d err=%v", f, chunks, err)
	}
	want := "收到：[fail]你好" + strings.Repeat("界", 300)
	if stream.String() != want || f.Assistant.Role != "assistant" || len(f.Assistant.Parts) != 1 || f.Assistant.Parts[0] != message.Text(want) {
		t.Fatalf("stream=%q assistant=%+v", stream.String(), f.Assistant)
	}
	if f.Usage.Input == nil || *f.Usage.Input != 313 || f.Usage.Output == nil || *f.Usage.Output != 311 {
		t.Fatalf("wrong usage: %+v", f.Usage)
	}
}

func TestDemoOutputLimit(t *testing.T) {
	req := demoRequest()
	req.MaxOutput = 2
	var stream string
	f, err := (Demo{}).Generate(t.Context(), req, func(d model.Delta) error { stream += d.Fragment; return nil })
	if err != nil || f.Stop != model.StopLength || stream != "收到" || *f.Usage.Output != 2 || f.Assistant.Parts[0] != message.Text(stream) {
		t.Fatalf("final=%+v stream=%q err=%v", f, stream, err)
	}
}

func TestDemoStopsOnCallbackError(t *testing.T) {
	rejected := errors.New("receiver stopped")
	calls := 0
	_, err := (Demo{}).Generate(t.Context(), demoRequest(), func(model.Delta) error { calls++; return rejected })
	if err != rejected || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDemoBarrier(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		started, release := make(chan struct{}), make(chan struct{})
		failure := errors.New("offline failure")
		demo := Demo{Started: started, Release: release, Err: failure}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := demo.Generate(ctx, demoRequest(), func(model.Delta) error { t.Error("unexpected delta"); return nil })
			done <- err
		}()
		<-started
		if cancelRun {
			cancel()
		} else {
			close(release)
		}
		err := <-done
		cancel()
		if cancelRun {
			var e *model.Error
			if !errors.As(err, &e) || e.Category != model.ErrorUnsafeReplay || e.Cause != context.Canceled {
				t.Fatalf("unexpected cancellation: %#v", err)
			}
		} else if err != failure {
			t.Fatalf("expected injected failure, got %v", err)
		}
	}
}

func TestDemoInvalidRequestDoesNotStream(t *testing.T) {
	for _, req := range []model.Request{{MaxOutput: 10}, {MaxAttempts: 1}} {
		_, err := (Demo{}).Generate(t.Context(), req, func(model.Delta) error { t.Fatal("unexpected delta"); return nil })
		var e *model.Error
		if !errors.As(err, &e) || e.Category != model.ErrorUnsupported || e.Attempts != 0 {
			t.Fatalf("unexpected failure: %#v", err)
		}
	}
}
