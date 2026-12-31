package coding

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

// go-kernel §5.2 contract values for text-delta coalescing; pinned literally
// so a change to the implementation constants is a visible failure.
const (
	coalesceWindow = 16 * time.Millisecond
	coalesceBytes  = 512
)

// deltaStep is one action of a scripted streaming provider: emit a fragment,
// or when final is set, return it and end the request.
type deltaStep struct {
	block int
	kind  string
	text  string
	final *model.Final
}

func finalStep(f model.Final) deltaStep { return deltaStep{final: &f} }

// scriptedDeltas emits exactly the steps fed on steps, parking between them so
// the test owns the fake clock. Every Generate of the Run drains the same queue.
func scriptedDeltas(steps <-chan deltaStep) providerFunc {
	return func(ctx context.Context, _ model.Request, emit func(model.Delta) error) (model.Final, error) {
		for {
			var step deltaStep
			select {
			case <-ctx.Done():
				return model.Final{}, ctx.Err()
			case step = <-steps:
			}
			if step.final != nil {
				return *step.final, nil
			}
			if err := emit(model.Delta{Block: step.block, Kind: step.kind, Fragment: step.text}); err != nil {
				return model.Final{}, err
			}
		}
	}
}

// deltaRun drives one Run against a scripted stream and records every event
// published from the subscription cut onward.
type deltaRun struct {
	s     *Session
	steps chan deltaStep
	sub   session.Subscription
	from  uint64 // Seq of the last event before the subscription
	rec   session.Receipt
}

func startDeltaRun(t *testing.T, regs []tool.Registration) *deltaRun {
	t.Helper()
	ctx := t.Context()
	r := &deltaRun{steps: make(chan deltaStep)}
	r.s = openWith(t, scriptedConfig(journal.NewMemory(), scriptedDeltas(r.steps), regs), OpenOptions{CWD: "/demo"})
	snap, err := r.s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	snap, err = r.s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.sub, err = r.s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	r.from = snap.Stamp.At.Seq
	r.rec, err = r.s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "hello"})
	if err != nil || r.rec.Disposition != session.Accepted || r.rec.Run == "" {
		t.Fatalf("submit: %+v %v", r.rec, err)
	}
	return r
}

// feed hands a fragment to the in-flight request; the unbuffered step channel
// returns once the provider took it.
func (r *deltaRun) feed(block int, kind, text string) {
	r.steps <- deltaStep{block: block, kind: kind, text: text}
}

func (r *deltaRun) snapshot(t *testing.T) session.Snapshot {
	t.Helper()
	snap, err := r.s.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

// finish ends the in-flight request with final and settles the Run.
func (r *deltaRun) finish(t *testing.T, final model.Final) (session.RunResult, []session.Event) {
	t.Helper()
	r.steps <- finalStep(final)
	return r.settle(t)
}

// settle waits for the Run terminal state and settlement, then reads every
// event up to the settled cursor.
func (r *deltaRun) settle(t *testing.T) (session.RunResult, []session.Event) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res, err := r.s.WaitRun(ctx, r.rec.Run)
	if err != nil {
		t.Fatalf("WaitRun: %v", err)
	}
	cur, err := r.s.WaitForSettled(ctx)
	if err != nil {
		t.Fatalf("WaitForSettled: %v", err)
	}
	var evs []session.Event
	for seq := r.from + 1; seq <= cur.Seq; seq++ {
		e, err := r.sub.Next(ctx)
		if err != nil {
			t.Fatalf("Next %d: %v", seq, err)
		}
		if e.Stamp.At.Seq != seq {
			t.Fatalf("event seq %d, want %d (%s)", e.Stamp.At.Seq, seq, e.Kind)
		}
		evs = append(evs, e)
	}
	return res, evs
}

type fragment struct {
	seq   uint64
	block int
	kind  string
	text  string
}

func messageEvents(evs []session.Event) []session.Event {
	var out []session.Event
	for _, e := range evs {
		if e.Kind == session.EventMessage {
			out = append(out, e)
		}
	}
	return out
}

