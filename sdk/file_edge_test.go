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

func customRuntime(t *testing.T, dataDir string, st journal.Store, mt journal.MetaStore, bl journal.BlobStore) sdk.Runtime {
	t.Helper()
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, Store: st, Meta: mt, Blobs: bl})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r
}

func TestFileBlobStreamBlocksDeleteAndCollectK40K41(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r := customRuntime(t, dataDir, backend, backend, backend)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("pinned by reader"))
	if err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	_ = s.Close(t.Context())
	if err := r.Archive(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	stream, err := backend.OpenBlob(t.Context(), id, b)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.CollectBlobs(t.Context(), id); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("CollectBlobs with open blob stream err = %v", err)
	}
	if err := r.Delete(t.Context(), id); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Delete with open blob stream err = %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.CollectBlobs(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	// Blob was unreferenced in Meta/history and swept only after stream closed.
	if _, err := backend.OpenBlob(t.Context(), id, b); err == nil {
		t.Fatal("orphan blob survived CollectBlobs after stream close")
	}
	if err := r.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

type failOpenBlobStore struct {
	journal.BlobStore
	fail atomic.Bool
}

func (b *failOpenBlobStore) OpenBlob(ctx context.Context, sid message.SessionID, ref message.Blob) (io.ReadCloser, error) {
	if b.fail.CompareAndSwap(true, false) {
		return nil, errors.New("injected blob read failure during Branch copy")
	}
	return b.BlobStore.OpenBlob(ctx, sid, ref)
}

func TestFileBranchCopyFailureInvisibleAndCleanedK59(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	fb := &failOpenBlobStore{BlobStore: backend}
	r := customRuntime(t, dataDir, backend, backend, fb)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("copy fail payload"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "bf-u1", Route: session.Prompt, Text: "branch with attachment", Files: []message.Blob{b}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Control().WaitRun(t.Context(), rec.Run); err != nil {
		t.Fatal(err)
	}
	u := firstRoleEntry(openPages(t, s), "user", 0)
	snap, _ := s.Observer().Snapshot(t.Context())

	fb.fail.Store(true)
	if _, _, err := s.Tree().Branch(t.Context(), session.Cut{View: snap.View, Entry: u.ID}); err == nil {
		t.Fatal("expected Branch blob failure")
	}
	rows, err := r.List(t.Context(), sdk.SessionFilter{IncludeArchived: true})
	if err != nil || len(rows) != 1 || rows[0].ID != s.ID() {
		t.Fatalf("failed Branch became visible in List: %+v %v", rows, err)
	}
	manifestFiles, _ := filepath.Glob(filepath.Join(dataDir, "manifests", "*.json"))
	foundDeleted := false
	for _, mf := range manifestFiles {
		raw, _ := os.ReadFile(mf)
		if !strings.Contains(string(raw), string(s.ID())) {
			if strings.Contains(string(raw), `"deleted"`) {
				foundDeleted = true
			} else {
				t.Fatalf("unpublished Branch manifest left non-deleted: %s", raw)
			}
		}
	}
	if !foundDeleted {
		t.Fatal("expected cleanup tombstone for failed Branch")
	}
	_ = s.Close(t.Context())
}

type jitterMeta struct {
	journal.MetaStore
	n atomic.Uint64
}

func (m *jitterMeta) LoadMeta(ctx context.Context, id message.SessionID) (journal.Meta, error) {
	meta, err := m.MetaStore.LoadMeta(ctx, id)
	meta.MetaCASRevision += m.n.Add(1)
	return meta, err
}

func TestFileReadOnlyConcurrentMetaConflictExhaustionK60(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r0 := customRuntime(t, dataDir, backend, backend, backend)
	s, err := r0.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "ro-conc", "stable")
	id := s.ID()
	_ = s.Close(t.Context())
	if err := r0.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	jm := &jitterMeta{MetaStore: backend}
	r := customRuntime(t, dataDir, backend, jm, backend)
	hpath := filepath.Join(dataDir, "sessions", string(id), "history.jsonl")
	before, _ := os.ReadFile(hpath)
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true}); !errors.Is(err, session.ErrReadConflict) {
		t.Fatalf("unstable ReadOnly Open err = %v, want ErrReadConflict", err)
	}
	after, _ := os.ReadFile(hpath)
	if string(before) != string(after) {
		t.Fatal("failed ReadOnly changed history.jsonl")
	}
	if backups, _ := filepath.Glob(filepath.Join(dataDir, "sessions", string(id), "history.corrupt-*")); len(backups) != 0 {
		t.Fatalf("ReadOnly wrote corrupt backup: %v", backups)
	}
}

