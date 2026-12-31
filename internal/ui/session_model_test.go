package ui

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// --- Minimal fake session/observer using interface embedding for unoverridden methods ---

type fakeSub struct {
	mu     sync.Mutex
	events chan session.Event
	closed chan struct{}
	once   sync.Once
}

func newFakeSub() *fakeSub {
	return &fakeSub{events: make(chan session.Event, 64), closed: make(chan struct{})}
}

func (s *fakeSub) Next(ctx context.Context) (session.Event, error) {
	select {
	case ev := <-s.events:
		return ev, nil
	case <-s.closed:
		return session.Event{}, errors.New("sub closed")
	case <-ctx.Done():
		return session.Event{}, ctx.Err()
	}
}
func (s *fakeSub) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

type fakeObs struct {
	session.Observer
	mu            sync.Mutex
	snap          session.Snapshot
	page          session.Page
	curSub        *fakeSub
	snapGate      <-chan struct{} // blocks Snapshot() until closed (for K44 test)
	histEntry     map[message.EntryID]session.HistoryItem
	lastSubCursor session.Cursor
	subCount      int
}

func (o *fakeObs) Snapshot(ctx context.Context) (session.Snapshot, error) {
	if o.snapGate != nil {
		select {
		case <-o.snapGate:
		case <-ctx.Done():
			return session.Snapshot{}, ctx.Err()
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.snap, nil
}

func (o *fakeObs) SnapshotPage(ctx context.Context, limit int) (session.Snapshot, session.Page, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	p := o.page
	if p.View == (session.ViewID{}) {
		p.View = o.snap.View
	}
	return o.snap, p, nil
}

func (o *fakeObs) HistoryPage(ctx context.Context, token string, limit int) (session.Page, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.page, nil
}

func (o *fakeObs) HistoryEntry(ctx context.Context, view session.ViewID, id message.EntryID) (session.HistoryItem, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if it, ok := o.histEntry[id]; ok {
		return it, nil
	}
	return session.HistoryItem{}, errors.New("entry not found")
}

func (o *fakeObs) Subscribe(ctx context.Context, after session.Cursor) (session.Subscription, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.subCount++
	o.lastSubCursor = after
	if o.curSub == nil {
		o.curSub = newFakeSub()
	}
	return o.curSub, nil
}

func (o *fakeObs) push(ev session.Event) {
	o.mu.Lock()
	sub := o.curSub
	o.mu.Unlock()
	if sub != nil {
		sub.events <- ev
	}
}

type fakeJobs struct {
	session.JobControl
	outputs []session.JobOutput
	calls   int
	mu      sync.Mutex
}

func (j *fakeJobs) List(ctx context.Context) ([]session.JobSummary, error) { return nil, nil }
func (j *fakeJobs) ReadOutput(ctx context.Context, id message.JobID, from uint64, max int) (session.JobOutput, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.calls >= len(j.outputs) {
		return session.JobOutput{From: from, Cursor: from, EOF: true}, nil
	}
	out := j.outputs[j.calls]
	j.calls++
	return out, nil
}
func (j *fakeJobs) Cancel(ctx context.Context, id message.JobID) (session.JobSummary, error) {
	return session.JobSummary{ID: id, State: session.JobCanceled}, nil
}
func (j *fakeJobs) ResolveUnknown(ctx context.Context, id message.JobID, note string) error {
	return nil
}

type fakeCtrl struct {
	session.Control
	mu        sync.Mutex
	responses []session.Response
}

func (c *fakeCtrl) Respond(ctx context.Context, r session.Response) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.responses = append(c.responses, r)
	return nil
}
func (c *fakeCtrl) Submit(ctx context.Context, in session.Input) (session.Receipt, error) {
	return session.Receipt{ID: in.ID, Disposition: session.Accepted, Outcome: session.OutcomeCommitted}, nil
}
func (c *fakeCtrl) LookupInput(ctx context.Context, id message.PromptID) (session.Receipt, error) {
	return session.Receipt{ID: id}, errors.New("not found")
}

type fakeSess struct {
	session.Session
	id    message.SessionID
	obs   *fakeObs
	ctrl  *fakeCtrl
	jobs  *fakeJobs
	inbox session.Inbox
}

func (f *fakeSess) ID() message.SessionID      { return f.id }
func (f *fakeSess) Observer() session.Observer { return f.obs }
func (f *fakeSess) Control() session.Control   { return f.ctrl }
func (f *fakeSess) Jobs() session.JobControl   { return f.jobs }
func (f *fakeSess) Inbox() session.Inbox       { return f.inbox }
func (f *fakeSess) Flush(ctx context.Context) (session.SavePoint, error) {
	return session.SavePoint{}, nil
}
func (f *fakeSess) Close(ctx context.Context) error { return nil }

func pumpUntil(t *testing.T, fp *fakePoster, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		fp.drain()
		if cond() {
			return
		}
		runtime.Gosched()
	}
	fp.drain()
	t.Fatalf("timed out waiting for: %s", desc)
}