// fragments returns the published text fragments in order.
func fragments(evs []session.Event) []fragment {
	var out []fragment
	for _, e := range messageEvents(evs) {
		me := e.Payload.(session.MessageEvent)
		if me.Final == nil && me.Kind != "reset" && me.Fragment != "" {
			out = append(out, fragment{seq: e.Stamp.At.Seq, block: me.Block, kind: me.Kind, text: me.Fragment})
		}
	}
	return out
}

// finalSeqs returns the Seq of every terminal assistant message.
func finalSeqs(evs []session.Event) []uint64 {
	var out []uint64
	for _, e := range messageEvents(evs) {
		if e.Payload.(session.MessageEvent).Final != nil {
			out = append(out, e.Stamp.At.Seq)
		}
	}
	return out
}

// inboxSeq returns the Seq of the EventInbox carrying the given draft revision.
func inboxSeq(evs []session.Event, rev uint64) uint64 {
	for _, e := range evs {
		if e.Kind == session.EventInbox && e.Payload.(session.InboxEvent).DraftRevision == rev {
			return e.Stamp.At.Seq
		}
	}
	return 0
}

// stoppingSeq returns the Seq of the EventRun announcing StateStopping.
func stoppingSeq(evs []session.Event) uint64 {
	for _, e := range evs {
		if e.Kind == session.EventRun && e.Payload.(session.RunEvent).State == session.StateStopping {
			return e.Stamp.At.Seq
		}
	}
	return 0
}

// terminalSeq returns the Seq of the Run terminal event.
func terminalSeq(t *testing.T, evs []session.Event) uint64 {
	t.Helper()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == session.EventRun && evs[i].Payload.(session.RunEvent).Result != nil {
			return evs[i].Stamp.At.Seq
		}
	}
	t.Fatal("no terminal run event")
	return 0
}

// assertOrdered requires strictly increasing MessageEvent versions and no text
// fragment after the boundary at seq.
func assertOrdered(t *testing.T, evs []session.Event, seq uint64) {
	t.Helper()
	var last uint64
	for _, e := range messageEvents(evs) {
		me := e.Payload.(session.MessageEvent)
		if me.Version <= last {
			t.Fatalf("version %d not above %d at seq %d", me.Version, last, e.Stamp.At.Seq)
		}
		last = me.Version
		if me.Final == nil && me.Kind != "reset" && me.Fragment != "" && e.Stamp.At.Seq > seq {
			t.Fatalf("fragment %q published after boundary seq %d (seq %d)", me.Fragment, seq, e.Stamp.At.Seq)
		}
	}
}

// TestDeltaCoalesceWindowMergesOneBlock: N fragments of one block inside one
// 16ms window publish as ONE EventMessage carrying the exact concatenation, and
// the next window publishes its own single event.
func TestDeltaCoalesceWindowMergesOneBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startDeltaRun(t, nil)
		defer r.s.Close(context.Background())
		const n = 40
		for range n {
			r.feed(0, "text", "x")
		}
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 0 {
			t.Fatalf("fragments published before the window elapsed: %+v", snap.Streams)
		}
		time.Sleep(coalesceWindow)
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 1 || snap.Streams[0].Text != strings.Repeat("x", n) {
			t.Fatalf("window flush: %+v", snap.Streams)
		}

		for range n {
			r.feed(0, "text", "y")
		}
		time.Sleep(coalesceWindow)
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 1 || snap.Streams[0].Text != strings.Repeat("x", n)+strings.Repeat("y", n) {
			t.Fatalf("second window: %+v", snap.Streams)
		}
		res, evs := r.finish(t, textFinal("done"))
		if res.Outcome != session.RunCompleted {
			t.Fatalf("run: %+v", res)
		}
		frags := fragments(evs)
		if len(frags) != 2 || frags[0].text != strings.Repeat("x", n) || frags[1].text != strings.Repeat("y", n) ||
			frags[0].block != 0 || frags[1].block != 0 || frags[0].kind != "text" || frags[1].kind != "text" {
			t.Fatalf("fragments = %+v", frags)
		}
		finals := finalSeqs(evs)
		if len(finals) != 1 {
			t.Fatalf("final events = %v", finals)
		}
		assertOrdered(t, evs, finals[0])
		assertOrdered(t, evs, terminalSeq(t, evs))
	})
}

