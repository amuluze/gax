package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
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
	pages         func(token string, limit int) (session.Page, error) // prefix paging; nil = single page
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
	snap, fn := o.snap, o.pages
	o.mu.Unlock()
	if fn != nil {
		p, err := fn("", limit)
		return snap, p, err
	}
	p := o.page
	if p.View == (session.ViewID{}) {
		p.View = snap.View
	}
	return snap, p, nil
}

func (o *fakeObs) HistoryPage(ctx context.Context, token string, limit int) (session.Page, error) {
	o.mu.Lock()
	fn := o.pages
	o.mu.Unlock()
	if fn != nil {
		return fn(token, limit)
	}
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
	mu         sync.Mutex
	responses  []session.Response
	submits    []session.Input
	submitGate <-chan struct{}
}

func (c *fakeCtrl) Respond(ctx context.Context, r session.Response) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.responses = append(c.responses, r)
	return nil
}
func (c *fakeCtrl) Submit(ctx context.Context, in session.Input) (session.Receipt, error) {
	c.mu.Lock()
	c.submits = append(c.submits, in)
	gate := c.submitGate
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return session.Receipt{}, ctx.Err()
		}
	}
	return session.Receipt{ID: in.ID, Disposition: session.Accepted, Outcome: session.OutcomeCommitted}, nil
}

func (c *fakeCtrl) submitCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.submits)
}
func (c *fakeCtrl) LookupInput(ctx context.Context, id message.PromptID) (session.Receipt, error) {
	return session.Receipt{ID: id}, errors.New("not found")
}

type fakeSess struct {
	session.Session
	id             message.SessionID
	obs            *fakeObs
	ctrl           *fakeCtrl
	jobs           *fakeJobs
	inbox          session.Inbox
	putAttachment  func(ctx context.Context, mediaType string, r io.Reader) (message.Blob, error)
	openAttachment func(ctx context.Context, b message.Blob) (io.ReadCloser, error)
}

func (f *fakeSess) OpenAttachment(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
	if f.openAttachment != nil {
		return f.openAttachment(ctx, b)
	}
	return nil, errors.New("OpenAttachment not configured")
}

func (f *fakeSess) PutAttachment(ctx context.Context, mediaType string, r io.Reader) (message.Blob, error) {
	if f.putAttachment != nil {
		return f.putAttachment(ctx, mediaType, r)
	}
	return message.Blob{}, errors.New("PutAttachment not configured")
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

func TestStreamBlocksSeparateKindResetAndFinal(t *testing.T) {
	fp, obs, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	push := func(seq uint64, p session.MessageEvent) {
		st := baseStamp("i1", seq, "gen1", 1, "L1", 1)
		obs.push(session.Event{Stamp: st, Kind: session.EventMessage, Payload: p})
	}

	// Same block index used for answer then reasoning: blocks must stay split.
	push(6, session.MessageEvent{Kind: "text", Block: 0, Version: 1, Fragment: "answer-"})
	push(7, session.MessageEvent{Kind: "reasoning", Block: 0, Version: 2, Fragment: "plan"})
	pumpUntil(t, fp, "reasoning and text blocks applied", func() bool { return ctrl.cursor.Seq == 7 })
	streams := ctrl.StreamsSig.Peek()
	if len(streams) != 2 {
		t.Fatalf("expected 2 separated blocks, got %+v", streams)
	}
	if streams[0].Kind != "reasoning" || streams[0].Text != "plan" ||
		streams[1].Kind != "text" || streams[1].Text != "answer-" {
		t.Fatalf("unexpected block split/order: %+v", streams)
	}

	// Retry reset clears accumulated preview blocks and fences stale fragments.
	push(8, session.MessageEvent{Kind: "reset", Block: 0, Version: 3})
	pumpUntil(t, fp, "reset applied", func() bool { return ctrl.cursor.Seq == 8 })
	if got := ctrl.StreamsSig.Peek(); len(got) != 0 {
		t.Fatalf("reset must clear live blocks, got %+v", got)
	}
	push(9, session.MessageEvent{Kind: "text", Block: 0, Version: 2, Fragment: "STALE"})
	pumpUntil(t, fp, "stale fragment ignored", func() bool { return ctrl.cursor.Seq == 9 })
	if got := ctrl.StreamsSig.Peek(); len(got) != 0 {
		t.Fatalf("stale fragment resurrected a reset block: %+v", got)
	}

	push(10, session.MessageEvent{Kind: "text", Block: 0, Version: 4, Fragment: "fresh"})
	push(11, session.MessageEvent{Kind: "reasoning", Block: 0, Version: 5, Fragment: "why"})
	pumpUntil(t, fp, "second attempt blocks applied", func() bool { return ctrl.cursor.Seq == 11 })
	final := message.Message{Role: "assistant", Parts: []message.Part{message.Text("final answer")}}
	st := baseStamp("i1", 12, "gen1", 1, "L1", 1)
	obs.push(session.Event{Stamp: st, Kind: session.EventMessage,
		Payload: session.MessageEvent{Version: 6, Entry: "a1", Kind: "text", Block: 0, Final: &final}})
	pumpUntil(t, fp, "final message applied", func() bool { return ctrl.cursor.Seq == 12 })
	if got := ctrl.StreamsSig.Peek(); len(got) != 0 {
		t.Fatalf("final message must clear every attempt block, got %+v", got)
	}
	hist := ctrl.HistSig.Peek()
	if len(hist) != 1 || hist[0].ID != "a1" || hist[0].Message == nil || hist[0].Message.Parts[0] != message.Text("final answer") {
		t.Fatalf("final message not projected into history: %+v", hist)
	}
}

func TestHistoryRefreshPreservesLiveCards(t *testing.T) {
	_, _, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	view := ctrl.snap.View
	ctrl.upsertCardOnUI(session.Card{Key: "call-live", Kind: "tool", Status: "running", Preview: "bash"})
	ctrl.CardsSig.Set(ctrl.orderedCardsOnUI())

	entries := []session.HistoryItem{{ID: "u1", Type: "message", Source: "user", OnPath: true,
		Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("hi")}}}}
	ctrl.applyHistoryItemsOnUI(entries, view)
	cards := ctrl.CardsSig.Peek()
	if len(cards) != 1 || cards[0].Key != "call-live" || cards[0].Status != "running" {
		t.Fatalf("history rebuild dropped live card: %+v", cards)
	}

	// A history card still 'running' must adopt the live terminal status.
	ctrl.upsertCardOnUI(session.Card{Key: "call-a", Kind: "tool", Status: "ok", Preview: "edit"})
	ctrl.CardsSig.Set(ctrl.orderedCardsOnUI())
	entries = append(entries, session.HistoryItem{ID: "a1", Type: "message", OnPath: true,
		Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Call{ID: "call-a", Name: "edit", Arguments: `{}`}}}})
	ctrl.applyHistoryItemsOnUI(entries, view)
	found := map[string]session.Card{}
	for _, c := range ctrl.CardsSig.Peek() {
		found[c.Key] = c
	}
	if found["call-a"].Status != "ok" {
		t.Fatalf("live terminal status not merged: %+v", found)
	}
	if _, ok := found["call-live"]; !ok {
		t.Fatalf("unprojected live card lost after second refresh: %+v", found)
	}
}

