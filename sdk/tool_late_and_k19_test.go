package sdk_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

func TestLateEvidenceAndVerificationK58(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	enteredTool := make(chan struct{})
	releaseTool := make(chan struct{})
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "c-late", Name: "hang_tool", Arguments: `{"x":1}`}), nil
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		toolResCount := 0
		for _, h := range req.History {
			for _, p := range h.Parts {
				if r, ok := p.(message.Result); ok && r.For == "c-late" {
					toolResCount++
					if r.Status != message.ResultUnknown {
						t.Errorf("original result changed from unknown: %+v", r)
					}
				}
			}
			if h.Role == "user" {
				for _, p := range h.Parts {
					if tx, ok := p.(message.Text); ok && (strings.Contains(string(tx), "late side effect succeeded") || strings.Contains(string(tx), "manual check evidence")) {
						t.Errorf("private note leaked into model History: %s", tx)
					}
				}
			}
		}
		if toolResCount != 1 {
			t.Errorf("model saw %d results for c-late, want 1", toolResCount)
		}
		return textEndFinal("clean model projection"), nil
	})
	reg := tool.Registration{
		Name: "hang_tool", Source: "test-late", Effect: tool.Read, Description: "hang", Schema: `{"type":"object","properties":{"x":{"type":"number"}}}`,
		New: func(message.SessionID) (tool.Tool, error) {
			return toolFunc(func(ctx context.Context, _ tool.Invocation, progress func(tool.Progress) error) (message.Result, error) {
				_ = progress(tool.Progress{SideEffectStarted: true, Summary: "side effect started"})
				close(enteredTool)
				// Deliberately ignore ctx cancellation and return late.
				<-releaseTool
				return message.Result{Status: message.ResultOK, Text: "late side effect succeeded"}, nil
			}), nil
		},
	}
	s := openScriptedSession(t, dataDir, cwd, m, func(o *sdk.Options, _ *sdk.OpenOptions) {
		o.Tools = []tool.Registration{reg}
	})
	enableToolsForTest(t, s)
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "late-run", Route: session.Prompt, Text: "start hanging tool"})
	if err != nil {
		t.Fatal(err)
	}
	<-enteredTool
	if _, err := s.Control().Abort(t.Context(), rec.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	// Abort returned only after run finalization, which waits for Sync'd toolResult.
	var origID message.EntryID
	for _, it := range openPages(t, s) {
		if it.Message == nil {
			continue
		}
		for _, p := range it.Message.Parts {
			if r, ok := p.(message.Result); ok && r.For == "c-late" {
				if r.Status != message.ResultUnknown {
					t.Fatalf("expected unknown after side-effect-started hang, got %+v", r)
				}
				origID = it.ID
			}
		}
	}
	if origID == "" {
		t.Fatal("missing original unknown toolResult")
	}
	if _, err := s.History().RecordVerification(t.Context(), session.Verification{ID: "ver-k58", Target: origID, Conclusion: "not_applied", Text: "manual check evidence"}); err != nil {
		t.Fatal(err)
	}
	beforeLate, _ := s.Observer().Snapshot(t.Context())
	sub, err := s.Observer().Subscribe(t.Context(), beforeLate.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	close(releaseTool)
	// Deterministic subscription barrier until late_evidence note is appended.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	foundLate := false
	for !foundLate {
		if _, err := sub.Next(ctx); err != nil {
			t.Fatal(err)
		}
		for _, it := range openPages(t, s) {
			if it.Source == "late_evidence" && it.EvidenceTarget == origID {
				foundLate = true
			}
		}
	}

	countResult, countVer, countLate := 0, 0, 0
	for _, it := range openPages(t, s) {
		if it.Source == "late_evidence" {
			countLate++
		}
		if it.Verification != nil && it.Verification.ID == "ver-k58" {
			countVer++
		}
		if it.Message != nil {
			for _, p := range it.Message.Parts {
				if r, ok := p.(message.Result); ok && r.For == "c-late" {
					countResult++
				}
			}
		}
	}
	if countResult != 1 || countVer != 1 || countLate != 1 {
		t.Fatalf("result/verification/late counts = %d/%d/%d, want 1/1/1", countResult, countVer, countLate)
	}
	// Late evidence and verification travel with target in Fork. Flush waits for
	// the async side-note SaveMeta after logical append.
	if _, err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	snapF, _ := s.Observer().Snapshot(t.Context())
	forked, err := s.Tree().Fork(t.Context(), &session.Cut{View: snapF.View, Entry: origID})
	if err != nil {
		t.Fatal(err)
	}
	fVer, fLate := 0, 0
	for _, it := range openPages(t, forked) {
		if it.Source == "late_evidence" {
			fLate++
		}
		if it.Verification != nil {
			fVer++
		}
	}
	_ = forked.Close(t.Context())
	if fVer != 1 || fLate != 1 {
		t.Fatalf("Fork verification/late counts = %d/%d, want 1/1", fVer, fLate)
	}

	promptCompleted(t, s, "after-late", "continue after late evidence")
}

func TestOldRunBackgroundJobSideNoteK19(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	enteredR2 := make(chan struct{})
	allowR2Finish := make(chan struct{})
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "bg1", Name: "bash", Arguments: argsJSON(t, map[string]any{"mode": "background", "command": "sleep 0.4; echo OLD_R1_RESULT"})}), nil
	})
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return textEndFinal("r1 yielded for background"), nil
	})
	var r2Calls atomic.Int32
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		r2Calls.Add(1)
		for _, h := range req.History {
			if h.Role == "user" {
				for _, p := range h.Parts {
					if tx, ok := p.(message.Text); ok && strings.Contains(string(tx), "OLD_R1_RESULT") {
						t.Errorf("old Run job output injected into r2 model History: %s", tx)
					}
				}
			}
		}
		close(enteredR2)
		<-allowR2Finish
		return textEndFinal("r2 finished clean"), nil
	})
	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s)
	rec1, err := s.Control().Submit(t.Context(), session.Input{ID: "r1-p", Route: session.Prompt, Text: "start old bg"})
	if err != nil {
		t.Fatal(err)
	}
	// Deterministically wait until Run r1 is waiting on the background job.
	waitState(t, s, session.StateWaiting)
	if _, err := s.Control().Abort(t.Context(), rec1.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	snap1, _ := s.Observer().Snapshot(t.Context())
	sub, err := s.Observer().Subscribe(t.Context(), snap1.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	rec2, err := s.Control().Submit(t.Context(), session.Input{ID: "r2-p", Route: session.Prompt, Text: "start r2"})
	if err != nil {
		t.Fatal(err)
	}
	<-enteredR2

	// While r2's Generate is in flight, old r1 job completes: terminal event once.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	termEvents, sideNotes := 0, 0
	for termEvents == 0 || sideNotes == 0 {
		ev, err := sub.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if je, ok := ev.Payload.(session.JobEvent); ok && je.Job.State == session.JobCompleted && je.CompletionSeq > 0 {
			termEvents++
		}
		sideNotes = 0
		for _, it := range openPages(t, s) {
			if it.Source == "job_result" {
				if it.Advance || it.ModelVisible {
					t.Fatalf("old Run result note advanced leaf or marked modelVisible: %+v", it)
				}
				sideNotes++
			}
		}
	}
	if termEvents != 1 || sideNotes != 1 {
		t.Fatalf("expected 1 terminal event and 1 side note, got %d/%d", termEvents, sideNotes)
	}
	snapMid, _ := s.Observer().Snapshot(t.Context())
	if snapMid.State != session.StateRunning {
		t.Fatalf("old job completion woke/interrupted r2: state %s", snapMid.State)
	}
	close(allowR2Finish)
	res2, err := s.Control().WaitRun(t.Context(), rec2.Run)
	if err != nil || res2.Outcome != session.RunCompleted || r2Calls.Load() != 1 {
		t.Fatalf("r2 result %+v err %v calls=%d", res2, err, r2Calls.Load())
	}
}

func waitState(t *testing.T, s session.Session, want session.RunState) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		snap, err := s.Observer().Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if snap.State == want {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("state never became %s (current %s)", want, snap.State)
		}
		runtime.Gosched()
	}
}