// TestDeltaCoalesceByteBudgetFlushesWithoutTimer: 512 accumulated bytes flush
// at once, while a batch below the budget waits for the window.
func TestDeltaCoalesceByteBudgetFlushesWithoutTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startDeltaRun(t, nil)
		defer r.s.Close(context.Background())
		start := time.Now()
		r.feed(0, "text", strings.Repeat("a", 256))
		r.feed(0, "text", strings.Repeat("b", 256))
		synctest.Wait()
		snap := r.snapshot(t)
		if !time.Now().Equal(start) || len(snap.Streams) != 1 || snap.Streams[0].Text != strings.Repeat("a", 256)+strings.Repeat("b", 256) {
			t.Fatalf("%dB must flush without the window: +%v streams=%+v", coalesceBytes, time.Since(start), snap.Streams)
		}

		r.feed(0, "text", strings.Repeat("c", 255))
		r.feed(0, "text", strings.Repeat("d", 255))
		synctest.Wait()
		snap = r.snapshot(t)
		if !time.Now().Equal(start) || len(snap.Streams) != 1 || len(snap.Streams[0].Text) != coalesceBytes {
			t.Fatalf("%dB must wait for the window: +%v streams=%+v", coalesceBytes-2, time.Since(start), snap.Streams)
		}
		time.Sleep(coalesceWindow)
		synctest.Wait()
		snap = r.snapshot(t)
		if len(snap.Streams) != 1 || len(snap.Streams[0].Text) != 2*coalesceBytes-2 {
			t.Fatalf("window flush after byte budget: %+v", snap.Streams)
		}
		_, evs := r.finish(t, textFinal("done"))
		frags := fragments(evs)
		if len(frags) != 2 || len(frags[0].text) != coalesceBytes || len(frags[1].text) != coalesceBytes-2 {
			t.Fatalf("fragments = %+v", frags)
		}
		assertOrdered(t, evs, finalSeqs(evs)[0])
	})
}

// TestDeltaCoalesceBoundaryFlushesBeforeTerminal: a tool-call or text final is
// a non-mergeable boundary; the buffered tail lands before it and no text is
// published after the terminal event.
func TestDeltaCoalesceBoundaryFlushesBeforeTerminal(t *testing.T) {
	for _, tc := range []struct {
		name string
		regs []tool.Registration
		last func(r *deltaRun, t *testing.T) (session.RunResult, []session.Event)
	}{
		{"text-final", nil, func(r *deltaRun, t *testing.T) (session.RunResult, []session.Event) {
			return r.finish(t, textFinal("done"))
		}},
		{"tool-call", []tool.Registration{probeRegistration(&probeTool{})}, func(r *deltaRun, t *testing.T) (session.RunResult, []session.Event) {
			r.steps <- finalStep(callFinal("probe-1", "probe", "{}"))
			// The request after the tool result ends the Run.
			return r.finish(t, textFinal("done"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := startDeltaRun(t, tc.regs)
				defer r.s.Close(context.Background())
				r.feed(0, "text", "tail ")
				r.feed(0, "text", "before ")
				r.feed(0, "text", "final")
				synctest.Wait()
				if snap := r.snapshot(t); len(snap.Streams) != 0 {
					t.Fatalf("fragments published inside the window: %+v", snap.Streams)
				}
				res, evs := tc.last(r, t)
				if res.Outcome != session.RunCompleted {
					t.Fatalf("run: %+v", res)
				}
				frags := fragments(evs)
				if len(frags) != 1 || frags[0].text != "tail before final" {
					t.Fatalf("fragments = %+v", frags)
				}
				finals := finalSeqs(evs)
				if len(finals) == 0 || frags[0].seq >= finals[0] {
					t.Fatalf("tail %d must precede the final %v", frags[0].seq, finals)
				}
				assertOrdered(t, evs, finals[0])
				assertOrdered(t, evs, terminalSeq(t, evs))
			})
		})
	}
}

