package sdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func newDataRuntime(t *testing.T, dataDir string) sdk.Runtime {
	t.Helper()
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

func promptCompleted(t *testing.T, s session.Session, id, text string) {
	t.Helper()
	r, err := s.Control().Submit(t.Context(), session.Input{ID: message.PromptID(id), Route: session.Prompt, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Control().WaitRun(t.Context(), r.Run)
	if err != nil || res.Outcome != session.RunCompleted {
		t.Fatalf("run result %+v err %v", res, err)
	}
}

func openPages(t *testing.T, s session.Session) []session.HistoryItem {
	t.Helper()
	_, p, err := s.Observer().SnapshotPage(t.Context(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	out := append([]session.HistoryItem(nil), p.Entries...)
	for p.Next != "" {
		p, err = s.Observer().HistoryPage(t.Context(), p.Next, 1000)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Entries...)
	}
	return out
}

func sMustSnap(t *testing.T, s session.Session) session.Snapshot {
	t.Helper()
	snap, err := s.Observer().Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func firstRoleEntry(items []session.HistoryItem, role string, occurrence int) session.HistoryItem {
	n := 0
	for _, it := range items {
		if it.Message != nil && it.Message.Role == role {
			if n == occurrence {
				return it
			}
			n++
		}
	}
	return session.HistoryItem{}
}

func TestFileCreateCloseResumeAndReadOnlyK24K31S11(t *testing.T) {
	dataDir := t.TempDir()
	cwd := t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd, Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "p1", "durable first")
	promptCompleted(t, s, "p2", "durable second")
	blob, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("draft attachment"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "keep my draft", Files: []message.Blob{blob}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Config().SetWorkspaceEnabled(t.Context(), sMustSnap(t, s).WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	snapBefore, err := s.Observer().Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, pBefore, err := s.Observer().SnapshotPage(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	oldTokenBeforeClose := pBefore.Next
	itemsBefore := openPages(t, s)
	id := s.ID()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Empty CWD on writable Resume uses the stored binding and stays writable.
	resumed, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id})
	if err != nil {
		t.Fatal(err)
	}
	snapAfter, _ := resumed.Observer().Snapshot(t.Context())
	if snapAfter.ReadOnly || snapAfter.CWD != snapBefore.CWD {
		t.Fatalf("empty-CWD resume must use stored workspace: %+v", snapAfter)
	}
	if snapAfter.Leaf != snapBefore.Leaf || snapAfter.Revision != snapBefore.Revision || snapAfter.View.Generation != snapBefore.View.Generation {
		t.Fatalf("resume changed view: before %+v after %+v", snapBefore.View, snapAfter.View)
	}
	if snapAfter.Draft.Text != "keep my draft" || snapAfter.Synced != snapBefore.Synced {
		t.Fatalf("draft/synced not preserved: %+v", snapAfter)
	}
	if snapAfter.WorkspaceEnabled || !snapAfter.WorkspaceSavedEnabled {
		t.Fatalf("reopen must not re-authorize workspace: %+v", snapAfter)
	}
	if oldTokenBeforeClose != "" {
		if _, err := resumed.Observer().HistoryPage(t.Context(), oldTokenBeforeClose, 2); !errors.Is(err, session.ErrStale) {
			t.Fatalf("pre-close token on new instance err = %v", err)
		}
	}
	itemsAfter := openPages(t, resumed)
	if len(itemsAfter) != len(itemsBefore) {
		t.Fatalf("entries %d != %d", len(itemsAfter), len(itemsBefore))
	}
	for i := range itemsAfter {
		if itemsAfter[i].InputID != itemsBefore[i].InputID || !itemsAfter[i].At.Equal(itemsBefore[i].At) {
			t.Fatalf("entry %d lost InputID/At across reopen", i)
		}
	}
	att, err := resumed.OpenAttachment(t.Context(), blob)
	if err != nil {
		t.Fatal(err)
	}
	content, _ := io.ReadAll(att)
	_ = att.Close()
	if string(content) != "draft attachment" {
		t.Fatalf("blob content %q", content)
	}

	// A second writable handle is rejected; a ReadOnly handle may coexist.
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd}); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("second writable err = %v", err)
	}
	ro, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	roSnap, _ := ro.Observer().Snapshot(t.Context())
	if !roSnap.ReadOnly || roSnap.Synced != 0 || roSnap.WorkspaceEnabled {
		t.Fatalf("readonly snapshot %+v", roSnap)
	}
	if _, err := ro.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "no"}); !errors.Is(err, session.ErrReadOnly) {
		t.Fatalf("readonly SaveDraft err %v", err)
	}
	if _, err := ro.Control().Submit(t.Context(), session.Input{ID: "ro1", Route: session.Prompt, Text: "no"}); !errors.Is(err, session.ErrReadOnly) {
		t.Fatalf("readonly Submit err %v", err)
	}
	if err := ro.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := resumed.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Move original directory: ReadOnly still works, writable must fail with
	// WorkspaceChanged until explicit Rebind.
	newCWD := t.TempDir()
	movedOld := cwd + "-moved"
	if err := os.Rename(cwd, movedOld); err != nil {
		t.Fatal(err)
	}
	roMoved, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = roMoved.Close(t.Context())
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: newCWD}); !errors.Is(err, session.ErrWorkspaceChanged) {
		t.Fatalf("moved cwd resume err %v", err)
	}
	if err := r.Rebind(t.Context(), id, cwd, newCWD); err != nil {
		t.Fatal(err)
	}
	rebound, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: newCWD})
	if err != nil {
		t.Fatal(err)
	}
	snapRebound, _ := rebound.Observer().Snapshot(t.Context())
	if snapRebound.CWD != newCWD || snapRebound.WorkspaceEnabled || snapRebound.Leaf != snapBefore.Leaf {
		t.Fatalf("rebound snapshot %+v", snapRebound)
	}
	_ = rebound.Close(t.Context())
}