func TestDraftSyncIgnoresProgrammaticEcho(t *testing.T) {
	_, _, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	files := []message.Blob{{ID: "b1", MediaType: "image/png", Size: 3}}
	ctrl.syncDraftFromSnapshotOnUI(message.DraftState{Text: "server", Files: files, Revision: 7})
	if ctrl.DraftSig.Peek() != "server" || !blobListEqual(ctrl.PendingFilesSig.Peek(), files) || ctrl.draftRev != 7 {
		t.Fatalf("snapshot draft not adopted: text=%q files=%+v rev=%d", ctrl.DraftSig.Peek(), ctrl.PendingFilesSig.Peek(), ctrl.draftRev)
	}
	if ctrl.draftEditing || ctrl.draftTimer != nil {
		t.Fatal("programmatic draft sync must not arm a local save")
	}
	// View watcher callback for the programmatic Set must be a no-op.
	ctrl.OnDraftEdited("server")
	if ctrl.draftEditing || ctrl.draftTimer != nil {
		t.Fatal("programmatic DraftSig watcher echo marked draft dirty")
	}
	ctrl.OnDraftEdited("local")
	if !ctrl.draftEditing || ctrl.DraftSig.Peek() != "local" || ctrl.draftTimer == nil {
		t.Fatal("real local edit was not tracked")
	}
	ctrl.OnDraftEdited("server")
	if ctrl.draftEditing {
		t.Fatal("reverting to the authoritative draft must stop tracking edits")
	}
}

func TestSubmitDraftGuardsInFlightDuplicate(t *testing.T) {
	fp, _, sess, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	gate := make(chan struct{})
	sess.ctrl.mu.Lock()
	sess.ctrl.submitGate = gate
	sess.ctrl.mu.Unlock()
	ctrl.OnDraftEdited("hello")
	ctrl.SubmitDraft(false)
	if !ctrl.SubmitInFlightSig.Peek() {
		t.Fatal("submit in-flight flag not set")
	}
	ctrl.SubmitDraft(false)
	ctrl.PrimaryButtonAction() // idle + in-flight must not start a duplicate
	pumpUntil(t, fp, "first submit reached control", func() bool { return sess.ctrl.submitCount() == 1 })
	close(gate)
	pumpUntil(t, fp, "submit completed and cleared in-flight", func() bool {
		return !ctrl.SubmitInFlightSig.Peek() && ctrl.DraftSig.Peek() == ""
	})
	if got := sess.ctrl.submitCount(); got != 1 {
		t.Fatalf("duplicate submission sent: %d", got)
	}
}