func baseStamp(inst string, seq uint64, gen string, epoch uint64, leaf message.EntryID, rev uint64) session.Stamp {
	v := session.ViewID{Instance: inst, Generation: gen, PathEpoch: epoch, Revision: rev, Leaf: leaf}
	return session.Stamp{View: v, At: session.Cursor{Instance: inst, Seq: seq}, Session: "s1", Run: "run1", Turn: 1, Attempt: 1}
}

func newBaseController(t *testing.T, inst string, seq uint64) (*fakePoster, *fakeObs, *fakeSess, *SessionController) {
	t.Helper()
	st := baseStamp(inst, seq, "gen1", 1, "L1", 1)
	obs := &fakeObs{
		snap:      session.Snapshot{View: st.View, Stamp: st, State: session.StateIdle, TargetConfirmed: true, TargetID: "p/m"},
		histEntry: map[message.EntryID]session.HistoryItem{},
	}
	sess := &fakeSess{id: "s1", obs: obs, ctrl: &fakeCtrl{}, jobs: &fakeJobs{}}
	fp := &fakePoster{}
	d := NewUIDelivery(fp.post, "snapshot")
	ctrl := NewSessionController(sess, d, nil)
	ctrl.StartOnUI()
	pumpUntil(t, fp, "initial baseline installed", func() bool { return ctrl.cursor.Seq == seq && ctrl.curSub != nil })
	return fp, obs, sess, ctrl
}

func TestK18GapDirect(t *testing.T) {
	st := baseStamp("i1", 5, "gen1", 1, "L1", 1)
	sub1 := newFakeSub()
	obs := &fakeObs{snap: session.Snapshot{View: st.View, Stamp: st, State: session.StateIdle, TargetConfirmed: true}, curSub: sub1, histEntry: map[message.EntryID]session.HistoryItem{}}
	sess := &fakeSess{id: "s1", obs: obs, ctrl: &fakeCtrl{}, jobs: &fakeJobs{}}
	fp := &fakePoster{}
	ctrl := NewSessionController(sess, NewUIDelivery(fp.post, "snapshot"), nil)
	ctrl.StartOnUI()
	pumpUntil(t, fp, "init", func() bool { return ctrl.cursor.Seq == 5 })

	// Now push seq 8 into sub1 directly (skipping seq 7).
	sub1.events <- session.Event{Stamp: baseStamp("i1", 8, "gen1", 1, "L1", 1), Kind: session.EventMessage, Payload: session.MessageEvent{Fragment: "GAP_SHOULD_NOT_APPEAR", Block: 0, Version: 1}}

	// Resync baseline snapshot at seq 10 contains approval 7 and clean stream state.
	obs.mu.Lock()
	snap2 := obs.snap
	snap2.Stamp = baseStamp("i1", 10, "gen1", 1, "L1", 2)
	snap2.View = snap2.Stamp.View
	snap2.Questions = []session.Interaction{{ID: "req-7", Kind: "approval", Body: "seq7审批", ExpiresAt: time.Now().Add(time.Minute)}}
	snap2.Streams = nil
	obs.snap = snap2
	obs.curSub = newFakeSub()
	obs.mu.Unlock()

	pumpUntil(t, fp, "resync restores seq 10 baseline with approval", func() bool {
		qs := ctrl.QuestionsSig.Peek()
		return ctrl.cursor.Seq >= 10 && len(qs) == 1 && qs[0].ID == "req-7"
	})
	if ctrl.obs.(*fakeObs).lastSubCursor.Seq != 10 {
		// lastSubCursor is from most recent Subscribe (snap cursor).
		t.Fatalf("Subscribe after resync must use snapshot cursor, got %+v", ctrl.obs.(*fakeObs).lastSubCursor)
	}
	for _, sp := range ctrl.StreamsSig.Peek() {
		if strings.Contains(sp.Text, "GAP_SHOULD_NOT_APPEAR") {
			t.Fatal("event across gap must never be applied")
		}
	}
}

