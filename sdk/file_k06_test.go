package sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func runtimeOnBackend(t *testing.T, backend *store.Backend, mt journal.MetaStore) sdk.Runtime {
	t.Helper()
	if mt == nil {
		mt = backend
	}
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: t.TempDir(), Store: backend, Meta: mt, Blobs: backend})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

func TestFileEmptyRootNavigateK11(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r := runtimeOnBackend(t, backend, nil)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "k11-u1", "first root question")
	promptCompleted(t, s, "k11-u2", "second branch question")
	before, _ := s.Observer().Snapshot(t.Context())
	mBefore, err := backend.LoadMeta(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	u1 := firstRoleEntry(openPages(t, s), "user", 0)
	u2Old := firstRoleEntry(openPages(t, s), "user", 1)
	cand, err := s.Tree().Navigate(t.Context(), session.Cut{View: before.View, Entry: u1.ID}, session.DraftDecision{ExpectedRevision: 0, Action: "replace"})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := s.Observer().Snapshot(t.Context())
	if after.Leaf != "" || cand.Text != "first root question" || after.Draft.Text != "first root question" || after.Revision != before.Revision || after.View.PathEpoch != before.View.PathEpoch+1 || after.Synced != before.Synced {
		t.Fatalf("empty root navigate snapshot %+v cand %+v", after, cand)
	}
	id := s.ID()
	_ = s.Close(t.Context())
	for i := 0; i < 2; i++ {
		re, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
		if err != nil {
			t.Fatalf("empty root reopen %d: %v", i, err)
		}
		rs, _ := re.Observer().Snapshot(t.Context())
		mr, _ := backend.LoadMeta(t.Context(), id)
		if rs.Leaf != "" || rs.Draft.Text != "first root question" || mr.Leaf != "" || mr.Position.Offset != mBefore.Position.Offset {
			t.Fatalf("empty root rebound on reopen %d: leaf=%q draft=%q pos=%d want %d", i, rs.Leaf, rs.Draft.Text, mr.Position.Offset, mBefore.Position.Offset)
		}
		_ = re.Close(t.Context())
	}

	// Append U3 from the empty root; old branch never revives on reopen.
	rootSess, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, rootSess, "k11-u3", "new from root")
	u3Snap, _ := rootSess.Observer().Snapshot(t.Context())
	for _, it := range openPages(t, rootSess) {
		if (it.ID == u1.ID || it.ID == u2Old.ID) && it.OnPath {
			t.Fatalf("old branch node %s revived on new root path", it.ID)
		}
	}
	_ = rootSess.Close(t.Context())
	reopened, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(t.Context())
	rSnap, _ := reopened.Observer().Snapshot(t.Context())
	if rSnap.Leaf != u3Snap.Leaf {
		t.Fatalf("reopen leaf %s != U3 branch leaf %s", rSnap.Leaf, u3Snap.Leaf)
	}
}