func TestLongSessionTranscriptKeepsNewestEntries(t *testing.T) {
	const total = 250
	entries := make([]session.HistoryItem, 0, total)
	parent := message.EntryID("")
	for i := 1; i <= total; i++ {
		id := message.EntryID("e" + itoa(i))
		entries = append(entries, session.HistoryItem{
			ID: id, ParentID: parent, Type: "message", Advance: true, OnPath: true,
			Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("msg-" + itoa(i))}},
		})
		parent = id
	}
	leaf := entries[total-1].ID
	st := baseStamp("i1", 5, "gen1", 1, leaf, total)
	obs := &fakeObs{
		snap:      session.Snapshot{View: st.View, Stamp: st, State: session.StateIdle, TargetConfirmed: true, TargetID: "p/m"},
		histEntry: map[message.EntryID]session.HistoryItem{},
	}
	// Kernel semantics: token "" is the oldest page, Next walks forward.
	obs.pages = func(token string, limit int) (session.Page, error) {
		start := 0
		if token != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(token, "off:"))
			if err != nil {
				return session.Page{}, session.ErrStale
			}
			start = n
		}
		end := min(start+limit, len(entries))
		p := session.Page{View: st.View, Revision: total, Entries: append([]session.HistoryItem(nil), entries[start:end]...)}
		if end < len(entries) {
			p.Next = "off:" + itoa(end)
		}
		return p, nil
	}
	sess := &fakeSess{id: "s1", obs: obs, ctrl: &fakeCtrl{}, jobs: &fakeJobs{}}
	fp := &fakePoster{}
	ctrl := NewSessionController(sess, NewUIDelivery(fp.post, "snapshot"), nil)
	ctrl.StartOnUI()
	defer ctrl.CloseOnUI()
	pumpUntil(t, fp, "baseline installed", func() bool { return ctrl.cursor.Seq == 5 && ctrl.curSub != nil })

	hist := ctrl.HistSig.Peek()
	if len(hist) != total || hist[len(hist)-1].ID != leaf {
		t.Fatalf("baseline transcript must project the whole branch: got %d items", len(hist))
	}

	// An entry appended after the baseline arrives as EventHistory; the
	// transcript must grow instead of being replaced by the oldest page.
	next := session.HistoryItem{ID: "e251", ParentID: leaf, Type: "message", Advance: true, OnPath: true,
		Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text("newest")}}}
	obs.mu.Lock()
	obs.histEntry["e251"] = next
	snap := obs.snap
	snap.Stamp = baseStamp("i1", 6, "gen1", 1, "e251", total+1)
	snap.View = snap.Stamp.View
	obs.snap = snap
	obs.mu.Unlock()
	obs.push(session.Event{Stamp: snap.Stamp, Kind: session.EventHistory,
		Payload: session.HistoryEvent{EntryID: "e251", ParentID: leaf, Type: "message", Revision: total + 1}})
	pumpUntil(t, fp, "new entry projected", func() bool {
		h := ctrl.HistSig.Peek()
		return len(h) > 0 && h[len(h)-1].ID == "e251"
	})
	hist = ctrl.HistSig.Peek()
	if len(hist) != total+1 || hist[0].ID != "e1" {
		t.Fatalf("incremental history truncated the transcript: got %d items (first=%s)", len(hist), hist[0].ID)
	}
}

func TestSubmitDraftAllowsAttachmentsOnly(t *testing.T) {
	fp, _, sess, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	blob := message.Blob{ID: "b1", MediaType: "image/png", Size: 3}
	ctrl.PendingFilesSig.Set([]message.Blob{blob})
	ctrl.SubmitDraft(false)
	pumpUntil(t, fp, "attachment-only submit reached control", func() bool { return sess.ctrl.submitCount() == 1 })
	sess.ctrl.mu.Lock()
	in := sess.ctrl.submits[0]
	sess.ctrl.mu.Unlock()
	if in.Text != "" || len(in.Files) != 1 || in.Files[0].ID != "b1" {
		t.Fatalf("attachment-only submit lost its files: %+v", in)
	}
	pumpUntil(t, fp, "accepted submit clears pending files", func() bool {
		return !ctrl.SubmitInFlightSig.Peek() && len(ctrl.PendingFilesSig.Peek()) == 0
	})
}

func TestToolNameNeverFromResultPreview(t *testing.T) {
	fp, obs, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()

	push := func(seq uint64, te session.ToolEvent) {
		obs.push(session.Event{Stamp: baseStamp("i1", seq, "gen1", 1, "L1", 1), Kind: session.EventTool, Payload: te})
	}
	// Running card: kernel Preview is the tool name.
	push(6, session.ToolEvent{Card: session.Card{Key: "c1", Kind: "tool", Status: "running", Preview: "bash"}})
	pumpUntil(t, fp, "running card applied", func() bool { return ctrl.cursor.Seq == 6 })
	if got := ctrl.ToolNamesSig.Peek()["c1"]; got != "bash" {
		t.Fatalf("running card name = %q, want bash", got)
	}

	// Terminal card: kernel replaces Preview with the output text.
	res := message.Result{For: "c1", Status: message.ResultOK, Text: "exit_code=0\nstdout: hi"}
	push(7, session.ToolEvent{Card: session.Card{Key: "c1", Kind: "tool", Status: "ok", Preview: res.Text}, Result: &res})
	pumpUntil(t, fp, "terminal card applied", func() bool { return ctrl.cursor.Seq == 7 })
	if got := ctrl.ToolNamesSig.Peek()["c1"]; got != "bash" {
		t.Fatalf("result preview leaked into tool name: %q", got)
	}

	// A history entry projected incrementally keeps name/output/status authoritative.
	ctrl.upsertHistoryItemOnUI(session.HistoryItem{ID: "a1", Type: "message", OnPath: true, Advance: true,
		Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Call{ID: "c2", Name: "read", Arguments: `{"path":"x"}`},
		}}})
	ctrl.upsertHistoryItemOnUI(session.HistoryItem{ID: "r1", ParentID: "a1", Type: "message", OnPath: true, Advance: true,
		Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Result{For: "c2", Status: message.ResultError, Text: "Error: missing"},
		}}})
	if got := ctrl.ToolNamesSig.Peek()["c2"]; got != "read" {
		t.Fatalf("incremental call name = %q, want read", got)
	}
	status := map[string]string{}
	for _, c := range ctrl.CardsSig.Peek() {
		status[c.Key] = c.Status
	}
	if status["c2"] != string(message.ResultError) {
		t.Fatalf("incremental result status not projected: %+v", status)
	}
	if out := ctrl.ToolOutSig.Peek()["c2"]; out.Text != "Error: missing" {
		t.Fatalf("incremental result output not projected: %+v", out)
	}
}