func TestK38BlockVersionDedupForeignViewAndFailedStreamsLifecycle(t *testing.T) {
	st := baseStamp("i1", 10, "gen1", 1, "L1", 1)
	snap := session.Snapshot{View: st.View, Stamp: st, State: session.StateRunning, TargetConfirmed: true,
		FailedStreams: []session.StreamPreview{{Run: "r0", Block: 0, Kind: "text", Text: "failed-instance-preview", Version: 1}},
	}
	sub := newFakeSub()
	obs := &fakeObs{snap: snap, curSub: sub, histEntry: map[message.EntryID]session.HistoryItem{}}
	fp := &fakePoster{}
	ctrl := NewSessionController(&fakeSess{id: "s1", obs: obs, ctrl: &fakeCtrl{}, jobs: &fakeJobs{}}, NewUIDelivery(fp.post, "snapshot"), nil)
	ctrl.StartOnUI()
	pumpUntil(t, fp, "init baseline", func() bool { return ctrl.cursor.Seq == 10 })
	if len(ctrl.FailedSig.Peek()) != 1 {
		t.Fatal("same-instance FailedStreams must be restored on initial Snapshot")
	}

	// Block version 5 then older version 3 on same block -> version 3 ignored.
	sub.events <- session.Event{Stamp: baseStamp("i1", 11, "gen1", 1, "L1", 1), Kind: session.EventMessage,
		Payload: session.MessageEvent{Fragment: "fresh", Block: 0, Version: 5}}
	sub.events <- session.Event{Stamp: baseStamp("i1", 12, "gen1", 1, "L1", 1), Kind: session.EventMessage,
		Payload: session.MessageEvent{Fragment: "-STALE", Block: 0, Version: 3}}
	pumpUntil(t, fp, "block versions applied up to seq 12", func() bool { return ctrl.cursor.Seq == 12 })
	streams := ctrl.StreamsSig.Peek()
	if len(streams) != 1 || streams[0].Text != "fresh" {
		t.Fatalf("stale block version was not deduped: %+v", streams)
	}

	// New Run starts (new RunID) -> kernel clears c.failed, local projection clears old failed previews.
	obs.mu.Lock()
	s1 := obs.snap
	s1.Stamp = baseStamp("i1", 13, "gen1", 1, "L1", 1)
	s1.Stamp.Run = "run2"
	s1.Streams = nil
	s1.FailedStreams = nil
	obs.snap = s1
	obs.mu.Unlock()
	r13 := baseStamp("i1", 13, "gen1", 1, "L1", 1)
	r13.Run = "run2"
	sub.events <- session.Event{Stamp: r13, Kind: session.EventRun,
		Payload: session.RunEvent{State: session.StateRunning}}
	pumpUntil(t, fp, "new run event applied", func() bool { return ctrl.cursor.Seq >= 13 && len(ctrl.FailedSig.Peek()) == 0 })

	// Foreign view (different PathEpoch) event must not apply; triggers full snapshot resync.
	snap2 := ctrl.snap
	snap2.Stamp = baseStamp("i1", 20, "gen1", 2, "L2", 2)
	snap2.View = snap2.Stamp.View
	obs.mu.Lock()
	obs.snap = snap2
	obs.curSub = newFakeSub()
	obs.mu.Unlock()
	badStamp := baseStamp("i1", 14, "gen1", 1, "L1", 1) // old PathEpoch=1
	sub.events <- session.Event{Stamp: badStamp, Kind: session.EventMessage, Payload: session.MessageEvent{Fragment: "FOREIGN_LEAF", Block: 9, Version: 1}}
	pumpUntil(t, fp, "foreign view resync to PathEpoch 2", func() bool { return ctrl.snap.View.PathEpoch == 2 && ctrl.cursor.Seq == 20 })
}

