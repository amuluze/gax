package coding

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type providerFunc func(context.Context, model.Request, func(model.Delta) error) (model.Final, error)

func (f providerFunc) Generate(ctx context.Context, r model.Request, emit func(model.Delta) error) (model.Final, error) {
	return f(ctx, r, emit)
}

func scriptedConfig(b journal.MemoryBackend, p model.Provider, regs []tool.Registration) Config {
	var n atomic.Int64
	base := session.ModelSelection{Provider: "test", Model: "script", TargetID: "test/script"}
	other := session.ModelSelection{Provider: "test", Model: "other", TargetID: "test/other"}
	return Config{
		Now: time.Now, NewID: func(kind string) string { return fmt.Sprint(kind, n.Add(1)) },
		Store: b, Runs: make(chan struct{}, 16),
		Loop:  agent.Loop{Provider: p, Slots: make(chan struct{}, 8), MaxTurns: 64, MaxGenerates: 128, MaxTokens: 1_000_000},
		Tools: regs, DefaultModel: base, Models: []session.ModelSelection{base, other},
		ApprovalFloor: session.ApprovalYolo, ApprovalTimeout: 5 * time.Second,
	}
}

func openWith(t *testing.T, cfg Config, opts OpenOptions) *Session {
	t.Helper()
	s, err := Open(t.Context(), cfg, opts, func(message.SessionID) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	return s
}

func TestSteerTurnsAndContinueK01S1(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 8)
	release := make(chan struct{}, 8)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	s := openTest(t, cfg)
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.WorkspaceEnabled || snap.WorkspaceSavedEnabled || snap.ApprovalMode != session.ApprovalWrite {
		t.Fatal(snap, err)
	}
	start, err := s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer start.Close()

	r1, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "first"})
	if err != nil || r1.Disposition != session.Accepted || r1.Run == "" {
		t.Fatal(r1, err)
	}
	<-started
	if r, err := s.Submit(ctx, session.Input{ID: "bad", Route: session.Prompt, Text: "busy"}); err != nil || r.Reason != "run_active_use_steer" {
		t.Fatal(r, err)
	}
	if r, err := s.Submit(ctx, session.Input{ID: "wrong", Route: session.Steer, Target: "other-run", Text: "busy"}); err != nil || r.Reason != "invalid_target" {
		t.Fatal(r, err)
	}
	var steers []session.Receipt
	for i, text := range []string{"one", "two", "three"} {
		r, err := s.Submit(ctx, session.Input{ID: message.PromptID(fmt.Sprintf("s%d", i+1)), Route: session.Steer, Target: r1.Run, Text: text})
		if err != nil || r.Disposition != session.Queued || r.Outcome != session.OutcomePending || r.Run != r1.Run || r.InputID == "" {
			t.Fatal(r, err)
		}
		steers = append(steers, r)
	}
	if dup, err := s.Submit(ctx, session.Input{ID: "s1", Route: session.Steer, Target: r1.Run, Text: "one"}); err != nil || dup != steers[0] {
		t.Fatal(dup, err)
	}
	snap, err = s.Snapshot(ctx)
	if err != nil || snap.State != session.StateRunning || len(snap.Pending) != 3 {
		t.Fatal(snap, err)
	}
	for i, p := range snap.Pending {
		if p.Route != session.Steer || p.Receipt.ID != steers[i].ID || p.Claimed {
			t.Fatal(p)
		}
	}
	for i := range 3 {
		release <- struct{}{}
		<-started
		if got, err := s.LookupInput(ctx, steers[i].ID); err != nil || got.Outcome != session.OutcomeDurable {
			t.Fatalf("steer %d before delivery: %+v %v", i, got, err)
		}
	}
	release <- struct{}{}
	res, err := s.Control().WaitRun(ctx, r1.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	cur, err := s.Control().WaitForSettled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range steers {
		got, err := s.LookupInput(ctx, r.ID)
		if err != nil || got.Outcome != session.OutcomeDelivered {
			t.Fatal(r, got, err)
		}
	}
	pager, err := s.Observer().HistoryPage(ctx, "", 50)
	if err != nil || len(pager.Entries) != 8 {
		t.Fatal(pager, err)
	}
	wantInputs := []message.InputID{r1.InputID, steers[0].InputID, steers[1].InputID, steers[2].InputID}
	userTexts := []string{"first", "one", "two", "three"}
	for i := range 4 {
		u := pager.Entries[i*2]
		a := pager.Entries[i*2+1]
		if u.Type != "message" || u.InputID != wantInputs[i] || u.Message == nil || u.Message.Role != "user" || a.Message == nil || a.Message.Role != "assistant" {
			t.Fatalf("turn %d: %+v %+v", i, u, a)
		}
		if got := string(a.Message.Parts[0].(message.Text)); got != "收到："+userTexts[i] {
			t.Fatalf("turn %d assistant received %q", i, got)
		}
	}
	// Drain events from cursor without relying on sleeps, then verify one
	// Run terminal and one settled event across all four turns.
	sub, err := s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	var runTerminals, settled int
	for seq := snap.Stamp.At.Seq + 1; seq <= cur.Seq; seq++ {
		e, err := sub.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		switch p := e.Payload.(type) {
		case session.RunEvent:
			if p.Result != nil {
				runTerminals++
			}
		case session.SettledEvent:
			settled++
		}
	}
	if runTerminals != 1 || settled != 1 {
		t.Fatalf("terminal=%d settled=%d", runTerminals, settled)
	}

	// Continue requests omit user history but preserve draft and staged sources.
	rev, err := s.SaveDraft(ctx, message.DraftState{Text: "unfinished"})
	if err != nil || rev != 1 {
		t.Fatal(rev, err)
	}
	cr, err := s.Submit(ctx, session.Input{ID: "cont", Continue: true})
	if err != nil || cr.Disposition != session.Accepted || cr.Run == "" || cr.Run == r1.Run {
		t.Fatal(cr, err)
	}
	<-started
	release <- struct{}{}
	res, err = s.WaitRun(ctx, cr.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err = s.Snapshot(ctx)
	if err != nil || snap.Draft.Text != "unfinished" || snap.Draft.Revision != 1 {
		t.Fatal(snap, err)
	}
	all, err := s.HistoryPage(ctx, "", 50)
	if err != nil || len(all.Entries) != 10 || all.Entries[8].Type != "note" || all.Entries[8].Summary != "continue" || all.Entries[9].Message.Role != "assistant" {
		t.Fatal(all, err)
	}
}

func TestWithdrawRestoreAndInterruptK15S2(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 4)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: make(chan struct{})})
	s := openTest(t, cfg)
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	for i, text := range []string{"first", "second", "third"} {
		got, err := s.Submit(ctx, session.Input{ID: message.PromptID(fmt.Sprintf("q%d", i)), Route: session.Steer, Target: r.Run, Text: text})
		if err != nil || got.Disposition != session.Queued {
			t.Fatal(got, err)
		}
	}
	if err := s.CancelInput(ctx, "q1", true); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(ctx)
	if err != nil || len(snap.Staged) != 1 || len(snap.Pending) != 2 || snap.Staged[0].Text != "second" {
		t.Fatal(snap, err)
	}
	if err := s.CancelInput(ctx, "q0", false); err != nil {
		t.Fatal(err)
	}
	snap, err = s.Snapshot(ctx)
	if err != nil || len(snap.Pending) != 1 || len(snap.Staged) != 1 {
		t.Fatal(snap, err)
	}
	stop, err := s.Abort(ctx, r.Run, session.Interrupt)
	if err != nil || stop.RestoreID != "" || len(stop.Restored) != 0 {
		t.Fatal(stop, err)
	}
	snap, err = s.Snapshot(ctx)
	if err != nil || len(snap.Pending) != 0 || len(snap.Restores) != 0 || len(snap.Staged) != 2 {
		t.Fatal(snap, err)
	}
	res, err := s.WaitRun(ctx, r.Run)
	if err != nil || res.Outcome != session.RunStopped || res.Reason != "user_abort" {
		t.Fatal(res, err)
	}
	if got, err := s.LookupInput(ctx, "q0"); err != nil || got.Outcome != session.OutcomeWithdrawn {
		t.Fatal(got, err)
	}
	if err := s.RemoveStaged(ctx, snap.Staged[0].InputID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveStaged(ctx, snap.Staged[0].InputID); err != nil {
		t.Fatal(err)
	}

	// A second stop withdraws the remaining queued item as a durable batch.
	release := make(chan struct{}, 1)
	cfg.Loop.Provider = providers.Demo{Started: started, Release: release}
	s2 := openTest(t, cfg)
	r2, err := s2.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "base"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := s2.Submit(ctx, session.Input{ID: "w1", Route: session.Steer, Target: r2.Run, Text: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Submit(ctx, session.Input{ID: "w2", Route: session.Steer, Target: r2.Run, Text: "two"}); err != nil {
		t.Fatal(err)
	}
	stop, err = s2.Abort(ctx, r2.Run, session.Withdraw)
	if err != nil || stop.RestoreID == "" || len(stop.Restored) != 2 || stop.Restored[0].ID != "w1" || stop.Restored[1].ID != "w2" {
		t.Fatal(stop, err)
	}
	snap2, err := s2.Snapshot(ctx)
	if err != nil || len(snap2.Restores) != 1 || snap2.Restores[0].ID != stop.RestoreID || snap2.Restores[0].Items[0].Text != "one" || snap2.Restores[0].Items[1].Text != "two" {
		t.Fatal(snap2, err)
	}
	if got, err := s2.LookupInput(ctx, "w1"); err != nil || got.Outcome != session.OutcomeWithdrawn {
		t.Fatal(got, err)
	}
	// Merge conflicts leave the batch intact; retry with current draft revision.
	rev, err := s2.SaveDraft(ctx, message.DraftState{Text: "mine"})
	if err != nil || rev != 1 {
		t.Fatal(rev, err)
	}
	err = s2.ResolveRestore(ctx, stop.RestoreID, session.RestoreResolution{Draft: message.DraftState{Text: "merged", Revision: 0}})
	if !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	snap2, _ = s2.Snapshot(ctx)
	if len(snap2.Restores) != 1 {
		t.Fatal(snap2)
	}
	err = s2.ResolveRestore(ctx, stop.RestoreID, session.RestoreResolution{Draft: message.DraftState{Text: "mine + one + two", Revision: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.ResolveRestore(ctx, stop.RestoreID, session.RestoreResolution{Draft: message.DraftState{Text: "again", Revision: 1}}); err != nil {
		t.Fatal(err)
	}
	snap2, _ = s2.Snapshot(ctx)
	if snap2.Draft.Text != "mine + one + two" || snap2.Draft.Revision != 2 || len(snap2.Restores) != 0 {
		t.Fatal(snap2)
	}
}

func TestStagedResubmitAndDraftVersionsK15K07(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 4)
	release := make(chan struct{}, 4)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	s := openTest(t, cfg)
	blob, err := s.PutAttachment(ctx, "text/plain", strings.NewReader("attachment"))
	if err != nil {
		t.Fatal(err)
	}
	rev, err := s.SaveDraft(ctx, message.DraftState{Text: "old", Files: []message.Blob{blob}})
	if err != nil || rev != 1 {
		t.Fatal(rev, err)
	}
	read, err := s.OpenAttachment(ctx, blob)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, err := read.Read(buf)
	read.Close()
	if err != nil && err.Error() != "EOF" || string(buf[:n]) != "attachment" {
		t.Fatal(string(buf[:n]), err)
	}
	if _, err := s.SaveDraft(ctx, message.DraftState{Text: "stale", Revision: 0}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.PutAttachment(ctx, "text/plain", strings.NewReader(strings.Repeat("x", maxAttachmentBytes+1))); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}

	// Persisted newer draft survives an admission carrying an older revision.
	if rev2, err := s.SaveDraft(ctx, message.DraftState{Text: "newer", Revision: 1, Files: []message.Blob{blob}}); err != nil || rev2 != 2 {
		t.Fatal(rev2, err)
	}
	old := uint64(1)
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "send", DraftRevision: &old})
	if err != nil || r.Disposition != session.Accepted {
		t.Fatal(r, err)
	}
	<-started
	snap, _ := s.Snapshot(ctx)
	if snap.Draft.Text != "newer" || snap.Draft.Revision != 2 {
		t.Fatalf("late admission cleared newer draft: %+v", snap.Draft)
	}
	release <- struct{}{}
	if _, err := s.WaitRun(ctx, r.Run); err != nil {
		t.Fatal(err)
	}
	_, _ = s.WaitForSettled(ctx)

	// Put an item into staged via a canceled Steer, then reject mismatched resend.
	r2, err := s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "base"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := s.Submit(ctx, session.Input{ID: "st", Route: session.Steer, Target: r2.Run, Text: "staged text"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelInput(ctx, "st", true); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Staged) != 1 {
		t.Fatal(snap.Staged)
	}
	stagedID := snap.Staged[0].InputID
	if res, err := s.Submit(ctx, session.Input{ID: "bad-resubmit", Route: session.Steer, Target: r2.Run, Text: "different", OriginInputID: stagedID}); err != nil || res.Reason != "staged_mismatch" {
		t.Fatal(res, err)
	}
	if snap, _ := s.Snapshot(ctx); len(snap.Staged) != 1 {
		t.Fatal(snap.Staged)
	}
	// Stop base run cleanly before resubmitting the staged item.
	if _, err := s.Abort(ctx, r2.Run, session.Interrupt); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	_, _ = s.WaitRun(ctx, r2.Run)
	// Resume the staged item as a fresh Prompt.
	res, err := s.Submit(ctx, session.Input{ID: "re", Route: session.Prompt, Text: "staged text", OriginInputID: stagedID})
	if err != nil || res.Disposition != session.Accepted {
		t.Fatal(res, err)
	}
	<-started
	release <- struct{}{}
	if _, err := s.WaitRun(ctx, res.Run); err != nil {
		t.Fatal(err)
	}
	_, _ = s.WaitForSettled(ctx)
	snap, _ = s.Snapshot(ctx)
	if len(snap.Staged) != 0 {
		t.Fatal(snap.Staged)
	}

	// Clearing the matching draft revision advances it, blocking stale saves.
	current := snap.Draft.Revision
	r3, err := s.Submit(ctx, session.Input{ID: "clear", Route: session.Prompt, Text: "clear now", DraftRevision: &current})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	release <- struct{}{}
	if _, err := s.WaitRun(ctx, r3.Run); err != nil {
		t.Fatal(err)
	}
	_, _ = s.WaitForSettled(ctx)
	snap, _ = s.Snapshot(ctx)
	if snap.Draft.Text != "" || snap.Draft.Revision != current+1 {
		t.Fatal(snap.Draft)
	}
	if _, err := s.SaveDraft(ctx, message.DraftState{Text: "late", Revision: current}); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
}

func TestInputCapacityK44(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 4)
	release := make(chan struct{}, 4)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	s := openTest(t, cfg)
	rev, err := s.SaveDraft(ctx, message.DraftState{Text: "preserved"})
	if err != nil || rev != 1 {
		t.Fatal(rev, err)
	}
	raw, _ := s.Submit(ctx, session.Input{ID: "too-big", Route: session.Prompt, Text: strings.Repeat("x", maxInputBytes), DraftRevision: &rev})
	if raw.Disposition != session.Rejected || raw.Reason != "input_too_large" {
		t.Fatal(raw)
	}
	snap, _ := s.Snapshot(ctx)
	if snap.Draft.Text != "preserved" || snap.Draft.Revision != 1 {
		t.Fatal(snap.Draft)
	}
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "base"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	large := strings.Repeat("y", 132<<10)
	rejectedAt := 0
	for i := range 40 {
		res, err := s.Submit(ctx, session.Input{ID: message.PromptID(fmt.Sprint("s", i)), Route: session.Steer, Target: r.Run, Text: large})
		if err != nil {
			t.Fatal(err)
		}
		if res.Disposition == session.Rejected {
			if res.Reason != "queue_full" {
				t.Fatal(res)
			}
			rejectedAt = i
			break
		}
	}
	if rejectedAt == 0 || rejectedAt >= 32 {
		t.Fatalf("pending limit reached at %d", rejectedAt)
	}
	if _, err := s.Abort(ctx, r.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
}

func TestMetadataFailureDoesNotPoisonNextOptionK16(t *testing.T) {
	ctx := t.Context()
	base := journal.NewMemory()
	b := &failMetaStore{MemoryBackend: base}
	cfg := scriptedConfig(b, providerFunc(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return model.Final{Stop: model.StopEnd, Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("ok")}}}, nil
	}), nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	snap, _ := s.Snapshot(ctx)
	before := snap.ConfigRevision
	b.fail.Store(true)
	if _, err := s.SetModel(ctx, session.ModelSelection{Provider: "test", Model: "other", TargetID: "test/other"}); err == nil {
		t.Fatal("injected SaveMeta failure was not surfaced")
	}
	if _, err := s.SetThinking(ctx, model.ThinkingConfig{Level: "low", BudgetTokens: 123}); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if snap.Model.Model != "script" || snap.Thinking.Level != "low" || snap.Thinking.BudgetTokens != 123 || snap.ConfigRevision != before+1 {
		t.Fatal(snap.Model, snap.Thinking, snap.ConfigRevision)
	}
	m, err := base.LoadMeta(ctx, s.ID())
	if err != nil || m.ModelID != "script" || m.ThinkingLevel != "low" || m.ThinkingBudgetTokens != 123 {
		t.Fatal(m, err)
	}
}

type failMetaStore struct {
	journal.MemoryBackend
	fail atomic.Bool
}

func (b *failMetaStore) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	if b.fail.Swap(false) {
		return 0, errors.New("injected SaveMeta failure")
	}
	return b.MemoryBackend.SaveMeta(ctx, expected, m)
}
