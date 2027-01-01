package coding

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

// waitStreamPreviews polls Snapshot until keep accepts the live stream
// previews: merged text deltas (§5.2) may sit in the 16ms coalescing window
// before they are published. It returns the snapshot that satisfied keep.
func waitStreamPreviews(t *testing.T, ctx context.Context, s *Session, want string, keep func([]session.StreamPreview) bool) session.Snapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		snap, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if keep(snap.Streams) {
			return snap
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not flushed within the coalescing window: %+v", want, snap.Streams)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestOldRunAbortCannotCancelNewRunK13(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 2)
	release := make(chan struct{}, 2)
	cfg := scriptedConfig(journal.NewMemory(), providers.Demo{Started: started, Release: release}, nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	r1, err := s.Submit(ctx, session.Input{ID: "r1", Route: session.Prompt, Text: "first"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	release <- struct{}{}
	if res, err := s.WaitRun(ctx, r1.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
	_, _ = s.WaitForSettled(ctx)

	r2, err := s.Submit(ctx, session.Input{ID: "r2", Route: session.Prompt, Text: "second"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	stop, err := s.Abort(ctx, r1.Run, session.Interrupt)
	if err != nil || stop.RestoreID != "" || len(stop.Restored) != 0 {
		t.Fatal(stop, err)
	}
	snap, _ := s.Snapshot(ctx)
	if snap.State != session.StateRunning || snap.LastRun == nil || snap.LastRun.ID != r1.Run {
		t.Fatal(snap.State, snap.LastRun)
	}
	release <- struct{}{}
	if res, err := s.WaitRun(ctx, r2.Run); err != nil || res.Outcome != session.RunCompleted {
		t.Fatal(res, err)
	}
}

type blockingProvider struct {
	started chan<- struct{}
	release <-chan struct{}
}

func (b blockingProvider) Generate(ctx context.Context, _ model.Request, _ func(model.Delta) error) (model.Final, error) {
	if b.started != nil {
		b.started <- struct{}{}
	}
	<-b.release
	if err := ctx.Err(); err != nil {
		return model.Final{}, &model.Error{Category: model.ErrorUnsafeReplay, Cause: err}
	}
	return textFinal("done"), nil
}

func waitStopping(t *testing.T, sub session.Subscription) {
	t.Helper()
	for {
		e, err := sub.Next(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if ev, ok := e.Payload.(session.RunEvent); ok && ev.State == session.StateStopping {
			return
		}
	}
}

func TestStopFirstPolicyWinsK02S2(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	cfg := scriptedConfig(journal.NewMemory(), blockingProvider{started: started, release: release}, nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	snap, _ := s.Snapshot(ctx)
	sub, err := s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "wait"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := s.Submit(ctx, session.Input{ID: "s", Route: session.Steer, Target: r.Run, Text: "later"}); err != nil {
		t.Fatal(err)
	}
	first := make(chan struct {
		stop session.StopResult
		err  error
	}, 1)
	go func() {
		st, err := s.Abort(ctx, r.Run, session.Withdraw)
		first <- struct {
			stop session.StopResult
			err  error
		}{st, err}
	}()
	waitStopping(t, sub)
	if _, err := s.Abort(ctx, r.Run, session.Interrupt); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	close(release)
	result := <-first
	if result.err != nil || result.stop.RestoreID == "" || len(result.stop.Restored) != 1 || result.stop.Restored[0].ID != "s" {
		t.Fatal(result)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunStopped || res.Reason != "user_abort" {
		t.Fatal(res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Restores) != 1 || len(snap.Staged) != 0 || len(snap.Pending) != 0 {
		t.Fatal(snap.Restores, snap.Staged, snap.Pending)
	}
	// Another stop of the same finished identity must not consume the batch.
	if st, err := s.Abort(ctx, r.Run, session.Withdraw); err != nil || st.RestoreID != "" || len(st.Restored) != 0 {
		t.Fatal(st, err)
	}
}

func TestAbortTimeoutLeavesDurableRestoreK15S2(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	cfg := scriptedConfig(journal.NewMemory(), blockingProvider{started: started, release: release}, nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	snap, _ := s.Snapshot(ctx)
	sub, err := s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "wait"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := s.Submit(ctx, session.Input{ID: "s", Route: session.Steer, Target: r.Run, Text: "take back"}); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()
	done := make(chan error, 1)
	go func() {
		_, err := s.Abort(waitCtx, r.Run, session.Withdraw)
		done <- err
	}()
	waitStopping(t, sub)
	cancelWait()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("Abort timeout should end only the caller wait:", err)
	}
	close(release)
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunStopped {
		t.Fatal(res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Restores) != 1 {
		t.Fatal(snap)
	}
	id := snap.Restores[0].ID
	if err := s.ResolveRestore(ctx, id, session.RestoreResolution{ToStaged: true}); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Restores) != 0 || len(snap.Staged) != 1 || snap.Staged[0].Text != "take back" {
		t.Fatal(snap.Restores, snap.Staged)
	}
	if err := s.ResolveRestore(ctx, id, session.RestoreResolution{ToStaged: true}); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Staged) != 1 {
		t.Fatal("duplicate restore resolution duplicated staged content")
	}
}

func TestStopDuringClaimSyncKeepsSingleHistoryEntryK02K47(t *testing.T) {
	ctx := t.Context()
	b := &pausedStore{MemoryBackend: journal.NewMemory()}
	cfg := configuration(b, providers.Demo{})
	s := openTest(t, cfg)
	b.syncAt = make(chan struct{})
	b.resume = make(chan struct{})
	r, err := s.Submit(ctx, prompt)
	if err != nil {
		t.Fatalf("Submit returned before the async claim sync: %v", err)
	}
	<-b.syncAt
	got, err := s.LookupInput(ctx, prompt.ID)
	if err != nil || got.Outcome != session.OutcomeCommitted {
		t.Fatalf("claim before sync: %+v %v", got, err)
	}
	abort := make(chan error, 1)
	go func() {
		_, err := s.Abort(ctx, r.Run, session.Withdraw)
		abort <- err
	}()
	// C must continue processing stop/query while the writer is blocked.
	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for snap.State != session.StateStopping {
		snap, err = s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
	}
	close(b.resume)
	if err := <-abort; err != nil {
		t.Fatal(err)
	}
	if res, err := s.WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunStopped {
		t.Fatal(res, err)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := s.HistoryPage(ctx, "", 10)
	if err != nil || len(page.Entries) != 1 || page.Entries[0].InputID != r.InputID {
		t.Fatal(page, err)
	}
	snap, _ = s.Snapshot(ctx)
	if len(snap.Restores) != 0 || len(snap.Staged) != 0 {
		t.Fatal(snap.Restores, snap.Staged)
	}
	if got, _ := s.LookupInput(ctx, prompt.ID); got.Outcome != session.OutcomeFailed {
		t.Fatal(got)
	}
}

func TestSnapshotRecoveryDuringStreamAndDraftK17(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	provider := providerFunc(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: "partial"}); err != nil {
			return model.Final{}, err
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
		return textFinal("complete"), nil
	})
	cfg := scriptedConfig(journal.NewMemory(), provider, nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	if _, err := s.SetThinking(ctx, model.ThinkingConfig{Level: "high", BudgetTokens: 300}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetApprovalMode(ctx, session.ApprovalAlwaysAsk); err != nil {
		t.Fatal(err)
	}
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	blob, err := s.PutAttachment(ctx, "text/plain", strings.NewReader("file body"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveDraft(ctx, message.DraftState{Text: "draft", Files: []message.Blob{blob}}); err != nil {
		t.Fatal(err)
	}
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := s.Submit(ctx, session.Input{ID: "steer", Route: session.Steer, Target: r.Run, Text: "new direction"}); err != nil {
		t.Fatal(err)
	}
	snap = waitStreamPreviews(t, ctx, s, "partial", func(ps []session.StreamPreview) bool {
		return len(ps) == 1 && ps[0].Text == "partial"
	})
	if snap.Model.Provider != "test" || snap.Thinking.Level != "high" || snap.Thinking.BudgetTokens != 300 || snap.ApprovalMode != session.ApprovalAlwaysAsk {
		t.Fatal(snap.Model, snap.Thinking, snap.ApprovalMode)
	}
	if snap.WorkspaceEnabled != true || snap.Draft.Text != "draft" || len(snap.Draft.Files) != 1 || snap.Draft.Files[0] != blob {
		t.Fatal(snap.WorkspaceEnabled, snap.Draft)
	}
	if len(snap.Pending) != 1 || snap.Pending[0].Receipt.ID != "steer" || snap.Pending[0].Claimed || len(snap.Streams) != 1 {
		t.Fatal(snap.Pending, snap.Streams)
	}
	if snap.Streams[0].Text != "partial" || snap.Streams[0].Run != r.Run || snap.Streams[0].Version == 0 {
		t.Fatal(snap.Streams)
	}
	if len(snap.Admitting) != 0 || snap.SaveErr != "" || snap.State != session.StateRunning {
		t.Fatal(snap.Admitting, snap.SaveErr, snap.State)
	}
	// A fresh observer can reconstruct exactly these values from Snapshot.
	snap2, page, err := s.SnapshotPage(ctx, 10)
	if err != nil || snap2.View != page.View || snap2.Stamp.At != snap.Stamp.At || snap2.Draft.Revision != snap.Draft.Revision {
		t.Fatal(snap2, page, err)
	}
	// Cancel stream, verify partial preview persists in FailedStreams, then
	// starts a new Run and is cleared.
	if _, err := s.Abort(ctx, r.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitRun(ctx, r.Run); err != nil {
		t.Fatal(err)
	}
	_, _ = s.WaitForSettled(ctx)
	snap, _ = s.Snapshot(ctx)
	if len(snap.FailedStreams) != 1 || snap.FailedStreams[0].Text != "partial" {
		t.Fatal(snap.FailedStreams)
	}
}

func TestSaveErrorVisibleWithoutCloseDeadlock(t *testing.T) {
	ctx := t.Context()
	base := journal.NewMemory()
	b := &failFirstMetaStore{MemoryBackend: base}
	cfg := scriptedConfig(b, providerFunc(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		return textFinal("ok"), nil
	}), nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	b.fail.Store(true)
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "hi"})
	if err == nil || r.Disposition != session.Rejected {
		t.Fatal(r, err)
	}
	snap, _ := s.Snapshot(ctx)
	if snap.SaveErr == "" || snap.State != session.StateIdle {
		t.Fatal(snap.SaveErr, snap.State)
	}
}

func waitSnapshot(t *testing.T, s *Session, pred func(session.Snapshot) bool) session.Snapshot {
	t.Helper()
	for range 100000 {
		snap, err := s.Snapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if pred(snap) {
			return snap
		}
		runtime.Gosched()
	}
	t.Fatal("condition not reached")
	return session.Snapshot{}
}

func waitDurableInput(t *testing.T, s *Session, id message.PromptID) {
	t.Helper()
	for range 100000 {
		receipt, err := s.LookupInput(t.Context(), id)
		if err == nil && receipt.Outcome == session.OutcomeDurable {
			return
		}
		if err != nil && !errors.Is(err, session.ErrBusy) && !errors.Is(err, session.ErrOutcomeUnknown) {
			t.Fatal(err)
		}
		runtime.Gosched()
	}
	t.Fatal("input never became durable")
}

func installLoopBarrier(cfg *Config, target string) (entered, release chan struct{}) {
	entered = make(chan struct{})
	release = make(chan struct{})
	cfg.loopHook = func(_ context.Context, stage string) {
		if stage == target {
			close(entered)
			<-release
		}
	}
	return entered, release
}

func abortAfterStopping(t *testing.T, s *Session, runID message.RunID, policy session.StopPolicy, release chan struct{}) session.StopResult {
	t.Helper()
	done := make(chan struct {
		stop session.StopResult
		err  error
	}, 1)
	go func() {
		stop, err := s.Abort(t.Context(), runID, policy)
		done <- struct {
			stop session.StopResult
			err  error
		}{stop, err}
	}()
	waitSnapshot(t, s, func(snap session.Snapshot) bool { return snap.State == session.StateStopping })
	close(release)
	out := <-done
	if out.err != nil {
		t.Fatal(out.err)
	}
	return out.stop
}

func TestClaimBeforeCommitStopRecoversOnceK02K14S2(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stage  string
		policy session.StopPolicy
	}{
		{"reply unread", "after-next-request", session.Withdraw},
		{"granted before commit", "after-claim", session.Interrupt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg := scriptedConfig(journal.NewMemory(), providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
				t.Fatal("provider dispatched after uncommitted claim stop")
				return textFinal("unexpected"), nil
			}), nil)
			entered, release := installLoopBarrier(&cfg, tc.stage)
			s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
			started := make(chan session.Receipt, 1)
			go func() {
				r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "wait for claim"})
				if err != nil {
					t.Error(err)
				}
				started <- r
			}()
			<-entered
			snap := waitSnapshot(t, s, func(snap session.Snapshot) bool {
				return len(snap.Pending) == 1 && snap.Pending[0].Claimed
			})
			if snap.Pending[0].Receipt.ID != "p1" || snap.Pending[0].Receipt.Disposition != session.Accepted {
				t.Fatal(snap.Pending)
			}
			r, err := s.LookupInput(ctx, "p1")
			if err != nil || r.Run == "" {
				t.Fatal(r, err)
			}
			stop := abortAfterStopping(t, s, r.Run, tc.policy, release)
			<-started
			if _, err := s.WaitForSettled(ctx); err != nil {
				t.Fatal(err)
			}
			final, _ := s.Snapshot(ctx)
			page, _ := s.HistoryPage(ctx, "", 10)
			if len(page.Entries) != 0 || len(final.Pending) != 0 {
				t.Fatal(page, final.Pending)
			}
			if tc.policy == session.Withdraw {
				if stop.RestoreID == "" || len(stop.Restored) != 1 || stop.Restored[0].Text != "wait for claim" || len(final.Restores) != 1 || len(final.Staged) != 0 {
					t.Fatal(stop, final.Restores, final.Staged)
				}
			} else {
				if stop.RestoreID != "" || len(stop.Restored) != 0 || len(final.Staged) != 1 || len(final.Restores) != 0 || final.Staged[0].Text != "wait for claim" {
					t.Fatal(stop, final.Staged, final.Restores)
				}
			}
		})
	}
}

func TestCommitReplyUnreadLeavesSingleHistoryEntryK14S2(t *testing.T) {
	ctx := t.Context()
	providerCalls := atomic.Int32{}
	cfg := scriptedConfig(journal.NewMemory(), providerFunc(func(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
		providerCalls.Add(1)
		return textFinal("must not run"), nil
	}), nil)
	entered, release := installLoopBarrier(&cfg, "after-commit-request")
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "committed once"})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	waitDurableInput(t, s, "p1")
	snap := waitSnapshot(t, s, func(snap session.Snapshot) bool {
		return len(snap.Pending) == 0 && snap.Revision == 1
	})
	if snap.State != session.StateRunning || len(snap.Staged) != 0 || len(snap.Restores) != 0 {
		t.Fatal(snap)
	}
	stop := abortAfterStopping(t, s, r.Run, session.Interrupt, release)
	if stop.RestoreID != "" || len(stop.Restored) != 0 {
		t.Fatal(stop)
	}
	if _, err := s.WaitForSettled(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := s.HistoryPage(ctx, "", 10)
	if err != nil || len(page.Entries) != 1 || page.Entries[0].InputID != r.InputID {
		t.Fatal(page, err)
	}
	final, _ := s.Snapshot(ctx)
	if len(final.Staged) != 0 || len(final.Restores) != 0 || len(final.Pending) != 0 || providerCalls.Load() != 0 {
		t.Fatal(final, providerCalls.Load())
	}
	if got, _ := s.LookupInput(ctx, "p1"); got.Outcome != session.OutcomeFailed || got.Reason != "user_abort" {
		t.Fatal(got)
	}
}

func TestCanceledAndStaleClaimRequestsDoNotIssueTicketsK14(t *testing.T) {
	r := &run{loopGen: 2, loopRunning: true}
	c := &coordinator{active: r}
	resp := make(chan loopTurn, 1)
	r.cancelRequest("cancelled")
	c.handleNextTurn(r, 2, "cancelled", resp)
	if len(resp) != 0 || r.claim != nil {
		t.Fatal("canceled queued request issued a claim or reply")
	}
	c.handleNextTurn(r, 1, "stale-generation", resp)
	if got := <-resp; got.kind != loopTurnExit {
		t.Fatalf("stale Loop generation got %+v", got)
	}
	if r.claim != nil {
		t.Fatal("stale generation issued a claim")
	}
}

type failFirstMetaStore struct {
	journal.MemoryBackend
	fail atomic.Bool
}

func (b *failFirstMetaStore) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	if b.fail.Swap(false) {
		return 0, errors.New("disk error")
	}
	return b.MemoryBackend.SaveMeta(ctx, expected, m)
}

func TestSnapshotStreamPreviewKeepsReasoningAndTextBlocks(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	release := make(chan struct{})
	provider := providerFunc(func(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
		if err := emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: "think"}); err != nil {
			return model.Final{}, err
		}
		if err := emit(model.Delta{Block: 0, Kind: "text", Fragment: "answer"}); err != nil {
			return model.Final{}, err
		}
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
		return textFinal("done"), nil
	})
	cfg := scriptedConfig(journal.NewMemory(), provider, nil)
	s := openWith(t, cfg, OpenOptions{CWD: "/logical"})
	snap, _ := s.Snapshot(ctx)
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	r, err := s.Submit(ctx, session.Input{ID: "p", Route: session.Prompt, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	snap = waitStreamPreviews(t, ctx, s, "reasoning + text", func(ps []session.StreamPreview) bool {
		return len(ps) == 2 && ps[0].Kind == "reasoning" && ps[0].Text == "think" && ps[1].Kind == "text" && ps[1].Text == "answer"
	})
	if len(snap.Streams) != 2 {
		t.Fatalf("expected reasoning + text previews, got %+v", snap.Streams)
	}
	if snap.Streams[0].Kind != "reasoning" || snap.Streams[0].Text != "think" ||
		snap.Streams[1].Kind != "text" || snap.Streams[1].Text != "answer" {
		t.Fatalf("reasoning leaked into answer block: %+v", snap.Streams)
	}
	if _, err := s.Abort(ctx, r.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitRun(ctx, r.Run); err != nil {
		t.Fatal(err)
	}
	_, _ = s.WaitForSettled(ctx)
	snap, _ = s.Snapshot(ctx)
	if len(snap.FailedStreams) != 2 {
		t.Fatalf("expected both unfinished blocks in FailedStreams, got %+v", snap.FailedStreams)
	}
	if len(snap.Streams) != 0 {
		t.Fatalf("finished run must not keep live streams, got %+v", snap.Streams)
	}
}