func TestK44ReferenceHoldsSubsequentApprovalAtBarrier(t *testing.T) {
	st := baseStamp("i1", 20, "gen1", 1, "L1", 1)
	snap := session.Snapshot{View: st.View, Stamp: st, State: session.StateRunning, TargetConfirmed: true}
	sub := newFakeSub()
	gate := make(chan struct{})
	obs := &fakeObs{snap: snap, curSub: sub, snapGate: gate, histEntry: map[message.EntryID]session.HistoryItem{}}
	fp := &fakePoster{}
	ctrl := NewSessionController(&fakeSess{id: "s1", obs: obs, ctrl: &fakeCtrl{}, jobs: &fakeJobs{}}, NewUIDelivery(fp.post, "snapshot"), nil)
	ctrl.StartOnUI()
	// initial Snapshot doesn't call Snapshot (uses SnapshotPage), so it proceeds.
	pumpUntil(t, fp, "initial baseline at seq 20", func() bool { return ctrl.cursor.Seq == 20 })

	// Push seq 21 stream block, seq 22 EventReference (Entry E1), seq 23 approval, seq 24 stream block.
	sub.events <- session.Event{Stamp: baseStamp("i1", 21, "gen1", 1, "L1", 1), Kind: session.EventMessage,
		Payload: session.MessageEvent{Fragment: "before-ref", Block: 1, Version: 1}}
	refStamp := baseStamp("i1", 22, "gen1", 1, "L1", 1)
	sub.events <- session.Event{Stamp: refStamp, Kind: session.EventReference,
		Payload: session.ReferenceEvent{RequestID: "req-23", Original: session.EventInteraction, Entry: "E1"}}
	sub.events <- session.Event{Stamp: baseStamp("i1", 23, "gen1", 1, "L1", 1), Kind: session.EventInteraction,
		Payload: session.InteractionEvent{Interaction: session.Interaction{ID: "req-23", Kind: "approval", Body: "big-ref-after-approval"}}}
	sub.events <- session.Event{Stamp: baseStamp("i1", 24, "gen1", 1, "L1", 1), Kind: session.EventMessage,
		Payload: session.MessageEvent{Fragment: "after-ref", Block: 2, Version: 1}}

	pumpUntil(t, fp, "reference worker started and holding barrier", func() bool {
		fp.drain()
		return ctrl.refBarrierOpen && len(ctrl.heldEvents) >= 2
	})
	// While refetch blocked on snapGate, approval 23 and block 24 must NOT be applied yet.
	if len(ctrl.QuestionsSig.Peek()) != 0 {
		t.Fatalf("approval crossed reference barrier before catch-up: %+v", ctrl.QuestionsSig.Peek())
	}

	// Unblock refetch with snapshot that already includes approval (or at seq 23).
	obs.mu.Lock()
	s2 := obs.snap
	s2.Stamp = baseStamp("i1", 22, "gen1", 1, "L1", 1)
	s2.Questions = nil
	obs.snap = s2
	obs.mu.Unlock()
	close(gate)

	pumpUntil(t, fp, "reference barrier released and held events drained in order", func() bool {
		qs := ctrl.QuestionsSig.Peek()
		return !ctrl.refBarrierOpen && ctrl.cursor.Seq == 24 && len(qs) == 1 && qs[0].ID == "req-23"
	})
	// Stream block 2 from seq 24 applied; block 1 still present.
	found := false
	for _, sp := range ctrl.StreamsSig.Peek() {
		if sp.Text == "after-ref" {
			found = true
		}
	}
	if !found {
		t.Fatalf("post-barrier stream block 24 lost: %+v", ctrl.StreamsSig.Peek())
	}
}

func TestK61JobOutputContinuationTruncatedAndApprovalRequestID(t *testing.T) {
	fp, _, sess, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	jid := message.JobID("job-1")
	sess.jobs.outputs = []session.JobOutput{
		{From: 0, Cursor: 100, Text: "chunk-A", EOF: false},
		{From: 150, Cursor: 200, Text: "chunk-B", Truncated: true, EOF: true},
	}
	ctrl.ReadJobOutput(jid)
	pumpUntil(t, fp, "first chunk read", func() bool { return ctrl.JobOutSig.Peek()[jid] == "chunk-A" })
	ctrl.ReadJobOutput(jid)
	pumpUntil(t, fp, "second chunk with gap read", func() bool { return ctrl.JobGapSig.Peek()[jid] })
	if got := ctrl.JobOutSig.Peek()[jid]; got != "chunk-Achunk-B" {
		t.Fatalf("job output continuation text = %q", got)
	}

	// Respond by exact RequestID == Interaction.ID.
	ctrl.Respond("req-exact-42", "allow")
	pumpUntil(t, fp, "approval Respond recorded with exact RequestID", func() bool {
		sess.ctrl.mu.Lock()
		defer sess.ctrl.mu.Unlock()
		return len(sess.ctrl.responses) == 1 && sess.ctrl.responses[0].RequestID == "req-exact-42" && sess.ctrl.responses[0].Decision == "allow"
	})
}
