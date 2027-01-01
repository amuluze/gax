package coding

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type compactStep func(context.Context, model.Request) (model.Final, error)

type compactProvider struct {
	mu       sync.Mutex
	steps    []compactStep
	fallback compactStep
	seen     []model.Request
}

func (p *compactProvider) push(steps ...compactStep) {
	p.mu.Lock()
	p.steps = append(p.steps, steps...)
	p.mu.Unlock()
}

func (p *compactProvider) setFallback(fn compactStep) {
	p.mu.Lock()
	p.fallback = fn
	p.mu.Unlock()
}

func (p *compactProvider) Generate(ctx context.Context, req model.Request, _ func(model.Delta) error) (model.Final, error) {
	p.mu.Lock()
	p.seen = append(p.seen, req)
	var step compactStep
	if len(p.steps) > 0 {
		step = p.steps[0]
		p.steps = p.steps[1:]
	} else {
		step = p.fallback
	}
	p.mu.Unlock()
	if step == nil {
		return model.Final{}, &model.Error{Category: model.ErrorModelUnavailable}
	}
	return step(ctx, req)
}

func (p *compactProvider) requests() []model.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]model.Request(nil), p.seen...)
}

type compactResult struct {
	r   session.CompactReceipt
	err error
}

func newCompactTestSession(t *testing.T, p model.Provider, window int) *Session {
	t.Helper()
	cfg := scriptedConfig(journal.NewMemory(), p, nil)
	if window > 0 {
		maxOut := window / 4
		if maxOut < 128 {
			maxOut = 128
		}
		cfg.ModelLimits = func(provider, modelID string) (int, int) {
			return window, maxOut
		}
	}
	return openWith(t, cfg, OpenOptions{CWD: "/demo"})
}

func isSummaryRequest(req model.Request) bool {
	for _, sys := range req.System {
		if strings.Contains(sys, "会话上下文压缩器") {
			return true
		}
	}
	return false
}

func summaryRequests(reqs []model.Request) []model.Request {
	var out []model.Request
	for _, req := range reqs {
		if isSummaryRequest(req) {
			out = append(out, req)
		}
	}
	return out
}