func TestJobResultNotConsumedOnProviderFailureK33(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	allowFail := make(chan struct{})
	inFlight := make(chan struct{})
	m := &scriptModel{}
	m.push(func(context.Context, model.Request) (model.Final, error) {
		return toolCallsFinal(message.Call{ID: "bg-f", Name: "bash", Arguments: argsJSON(t, map[string]any{"mode": "background", "command": "sleep 0.2; echo FAIL_CASE_OUT"})}), nil
	})
	m.push(func(context.Context, model.Request) (model.Final, error) {
		close(inFlight)
		<-allowFail
		return model.Final{Stop: model.StopError}, errors.New("injected provider failure")
	})
	m.push(func(_ context.Context, req model.Request) (model.Final, error) {
		found := false
		for _, h := range req.History {
			if h.Role == "user" {
				for _, p := range h.Parts {
					if tx, ok := p.(message.Text); ok && strings.Contains(string(tx), "[后台作业 ") {
						found = true
					}
				}
			}
		}
		if !found {
			t.Errorf("continue request did not include unconsumed job_result note")
		}
		return textEndFinal("recovered after failure"), nil
	})
	s := openScriptedSession(t, dataDir, cwd, m, nil)
	enableToolsForTest(t, s)
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "k33-p1", Route: session.Prompt, Text: "start bg then fail model"})
	if err != nil {
		t.Fatal(err)
	}
	<-inFlight
	// Deterministic barrier: job result note must be recorded & pending WHILE the
	// failing Generate is in flight.
	waitPendingJobs(t, s, 1)
	close(allowFail)
	res, err := s.Control().WaitRun(t.Context(), rec.Run)
	if err != nil || res.Outcome != session.RunFailed {
		t.Fatalf("expected provider failure RunResult, got %+v %v", res, err)
	}
	snapFail, _ := s.Observer().Snapshot(t.Context())
	if len(snapFail.PendingJobs) != 1 {
		t.Fatalf("failed Generate wrongly consumed pending job note: %+v", snapFail.PendingJobs)
	}
	// Explicit Continue succeeds and consumes the exact note in that request.
	cont, err := s.Control().Submit(t.Context(), session.Input{ID: "k33-cont", Route: session.Prompt, Continue: true})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := s.Control().WaitRun(t.Context(), cont.Run)
	if err != nil || res2.Outcome != session.RunCompleted {
		t.Fatalf("continue run result: %+v %v", res2, err)
	}
	snapAfter, _ := s.Observer().Snapshot(t.Context())
	if len(snapAfter.PendingJobs) != 0 {
		t.Fatalf("successful main Generate did not consume note: %+v", snapAfter.PendingJobs)
	}
}

func waitPendingJobs(t *testing.T, s session.Session, want int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		snap, err := s.Observer().Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.PendingJobs) == want {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("PendingJobs count never became %d (got %d)", want, len(snap.PendingJobs))
		}
		runtime.Gosched()
	}
}