func TestFileNavigateBranchForkAndTokensK28S7(t *testing.T) {
	dataDir := t.TempDir()
	cwd := t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "u1", "first question")
	promptCompleted(t, s, "u2", "second question")
	items := openPages(t, s)
	u2 := firstRoleEntry(items, "user", 1)
	a1 := items[len(items)-3] // user1, asst1, user2, asst2 layout assumption avoided below
	for i, it := range items {
		if it.ID == u2.ID && i > 0 {
			a1 = items[i-1]
			break
		}
	}
	if !u2.Advance || a1.Message == nil {
		t.Fatalf("unexpected layout: %+v", items)
	}
	snap1, p1, err := s.Observer().SnapshotPage(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	oldToken := p1.Next
	if oldToken == "" {
		t.Fatal("expected pagination token")
	}

	// Pure cut to u2 resolves to its parent (a1) and keeps draft.
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "original draft"}); err != nil {
		t.Fatal(err)
	}
	cand, err := s.Tree().Navigate(t.Context(), session.Cut{View: snap1.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: 1, Action: "preserve"})
	if err != nil {
		t.Fatal(err)
	}
	if cand.Text != "second question" {
		t.Fatalf("candidate %+v", cand)
	}
	snapNav, _ := s.Observer().Snapshot(t.Context())
	if snapNav.Leaf != a1.ID || snapNav.View.PathEpoch != snap1.View.PathEpoch+1 || snapNav.Revision != snap1.Revision || snapNav.Draft.Text != "original draft" {
		t.Fatalf("after navigate %+v", snapNav)
	}
	if _, err := s.Observer().HistoryPage(t.Context(), oldToken, 1); !errors.Is(err, session.ErrStale) {
		t.Fatalf("pre-navigate token err %v", err)
	}
	_, pNav, _ := s.Observer().SnapshotPage(t.Context(), 1)
	postNavToken := pNav.Next
	u2Entry, err := s.Observer().HistoryEntry(t.Context(), snapNav.View, u2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u2Entry.OnPath {
		t.Fatal("u2 must not be on selected path after navigate")
	}

	// Branch at u2 returns candidate draft and copies prefix before u2.
	branchSess, branchDraft, err := s.Tree().Branch(t.Context(), session.Cut{View: snapNav.View, Entry: u2.ID})
	if err != nil {
		t.Fatal(err)
	}
	branchSnap, _ := branchSess.Observer().Snapshot(t.Context())
	if branchSess.ID() == s.ID() || branchDraft.Text != "second question" || branchSnap.Draft.Text != "second question" || branchSnap.WorkspaceEnabled {
		t.Fatalf("branch summary %+v draft %+v", branchSnap, branchDraft)
	}
	branchItems := openPages(t, branchSess)
	for _, it := range branchItems {
		if it.ID == u2.ID {
			t.Fatal("branch copied target user message itself")
		}
	}
	branchID := branchSess.ID()
	_ = branchSess.Close(t.Context())
	branchReopen, err := r.Open(t.Context(), sdk.OpenOptions{Resume: branchID, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	if got := openPages(t, branchReopen); len(got) != len(branchItems) {
		t.Fatalf("branch disk reopen entries %d != %d", len(got), len(branchItems))
	}
	_ = branchReopen.Close(t.Context())

	// Full-tree Fork copies sibling branch too and keeps selected Leaf.
	forkFull, err := s.Tree().Fork(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	fsnap, _ := forkFull.Observer().Snapshot(t.Context())
	if fsnap.Leaf != snapNav.Leaf || len(openPages(t, forkFull)) != len(openPages(t, s)) {
		t.Fatalf("full fork leaf/count mismatch %+v", fsnap)
	}
	_ = forkFull.Close(t.Context())

	// Append preserves post-navigate page token.
	promptCompleted(t, s, "u3", "after navigate")
	if _, err := s.Observer().HistoryPage(t.Context(), postNavToken, 1); err != nil {
		t.Fatalf("append invalidated token: %v", err)
	}
	// Non-user Branch and stale Cut must fail cleanly.
	if _, _, err := s.Tree().Branch(t.Context(), session.Cut{View: snap1.View, Entry: a1.ID}); err == nil {
		t.Fatal("expected stale cut error")
	}
	freshSnap, _ := s.Observer().Snapshot(t.Context())
	if _, _, err := s.Tree().Branch(t.Context(), session.Cut{View: freshSnap.View, Entry: a1.ID}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("branch on assistant err %v", err)
	}
	_ = s.Close(t.Context())
}

func TestFileNavigatePendingRejectsDraftAndNewRunsS7(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	bm := &blockingMeta{MetaStore: backend, entered: make(chan struct{}), release: make(chan struct{})}
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, Store: backend, Meta: bm, Blobs: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "n1", "one")
	promptCompleted(t, s, "n2", "two")
	items := openPages(t, s)
	u2 := firstRoleEntry(items, "user", 1)
	snap, _ := s.Observer().Snapshot(t.Context())
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "draft conflict"}); err != nil {
		t.Fatal(err)
	}
	bm.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := s.Tree().Navigate(context.Background(), session.Cut{View: snap.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: 1, Action: "replace"})
		done <- err
	}()
	select {
	case <-bm.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("navigate SaveMeta barrier not reached")
	}
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "busy", Revision: 1}); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("SaveDraft during pendingNav err %v", err)
	}
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "during-nav", Route: session.Prompt, Text: "busy"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Disposition != session.Rejected || !strings.Contains(rec.Reason, "nav_in_progress") {
		t.Fatalf("Submit during pendingNav receipt %+v", rec)
	}
	close(bm.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	bm.armed.Store(false)
	_ = s.Close(t.Context())
}