func TestHistoryEntryFetchFailureFallsBackToFullRefresh(t *testing.T) {
	const total = 4
	entries := make([]session.HistoryItem, 0, total)
	parent := message.EntryID("")
	for i := 1; i <= total; i++ {
		id := message.EntryID("e" + itoa(i))
		entries = append(entries, session.HistoryItem{ID: id, ParentID: parent, Type: "message", Advance: true, OnPath: true,
			Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("msg-" + itoa(i))}}})
		parent = id
	}
	leaf := entries[total-2].ID
	st := baseStamp("i1", 5, "gen1", 1, leaf, total-1)
	obs := &fakeObs{
		snap:      session.Snapshot{View: st.View, Stamp: st, State: session.StateIdle, TargetConfirmed: true},
		histEntry: map[message.EntryID]session.HistoryItem{}, // HistoryEntry always fails
	}
	// The kernel already holds the newest entry, but the baseline snapshot is at
	// the earlier prefix.
	shown := total - 1
	view := obs.snap.View
	obs.pages = func(token string, limit int) (session.Page, error) {
		start := 0
		if token != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(token, "off:"))
			if err != nil {
				return session.Page{}, session.ErrStale
			}
			start = n
		}
		end := min(start+limit, shown)
		p := session.Page{View: view, Revision: uint64(shown), Entries: append([]session.HistoryItem(nil), entries[start:end]...)}
		if end < shown {
			p.Next = "off:" + itoa(end)
		}
		return p, nil
	}
	sess := &fakeSess{id: "s1", obs: obs, ctrl: &fakeCtrl{}, jobs: &fakeJobs{}}
	fp := &fakePoster{}
	ctrl := NewSessionController(sess, NewUIDelivery(fp.post, "snapshot"), nil)
	ctrl.StartOnUI()
	defer ctrl.CloseOnUI()
	pumpUntil(t, fp, "baseline installed", func() bool { return ctrl.cursor.Seq == 5 && ctrl.curSub != nil })
	if got := len(ctrl.HistSig.Peek()); got != total-1 {
		t.Fatalf("baseline should only know the prefix at its cursor: got %d items", got)
	}
	newLeaf := entries[total-1].ID
	obs.mu.Lock()
	shown = total
	snap := obs.snap
	snap.Stamp = baseStamp("i1", 6, "gen1", 1, newLeaf, total)
	snap.View = snap.Stamp.View
	view = snap.View
	obs.snap = snap
	obs.mu.Unlock()
	obs.push(session.Event{Stamp: snap.Stamp, Kind: session.EventHistory,
		Payload: session.HistoryEvent{EntryID: newLeaf, Type: "message", Revision: total}})
	pumpUntil(t, fp, "fallback refresh projected the whole prefix", func() bool {
		h := ctrl.HistSig.Peek()
		return len(h) == total && h[len(h)-1].ID == newLeaf
	})
}

func TestFinishedReasoningRetainedForEntry(t *testing.T) {
	fp, obs, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	push := func(seq uint64, p session.MessageEvent) {
		st := baseStamp("i1", seq, "gen1", 1, "L1", 1)
		obs.push(session.Event{Stamp: st, Kind: session.EventMessage, Payload: p})
	}

	push(6, session.MessageEvent{Kind: "reasoning", Block: 0, Version: 1, Fragment: "先读文件"})
	push(7, session.MessageEvent{Kind: "reasoning", Block: 1, Version: 2, Fragment: "再改代码"})
	push(8, session.MessageEvent{Kind: "text", Block: 0, Version: 3, Fragment: "答案"})
	pumpUntil(t, fp, "live blocks applied", func() bool { return ctrl.cursor.Seq == 8 })
	if len(ctrl.ReasoningSig.Peek()) != 0 {
		t.Fatalf("live reasoning must not be retained before finalization: %+v", ctrl.ReasoningSig.Peek())
	}

	final := message.Message{Role: "assistant", Parts: []message.Part{message.Text("答案")}}
	st := baseStamp("i1", 9, "gen1", 1, "L1", 1)
	obs.push(session.Event{Stamp: st, Kind: session.EventMessage,
		Payload: session.MessageEvent{Version: 4, Entry: "a1", Kind: "text", Block: 0, Final: &final}})
	pumpUntil(t, fp, "final message applied", func() bool { return ctrl.cursor.Seq == 9 })

	got := ctrl.ReasoningSig.Peek()
	if len(got) != 1 || got["a1"] != "先读文件\n\n再改代码" {
		t.Fatalf("finished reasoning not retained in block order: %+v", got)
	}
	if live := ctrl.StreamsSig.Peek(); len(live) != 0 {
		t.Fatalf("live blocks must be cleared on final: %+v", live)
	}

	ctrl.retainReasoningOnUI("", "x")
	ctrl.retainReasoningOnUI("a2", "   ")
	if len(ctrl.ReasoningSig.Peek()) != 1 {
		t.Fatalf("blank reasoning retained: %+v", ctrl.ReasoningSig.Peek())
	}

	for i := 0; i < retainedReasoningCap+10; i++ {
		ctrl.retainReasoningOnUI(message.EntryID("bulk-"+itoa(i)), "r"+itoa(i))
	}
	got = ctrl.ReasoningSig.Peek()
	if len(got) != retainedReasoningCap {
		t.Fatalf("retention cap not enforced: %d entries", len(got))
	}
	if _, ok := got["a1"]; ok {
		t.Fatal("oldest retained reasoning was not evicted")
	}
	newest := message.EntryID("bulk-" + itoa(retainedReasoningCap+9))
	if got[newest] != "r"+itoa(retainedReasoningCap+9) {
		t.Fatalf("newest retained reasoning missing: %+v", got[newest])
	}
}

