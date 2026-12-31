package coding

import (
	"fmt"
	"testing"
	"time"

	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func steerInput(id string, run message.RunID) session.Input {
	return session.Input{ID: message.PromptID(id), Route: session.Steer, Target: run, Text: "steer " + id}
}

// TestSteerQueueLimitPerRun pins the per-Run Steer backlog bound: the first 32
// groups targeting the active Run are queued, the 33rd is rejected at once with
// queue_full while the Run is still blocked, and a Steer aimed elsewhere stays
// invalid_target.
func TestSteerQueueLimitPerRun(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 64)
	release := make(chan struct{}, 64)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	s := openTest(t, cfg)

	r1, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "first"})
	if err != nil || r1.Disposition != session.Accepted || r1.Run == "" {
		t.Fatal(r1, err)
	}
	<-started

	if r, err := s.Submit(ctx, steerInput("other", "not-the-active-run")); err != nil || r.Disposition != session.Rejected || r.Reason != "invalid_target" {
		t.Fatalf("foreign target: %+v %v", r, err)
	}

	for i := range 32 {
		r, err := s.Submit(ctx, steerInput(fmt.Sprint("s", i), r1.Run))
		if err != nil || r.Disposition != session.Queued || r.Outcome != session.OutcomePending || r.Run != r1.Run {
			t.Fatalf("steer %d: %+v %v", i, r, err)
		}
	}

	type reply struct {
		r   session.Receipt
		err error
	}
	done := make(chan reply, 1)
	go func() {
		r, err := s.Submit(ctx, steerInput("overflow", r1.Run))
		done <- reply{r, err}
	}()
	select {
	case got := <-done:
		if got.err != nil || got.r.Disposition != session.Rejected || got.r.Outcome != session.OutcomeRejected || got.r.Reason != "queue_full" {
			t.Fatalf("33rd steer: %+v %v", got.r, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("33rd steer blocked instead of an immediate queue_full receipt")
	}
	select {
	case <-started:
		t.Fatal("backpressure advanced the Run instead of rejecting")
	default:
	}
	snap, err := s.Snapshot(ctx)
	if err != nil || snap.State != session.StateRunning || len(snap.Pending) != 32 {
		t.Fatalf("snapshot: state=%v pending=%d err=%v", snap.State, len(snap.Pending), err)
	}
}

// TestSteerQueueRecountsForNewRun pins that the bound is per Run: ending the
// Run frees the budget for the next one.
func TestSteerQueueRecountsForNewRun(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 64)
	release := make(chan struct{}, 64)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	s := openTest(t, cfg)

	r1, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "first"})
	if err != nil || r1.Run == "" {
		t.Fatal(r1, err)
	}
	<-started
	for i := range 32 {
		if r, err := s.Submit(ctx, steerInput(fmt.Sprint("a", i), r1.Run)); err != nil || r.Disposition != session.Queued {
			t.Fatalf("run1 steer %d: %+v %v", i, r, err)
		}
	}
	if r, err := s.Submit(ctx, steerInput("a-overflow", r1.Run)); err != nil || r.Reason != "queue_full" {
		t.Fatalf("run1 overflow: %+v %v", r, err)
	}
	if _, err := s.Abort(ctx, r1.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Control().WaitRun(ctx, r1.Run); err != nil {
		t.Fatal(err)
	}

	r2, err := s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "second"})
	if err != nil || r2.Disposition != session.Accepted || r2.Run == "" || r2.Run == r1.Run {
		t.Fatal(r2, err)
	}
	<-started
	for i := range 32 {
		if r, err := s.Submit(ctx, steerInput(fmt.Sprint("b", i), r2.Run)); err != nil || r.Disposition != session.Queued || r.Run != r2.Run {
			t.Fatalf("run2 steer %d: %+v %v", i, r, err)
		}
	}
	if r, err := s.Submit(ctx, steerInput("b-overflow", r2.Run)); err != nil || r.Disposition != session.Rejected || r.Reason != "queue_full" {
		t.Fatalf("run2 overflow: %+v %v", r, err)
	}
}

// TestSteerQueueCountsTargetRunOnly pins the counting key: queued groups that
// belong to another Run never consume the active Run's budget.
func TestSteerQueueCountsTargetRunOnly(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 64)
	release := make(chan struct{}, 64)
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	s := openTest(t, cfg)

	r1, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "first"})
	if err != nil || r1.Run == "" {
		t.Fatal(r1, err)
	}
	<-started

	// Backlog already owed to a different Run: it must not fill this Run's queue.
	if _, err := call(ctx, s, func(c *coordinator) (struct{}, error) {
		for i := range 32 {
			tk := &ticket{
				input: session.Input{ID: message.PromptID(fmt.Sprint("foreign", i)), Route: session.Steer, Target: "some-other-run", Text: "foreign"},
				ready: make(chan struct{}),
			}
			c.pending = append(c.pending, &queuedInput{
				record: message.PendingRecord{InputID: message.InputID(fmt.Sprint("foreign-input", i)), Prompt: tk.input.ID, Text: "foreign"},
				ticket: tk,
			})
		}
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}

	for i := range 32 {
		if r, err := s.Submit(ctx, steerInput(fmt.Sprint("s", i), r1.Run)); err != nil || r.Disposition != session.Queued || r.Outcome != session.OutcomePending {
			t.Fatalf("steer %d: %+v %v", i, r, err)
		}
	}
	if r, err := s.Submit(ctx, steerInput("overflow", r1.Run)); err != nil || r.Disposition != session.Rejected || r.Reason != "queue_full" {
		t.Fatalf("33rd steer: %+v %v", r, err)
	}
}