func TestFileNavigateDraftChoicesK53S7(t *testing.T) {
	r := newDataRuntime(t, t.TempDir())
	cwd := t.TempDir()
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context())
	promptCompleted(t, s, "d-u1", "first")
	promptCompleted(t, s, "d-u2", "second candidate")
	u2 := firstRoleEntry(openPages(t, s), "user", 1)

	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "my in-progress draft"}); err != nil {
		t.Fatal(err)
	}
	// Empty Action on a non-empty draft is not consent.
	snap, _ := s.Observer().Snapshot(t.Context())
	if _, err := s.Tree().Navigate(t.Context(), session.Cut{View: snap.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: 1, Action: ""}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("empty action err = %v", err)
	}
	// Stale ExpectedRevision conflicts.
	if _, err := s.Tree().Navigate(t.Context(), session.Cut{View: snap.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: 9, Action: "stage"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("stale draft revision err = %v", err)
	}
	cand, err := s.Tree().Navigate(t.Context(), session.Cut{View: snap.View, Entry: u2.ID}, session.DraftDecision{ExpectedRevision: 1, Action: "stage"})
	if err != nil {
		t.Fatal(err)
	}
	after, _ := s.Observer().Snapshot(t.Context())
	if cand.Text != "second candidate" || after.Draft.Text != "second candidate" || len(after.Staged) != 1 || after.Staged[0].Text != "my in-progress draft" || after.Leaf != u2.ParentID {
		t.Fatalf("stage decision result wrong: draft=%+v staged=%+v cand=%+v", after.Draft, after.Staged, cand)
	}
	// Stage persisted atomically across reopen.
	id := s.ID()
	_ = s.Close(t.Context())
	re, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close(t.Context())
	rs, _ := re.Observer().Snapshot(t.Context())
	if rs.Draft.Text != "second candidate" || len(rs.Staged) != 1 || rs.Staged[0].Text != "my in-progress draft" {
		t.Fatalf("staged draft decision not persisted: %+v", rs)
	}
}