type failEntryMeta struct {
	journal.MetaStore
	armed    atomic.Bool
	baseline int
}

func (m *failEntryMeta) SaveMeta(ctx context.Context, expected uint64, meta journal.Meta) (uint64, error) {
	if m.armed.Load() && meta.EntryCount > m.baseline {
		return 0, errors.New("injected state.json failure after log append")
	}
	return m.MetaStore.SaveMeta(ctx, expected, meta)
}

func TestFileRescueWithSaveErrAndRecoveryK62(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	fm := &failEntryMeta{MetaStore: backend}
	r := customRuntime(t, dataDir, backend, fm, backend)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "pre-save-ok", "saved before failure")
	mBefore, err := backend.LoadMeta(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	fm.baseline = mBefore.EntryCount
	fm.armed.Store(true)
	id := s.ID()
	rec, err := s.Control().Submit(t.Context(), session.Input{ID: "after-save-fail", Route: session.Prompt, Text: "unsaved memory tail entry"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.Control().WaitRun(t.Context(), rec.Run)
	if _, err := s.Flush(t.Context()); err == nil {
		t.Fatal("Flush must report saveErr")
	}
	snap, _ := s.Observer().Snapshot(t.Context())
	if snap.SaveErr == "" {
		t.Fatalf("expected SaveErr in snapshot: %+v", snap)
	}
	bDir := filepath.Join(t.TempDir(), "must-not-publish-backup")
	if _, err := s.History().Export(t.Context(), session.ExportRequest{Mode: "backup", IncludeBlobs: true, TargetDir: bDir}); err == nil {
		t.Fatal("backup succeeded despite saveErr")
	}
	if _, err := os.Stat(bDir); !os.IsNotExist(err) {
		t.Fatalf("failed backup published target directory: %v", err)
	}
	rDir := filepath.Join(t.TempDir(), "rescue-save-err")
	res, err := s.History().Export(t.Context(), session.ExportRequest{Mode: "rescue", TargetDir: rDir})
	if err != nil {
		t.Fatal(err)
	}
	manifestRaw, _ := os.ReadFile(filepath.Join(rDir, "manifest.json"))
	var mf map[string]any
	_ = json.Unmarshal(manifestRaw, &mf)
	if mf["saveErrorPresent"] != true || len(res.Lossy) == 0 {
		t.Fatalf("rescue manifest missing saveErr/lossy: %s", manifestRaw)
	}
	rawLog, _ := os.ReadFile(filepath.Join(rDir, "history.jsonl"))
	_, entries, _, err := history.DecodeLines(strings.NewReader(string(rawLog)))
	if err != nil || len(entries) != res.Entries {
		t.Fatalf("rescue entries decode: %v %d %d", err, len(entries), res.Entries)
	}
	afterSnap, _ := s.Observer().Snapshot(t.Context())
	if afterSnap.SaveErr == "" {
		t.Fatal("Export cleared source SaveErr")
	}
	fm.armed.Store(false)
	_ = s.Close(context.Background())

	// Writable reopen recovers the unconfirmed tail and leaves exactly one
	// copy of the user entry (no duplicate user messages).
	ro, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, it := range openPages(t, ro) {
		if it.Message != nil && it.Message.Role == "user" {
			for _, p := range it.Message.Parts {
				if txt, ok := p.(message.Text); ok && strings.Contains(string(txt), "unsaved memory tail entry") {
					count++
				}
			}
		}
	}
	if count != 1 {
		t.Fatalf("user tail recovered count = %d, want 1", count)
	}
	_ = ro.Close(t.Context())
}

type syncFailStore struct {
	journal.Store
	fail atomic.Bool
}

type syncFailWriter struct {
	journal.Writer
	fail *atomic.Bool
}

func (w *syncFailWriter) Sync(ctx context.Context, pos journal.Position) error {
	if w.fail.Load() {
		return errors.New("injected lease Sync failure on reopen")
	}
	return w.Writer.Sync(ctx, pos)
}

func (s *syncFailStore) Acquire(ctx context.Context, id message.SessionID) (journal.Writer, error) {
	w, err := s.Store.Acquire(ctx, id)
	if err != nil {
		return nil, err
	}
	return &syncFailWriter{Writer: w, fail: &s.fail}, nil
}

func TestFileWritableResumeSyncFailureDoesNotWriteOrClearPendingK31K32(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	r := customRuntime(t, dataDir, backend, backend, backend)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "k31-sync", "durable before sync fault")
	id := s.ID()
	_ = s.Close(t.Context())

	// Inject one unmatched Pending record that writable reopen would normally
	// move to Staged only after Sync succeeds.
	spath := filepath.Join(dataDir, "sessions", string(id), "state.json")
	raw := map[string]json.RawMessage{}
	sb, _ := os.ReadFile(spath)
	_ = json.Unmarshal(sb, &raw)
	pb, _ := json.Marshal([]message.PendingRecord{{InputID: "k31-pending", Prompt: "p", Order: 1, Text: "must survive failed Sync"}})
	raw["pending"] = pb
	nb, _ := json.Marshal(raw)
	if err := os.WriteFile(spath, nb, 0o600); err != nil {
		t.Fatal(err)
	}
	hpath := filepath.Join(dataDir, "sessions", string(id), "history.jsonl")
	hBefore, _ := os.ReadFile(hpath)

	// Wrap only Store on the public Runtime so reopen Acquire returns Sync-failing writer.
	fs := &syncFailStore{Store: backend}
	fs.fail.Store(true)
	rFault := customRuntime(t, dataDir, fs, backend, backend)
	if _, err := rFault.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd}); err == nil {
		t.Fatal("writable Resume succeeded despite lease Sync failure")
	}
	hAfter, _ := os.ReadFile(hpath)
	stAfter, _ := os.ReadFile(spath)
	if string(hBefore) != string(hAfter) || !bytes.Contains(stAfter, []byte("must survive failed Sync")) {
		t.Fatalf("failed Sync modified log or Pending state")
	}
	// Lease and guard were released: a normal reopen with good Sync succeeds
	// and performs the pending reconciliation.
	r2 := customRuntime(t, dataDir, backend, backend, backend)
	good, err := r2.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer good.Close(t.Context())
	gs, _ := good.Observer().Snapshot(t.Context())
	if len(gs.Staged) != 1 || gs.Staged[0].Text != "must survive failed Sync" {
		t.Fatalf("post-recovery Pending reconcile wrong: %+v", gs)
	}
}

