package sdk_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func longText(tag string) string {
	return tag + strings.Repeat("这是一段用于撑大上下文的长文本内容，包含文件路径与结论细节。", 20)
}

func countTextInMessages(msgs []message.Message, needle string) int {
	n := 0
	for _, m := range msgs {
		for _, p := range m.Parts {
			if t, ok := p.(message.Text); ok {
				n += strings.Count(string(t), needle)
			}
		}
	}
	return n
}

func pushMainTurns(m *scriptModel, n int) {
	for i := 0; i < n; i++ {
		m.push(func(context.Context, model.Request) (model.Final, error) {
			return textEndFinal(longText("ASSISTANT_BODY_") + strings.Repeat("答", 80)), nil
		})
	}
}

func runMainTurns(t *testing.T, s session.Session, tag string, n int, seqStart int) {
	t.Helper()
	for i := 0; i < n; i++ {
		prompt := longText(tag) + "_" + strings.Repeat("问", 30) + fmt.Sprintf("_UNIQUE_PROMPT_%02d", seqStart+i)
		res := submitAndWait(t, s, tag+"-"+string(rune('0'+i/10))+string(rune('0'+i%10)), prompt)
		if res.Outcome != session.RunCompleted {
			t.Fatalf("main turn %d failed: %+v", i, res)
		}
	}
}

func compactionItems(t *testing.T, s session.Session) []session.HistoryItem {
	t.Helper()
	var out []session.HistoryItem
	for _, it := range openPages(t, s) {
		if it.Type == "compaction" {
			out = append(out, it)
		}
	}
	return out
}

func waitCompactIdle(t *testing.T, s session.Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		snap, err := s.Observer().Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !snap.Compacting {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("compaction never became idle")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestK35CompactionIdentityMutexCancelTimeoutAndCloseS6(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m := &scriptModel{}
	pushMainTurns(m, 8)
	s := openScriptedSession(t, dataDir, cwd, m, nil)
	defer s.Close(context.Background())
	runMainTurns(t, s, "TURN", 8, 0)

	// 1. In-flight summary: Prompt/Navigate/Fork/other Compact rejected; stale ID does not cancel.
	started := make(chan struct{})
	release := make(chan struct{})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		close(started)
		select {
		case <-release:
			return textEndFinal("不应提交的旧摘要"), nil
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
	})
	type compRes struct {
		r   session.CompactReceipt
		err error
	}
	r1 := make(chan compRes, 1)
	go func() {
		r, err := s.History().Compact(context.Background(), session.CompactRequest{OperationID: "op-A"})
		r1 <- compRes{r, err}
	}()
	<-started
	snap, _ := s.Observer().Snapshot(t.Context())
	if !snap.Compacting || snap.CompactID != "op-A" {
		t.Fatalf("Snapshot must expose active CompactID and Compacting: %+v", snap)
	}
	// Prompt rejected or blocked (never accepted into a running write).
	pr, err := s.Control().Submit(t.Context(), session.Input{ID: "during-compact", Route: session.Prompt, Text: "should not run"})
	if err == nil && pr.Disposition != session.Rejected {
		t.Fatalf("Prompt accepted during idle manual compaction: %+v", pr)
	}
	if _, err := s.Tree().Navigate(t.Context(), session.Cut{}, session.DraftDecision{}); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Navigate during compact err = %v, want ErrBusy", err)
	}
	if _, err := s.Tree().Fork(t.Context(), nil); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Fork during compact err = %v, want ErrBusy", err)
	}
	if _, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "op-B"}); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("second Compact during compact err = %v, want ErrBusy", err)
	}
	// Stale/non-matching ID reports ErrStale and does nothing.
	if err := s.History().CancelCompact(t.Context(), "stale-op-old"); !errors.Is(err, session.ErrStale) {
		t.Fatalf("stale CancelCompact err = %v, want ErrStale", err)
	}
	if snap, _ := s.Observer().Snapshot(t.Context()); !snap.Compacting {
		t.Fatal("stale CancelCompact canceled active compaction")
	}
	// Matching ID cancels without writing an entry.
	if err := s.History().CancelCompact(t.Context(), "op-A"); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case out := <-r1:
		if out.err != nil || out.r.Written || out.r.Entry != "" {
			t.Fatalf("canceled compaction wrote entry or errored: %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled Compact caller never returned")
	}
	waitCompactIdle(t, s)
	if n := len(compactionItems(t, s)); n != 0 {
		t.Fatalf("canceled compaction left %d compaction records", n)
	}

	// 2. Caller timeout only ends caller wait; compaction still commits and completes.
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		close(started2)
		select {
		case <-release2:
			return textEndFinal("超时后仍完成的摘要"), nil
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
	})
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 60*time.Millisecond)
	_, err = s.History().Compact(shortCtx, session.CompactRequest{OperationID: "op-timeout"})
	cancelShort()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected caller DeadlineExceeded, got %v", err)
	}
	if snap, _ := s.Observer().Snapshot(t.Context()); !snap.Compacting {
		t.Fatal("caller timeout wrongly canceled background compaction")
	}
	close(release2)
	waitCompactIdle(t, s)
	items := compactionItems(t, s)
	if len(items) != 1 || !strings.Contains(items[0].Summary, "超时后仍完成的摘要") {
		t.Fatalf("compaction after caller timeout missing: %+v", items)
	}
	// Completed OperationID cannot be reused.
	if _, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "op-timeout"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("reused OperationID err = %v, want ErrConflict", err)
	}

	// Between compactions without new turns there is no strictly-advancing cut: no write.
	noCut, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "op-nocut"})
	if err != nil || noCut.Written || len(compactionItems(t, s)) != 1 {
		t.Fatalf("expected no-benefit insufficient_history without write, got %+v %v", noCut, err)
	}
	// Add fresh turns so a third cut can advance past the first cover.
	pushMainTurns(m, 4)
	runMainTurns(t, s, "POST_FIRST_TURN", 4, 0)

	// 3. Close during compaction cancels and persists no extra compaction record.
	started3 := make(chan struct{})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		close(started3)
		<-ctx.Done()
		return model.Final{}, ctx.Err()
	})
	early := make(chan string, 1)
	go func() {
		r, err := s.History().Compact(context.Background(), session.CompactRequest{OperationID: "op-close"})
		early <- fmt.Sprintf("receipt=%+v err=%v", r, err)
	}()
	select {
	case <-started3:
	case msg := <-early:
		snap, _ := s.Observer().Snapshot(t.Context())
		t.Fatalf("Compact op-close returned early: %s (state=%s admission=%v pendingJobs=%d)", msg, snap.State, snap.Admitting, len(snap.PendingJobs))
	case <-time.After(5 * time.Second):
		t.Fatal("Compact op-close neither started summary nor returned")
	}
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelClose()
	if err := s.Close(closeCtx); err != nil {
		t.Fatalf("Close during compaction failed or hung: %v", err)
	}
}