// TestDeltaCoalesceKeepsBlocksApart: fragments of different blocks or kinds
// are separate streams and never share one event, whatever their timing.
func TestDeltaCoalesceKeepsBlocksApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startDeltaRun(t, nil)
		defer r.s.Close(context.Background())
		r.feed(0, "text", "a")
		r.feed(0, "text", "b")
		r.feed(1, "text", "c")
		r.feed(1, "text", "d")
		r.feed(0, "reasoning", "e")
		r.feed(0, "reasoning", "f")
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 2 || snap.Streams[0].Text != "ab" || snap.Streams[1].Text != "cd" {
			t.Fatalf("block change must flush the previous block only: %+v", snap.Streams)
		}
		time.Sleep(coalesceWindow)
		synctest.Wait()
		_, evs := r.finish(t, textFinal("done"))
		frags := fragments(evs)
		want := []fragment{{block: 0, kind: "text", text: "ab"}, {block: 1, kind: "text", text: "cd"}, {block: 0, kind: "reasoning", text: "ef"}}
		if len(frags) != len(want) {
			t.Fatalf("fragments = %+v, want %+v", frags, want)
		}
		for i := range want {
			if frags[i].block != want[i].block || frags[i].kind != want[i].kind || frags[i].text != want[i].text {
				t.Fatalf("fragment %d = %+v, want %+v", i, frags[i], want[i])
			}
		}
		assertOrdered(t, evs, finalSeqs(evs)[0])
	})
}

// TestDeltaCoalesceCancelFlushesTailBeforeTerminal: an Abort mid-stream keeps
// every emitted fragment (committed by the window or still buffered) and the
// buffered tail is published before the Run terminal event; nothing follows
// the terminal or the settlement.
func TestDeltaCoalesceCancelFlushesTailBeforeTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startDeltaRun(t, nil)
		defer r.s.Close(context.Background())
		r.feed(0, "text", "committed ")
		time.Sleep(coalesceWindow)
		synctest.Wait()
		r.feed(0, "text", "ta")
		r.feed(0, "text", "il")
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 1 || snap.Streams[0].Text != "committed " {
			t.Fatalf("pre-abort streams: %+v", snap.Streams)
		}
		if _, err := r.s.Abort(t.Context(), r.rec.Run, session.Interrupt); err != nil {
			t.Fatal(err)
		}
		res, evs := r.settle(t)
		if res.Outcome != session.RunStopped {
			t.Fatalf("run: %+v", res)
		}
		frags := fragments(evs)
		if len(frags) != 2 || frags[0].text != "committed " || frags[1].text != "tail" {
			t.Fatalf("fragments = %+v", frags)
		}
		term := terminalSeq(t, evs)
		if frags[1].seq >= term {
			t.Fatalf("tail %d published after terminal %d", frags[1].seq, term)
		}
		assertOrdered(t, evs, term)
		// Nothing is published after the cancel settles.
		time.Sleep(time.Second)
		synctest.Wait()
		if snap := r.snapshot(t); snap.Stamp.At.Seq != evs[len(evs)-1].Stamp.At.Seq {
			t.Fatalf("event published after settlement: seq %d > %d", snap.Stamp.At.Seq, evs[len(evs)-1].Stamp.At.Seq)
		}
	})
}

// TestDeltaCoalesceFlushesBeforeRetryReset: a retried attempt starts with a
// reset boundary; the failed attempt's buffered reasoning is flushed before it
// and never concatenated into the next attempt.
func TestDeltaCoalesceFlushesBeforeRetryReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		attempt := 0
		p := providerFunc(func(_ context.Context, _ model.Request, emit func(model.Delta) error) (model.Final, error) {
			attempt++
			if attempt == 1 {
				// Reasoning is not visible output, so the caller replays.
				_ = emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: "think "})
				_ = emit(model.Delta{Block: 0, Kind: "reasoning", Fragment: "hard"})
				return model.Final{}, &model.Error{Category: model.ErrorConnection, Replayable: true}
			}
			return textFinal("done"), nil
		})
		s := openWith(t, scriptedConfig(journal.NewMemory(), p, nil), OpenOptions{CWD: "/demo"})
		defer s.Close(context.Background())
		snap, err := s.Snapshot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sub, err := s.Subscribe(ctx, snap.Stamp.At)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := s.Submit(ctx, session.Input{ID: "p-retry", Route: session.Prompt, Text: "hello"})
		if err != nil || rec.Run == "" {
			t.Fatal(rec, err)
		}
		res, err := s.WaitRun(ctx, rec.Run)
		if err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run: %+v %v", res, err)
		}
		cur, err := s.WaitForSettled(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var evs []session.Event
		for seq := snap.Stamp.At.Seq + 1; seq <= cur.Seq; seq++ {
			e, err := sub.Next(ctx)
			if err != nil {
				t.Fatalf("Next %d: %v", seq, err)
			}
			evs = append(evs, e)
		}
		frags := fragments(evs)
		if len(frags) != 1 || frags[0].text != "think hard" {
			t.Fatalf("fragments = %+v", frags)
		}
		var reset, final uint64
		for _, e := range messageEvents(evs) {
			me := e.Payload.(session.MessageEvent)
			switch {
			case me.Kind == "reset":
				reset = e.Stamp.At.Seq
			case me.Final != nil:
				final = e.Stamp.At.Seq
			}
		}
		if reset == 0 || final == 0 || frags[0].seq >= reset || reset >= final {
			t.Fatalf("order fragment %d < reset %d < final %d", frags[0].seq, reset, final)
		}
	})
}

