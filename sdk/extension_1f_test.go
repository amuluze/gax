package sdk_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func open1F(t *testing.T, o sdk.Options, oo sdk.OpenOptions) (sdk.Runtime, session.Session) {
	t.Helper()
	r, err := sdk.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.Open(t.Context(), oo)
	if err != nil {
		r.Close(context.Background())
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.Close(context.Background())
		_ = r.Close(context.Background())
	})
	return r, s
}

func TestCommandLocalHandlingIdempotencyAndRunningK01S9(t *testing.T) {
	ctx := t.Context()
	m := &scriptModel{}
	var statusCalls, slowCalls atomic.Int32
	slowEntered := make(chan struct{})
	slowRelease := make(chan struct{})
	cmds := []extension.Command{
		{
			Name: "status", Description: "local status",
			Run: func(context.Context, extension.CommandContext, string) (extension.CommandResult, error) {
				statusCalls.Add(1)
				return extension.CommandResult{Text: "LOCAL_STATUS_OK"}, nil
			},
		},
		{
			Name: "slow", Description: "slow cmd",
			Run: func(ctx context.Context, _ extension.CommandContext, _ string) (extension.CommandResult, error) {
				slowCalls.Add(1)
				close(slowEntered)
				select {
				case <-slowRelease:
					return extension.CommandResult{Text: "slow done"}, nil
				case <-ctx.Done():
					return extension.CommandResult{}, ctx.Err()
				}
			},
		},
	}
	r, s := open1F(t,
		sdk.Options{DataDir: t.TempDir(), Commands: cmds, Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		}},
		sdk.OpenOptions{CWD: t.TempDir(), Model: "fake/model", Interactive: true},
	)
	_ = r
	// 1. Local slash command -> Handled, zero model calls, local note not in model history.
	rec, err := s.Control().Submit(ctx, session.Input{ID: "cmd-1", Route: session.Prompt, Text: "/status extra args"})
	if err != nil || rec.Disposition != session.Handled || rec.Outcome != session.OutcomeDelivered || rec.Run != "" {
		t.Fatalf("command receipt = %+v err=%v", rec, err)
	}
	lr, err := s.Control().LookupInput(ctx, "cmd-1")
	if err != nil || lr.Disposition != session.Handled {
		t.Fatalf("LookupInput command = %+v err=%v", lr, err)
	}
	m.mu.Lock()
	seenAfterCmd := len(m.seen)
	m.mu.Unlock()
	if seenAfterCmd != 0 {
		t.Fatalf("local command started model calls: %d", seenAfterCmd)
	}
	pages := openPages(t, s)
	foundNote := false
	for _, it := range pages {
		if it.Type == "note" && strings.Contains(it.Summary, "LOCAL_STATUS_OK") {
			if it.Command != "/status extra args" {
				t.Fatalf("local command note echo = %q, want /status extra args", it.Command)
			}
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatal("local command note missing from history")
	}
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		if countTextInMessages(req.History, "LOCAL_STATUS_OK") != 0 {
			t.Error("command local note leaked into model History")
		}
		return textEndFinal("normal model reply"), nil
	})
	submitAndWait(t, s, "after-cmd-prompt", "plain prompt")

	// 2. Concurrent duplicate PromptID on slow command -> executes Run once; different content -> ErrConflict.
	r1ch := make(chan session.Receipt, 1)
	r2ch := make(chan session.Receipt, 1)
	go func() {
		rc, _ := s.Control().Submit(ctx, session.Input{ID: "c-slow", Route: session.Prompt, Text: "/slow go"})
		r1ch <- rc
	}()
	<-slowEntered
	go func() {
		rc, _ := s.Control().Submit(ctx, session.Input{ID: "c-slow", Route: session.Prompt, Text: "/slow go"})
		r2ch <- rc
	}()
	if _, err := s.Control().Submit(ctx, session.Input{ID: "c-slow", Route: session.Prompt, Text: "/slow other"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("same command PromptID with different content want ErrConflict, got %v", err)
	}
	close(slowRelease)
	rr1 := <-r1ch
	rr2 := <-r2ch
	if rr1.Disposition != session.Handled || rr2.Disposition != session.Handled || slowCalls.Load() != 1 {
		t.Fatalf("duplicate command side effect count=%d r1=%+v r2=%+v", slowCalls.Load(), rr1, rr2)
	}

	// 3. Command during active Run is handled locally, not rejected by run_active and does not Steer model.
	modelEntered := make(chan struct{})
	modelRelease := make(chan struct{})
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		close(modelEntered)
		select {
		case <-modelRelease:
			return textEndFinal("r1 finished"), nil
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
	})
	recR, _ := s.Control().Submit(ctx, session.Input{ID: "run-active-1", Route: session.Prompt, Text: "start blocking run"})
	<-modelEntered
	rcDuring, err := s.Control().Submit(ctx, session.Input{ID: "cmd-in-run", Route: session.Prompt, Text: "/status"})
	if err != nil || rcDuring.Disposition != session.Handled || rcDuring.Run != "" {
		t.Fatalf("command during active Run not Handled: %+v err=%v", rcDuring, err)
	}
	if snap, _ := s.Observer().Snapshot(ctx); snap.State != session.StateRunning {
		t.Fatalf("local command disturbed active Run state: %s", snap.State)
	}
	close(modelRelease)
	rrDone, _ := s.Control().WaitRun(ctx, recR.Run)
	if rrDone.Outcome != session.RunCompleted || statusCalls.Load() != 2 {
		t.Fatalf("r1 did not complete cleanly: %+v statusCalls=%d", rrDone, statusCalls.Load())
	}
}