func TestK55K83CumulativeSummaryProjectionAndReloadS6(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m := &scriptModel{}
	pushMainTurns(m, 10)
	s := openScriptedSession(t, dataDir, cwd, m, func(o *sdk.Options, oo *sdk.OpenOptions) {})
	runMainTurns(t, s, "EARLY_PROMPT", 10, 0)
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		if countTextInMessages(req.History, "EARLY_PROMPT") == 0 {
			t.Error("summary input missing original covered turns")
		}
		return textEndFinal("首次摘要ALPHA_MARKER"), nil
	})
	rec1, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "comp-1"})
	if err != nil || !rec1.Written || rec1.Entry == "" {
		t.Fatalf("first compaction not written: %+v %v", rec1, err)
	}
	// Second batch of turns then compact again: summary input must contain first summary once + new delta once.
	pushMainTurns(m, 5)
	runMainTurns(t, s, "MIDDLE_DELTA", 5, 10)
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		return textEndFinal("二次摘要BETA_MARKER"), nil
	})
	// Capture the summary request via m.seen after completion.
	beforeCalls := len(m.seen)
	rec2, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "comp-2"})
	if err != nil || !rec2.Written {
		t.Fatalf("second compaction not written: %+v %v", rec2, err)
	}
	m.mu.Lock()
	var summaryReq model.Request
	for i := beforeCalls; i < len(m.seen); i++ {
		if m.seen[i].ToolChoice.Mode == "none" {
			summaryReq = m.seen[i]
		}
	}
	m.mu.Unlock()
	if countTextInMessages(summaryReq.History, "首次摘要ALPHA_MARKER") != 1 {
		t.Fatalf("second summary input must contain prior summary exactly once, got %d", countTextInMessages(summaryReq.History, "首次摘要ALPHA_MARKER"))
	}
	if countTextInMessages(summaryReq.History, "UNIQUE_PROMPT_00") != 0 {
		t.Fatal("second summary input re-included turn 00 already covered by first compaction")
	}
	// Every user prompt included in the incremental summary request must appear once (no duplicates).
	promptSeen := 0
	for _, m := range summaryReq.History {
		for _, p := range m.Parts {
			if tx, ok := p.(message.Text); ok {
				s := string(tx)
				for idx := 0; idx < 20; idx++ {
					mk := fmt.Sprintf("UNIQUE_PROMPT_%02d", idx)
					c := strings.Count(s, mk)
					if c > 1 {
						t.Fatalf("duplicate incremental prompt %s in summary input", mk)
					}
					promptSeen += c
				}
			}
		}
	}
	if countTextInMessages(summaryReq.History, "MIDDLE_DELTA") == 0 || promptSeen == 0 {
		t.Fatalf("second summary input missing incremental turns after first cut (promptSeen=%d)", promptSeen)
	}

	// Main model request now projects ONLY the latest cumulative summary once plus tail.
	pushMainTurns(m, 1)
	runMainTurns(t, s, "TAIL_AFTER_SECOND", 1, 15)
	m.mu.Lock()
	lastMain := m.seen[len(m.seen)-1]
	m.mu.Unlock()
	if countTextInMessages(lastMain.History, "二次摘要BETA_MARKER") != 1 {
		t.Fatalf("projected history must contain latest summary once, got %d", countTextInMessages(lastMain.History, "二次摘要BETA_MARKER"))
	}
	if countTextInMessages(lastMain.History, "首次摘要ALPHA_MARKER") != 0 {
		t.Fatal("projection retained superseded old summary alongside cumulative summary")
	}
	if countTextInMessages(lastMain.History, "EARLY_PROMPT") != 0 || countTextInMessages(lastMain.History, "TAIL_AFTER_SECOND") == 0 {
		t.Fatal("projection kept covered prefix or dropped tail after second compaction")
	}

	sidVal := sessionIDFromHistory(t, s)
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	r2, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, Providers: map[string]model.ProviderBinding{
		"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close(context.Background())
	s2, err := r2.Open(t.Context(), sdk.OpenOptions{Resume: sidVal, CWD: cwd, Model: "fake/model", Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close(context.Background())
	pushMainTurns(m, 1)
	runMainTurns(t, s2, "AFTER_REOPEN", 1, 20)
	m.mu.Lock()
	reopenMain := m.seen[len(m.seen)-1]
	m.mu.Unlock()
	if countTextInMessages(reopenMain.History, "二次摘要BETA_MARKER") != 1 || countTextInMessages(reopenMain.History, "首次摘要ALPHA_MARKER") != 0 {
		t.Fatalf("reopened session lost cumulative summary projection: %+v", reopenMain.History)
	}
}

func sessionIDFromHistory(t *testing.T, s session.Session) message.SessionID {
	t.Helper()
	snap, err := s.Observer().Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = snap
	// Session ID is exposed via Header/meta through Runtime.OpenSessions? Use Session ID from History? Fallback: Session interface has ID()?
	return s.ID()
}

func TestK55IndependentSummaryTargetRequiresOwnConfirmation(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	mainM := &scriptModel{}
	sumM := &scriptModel{}
	pushMainTurns(mainM, 6)
	pushMainTurns(sumM, 0)
	s := openScriptedSession(t, dataDir, cwd, mainM, func(o *sdk.Options, oo *sdk.OpenOptions) {
		o.Providers["sum"] = model.ProviderBinding{Provider: sumM, Targets: []model.TargetDescriptor{{Provider: "sum", Model: "sm"}}}
		oo.SummaryModel = "sum/sm"
	})
	defer s.Close(context.Background())
	runMainTurns(t, s, "SUM_MAIN_TURN", 6, 0)

	sumM.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		return textEndFinal("独立摘要短结果"), nil
	})
	// Unconfirmed independent summary target -> zero calls to summary provider.
	if _, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "ind-1"}); err == nil {
		t.Fatal("independent unconfirmed summary target compacted without error")
	}
	sumM.mu.Lock()
	sumCalls := len(sumM.seen)
	sumM.mu.Unlock()
	if sumCalls != 0 {
		t.Fatalf("unconfirmed summary target sent %d requests", sumCalls)
	}
	snap, _ := s.Observer().Snapshot(t.Context())
	if snap.SummaryTargetID == "" || snap.SummaryTargetConfirmed {
		t.Fatalf("unexpected summary target snapshot fields: %+v", snap)
	}
	if _, err := s.Config().ConfirmSummaryTarget(t.Context(), "wrong-id"); !errors.Is(err, session.ErrStale) {
		t.Fatalf("wrong ConfirmSummaryTarget err = %v, want ErrStale", err)
	}
	if _, err := s.Config().ConfirmSummaryTarget(t.Context(), snap.SummaryTargetID); err != nil {
		t.Fatal(err)
	}
	snap, _ = s.Observer().Snapshot(t.Context())
	if !snap.SummaryTargetConfirmed || !snap.TargetConfirmed {
		t.Fatalf("summary confirm unexpectedly changed main target confirm: %+v", snap)
	}
	rec, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "ind-2"})
	if err != nil || !rec.Written {
		t.Fatalf("confirmed summary compact failed: %+v %v", rec, err)
	}
	sumM.mu.Lock()
	defer sumM.mu.Unlock()
	if len(sumM.seen) != 1 || sumM.seen[0].Model != "sm" || sumM.seen[0].Attachments != nil {
		t.Fatalf("summary provider received wrong request: n=%d", len(sumM.seen))
	}
}

func TestK35WaitingSessionRejectsManualCompact(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "bg-wait-1", Name: "bash", Arguments: argsJSON(t, map[string]any{"mode": "background", "command": "sleep 0.4"})}), nil
	})
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return textEndFinal("waiting on bg"), nil
	})
	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s)
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "w1", Route: session.Prompt, Text: "run bg"})
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, s, session.StateWaiting)
	if _, err := s.History().Compact(t.Context(), session.CompactRequest{OperationID: "while-waiting"}); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("waiting manual Compact err = %v, want ErrBusy", err)
	}
	_, _ = s.Control().Abort(t.Context(), rec.Run, session.Interrupt)
}