func writeK12History(t *testing.T, dataDir string, id message.SessionID, oldGen, newGen string) ([]history.Entry, message.EntryID) {
	t.Helper()
	entries := []history.Entry{
		{ID: "e-u1", Advance: true, Type: "message", At: time.Now().UTC(), Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("K12 start")}}},
		{ID: "e-call", ParentID: "e-u1", Advance: true, Type: "message", Batch: 1, At: time.Now().UTC(), Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Call{ID: "call-A", Name: "toolA", Arguments: `{}`}, message.Call{ID: "call-B", Name: "toolB", Arguments: `{}`}}}},
		{ID: "e-res-b", ParentID: "e-call", Advance: true, Type: "message", Batch: 1, Ordinal: 1, At: time.Now().UTC(), Message: &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: "call-B", Status: message.ResultOK, Text: "B done"}}}},
		{ID: "e-note", ParentID: "e-res-b", Advance: false, Type: "note", Summary: "visible batch notice", At: time.Now().UTC()},
		{ID: "e-res-a", ParentID: "e-res-b", Advance: true, Type: "message", Batch: 1, Ordinal: 0, At: time.Now().UTC(), Message: &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: "call-A", Status: message.ResultOK, Text: "A done"}}}},
		{ID: "e-meta", ParentID: "e-res-a", Advance: false, Type: "meta_change", Summary: "mode changed", At: time.Now().UTC()},
	}
	_ = oldGen
	data, err := history.EncodeFull(history.Header{Session: id, Generation: newGen, CreatedAt: time.Now().UTC()}, entries)
	if err != nil {
		t.Fatal(err)
	}
	sdir := filepath.Join(dataDir, "sessions", string(id))
	if err := os.WriteFile(filepath.Join(sdir, "history.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	spath := filepath.Join(sdir, "state.json")
	raw := map[string]json.RawMessage{}
	sb, _ := os.ReadFile(spath)
	_ = json.Unmarshal(sb, &raw)
	posRaw, _ := json.Marshal(struct {
		Generation string `json:"generation"`
		Offset     int64  `json:"offset"`
	}{newGen, int64(len(data))})
	leafRaw, _ := json.Marshal("e-res-a")
	cntRaw, _ := json.Marshal(len(entries))
	raw["position"], raw["leafID"], raw["entryCount"] = posRaw, leafRaw, cntRaw
	out, _ := json.Marshal(raw)
	if err := os.WriteFile(spath, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return entries, "e-res-a"
}

func TestFileK12PathClosureAndProjectionOrder(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r := runtimeOnBackend(t, backend, nil)
	s0, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	id := s0.ID()
	oldGen := ""
	_ = s0.Close(t.Context())
	entries, lastID := writeK12History(t, dataDir, id, oldGen, "gen-k12-closed")

	s, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context())
	items := openPages(t, s)
	byID := map[message.EntryID]session.HistoryItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if !byID["e-u1"].CanNavigate || !byID["e-res-a"].CanNavigate || !byID["e-u1"].CanBranch {
		t.Fatalf("expected u1 and final result selectable: %+v %+v", byID["e-u1"], byID["e-res-a"])
	}
	for _, bad := range []message.EntryID{"e-call", "e-res-b", "e-note", "e-meta"} {
		it := byID[bad]
		if it.CanNavigate || it.CanBranch || it.CanFork {
			t.Fatalf("invalid cut %s marked capable: %+v", bad, it)
		}
	}
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "unchanged draft"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []message.EntryID{"e-call", "e-res-b", "e-note", "e-meta"} {
		snap, _ := s.Observer().Snapshot(t.Context())
		if _, err := s.Tree().Navigate(t.Context(), session.Cut{View: snap.View, Entry: bad}, session.DraftDecision{ExpectedRevision: 1, Action: "preserve"}); !errors.Is(err, session.ErrConflict) {
			t.Fatalf("Navigate(%s) err = %v", bad, err)
		}
		after, _ := s.Observer().Snapshot(t.Context())
		if after.Leaf != lastID || after.Draft.Text != "unchanged draft" || after.Revision != snap.Revision || after.View.PathEpoch != snap.View.PathEpoch {
			t.Fatalf("rejected cut %s mutated view/draft: %+v", bad, after)
		}
	}
	fresh, _ := s.Observer().Snapshot(t.Context())
	if _, _, err := s.Tree().Branch(t.Context(), session.Cut{View: fresh.View, Entry: "e-res-a"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("Branch on tool result err %v", err)
	}
	if _, err := s.Tree().Fork(t.Context(), &session.Cut{View: fresh.View, Entry: "e-res-b"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("Fork on partial result err %v", err)
	}

	// Projection orders results A then B despite physical B→note→A.
	msgs, err := history.ProjectMessages(entries, lastID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 {
		t.Fatalf("projected message count = %d, want 4", len(msgs))
	}
	firstRes, ok1 := msgs[2].Parts[0].(message.Result)
	secondRes, ok2 := msgs[3].Parts[0].(message.Result)
	if !ok1 || !ok2 || firstRes.For != "call-A" || secondRes.For != "call-B" {
		t.Fatalf("projection result order wrong: %+v", msgs)
	}
	// Model run from current leaf is accepted and completes.
	promptCompleted(t, s, "k12-run", "continue after paired batch")
	snapBeforeNav, _ := s.Observer().Snapshot(t.Context())
	u1ID := message.EntryID("e-u1")
	if _, err := s.Tree().Navigate(t.Context(), session.Cut{View: snapBeforeNav.View, Entry: u1ID}, session.DraftDecision{ExpectedRevision: snapBeforeNav.Draft.Revision, Action: "preserve"}); err != nil {
		t.Fatalf("navigate to u1 root: %v", err)
	}
	snapRoot, _ := s.Observer().Snapshot(t.Context())
	if _, err := s.Tree().Navigate(t.Context(), session.Cut{View: snapRoot.View, Entry: "e-res-a"}, session.DraftDecision{ExpectedRevision: snapRoot.Draft.Revision, Action: "preserve"}); err != nil {
		t.Fatalf("final result should be selectable from root: %v", err)
	}
}

func waitNavigateView(t *testing.T, sub session.Subscription) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		ev, err := sub.Next(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if ve, ok := ev.Payload.(session.ViewEvent); ok && ve.Reason == "navigate" {
			return
		}
	}
}

func TestFileBadTailOnlyRepairIsByteStableOnSecondOpenK22(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r := runtimeOnBackend(t, backend, nil)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "tail-only", "complete conversation")
	snapBefore, _ := s.Observer().Snapshot(t.Context())
	id := s.ID()
	_ = s.Close(t.Context())
	hpath := filepath.Join(dataDir, "sessions", string(id), "history.jsonl")
	f, err := os.OpenFile(hpath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	partial := []byte(`{"id":"partial-only"`)
	if _, err := f.Write(partial); err != nil {
		t.Fatal(err)
	}
	_ = f.Sync()
	_ = f.Close()

	re1, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	snap1, _ := re1.Observer().Snapshot(t.Context())
	if snap1.Leaf != snapBefore.Leaf || snap1.View.Generation == snapBefore.View.Generation || snap1.Synced != snapBefore.Synced {
		t.Fatalf("bad-tail-only repair changed leaf or did not advance generation: %+v", snap1)
	}
	_ = re1.Close(t.Context())
	bytes1, _ := os.ReadFile(hpath)

	re2, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer re2.Close(t.Context())
	snap2, _ := re2.Observer().Snapshot(t.Context())
	bytes2, _ := os.ReadFile(hpath)
	if snap2.View.Generation != snap1.View.Generation || string(bytes1) != string(bytes2) || snap2.Synced != snap1.Synced {
		t.Fatalf("second reopen rewrote repaired log: gen1=%s gen2=%s", snap1.View.Generation, snap2.View.Generation)
	}
}

func TestFileK06NavigateTimeoutFailureAndCloseRace(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	bm := &blockingMeta{MetaStore: backend, entered: make(chan struct{}), release: make(chan struct{})}
	r := runtimeOnBackend(t, backend, bm)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "k06-a", "turn one")
	promptCompleted(t, s, "k06-b", "turn two")
	snap, _ := s.Observer().Snapshot(t.Context())
	items := openPages(t, s)
	u2 := firstRoleEntry(items, "user", 1)
	sub, err := s.Observer().Subscribe(t.Context(), snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// 1) Caller ctx times out while SaveMeta is blocked; query stays live, and
	// after releasing the barrier C still commits memory and disk together.
	bm.armed.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	navDone := make(chan error, 1)
	go func() {
		_, err := s.Tree().Navigate(ctx, session.Cut{View: snap.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: 0, Action: "preserve"})
		navDone <- err
	}()
	<-bm.entered
	cancel()
	if err := <-navDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Navigate returned %v", err)
	}
	qctx, qcancel := context.WithTimeout(t.Context(), 2*time.Second)
	if _, err := s.Observer().HistoryPage(qctx, "", 10); err != nil {
		t.Fatalf("C mailbox blocked during pendingNav: %v", err)
	}
	qcancel()
	close(bm.release)
	waitNavigateView(t, sub)
	snapTimed, _ := s.Observer().Snapshot(t.Context())
	bm.armed.Store(false)
	_ = s.Close(t.Context())
	re1, err := r.Open(t.Context(), sdk.OpenOptions{Resume: s.ID(), CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	reSnap, _ := re1.Observer().Snapshot(t.Context())
	if reSnap.Leaf != snapTimed.Leaf || snapTimed.Leaf == snap.Leaf {
		t.Fatalf("canceled caller diverged memory/disk leaf: %s %s %s", reSnap.Leaf, snapTimed.Leaf, snap.Leaf)
	}
	_ = re1.Close(t.Context())

	// 2) SaveMeta failure leaves in-memory Leaf and PathEpoch unchanged, and
	// does not poison subsequent runs (non-critical Navigate write).
	fm := &failOnceMeta{MetaStore: backend}
	r2 := runtimeOnBackend(t, backend, fm)
	s2, err := r2.Open(t.Context(), sdk.OpenOptions{Resume: s.ID(), CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	snapBeforeFail, _ := s2.Observer().Snapshot(t.Context())
	fm.fail.Store(true)
	if _, err := s2.Tree().Navigate(t.Context(), session.Cut{View: snapBeforeFail.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: reSnap.Draft.Revision, Action: "preserve"}); err == nil {
		t.Fatal("expected Navigate SaveMeta failure")
	}
	afterFail, _ := s2.Observer().Snapshot(t.Context())
	if afterFail.Leaf != snapBeforeFail.Leaf || afterFail.View.PathEpoch != snapBeforeFail.View.PathEpoch {
		t.Fatalf("failed SaveMeta changed leaf: %+v", afterFail)
	}
	promptCompleted(t, s2, "k06-after-fail", "still runs after failed navigate")
	id2 := s2.ID()
	_ = s2.Close(t.Context())
	s3, err := r2.Open(t.Context(), sdk.OpenOptions{Resume: id2, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	_ = s3.Close(t.Context())
}