func requestText(req model.Request) string {
	var b strings.Builder
	for _, m := range req.History {
		for _, p := range m.Parts {
			switch v := p.(type) {
			case message.Text:
				b.WriteString(string(v))
				b.WriteByte('\n')
			case message.Result:
				b.WriteString(v.Text)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func waitCompactView(t *testing.T, sub session.Subscription, reason string) {
	t.Helper()
	for {
		e, err := sub.Next(t.Context())
		if err != nil {
			t.Fatalf("wait view %q: %v", reason, err)
		}
		if ev, ok := e.Payload.(session.ViewEvent); ok && ev.Reason == reason {
			return
		}
	}
}

func compactionEntries(t *testing.T, s *Session) []session.HistoryItem {
	t.Helper()
	page, err := s.HistoryPage(t.Context(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	var out []session.HistoryItem
	for _, it := range page.Entries {
		if it.Type == "compaction" {
			out = append(out, it)
		}
	}
	return out
}

func addCompactTurn(t *testing.T, s *Session, p *compactProvider, id, prompt, reply string) {
	t.Helper()
	p.push(func(context.Context, model.Request) (model.Final, error) {
		return textFinal(reply), nil
	})
	rec, err := s.Submit(t.Context(), session.Input{ID: message.PromptID(id), Route: session.Prompt, Text: prompt})
	if err != nil {
		t.Fatalf("submit %s: %v", id, err)
	}
	res, err := s.WaitRun(t.Context(), rec.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("run %s: %+v %v", id, res, err)
	}
	if _, err := s.WaitForSettled(t.Context()); err != nil {
		t.Fatalf("settled %s: %v", id, err)
	}
}

func TestCompactDeferredRegistrationRunsAtTurnClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		p := &compactProvider{}
		mainStarted := make(chan struct{})
		releaseMain := make(chan struct{})
		s := newCompactTestSession(t, p, 0)
		addCompactTurn(t, s, p, "setup-1", "setup prompt one", strings.Repeat("s", 200))
		addCompactTurn(t, s, p, "setup-2", "setup prompt two", strings.Repeat("t", 200))
		p.push(func(ctx context.Context, _ model.Request) (model.Final, error) {
			close(mainStarted)
			select {
			case <-releaseMain:
				return textFinal("assistant reply"), nil
			case <-ctx.Done():
				return model.Final{}, ctx.Err()
			}
		})
		p.push(func(context.Context, model.Request) (model.Final, error) {
			return textFinal("deferred summary"), nil
		})
		snap, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sub, err := s.Subscribe(ctx, snap.Stamp.At)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		rec, err := s.Submit(ctx, session.Input{ID: "p-defer", Route: session.Prompt, Text: "hello"})
		if err != nil || rec.Disposition != session.Accepted {
			t.Fatalf("submit: %+v %v", rec, err)
		}
		<-mainStarted

		first := make(chan compactResult, 1)
		go func() {
			r, err := s.Compact(ctx, session.CompactRequest{OperationID: "op-defer"})
			first <- compactResult{r, err}
		}()
		waitCompactView(t, sub, "compact_start")
		snap, err = s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !snap.Compacting || snap.CompactID != "op-defer" {
			t.Fatalf("pending deferred op not exposed: %+v", snap)
		}
		if _, err := s.Compact(ctx, session.CompactRequest{OperationID: "op-other"}); !errors.Is(err, session.ErrBusy) {
			t.Fatalf("second deferred op err = %v, want ErrBusy", err)
		}
		second := make(chan compactResult, 1)
		go func() {
			r, err := s.Compact(ctx, session.CompactRequest{OperationID: "op-defer"})
			second <- compactResult{r, err}
		}()
		synctest.Wait()
		close(releaseMain)

		out1 := <-first
		out2 := <-second
		if out1.err != nil || !out1.r.Written || out1.r.Entry == "" || out1.r.Reason != "compacted" {
			t.Fatalf("first deferred receipt: %+v %v", out1.r, out1.err)
		}
		if out2.err != nil || out2.r != out1.r {
			t.Fatalf("same OperationID did not share result: %+v %v vs %+v %v", out2.r, out2.err, out1.r, out1.err)
		}
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run after deferred compact: %+v %v", res, err)
		}
		if _, err := s.WaitForSettled(ctx); err != nil {
			t.Fatal(err)
		}
		summaries := summaryRequests(p.requests())
		if len(summaries) != 1 {
			t.Fatalf("summary requests = %d, want 1", len(summaries))
		}
		if summaries[0].Attachments != nil || summaries[0].Tools != nil || summaries[0].ToolChoice.Mode != "none" {
			t.Fatalf("summary must stay text-only with no attachments/tools: %+v", summaries[0])
		}
		comps := compactionEntries(t, s)
		if len(comps) != 1 || comps[0].ID != out1.r.Entry {
			t.Fatalf("compaction entries = %+v, want one matching %s", comps, out1.r.Entry)
		}
		if _, err := s.Compact(ctx, session.CompactRequest{OperationID: "op-defer"}); !errors.Is(err, session.ErrConflict) {
			t.Fatalf("completed deferred ID reuse err = %v, want ErrConflict", err)
		}
	})
}

func TestCompactDeferredByToolsRunsBeforeNextModelTurn(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	toolStarted := make(chan struct{})
	toolRelease := make(chan struct{})
	probe := &countingTool{name: "probe", entered: toolStarted, release: toolRelease}
	p := &compactProvider{}
	s := openWith(t, scriptedConfig(journal.NewMemory(), p, []tool.Registration{toolRegistration(probe, tool.Read)}), OpenOptions{CWD: dir})
	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}

	// Two prior complete turns so keep-recent-2 still leaves a safe cut while
	// the active tool turn is being closed.
	addCompactTurn(t, s, p, "setup-a", "setup prompt a", "setup reply a")
	addCompactTurn(t, s, p, "setup-b", "setup prompt b", "setup reply b")

	var summaryReq model.Request
	var nextReq model.Request
	p.push(func(context.Context, model.Request) (model.Final, error) {
		return callFinal("call-probe", "probe", `{"path":"x"}`), nil
	})
	p.push(func(_ context.Context, req model.Request) (model.Final, error) {
		summaryReq = req
		return textFinal("tool summary"), nil
	})
	p.push(func(_ context.Context, req model.Request) (model.Final, error) {
		nextReq = req
		return textFinal("after tool summary"), nil
	})

	snap, _ = s.Snapshot(ctx)
	sub, err := s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	rec, err := s.Submit(ctx, session.Input{ID: "p-tool", Route: session.Prompt, Text: "run probe"})
	if err != nil || rec.Disposition != session.Accepted {
		t.Fatalf("submit: %+v %v", rec, err)
	}
	<-toolStarted
	comp := make(chan compactResult, 1)
	go func() {
		r, err := s.Compact(ctx, session.CompactRequest{OperationID: "op-tool"})
		comp <- compactResult{r, err}
	}()
	waitCompactView(t, sub, "compact_start")
	// A pending Steer must stay queued and not be consumed by compaction.
	steer, err := s.Submit(ctx, session.Input{ID: "steer-tool", Route: session.Steer, Target: rec.Run, Text: "STEER_TOOL_MARKER"})
	if err != nil || steer.Disposition != session.Queued || steer.Run != rec.Run {
		t.Fatalf("steer during deferred compact: %+v %v", steer, err)
	}
	close(toolRelease)
	res, err := s.WaitRun(ctx, rec.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("tool run: %+v %v", res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	out := <-comp
	if out.err != nil || !out.r.Written || out.r.Reason != "compacted" {
		t.Fatalf("deferred compact receipt: %+v %v", out.r, out.err)
	}
	if !strings.Contains(requestText(summaryReq), "setup prompt a") {
		t.Fatal("deferred compaction summary input missing compacted prefix")
	}
	if strings.Contains(requestText(summaryReq), "STEER_TOOL_MARKER") {
		t.Fatal("compaction consumed pending steer")
	}
	nextText := requestText(nextReq)
	if !strings.Contains(nextText, "tool summary") || !strings.Contains(nextText, "STEER_TOOL_MARKER") || !strings.Contains(nextText, "executed probe") {
		t.Fatalf("next model request missing compacted summary or steer: %q", nextText)
	}
	if comps := compactionEntries(t, s); len(comps) != 1 {
		t.Fatalf("compaction entries = %d, want 1", len(comps))
	}
}

func TestAutoCompactSoftThresholdS6(t *testing.T) {
	const window = 10000
	t.Run("below threshold does not trigger", func(t *testing.T) {
		p := &compactProvider{}
		s := newCompactTestSession(t, p, window)
		addCompactTurn(t, s, p, "s1", strings.Repeat("p", 10), strings.Repeat("a", 90))
		addCompactTurn(t, s, p, "s2", strings.Repeat("p", 10), strings.Repeat("a", 2990))
		addCompactTurn(t, s, p, "s3", strings.Repeat("p", 10), strings.Repeat("a", 3890))
		addCompactTurn(t, s, p, "final", strings.Repeat("q", 1499), "final reply")
		if got := len(summaryRequests(p.requests())); got != 0 {
			t.Fatalf("below threshold summary requests = %d, want 0", got)
		}
		if comps := compactionEntries(t, s); len(comps) != 0 {
			t.Fatalf("below threshold compaction entries = %d, want 0", len(comps))
		}
	})

	t.Run("exactly 85 percent triggers once", func(t *testing.T) {
		p := &compactProvider{}
		s := newCompactTestSession(t, p, window)
		addCompactTurn(t, s, p, "s1", strings.Repeat("p", 10), strings.Repeat("a", 90))
		addCompactTurn(t, s, p, "s2", strings.Repeat("p", 10), strings.Repeat("a", 2990))
		addCompactTurn(t, s, p, "s3", strings.Repeat("p", 10), strings.Repeat("a", 3890))
		p.push(func(context.Context, model.Request) (model.Final, error) { return textFinal("S"), nil })
		p.push(func(context.Context, model.Request) (model.Final, error) { return textFinal("final reply"), nil })
		rec, err := s.Submit(t.Context(), session.Input{ID: "final", Route: session.Prompt, Text: strings.Repeat("q", 1500)})
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.WaitRun(t.Context(), rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run at 85%%: %+v %v", res, err)
		}
		if _, err := s.WaitForSettled(t.Context()); err != nil {
			t.Fatal(err)
		}
		summaries := summaryRequests(p.requests())
		if len(summaries) != 1 {
			t.Fatalf("at 85%% summary requests = %d, want 1", len(summaries))
		}
		if summaries[0].Attachments != nil || summaries[0].Tools != nil || summaries[0].ToolChoice.Mode != "none" {
			t.Fatalf("auto summary must stay text-only: %+v", summaries[0])
		}
		if comps := compactionEntries(t, s); len(comps) != 1 {
			t.Fatalf("at 85%% compaction entries = %d, want 1", len(comps))
		}
	})

	t.Run("single trigger while still above threshold", func(t *testing.T) {
		ctx := t.Context()
		p := &compactProvider{}
		s := newCompactTestSession(t, p, window)
		// Cumulative history before the final prompt: 100 + 4000 + 4290 = 8390.
		// Cut keeps recent 2 turns (4000+4290); after summary the projection is
		// ~8991, still above 85%, so the crossing guard must suppress repeats.
		addCompactTurn(t, s, p, "s1", strings.Repeat("p", 10), strings.Repeat("a", 90))
		addCompactTurn(t, s, p, "s2", strings.Repeat("p", 10), strings.Repeat("a", 3990))
		addCompactTurn(t, s, p, "s3", strings.Repeat("p", 10), strings.Repeat("a", 4280))
		mainStarted := make(chan struct{})
		releaseMain := make(chan struct{})
		p.push(func(context.Context, model.Request) (model.Final, error) { return textFinal("S"), nil })
		p.push(func(ctx context.Context, req model.Request) (model.Final, error) {
			if !strings.Contains(requestText(req), "S") {
				t.Error("first main request did not see auto summary")
			}
			close(mainStarted)
			select {
			case <-releaseMain:
				return textFinal(strings.Repeat("r", 100)), nil
			case <-ctx.Done():
				return model.Final{}, ctx.Err()
			}
		})
		p.push(func(_ context.Context, req model.Request) (model.Final, error) {
			text := requestText(req)
			if !strings.Contains(text, "S") || !strings.Contains(text, "STEER_REPEAT_MARKER") {
				t.Errorf("second main request missing summary or steer: %q", text)
			}
			return textFinal("done"), nil
		})
		rec, err := s.Submit(ctx, session.Input{ID: "final", Route: session.Prompt, Text: strings.Repeat("q", 700)})
		if err != nil {
			t.Fatal(err)
		}
		<-mainStarted
		if _, err := s.Submit(ctx, session.Input{ID: "steer-repeat", Route: session.Steer, Target: rec.Run, Text: "STEER_REPEAT_MARKER"}); err != nil {
			t.Fatal(err)
		}
		close(releaseMain)
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run still above threshold: %+v %v", res, err)
		}
		if _, err := s.WaitForSettled(ctx); err != nil {
			t.Fatal(err)
		}
		if got := len(summaryRequests(p.requests())); got != 1 {
			t.Fatalf("still-above run auto triggered %d times, want 1", got)
		}
		if comps := compactionEntries(t, s); len(comps) != 1 {
			t.Fatalf("still-above compaction entries = %d, want 1", len(comps))
		}
	})
}

func TestCompactDeferredCancelAndAbort(t *testing.T) {
	t.Run("cancel pending registration", func(t *testing.T) {
		ctx := t.Context()
		p := &compactProvider{}
		mainStarted := make(chan struct{})
		releaseMain := make(chan struct{})
		p.push(func(ctx context.Context, _ model.Request) (model.Final, error) {
			close(mainStarted)
			select {
			case <-releaseMain:
				return textFinal("continued after cancel"), nil
			case <-ctx.Done():
				return model.Final{}, ctx.Err()
			}
		})
		p.setFallback(func(context.Context, model.Request) (model.Final, error) {
			t.Error("canceled pending compaction must not run summary")
			return model.Final{}, &model.Error{Category: model.ErrorModelUnavailable}
		})
		s := newCompactTestSession(t, p, 0)
		snap, _ := s.Snapshot(ctx)
		sub, err := s.Subscribe(ctx, snap.Stamp.At)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		rec, err := s.Submit(ctx, session.Input{ID: "p-cancel", Route: session.Prompt, Text: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		<-mainStarted
		comp := make(chan compactResult, 1)
		go func() {
			r, err := s.Compact(ctx, session.CompactRequest{OperationID: "cancel-pending"})
			comp <- compactResult{r, err}
		}()
		waitCompactView(t, sub, "compact_start")
		if err := s.CancelCompact(ctx, "cancel-pending"); err != nil {
			t.Fatal(err)
		}
		out := <-comp
		if out.err != nil || out.r.Written || out.r.Reason != "canceled" {
			t.Fatalf("pending cancel receipt: %+v %v", out.r, out.err)
		}
		snap, _ = s.Snapshot(ctx)
		if snap.Compacting || snap.CompactID != "" {
			t.Fatalf("pending cancel left compact active: %+v", snap)
		}
		if _, err := s.Compact(ctx, session.CompactRequest{OperationID: "cancel-pending"}); !errors.Is(err, session.ErrConflict) {
			t.Fatalf("canceled ID reuse err = %v, want ErrConflict", err)
		}
		close(releaseMain)
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run after pending cancel: %+v %v", res, err)
		}
		if _, err := s.WaitForSettled(ctx); err != nil {
			t.Fatal(err)
		}
		if got := len(summaryRequests(p.requests())); got != 0 {
			t.Fatalf("summary requests after pending cancel = %d", got)
		}
		if comps := compactionEntries(t, s); len(comps) != 0 {
			t.Fatalf("compaction entries after pending cancel = %d", len(comps))
		}
	})

	t.Run("cancel running summary", func(t *testing.T) {
		ctx := t.Context()
		p := &compactProvider{}
		mainStarted := make(chan struct{})
		releaseMain := make(chan struct{})
		summaryStarted := make(chan struct{})
		s := newCompactTestSession(t, p, 0)
		addCompactTurn(t, s, p, "setup-1", "setup prompt one", strings.Repeat("s", 200))
		addCompactTurn(t, s, p, "setup-2", "setup prompt two", strings.Repeat("t", 200))
		p.push(func(ctx context.Context, _ model.Request) (model.Final, error) {
			close(mainStarted)
			select {
			case <-releaseMain:
				return textFinal("main done"), nil
			case <-ctx.Done():
				return model.Final{}, ctx.Err()
			}
		})
		p.push(func(ctx context.Context, _ model.Request) (model.Final, error) {
			close(summaryStarted)
			<-ctx.Done()
			return model.Final{}, ctx.Err()
		})
		snap, _ := s.Snapshot(ctx)
		sub, err := s.Subscribe(ctx, snap.Stamp.At)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		rec, err := s.Submit(ctx, session.Input{ID: "p-cancel-run", Route: session.Prompt, Text: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		<-mainStarted
		comp := make(chan compactResult, 1)
		go func() {
			r, err := s.Compact(ctx, session.CompactRequest{OperationID: "cancel-running"})
			comp <- compactResult{r, err}
		}()
		waitCompactView(t, sub, "compact_start")
		close(releaseMain)
		<-summaryStarted
		if err := s.CancelCompact(ctx, "cancel-running"); err != nil {
			t.Fatal(err)
		}
		out := <-comp
		if out.err != nil || out.r.Written || out.r.Reason != "canceled" {
			t.Fatalf("running cancel receipt: %+v %v", out.r, out.err)
		}
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run after running cancel: %+v %v", res, err)
		}
		if _, err := s.WaitForSettled(ctx); err != nil {
			t.Fatal(err)
		}
		if comps := compactionEntries(t, s); len(comps) != 0 {
			t.Fatalf("compaction entries after running cancel = %d", len(comps))
		}
	})

	t.Run("abort cancels running summary", func(t *testing.T) {
		ctx := t.Context()
		p := &compactProvider{}
		mainStarted := make(chan struct{})
		releaseMain := make(chan struct{})
		summaryStarted := make(chan struct{})
		s := newCompactTestSession(t, p, 0)
		addCompactTurn(t, s, p, "setup-1", "setup prompt one", strings.Repeat("s", 200))
		addCompactTurn(t, s, p, "setup-2", "setup prompt two", strings.Repeat("t", 200))
		p.push(func(ctx context.Context, _ model.Request) (model.Final, error) {
			close(mainStarted)
			select {
			case <-releaseMain:
				return textFinal("main done"), nil
			case <-ctx.Done():
				return model.Final{}, ctx.Err()
			}
		})
		p.push(func(ctx context.Context, _ model.Request) (model.Final, error) {
			close(summaryStarted)
			<-ctx.Done()
			return model.Final{}, ctx.Err()
		})
		snap, _ := s.Snapshot(ctx)
		sub, err := s.Subscribe(ctx, snap.Stamp.At)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		rec, err := s.Submit(ctx, session.Input{ID: "p-abort-run", Route: session.Prompt, Text: "hello"})
		if err != nil {
			t.Fatal(err)
		}
		<-mainStarted
		comp := make(chan compactResult, 1)
		go func() {
			r, err := s.Compact(ctx, session.CompactRequest{OperationID: "abort-running"})
			comp <- compactResult{r, err}
		}()
		waitCompactView(t, sub, "compact_start")
		close(releaseMain)
		<-summaryStarted
		if _, err := s.Abort(ctx, rec.Run, session.Interrupt); err != nil {
			t.Fatal(err)
		}
		out := <-comp
		if out.err != nil || out.r.Written || out.r.Reason != "canceled" {
			t.Fatalf("abort cancel receipt: %+v %v", out.r, out.err)
		}
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunStopped {
			t.Fatalf("run after abort: %+v %v", res, err)
		}
		if _, err := s.WaitForSettled(ctx); err != nil {
			t.Fatal(err)
		}
		if comps := compactionEntries(t, s); len(comps) != 0 {
			t.Fatalf("compaction entries after abort = %d", len(comps))
		}
	})
}