func TestFormatElapsed(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{-time.Second, "0s"},
		{0, "0s"},
		{5 * time.Second, "5s"},
		{59 * time.Second, "59s"},
		{60 * time.Second, "1m0s"},
		{125 * time.Second, "2m5s"},
	}
	for _, c := range cases {
		if got := formatElapsed(c.d); got != c.want {
			t.Fatalf("formatElapsed(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestRunActivityPhases(t *testing.T) {
	fp, obs, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	push := func(seq uint64, kind session.EventKind, payload session.EventPayload) {
		obs.push(session.Event{Stamp: baseStamp("i1", seq, "gen1", 1, "L1", 1), Kind: kind, Payload: payload})
	}

	ctrl.markRunStartOnUI("run1")
	if act := ctrl.runActivityOnUI(); !strings.HasPrefix(act.Text, "正在等待模型响应 · ") || act.Warn {
		t.Fatalf("waiting phase = %+v", act)
	}

	push(6, session.EventMessage, session.MessageEvent{Kind: "text", Block: 0, Version: 1, Fragment: "hi"})
	pumpUntil(t, fp, "first delta applied", func() bool { return ctrl.cursor.Seq == 6 })
	if act := ctrl.runActivityOnUI(); !strings.HasPrefix(act.Text, "正在生成… · ") || act.Warn {
		t.Fatalf("receiving phase = %+v", act)
	}

	push(7, session.EventTool, session.ToolEvent{Card: session.Card{Key: "c1", Kind: "tool", Status: "running", Preview: "read"}})
	pumpUntil(t, fp, "tool started", func() bool { return ctrl.cursor.Seq == 7 })
	if act := ctrl.runActivityOnUI(); !strings.HasPrefix(act.Text, "正在执行工具 · ") {
		t.Fatalf("tool phase = %+v", act)
	}

	push(8, session.EventTool, session.ToolEvent{
		Card:   session.Card{Key: "c1", Kind: "tool", Status: "ok", Preview: "read"},
		Result: &message.Result{For: "c1", Status: message.ResultOK, Text: "ok"},
	})
	pumpUntil(t, fp, "tool finished", func() bool { return ctrl.cursor.Seq == 8 })

	ctrl.lastActivityAt = time.Now().Add(-25 * time.Second)
	if act := ctrl.runActivityOnUI(); !strings.HasPrefix(act.Text, "已 25s 无新数据") || act.Warn {
		t.Fatalf("silent phase = %+v", act)
	}
	ctrl.lastActivityAt = time.Now().Add(-35 * time.Second)
	if act := ctrl.runActivityOnUI(); !strings.HasPrefix(act.Text, "已 35s 无新数据") || !act.Warn {
		t.Fatalf("long-silence phase = %+v", act)
	}

	ctrl.syncRunClockOnUI(session.StateIdle)
	if !ctrl.runStartedAt.IsZero() || !ctrl.lastActivityAt.IsZero() || ctrl.clockRunning || ctrl.clockRun != "" {
		t.Fatalf("idle must clear activity state: started=%v last=%v running=%v run=%q",
			ctrl.runStartedAt, ctrl.lastActivityAt, ctrl.clockRunning, ctrl.clockRun)
	}
	if act := ctrl.runActivityOnUI(); act.Text != "正在生成…" || act.Warn {
		t.Fatalf("idle fallback = %+v", act)
	}
}

func TestRunClockLifecycle(t *testing.T) {
	fp, _, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	if ctrl.clockRunning {
		t.Fatal("idle baseline must not run the clock")
	}

	ctrl.syncRunClockOnUI(session.StateRunning)
	if !ctrl.clockRunning {
		t.Fatal("clock must start while a run is active")
	}
	deadline := time.Now().Add(4 * time.Second)
	for ctrl.RunClockSig.Peek() == 0 && time.Now().Before(deadline) {
		fp.drain()
		time.Sleep(20 * time.Millisecond)
	}
	if ctrl.RunClockSig.Peek() == 0 {
		t.Fatal("clock did not tick while a run is active")
	}

	ctrl.syncRunClockOnUI(session.StateIdle)
	if ctrl.clockRunning {
		t.Fatal("clock must stop on idle")
	}
	fp.drain()
	ticks := ctrl.RunClockSig.Peek()
	time.Sleep(1300 * time.Millisecond)
	fp.drain()
	if got := ctrl.RunClockSig.Peek(); got != ticks {
		t.Fatalf("retired clock kept ticking: %d -> %d", ticks, got)
	}
}

func TestAttachmentChipSaveFailRetryRemoveAndLateReceipt(t *testing.T) {
	fp, _, sess, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	dir := t.TempDir()
	path := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(path, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	sess.putAttachment = func(ctx context.Context, mt string, r io.Reader) (message.Blob, error) {
		b, _ := io.ReadAll(r)
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		if n == 1 {
			return message.Blob{}, errors.New("disk full")
		}
		if n == 2 {
			<-gate
		}
		return message.Blob{ID: "blob-ok", MediaType: mt, Size: int64(len(b))}, nil
	}

	ctrl.AttachImages([]string{path})
	items := ctrl.AttachmentsSig.Peek()
	if len(items) != 1 || items[0].Status != AttachmentSaving || items[0].Name != "photo.png" {
		t.Fatalf("saving chip not registered synchronously: %+v", items)
	}
	if len(ctrl.PendingFilesSig.Peek()) != 0 {
		t.Fatal("a saving attachment must not enter pending blob references")
	}
	key := items[0].Key
	pumpUntil(t, fp, "first attachment save failed", func() bool {
		it := ctrl.AttachmentsSig.Peek()
		return len(it) == 1 && it[0].Status == AttachmentFailed
	})
	if !ctrl.attachmentsBlockSubmitOnUI() {
		t.Fatal("failed attachment must block submit until retry or remove")
	}
	if len(ctrl.PendingFilesSig.Peek()) != 0 {
		t.Fatal("failed save attached a blob reference")
	}

	// Retry blocks in flight; removing the chip drops the late success.
	ctrl.RetryAttachment(key)
	pumpUntil(t, fp, "retry reached PutAttachment", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls == 2
	})
	ctrl.RemoveAttachment(key)
	if got := ctrl.AttachmentsSig.Peek(); len(got) != 0 {
		t.Fatalf("remove left chips: %+v", got)
	}
	fp.mu.Lock()
	before := fp.calls
	fp.mu.Unlock()
	close(gate)
	pumpUntil(t, fp, "late attachment receipt discarded", func() bool {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		return fp.calls > before
	})
	fp.drain()
	if got := ctrl.AttachmentsSig.Peek(); len(got) != 0 {
		t.Fatalf("late receipt resurrected removed chip: %+v", got)
	}
	if len(ctrl.PendingFilesSig.Peek()) != 0 {
		t.Fatal("late receipt attached a removed chip")
	}

	// A normal success becomes a sendable blob reference with the filename kept.
	ctrl.AttachImages([]string{path})
	pumpUntil(t, fp, "third attachment saved", func() bool {
		it := ctrl.AttachmentsSig.Peek()
		return len(it) == 1 && it[0].Status == AttachmentSaved
	})
	if len(ctrl.PendingFilesSig.Peek()) != 1 || ctrl.PendingFilesSig.Peek()[0].ID != "blob-ok" {
		t.Fatalf("saved attachment missing from pending files: %+v", ctrl.PendingFilesSig.Peek())
	}
	if ctrl.attachmentsBlockSubmitOnUI() {
		t.Fatal("saved attachment must not block submit")
	}
}

func TestRemoveSubmittedAttachmentsKeepsNewerPendingChips(t *testing.T) {
	_, _, _, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	submitted := message.Blob{ID: "b1", MediaType: "image/png", Size: 10}
	late := message.Blob{ID: "b2", MediaType: "image/png", Size: 20}
	ctrl.publishAttachmentsOnUI([]PendingAttachment{
		{Key: "att-1", Name: "a.png", Blob: submitted, Status: AttachmentSaved},
		{Key: "att-2", Name: "b.png", Status: AttachmentSaving},
	})
	if len(ctrl.PendingFilesSig.Peek()) != 1 {
		t.Fatalf("pending files = %+v", ctrl.PendingFilesSig.Peek())
	}
	if !ctrl.removeSubmittedAttachmentsOnUI([]message.Blob{submitted}) {
		t.Fatal("newer saving chip must remain a local edit")
	}
	items := ctrl.AttachmentsSig.Peek()
	if len(items) != 1 || items[0].Key != "att-2" || items[0].Status != AttachmentSaving {
		t.Fatalf("remaining chips = %+v", items)
	}
	if len(ctrl.PendingFilesSig.Peek()) != 0 {
		t.Fatalf("submitted blob stayed pending: %+v", ctrl.PendingFilesSig.Peek())
	}
	ctrl.publishAttachmentsOnUI([]PendingAttachment{
		{Key: "att-3", Name: "c.png", Blob: late, Status: AttachmentSaved},
	})
	if !ctrl.removeSubmittedAttachmentsOnUI(nil) {
		t.Fatal("unsubmitted attachment must survive")
	}
	if len(ctrl.PendingFilesSig.Peek()) != 1 || ctrl.PendingFilesSig.Peek()[0] != late {
		t.Fatalf("unsubmitted pending files = %+v", ctrl.PendingFilesSig.Peek())
	}
}

type trackingReadCloser struct {
	*bytes.Reader
	closed *bool
}

func (t *trackingReadCloser) Close() error {
	if t.closed != nil {
		*t.closed = true
	}
	return nil
}

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestClipboardTempSweepAndCloseCleanup(t *testing.T) {
	base := t.TempDir()
	now := time.Now()
	oldDir := filepath.Join(base, "gax-clip-old")
	freshDir := filepath.Join(base, "gax-clip-fresh")
	otherDir := filepath.Join(base, "unrelated")
	for _, d := range []string{oldDir, freshDir, otherDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := now.Add(-25 * time.Hour)
	if err := os.Chtimes(oldDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if got := sweepStaleClipboardTempDirs(base, now, 24*time.Hour); got != 1 {
		t.Fatalf("first sweep removed %d, want 1", got)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("old clipboard dir still exists: %v", err)
	}
	for _, d := range []string{freshDir, otherDir} {
		if _, err := os.Stat(d); err != nil {
			t.Fatalf("sweep removed protected dir %s: %v", d, err)
		}
	}
	if got := sweepStaleClipboardTempDirs(base, now, 24*time.Hour); got != 0 {
		t.Fatalf("second sweep removed %d, want idempotent 0", got)
	}

	// Controller and app close paths clean pending clipboard temp directories.
	closeDir := filepath.Join(base, "gax-clip-close")
	if err := os.MkdirAll(closeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	closePath := filepath.Join(closeDir, "剪贴板图片.png")
	if err := os.WriteFile(closePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, ctrl := newBaseController(t, "clip-close", 1)
	ctrl.AttachmentsSig.Set([]PendingAttachment{{Key: "att-1", Name: "剪贴板图片.png", Path: closePath, Status: AttachmentSaving}})
	ctrl.CloseOnUI()
	if _, err := os.Stat(closeDir); !os.IsNotExist(err) {
		t.Fatalf("controller close left clipboard temp dir: %v", err)
	}

	defDir := filepath.Join(base, "gax-clip-deferred")
	if err := os.MkdirAll(defDir, 0o700); err != nil {
		t.Fatal(err)
	}
	defPath := filepath.Join(defDir, "剪贴板图片.png")
	if err := os.WriteFile(defPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	app := &DesktopApp{deferredAttachPaths: []string{defPath}}
	app.cleanupClipboardTempsOnUI()
	if _, err := os.Stat(defDir); !os.IsNotExist(err) {
		t.Fatalf("app close left deferred clipboard temp dir: %v", err)
	}
}

func TestAttachmentPreviewLifecycleAndLateDecodeDiscard(t *testing.T) {
	fp, _, sess, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	png := testPNGBytes(t)
	blob := message.Blob{ID: "b1", MediaType: "image/png", Size: int64(len(png))}

	closed := false
	sess.openAttachment = func(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
		if b != blob {
			return nil, errors.New("forged blob")
		}
		return &trackingReadCloser{bytes.NewReader(png), &closed}, nil
	}
	ctrl.OpenAttachmentPreview(blob, "photo.png")
	if !ctrl.PreviewOpenSig.Peek() || !ctrl.PreviewLoadingSig.Peek() || ctrl.PreviewTitleSig.Peek() != "photo.png" {
		t.Fatalf("preview not opened loading: open=%v loading=%v title=%q", ctrl.PreviewOpenSig.Peek(), ctrl.PreviewLoadingSig.Peek(), ctrl.PreviewTitleSig.Peek())
	}
	pumpUntil(t, fp, "preview image decoded", func() bool {
		return !ctrl.PreviewLoadingSig.Peek() && ctrl.PreviewImgSig.Peek() != nil
	})
	if closed {
		t.Fatal("preview must hold its blob stream until dismissed")
	}
	ctrl.DismissAttachmentPreviewOnUI()
	if !closed {
		t.Fatal("dismiss must release the blob stream")
	}
	if ctrl.PreviewOpenSig.Peek() || ctrl.PreviewImgSig.Peek() != nil || ctrl.PreviewTitleSig.Peek() != "" {
		t.Fatal("dismiss did not clear preview state")
	}

	// A decode finishing after dismissal closes its stream and is never shown.
	gate := make(chan struct{})
	lateClosed := false
	sess.openAttachment = func(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
		<-gate
		return &trackingReadCloser{bytes.NewReader(png), &lateClosed}, nil
	}
	ctrl.OpenAttachmentPreview(blob, "late.png")
	ctrl.DismissAttachmentPreviewOnUI()
	close(gate)
	pumpUntil(t, fp, "late preview stream closed", func() bool { return lateClosed })
	if ctrl.PreviewImgSig.Peek() != nil || ctrl.PreviewOpenSig.Peek() {
		t.Fatal("late preview result resurrected a dismissed preview")
	}

	// Open failure surfaces a reason but keeps the modal open for dismissal.
	sess.openAttachment = func(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
		return nil, errors.New("forged reference")
	}
	ctrl.OpenAttachmentPreview(blob, "bad.png")
	pumpUntil(t, fp, "preview open error shown", func() bool {
		return !ctrl.PreviewLoadingSig.Peek() && strings.Contains(ctrl.PreviewErrSig.Peek(), "无法打开本地附件")
	})
	if !ctrl.PreviewOpenSig.Peek() {
		t.Fatal("error preview must stay open until dismissed")
	}
	ctrl.DismissAttachmentPreviewOnUI()

	// Non-image blobs never open an image preview.
	ctrl.OpenAttachmentPreview(message.Blob{ID: "t1", MediaType: "text/plain"}, "file.txt")
	if ctrl.PreviewOpenSig.Peek() {
		t.Fatal("non-image blob opened image preview")
	}

	// WebP decodes through golang.org/x/image/webp registration.
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRkAAAABXRUJQVlA4IDQAAADQAQCdASoCAAIAAgA0JZgCdAEO/gPIAAD+4p9hDzz1v8gubqShGz0MATI/8B/Ev7AisrAA")
	if err != nil {
		t.Fatal(err)
	}
	webp := message.Blob{ID: "w1", MediaType: "image/webp", Size: int64(len(webpBytes))}
	if !attachmentPreviewable(webp) || attachmentPreviewUnsupported(webp) {
		t.Fatal("webp preview classification wrong")
	}
	webpClosed := false
	sess.openAttachment = func(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
		return &trackingReadCloser{bytes.NewReader(webpBytes), &webpClosed}, nil
	}
	ctrl.OpenAttachmentPreview(webp, "photo.webp")
	pumpUntil(t, fp, "webp preview decoded", func() bool {
		return !ctrl.PreviewLoadingSig.Peek() && ctrl.PreviewImgSig.Peek() != nil
	})
	if ctrl.PreviewErrSig.Peek() != "" {
		t.Fatalf("webp preview error: %q", ctrl.PreviewErrSig.Peek())
	}
	ctrl.DismissAttachmentPreviewOnUI()
	if !webpClosed {
		t.Fatal("webp preview stream not released on dismiss")
	}
	// Other image/* types still fall back to the unsupported tooltip path.
	svg := message.Blob{ID: "s1", MediaType: "image/svg+xml"}
	if attachmentPreviewable(svg) || !attachmentPreviewUnsupported(svg) {
		t.Fatal("svg should stay unsupported for in-app preview")
	}
}

func TestAttachImagesThenSubmitWaitsForSaveAndStopsOnFailure(t *testing.T) {
	fp, _, sess, ctrl := newBaseController(t, "i1", 5)
	defer ctrl.CloseOnUI()
	path := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(path, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	sess.putAttachment = func(ctx context.Context, mt string, r io.Reader) (message.Blob, error) {
		<-gate
		return message.Blob{ID: "blob-auto", MediaType: mt, Size: 3}, nil
	}
	ctrl.OnDraftEdited("带图发送")
	ctrl.AttachImagesThenSubmit([]string{path})
	if got := sess.ctrl.submitCount(); got != 0 {
		t.Fatalf("submitted before attachment saved: %d", got)
	}
	close(gate)
	pumpUntil(t, fp, "auto submit after attachment saved", func() bool {
		return sess.ctrl.submitCount() == 1 && ctrl.DraftSig.Peek() == "" && !ctrl.SubmitInFlightSig.Peek()
	})
	sess.ctrl.mu.Lock()
	in := sess.ctrl.submits[0]
	sess.ctrl.mu.Unlock()
	if in.Text != "带图发送" || len(in.Files) != 1 || in.Files[0].ID != "blob-auto" {
		t.Fatalf("auto-submitted input = %+v", in)
	}
	// A later attachment must not retrigger the already consumed submit.
	ctrl.AttachImages([]string{path})
	pumpUntil(t, fp, "plain attach does not resubmit", func() bool {
		return len(ctrl.AttachmentsSig.Peek()) == 1 && ctrl.AttachmentsSig.Peek()[0].Status == AttachmentSaved
	})
	if got := sess.ctrl.submitCount(); got != 1 {
		t.Fatalf("plain attachment triggered submit: %d", got)
	}

	// Save failure cancels auto-submit until the user resolves the chip.
	fp2, _, sess2, ctrl2 := newBaseController(t, "i2", 5)
	defer ctrl2.CloseOnUI()
	sess2.putAttachment = func(ctx context.Context, mt string, r io.Reader) (message.Blob, error) {
		return message.Blob{}, errors.New("disk full")
	}
	ctrl2.OnDraftEdited("失败发送")
	ctrl2.AttachImagesThenSubmit([]string{path})
	pumpUntil(t, fp2, "auto submit attachment failed", func() bool {
		it := ctrl2.AttachmentsSig.Peek()
		return len(it) == 1 && it[0].Status == AttachmentFailed
	})
	if got := sess2.ctrl.submitCount(); got != 0 {
		t.Fatalf("failed attachment auto-submitted: %d", got)
	}
	if ctrl2.DraftSig.Peek() != "失败发送" {
		t.Fatalf("draft lost on failed auto-submit: %q", ctrl2.DraftSig.Peek())
	}
	key := ctrl2.AttachmentsSig.Peek()[0].Key
	ctrl2.RemoveAttachment(key)
	fp2.drain()
	if got := sess2.ctrl.submitCount(); got != 0 {
		t.Fatalf("removing failed chip auto-submitted: %d", got)
	}
}