// TestDeltaCoalesceAbortFlushesBeforeStopping: an Abort inside the window is a
// §6 Run-state boundary on C; the buffered tail is published before the
// stopping event and therefore also lands in FailedStreams.
func TestDeltaCoalesceAbortFlushesBeforeStopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startDeltaRun(t, nil)
		defer r.s.Close(context.Background())
		r.feed(0, "text", "committed ")
		time.Sleep(coalesceWindow)
		synctest.Wait()
		r.feed(0, "text", "ta")
		r.feed(0, "text", "il")
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 1 || snap.Streams[0].Text != "committed " {
			t.Fatalf("pre-abort streams: %+v", snap.Streams)
		}
		if _, err := r.s.Abort(t.Context(), r.rec.Run, session.Interrupt); err != nil {
			t.Fatal(err)
		}
		res, evs := r.settle(t)
		if res.Outcome != session.RunStopped {
			t.Fatalf("run: %+v", res)
		}
		frags := fragments(evs)
		stopping := stoppingSeq(evs)
		if len(frags) != 2 || frags[0].text != "committed " || frags[1].text != "tail" {
			t.Fatalf("fragments = %+v", frags)
		}
		if stopping == 0 || frags[1].seq >= stopping {
			t.Fatalf("tail %d must precede EventRun(stopping) %d", frags[1].seq, stopping)
		}
		snap := r.snapshot(t)
		if len(snap.FailedStreams) != 1 || snap.FailedStreams[0].Kind != "text" || snap.FailedStreams[0].Text != "committed tail" {
			t.Fatalf("failed streams = %+v", snap.FailedStreams)
		}
	})
}

// TestDeltaCoalesceUnrelatedEventDoesNotStraddle: an unrelated identity
// published while text is buffered (a draft save → EventInbox) is a §6
// boundary: everything emitted before it is published before it, and nothing
// emitted after it shares that event.
func TestDeltaCoalesceUnrelatedEventDoesNotStraddle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startDeltaRun(t, nil)
		defer r.s.Close(context.Background())
		r.feed(0, "text", "be")
		r.feed(0, "text", "fore")
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 0 {
			t.Fatalf("precondition: text must still be buffered: %+v", snap.Streams)
		}
		if _, err := r.s.SaveDraft(t.Context(), message.DraftState{Text: "draft"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if snap := r.snapshot(t); len(snap.Streams) != 1 || snap.Streams[0].Text != "before" {
			t.Fatalf("boundary must publish the buffered text first: %+v", snap.Streams)
		}
		r.feed(0, "text", "af")
		r.feed(0, "text", "ter")
		_, evs := r.finish(t, textFinal("done"))
		frags := fragments(evs)
		inbox := inboxSeq(evs, 1)
		if len(frags) != 2 || frags[0].text != "before" || frags[1].text != "after" {
			t.Fatalf("fragments = %+v", frags)
		}
		if inbox == 0 || frags[0].seq >= inbox || frags[1].seq <= inbox {
			t.Fatalf("EventMessage straddles EventInbox %d: %+v", inbox, frags)
		}
		assertOrdered(t, evs, finalSeqs(evs)[0])
	})
}