func TestFileBackupRetainsOpaqueShareDropsItK62(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "op-u", "text visible to share")
	items := openPages(t, s)
	parent := items[len(items)-1].ID
	id := s.ID()
	_ = s.Close(t.Context())
	op := history.Entry{
		ID: "opaque-entry", ParentID: parent, Advance: true, Type: "message", At: time.Now().UTC(),
		Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Text("signed text"), message.Opaque{Scope: message.Scope{TargetID: "demo/offline", Provider: "demo"}, Kind: "sig", Data: []byte("PRIVATE_OPAQUE_BYTES")},
		}},
	}
	line, err := history.EncodeEntry(op)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dataDir, "sessions", string(id), "history.jsonl"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()

	s2, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close(t.Context())
	shareDir := filepath.Join(t.TempDir(), "share")
	sh, err := s2.History().Export(t.Context(), session.ExportRequest{TargetDir: shareDir})
	if err != nil {
		t.Fatal(err)
	}
	shareRaw, _ := os.ReadFile(filepath.Join(shareDir, "transcript.jsonl"))
	if sh.ContainsOpaque || bytes.Contains(shareRaw, []byte("PRIVATE_OPAQUE_BYTES")) {
		t.Fatalf("share leaked Opaque: %+v %s", sh, shareRaw)
	}
	bDir := filepath.Join(t.TempDir(), "backup")
	bk, err := s2.History().Export(t.Context(), session.ExportRequest{Mode: "backup", IncludeBlobs: true, TargetDir: bDir})
	if err != nil {
		t.Fatal(err)
	}
	native, _ := os.ReadFile(filepath.Join(bDir, "history.jsonl"))
	_, backEntries, _, err := history.DecodeLines(bytes.NewReader(native))
	if err != nil || !bk.ContainsOpaque {
		t.Fatalf("backup decode/ContainsOpaque: %v %+v", err, bk)
	}
	foundOpaque := false
	for _, e := range backEntries {
		if e.Message == nil {
			continue
		}
		for _, p := range e.Message.Parts {
			if o, ok := p.(message.Opaque); ok && bytes.Equal(o.Data, []byte("PRIVATE_OPAQUE_BYTES")) {
				foundOpaque = true
			}
		}
	}
	if !foundOpaque {
		t.Fatal("backup native JSONL lost exact Opaque bytes")
	}
}