func TestFileCrashTailRepairAndPendingReconcileK22K32S4(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "orig-input", "persisted user text")
	items := openPages(t, s)
	userEntry := firstRoleEntry(items, "user", 0)
	lastLeaf := items[len(items)-1].ID
	var maxBatch uint64
	for _, it := range items {
		if it.Batch > maxBatch {
			maxBatch = it.Batch
		}
	}
	id := s.ID()
	beforeCrashSnap, _ := s.Observer().Snapshot(t.Context())
	_ = s.Close(t.Context())

	dir := filepath.Join(dataDir, "sessions", string(id))
	hpath := filepath.Join(dir, "history.jsonl")
	callEntry := history.Entry{
		ID: "crash-call-entry", ParentID: lastLeaf, Advance: true, Type: "message", Batch: maxBatch + 1,
		At: time.Now().UTC(), Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Call{ID: "crash-call", Name: "read", Arguments: `{}`}}},
	}
	line, err := history.EncodeEntry(callEntry)
	if err != nil {
		t.Fatal(err)
	}
	line = append(line, '\n')
	partial := []byte(`{"id":"half-written"`)
	f, err := os.OpenFile(hpath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(append(append([]byte(nil), line...), partial...))
	if err == nil {
		err = f.Sync()
	}
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	originalOnDisk, _ := os.ReadFile(hpath)

	// Inject two Pending handoffs: one already persisted, one unmatched.
	spath := filepath.Join(dir, "state.json")
	rawMap := map[string]json.RawMessage{}
	sb, _ := os.ReadFile(spath)
	if err := json.Unmarshal(sb, &rawMap); err != nil {
		t.Fatal(err)
	}
	pending := []message.PendingRecord{
		{InputID: userEntry.InputID, Prompt: "orig-input", Order: 2, Text: "persisted user text"},
		{InputID: "unmatched-input", Prompt: "unmatched-prompt", Order: 1, Text: "stage me once"},
	}
	pb, _ := json.Marshal(pending)
	rawMap["pending"] = pb
	nb, _ := json.Marshal(rawMap)
	if err := os.WriteFile(spath, nb, 0o600); err != nil {
		t.Fatal(err)
	}

	reopened, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	repaired := openPages(t, reopened)
	var syntheticCount int
	var unknownID message.EntryID
	for _, it := range repaired {
		if it.Synthetic {
			syntheticCount++
			unknownID = it.ID
			if it.Message == nil {
				t.Fatalf("synthetic entry without message: %+v", it)
			}
			for _, p := range it.Message.Parts {
				res, ok := p.(message.Result)
				if !ok || res.Status != message.ResultUnknown || res.For != "crash-call" {
					t.Fatalf("bad synthetic result %+v", p)
				}
			}
		}
	}
	if syntheticCount != 1 {
		t.Fatalf("synthetic results = %d, want 1", syntheticCount)
	}
	snap, _ := reopened.Observer().Snapshot(t.Context())
	if snap.View.Generation == "" || snap.View.Generation == beforeCrashSnap.View.Generation || snap.Leaf != unknownID || len(snap.Pending) != 0 || len(snap.Staged) != 1 || snap.Staged[0].Text != "stage me once" {
		t.Fatalf("repaired snapshot %+v", snap)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "history.corrupt-*.jsonl"))
	if len(backups) != 1 {
		t.Fatalf("corrupt backups %v", backups)
	}
	backed, _ := os.ReadFile(backups[0])
	if !bytes.Equal(backed, originalOnDisk) {
		t.Fatal("corrupt backup does not contain full original bytes")
	}
	if err := reopened.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	again, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close(t.Context())
	againSnap, _ := again.Observer().Snapshot(t.Context())
	if len(againSnap.Staged) != 1 || len(openPages(t, again)) != len(repaired) {
		t.Fatalf("second reopen duplicated repair/staged: %+v", againSnap)
	}
	// Verification attaches to the synthetic unknown result without moving leaf.
	vid, err := again.History().RecordVerification(t.Context(), session.Verification{ID: "v1", Target: unknownID, Conclusion: "not_applied", Text: "checked no side effect"})
	if err != nil || vid == "" {
		t.Fatalf("verification %v %v", vid, err)
	}
	afterV, _ := again.Observer().Snapshot(t.Context())
	if afterV.Leaf != againSnap.Leaf || afterV.Revision != againSnap.Revision+1 {
		t.Fatalf("verification changed leaf: %+v", afterV)
	}
	againID, err := again.History().RecordVerification(t.Context(), session.Verification{ID: "v1", Target: unknownID, Conclusion: "not_applied", Text: "checked no side effect"})
	if err != nil || againID != vid {
		t.Fatalf("idempotent verification %v %v", againID, err)
	}
	if _, err := again.History().RecordVerification(t.Context(), session.Verification{ID: "v1", Target: unknownID, Conclusion: "applied", Text: "different"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("conflicting verification err %v", err)
	}
}

type blockingMeta struct {
	journal.MetaStore
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingMeta) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	if b.armed.Load() {
		b.once.Do(func() { close(b.entered) })
		select {
		case <-b.release:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	return b.MetaStore.SaveMeta(ctx, expected, m)
}