func TestCommandNextPromptHandoffAndStaleStagingK54(t *testing.T) {
	ctx := t.Context()
	// A. Valid idle NextPrompt: delivered as plain model text (never re-parsed as command) with real FollowUp receipt.
	m := &scriptModel{}
	var nextCmdCalls atomic.Int32
	cmds := []extension.Command{
		{
			Name: "nextcmd",
			Run: func(context.Context, extension.CommandContext, string) (extension.CommandResult, error) {
				nextCmdCalls.Add(1)
				return extension.CommandResult{Text: "ok", NextPrompt: "/status plain text not command"}, nil
			},
		},
	}
	_, s := open1F(t,
		sdk.Options{DataDir: t.TempDir(), Commands: cmds, Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		}},
		sdk.OpenOptions{CWD: t.TempDir(), Model: "fake/model"},
	)
	m.push(func(ctx context.Context, req model.Request) (model.Final, error) {
		lastUser := ""
		for _, msg := range req.History {
			if msg.Role == "user" {
				for _, p := range msg.Parts {
					if tx, ok := p.(message.Text); ok {
						lastUser = string(tx)
					}
				}
			}
		}
		if lastUser != "/status plain text not command" {
			t.Errorf("unexpected derived user text in model History: %q", lastUser)
		}
		return textEndFinal("derived answered"), nil
	})
	rec, err := s.Control().Submit(ctx, session.Input{ID: "nc-1", Route: session.Prompt, Text: "/nextcmd"})
	if err != nil || rec.Disposition != session.Handled || rec.FollowUp == "" {
		t.Fatalf("NextPrompt command receipt = %+v err=%v", rec, err)
	}
	var fuRec session.Receipt
	for deadline := time.Now().Add(3 * time.Second); ; {
		fuRec, err = s.Control().LookupInput(ctx, rec.FollowUp)
		if !errors.Is(err, session.ErrBusy) || time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err != nil || fuRec.ID != rec.FollowUp || fuRec.Run == "" {
		t.Fatalf("FollowUp receipt lookup = %+v err=%v", fuRec, err)
	}
	res, err := s.Control().WaitRun(ctx, fuRec.Run)
	if err != nil || res.Outcome != session.RunCompleted || nextCmdCalls.Load() != 1 {
		t.Fatalf("derived Run failed: %+v err=%v calls=%d", res, err, nextCmdCalls.Load())
	}

	// B. Stale idle origin: another Run started and finished before command returns -> staged once, no model call, no wake.
	m2 := &scriptModel{}
	cmdEnteredB := make(chan struct{})
	releaseCmdB := make(chan struct{})
	cmdsB := []extension.Command{{
		Name: "slowfill",
		Run: func(ctx context.Context, _ extension.CommandContext, _ string) (extension.CommandResult, error) {
			close(cmdEnteredB)
			<-releaseCmdB
			return extension.CommandResult{Text: "late", NextPrompt: "STALE_NEXT_TEXT_K54"}, nil
		},
	}}
	_, sb := open1F(t,
		sdk.Options{DataDir: t.TempDir(), Commands: cmdsB, Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m2, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		}},
		sdk.OpenOptions{CWD: t.TempDir(), Model: "fake/model"},
	)
	recCh := make(chan session.Receipt, 1)
	go func() {
		rc, _ := sb.Control().Submit(ctx, session.Input{ID: "cmd-stale-b", Route: session.Prompt, Text: "/slowfill"})
		recCh <- rc
	}()
	<-cmdEnteredB
	// Run an unrelated model Run to completion while command is in flight (idle generation advances).
	m2.push(func(context.Context, model.Request) (model.Final, error) { return textEndFinal("other run done"), nil })
	submitAndWait(t, sb, "other-run", "other model prompt")
	m2.mu.Lock()
	callsBeforeStale := len(m2.seen)
	m2.mu.Unlock()
	close(releaseCmdB)
	lateRec := <-recCh
	if lateRec.Disposition != session.Handled || lateRec.FollowUp != "" || lateRec.Reason != "next_prompt_staged" {
		t.Fatalf("stale origin must stage with no FollowUp: %+v", lateRec)
	}
	waitStagedCount(t, sb, 1)
	snapB, _ := sb.Observer().Snapshot(ctx)
	if snapB.Staged[0].Text != "STALE_NEXT_TEXT_K54" || snapB.Staged[0].OriginPromptID != "cmd-stale-b" || snapB.State != session.StateIdle {
		t.Fatalf("unexpected staged payload/state: %+v state=%s", snapB.Staged, snapB.State)
	}
	m2.mu.Lock()
	afterStaleCalls := len(m2.seen)
	m2.mu.Unlock()
	if afterStaleCalls != callsBeforeStale {
		t.Fatalf("stale NextPrompt triggered model calls: before=%d after=%d", callsBeforeStale, afterStaleCalls)
	}
	for _, it := range openPages(t, sb) {
		if it.Message != nil && it.Message.Role == "user" {
			for _, p := range it.Message.Parts {
				if tx, ok := p.(message.Text); ok && strings.Contains(string(tx), "STALE_NEXT_TEXT_K54") {
					t.Fatal("stale NextPrompt injected into model history")
				}
			}
		}
	}

	// C. Close before non-cooperative command returns: Close completes promptly and late return writes nothing.
	m3 := &scriptModel{}
	cmdStartedC := make(chan struct{})
	releaseCmdC := make(chan struct{})
	cmdsC := []extension.Command{{
		Name: "hangcmd",
		Run: func(context.Context, extension.CommandContext, string) (extension.CommandResult, error) {
			close(cmdStartedC)
			<-releaseCmdC // intentionally ignore ctx to simulate non-cooperative callback
			return extension.CommandResult{Text: "late close", NextPrompt: "AFTER_CLOSE_PROMPT"}, nil
		},
	}}
	dataDirC := t.TempDir()
	rC, sC := open1F(t,
		sdk.Options{DataDir: dataDirC, Commands: cmdsC, Providers: map[string]model.ProviderBinding{
			"fake": {Provider: m3, Targets: []model.TargetDescriptor{{Provider: "fake", Model: "model"}}},
		}},
		sdk.OpenOptions{CWD: t.TempDir(), Model: "fake/model"},
	)
	sidC := sC.ID()
	go func() {
		_, _ = sC.Control().Submit(ctx, session.Input{ID: "cmd-close-c", Route: session.Prompt, Text: "/hangcmd"})
	}()
	<-cmdStartedC
	closeCtx, cancelClose := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelClose()
	if err := sC.Close(closeCtx); err != nil {
		t.Fatalf("Close blocked on non-cooperative command: %v", err)
	}
	close(releaseCmdC)
	// Reopen via saved CWD from Runtime.List; verify no late staged/derived additions.
	rows, err := rC.List(context.Background(), sdk.SessionFilter{IncludeArchived: true})
	if err != nil || len(rows) == 0 {
		t.Fatalf("List failed: %v %v", rows, err)
	}
	sRe, err := rC.Open(context.Background(), sdk.OpenOptions{Resume: sidC, CWD: rows[0].CWD, Model: "fake/model"})
	if err != nil {
		t.Fatalf("reopen after close-during-command failed: %v", err)
	}
	defer sRe.Close(context.Background())
	snapRe, _ := sRe.Observer().Snapshot(context.Background())
	if len(snapRe.Staged) != 0 {
		t.Fatalf("late command return persisted staged input after Close: %+v", snapRe.Staged)
	}
	for _, it := range openPages(t, sRe) {
		if strings.Contains(it.Summary, "late close") {
			t.Fatal("late command return persisted local note after Close")
		}
	}
}

func waitStagedCount(t *testing.T, s session.Session, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		snap, err := s.Observer().Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Staged) == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("staged count never became %d (now %d)", want, len(snap.Staged))
		case <-time.After(5 * time.Millisecond):
		}
	}
}