func TestFileVerificationFollowsCopiedTargetOnlyK39(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "before-unpaired", "ancestor")
	pages := openPages(t, s)
	ancestor := pages[len(pages)-1].ID
	snapBefore, _ := s.Observer().Snapshot(t.Context())
	id := s.ID()
	_ = s.Close(t.Context())
	appendUnpairedCall(t, dataDir, id, snapBefore.Leaf, 1)

	s2, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close(t.Context())
	items := openPages(t, s2)
	var unknownID message.EntryID
	for _, it := range items {
		if it.Synthetic {
			unknownID = it.ID
		}
	}
	if unknownID == "" {
		t.Fatal("expected repaired synthetic unknown result")
	}
	if _, err := s2.History().RecordVerification(t.Context(), session.Verification{ID: "vfork", Target: unknownID, Conclusion: "partial", Text: "private verification evidence"}); err != nil {
		t.Fatal(err)
	}
	snap, _ := s2.Observer().Snapshot(t.Context())

	// Fork that includes target also copies verification side note.
	withTarget, err := s2.Tree().Fork(t.Context(), &session.Cut{View: snap.View, Entry: unknownID})
	if err != nil {
		t.Fatal(err)
	}
	foundNote := false
	for _, it := range openPages(t, withTarget) {
		if it.Verification != nil && it.Verification.ID == "vfork" {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatal("Fork including target lost verification note")
	}
	_ = withTarget.Close(t.Context())

	// Fork stopping before target must not include its verification note.
	withoutTarget, err := s2.Tree().Fork(t.Context(), &session.Cut{View: snap.View, Entry: ancestor})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range openPages(t, withoutTarget) {
		if it.Verification != nil || it.ID == unknownID {
			t.Fatal("Fork excluding target leaked note or target")
		}
	}
	_ = withoutTarget.Close(t.Context())

	// Model projection on current leaf excludes the side note.
	entries := make([]history.Entry, 0, len(openPages(t, s2)))
	for _, it := range openPages(t, s2) {
		entries = append(entries, history.FromHistoryItem(it))
	}
	msgs, err := history.ProjectMessages(entries, snap.Leaf)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		for _, p := range m.Parts {
			if tx, ok := p.(message.Text); ok && strings.Contains(string(tx), "private verification evidence") {
				t.Fatal("verification note entered model messages")
			}
		}
	}
}
