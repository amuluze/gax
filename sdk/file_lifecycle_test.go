package sdk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

type failOnceMeta struct {
	journal.MetaStore
	fail atomic.Bool
}

func (m *failOnceMeta) SaveMeta(ctx context.Context, expected uint64, meta journal.Meta) (uint64, error) {
	if m.fail.CompareAndSwap(true, false) {
		return 0, errors.New("injected Meta CAS failure after Replace")
	}
	return m.MetaStore.SaveMeta(ctx, expected, meta)
}

type failOnceDeleteStore struct {
	journal.Store
	fail atomic.Bool
}

func (s *failOnceDeleteStore) Delete(ctx context.Context, id message.SessionID) error {
	if s.fail.CompareAndSwap(true, false) {
		return errors.New("injected Store.Delete interruption")
	}
	return s.Store.Delete(ctx, id)
}

func appendUnpairedCall(t *testing.T, dataDir string, id message.SessionID, parent message.EntryID, batch uint64) {
	t.Helper()
	e := history.Entry{
		ID: message.EntryID("injected-call-" + string(id)), ParentID: parent, Advance: true, Type: "message", Batch: batch,
		At: time.Now().UTC(), Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Call{ID: message.CallID("call-" + string(id)), Name: "probe", Arguments: `{}`}}},
	}
	line, err := history.EncodeEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dataDir, "sessions", string(id), "history.jsonl"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(line, '\n')); err == nil {
		err = f.Sync()
	}
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
}

func TestFileReplacePublishedBeforeMetaSaveFailureK22(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	backend, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	fm := &failOnceMeta{MetaStore: backend}
	r, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, Store: backend, Meta: fm, Blobs: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close(context.Background())
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "g1", "anchor")
	snap, _ := s.Observer().Snapshot(t.Context())
	id := s.ID()
	_ = s.Close(t.Context())

	// Persist an unpaired Call after Meta.Position; first reopen replaces the
	// log (new generation) and then fails its first Meta SaveMeta.
	appendUnpairedCall(t, dataDir, id, snap.Leaf, 1)
	fm.fail.Store(true)
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd}); err == nil {
		t.Fatal("expected injected SaveMeta failure")
	}
	// Header RecoveryLeaf/RecoveryCount must recover the leaf on retry without
	// duplicating synthetic results.
	rec, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	items := openPages(t, rec)
	countSynthetic := 0
	for _, it := range items {
		if it.Synthetic {
			countSynthetic++
		}
	}
	if countSynthetic != 1 {
		t.Fatalf("synthetic count %d, want 1", countSynthetic)
	}
	if err := rec.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	rec2, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	defer rec2.Close(t.Context())
	if got := len(openPages(t, rec2)); got != len(items) {
		t.Fatalf("clean reopen appended entries: %d vs %d", got, len(items))
	}
}

func TestFileLifecycleCollectDeleteAndCrossInstanceBusyK40K41S11(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	keepBlob, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("keep referenced"))
	if err != nil {
		t.Fatal(err)
	}
	orphan, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("orphan object"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "attachment holder", Files: []message.Blob{keepBlob}}); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := r.Archive(t.Context(), id, true); err != nil {
		t.Fatalf("archive idle open session: %v", err)
	}
	rows, err := r.List(t.Context(), sdk.SessionFilter{IncludeArchived: true})
	if err != nil || len(rows) != 1 || !rows[0].Archived || rows[0].State != session.StateIdle {
		t.Fatalf("List rows=%+v err=%v", rows, err)
	}
	if err := r.Delete(t.Context(), id); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("delete open archived err %v", err)
	}
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.CollectBlobs(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	blobDir := filepath.Join(dataDir, "sessions", string(id), "blobs")
	if _, err := os.Stat(filepath.Join(blobDir, keepBlob.ID)); err != nil {
		t.Fatalf("referenced blob swept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(blobDir, orphan.ID)); !os.IsNotExist(err) {
		t.Fatalf("orphan blob not swept: %v", err)
	}
	// Unarchive makes Delete busy; re-archive allows it.
	if err := r.Archive(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(t.Context(), id); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("unarchived delete err %v", err)
	}
	if err := r.Archive(t.Context(), id, true); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "sessions", string(id))); !os.IsNotExist(err) {
		t.Fatalf("session dir still present: %v", err)
	}
	tb, err := os.ReadFile(filepath.Join(dataDir, "manifests", string(id)+".json"))
	if err != nil || !bytes.Contains(tb, []byte(`"deleted"`)) {
		t.Fatalf("manifest tombstone missing: %s %v", tb, err)
	}
	if err := r.Delete(t.Context(), id); err != nil {
		t.Fatalf("repeat delete tombstone: %v", err)
	}
	if _, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, CWD: cwd}); err == nil {
		t.Fatal("deleted session resurrected by Resume")
	}

	// Partial cleanup interruption leaves manifest deleting and state.json
	// already gone; retry by exact ID finishes and writes deleted tombstone.
	backend, _ := store.New(dataDir)
	fs := &failOnceDeleteStore{Store: backend}
	rFault, err := sdk.New(t.Context(), sdk.Options{DataDir: dataDir, Store: fs, Meta: backend, Blobs: backend})
	if err != nil {
		t.Fatal(err)
	}
	defer rFault.Close(context.Background())
	s2, err := rFault.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s2, "del2", "to delete partially")
	id2 := s2.ID()
	_ = s2.Close(t.Context())
	if err := rFault.Archive(t.Context(), id2, true); err != nil {
		t.Fatal(err)
	}
	fs.fail.Store(true)
	if err := rFault.Delete(t.Context(), id2); !errors.Is(err, session.ErrCleanupPending) {
		t.Fatalf("partial delete err = %v, want CleanupPending", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "sessions", string(id2), "state.json")); !os.IsNotExist(err) {
		t.Fatalf("state.json should already be deleted on interrupted cleanup: %v", err)
	}
	if err := rFault.Delete(t.Context(), id2); err != nil {
		t.Fatalf("retry delete after missing Meta: %v", err)
	}
	tb2, _ := os.ReadFile(filepath.Join(dataDir, "manifests", string(id2)+".json"))
	if !bytes.Contains(tb2, []byte(`"deleted"`)) {
		t.Fatalf("retry tombstone not deleted: %s", tb2)
	}

	// ReadOnly handle in r blocks r2 Delete and CollectBlobs.
	s3, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	id3 := s3.ID()
	_ = s3.Close(t.Context())
	if err := r.Archive(t.Context(), id3, true); err != nil {
		t.Fatal(err)
	}
	ro, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id3, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	r2 := newDataRuntime(t, dataDir)
	if err := r2.Delete(t.Context(), id3); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("cross-instance read-only Delete err %v", err)
	}
	if err := r2.CollectBlobs(t.Context(), id3); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("open CollectBlobs err %v", err)
	}
	if err := ro.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r2.Delete(t.Context(), id3); err != nil {
		t.Fatalf("delete after read-only close: %v", err)
	}
}

func TestFileRebindConfigFailureAndExportModesK24K34K62S11(t *testing.T) {
	dataDir, cwd := t.TempDir(), t.TempDir()
	r := newDataRuntime(t, dataDir)
	s, err := r.Open(t.Context(), sdk.OpenOptions{CWD: cwd})
	if err != nil {
		t.Fatal(err)
	}
	promptCompleted(t, s, "exp1", "export visible text")
	b, err := s.PutAttachment(t.Context(), "text/plain", strings.NewReader("export blob"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Inbox().SaveDraft(t.Context(), message.DraftState{Text: "draft private note", Files: []message.Blob{b}}); err != nil {
		t.Fatal(err)
	}
	id := s.ID()

	shareDir := filepath.Join(t.TempDir(), "share-out")
	sh, err := s.History().Export(t.Context(), session.ExportRequest{TargetDir: shareDir})
	if err != nil {
		t.Fatal(err)
	}
	if sh.ContainsOpaque || len(sh.Lossy) == 0 || sh.Entries == 0 {
		t.Fatalf("share result %+v", sh)
	}
	shareRaw, _ := os.ReadFile(filepath.Join(shareDir, "transcript.jsonl"))
	if !bytes.Contains(shareRaw, []byte("export visible text")) || bytes.Contains(shareRaw, []byte("draft private note")) {
		t.Fatalf("share transcript leaked or missed content: %s", shareRaw)
	}
	if _, err := s.History().Export(t.Context(), session.ExportRequest{TargetDir: shareDir}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("existing export target err %v", err)
	}
	if _, err := s.History().Export(t.Context(), session.ExportRequest{TargetDir: filepath.Join(cwd, "inside-src")}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("target inside source cwd err %v", err)
	}
	if _, err := s.History().Export(t.Context(), session.ExportRequest{Mode: "backup", TargetDir: filepath.Join(t.TempDir(), "b0")}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("backup without blobs err %v", err)
	}
	backupDir := filepath.Join(t.TempDir(), "backup-out")
	bk, err := s.History().Export(t.Context(), session.ExportRequest{Mode: "backup", IncludeBlobs: true, TargetDir: backupDir})
	if err != nil {
		t.Fatal(err)
	}
	if bk.Point.Synced < bk.Point.View.Revision {
		t.Fatalf("backup point not synced: %+v", bk.Point)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "blobs", b.ID)); err != nil {
		t.Fatalf("backup missing blob: %v", err)
	}
	stateRaw, _ := os.ReadFile(filepath.Join(backupDir, "state.json"))
	var stateFields map[string]any
	if err := json.Unmarshal(stateRaw, &stateFields); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"workspaceEnabled", "confirmedTargetID", "confirmedSummaryTargetID"} {
		if _, ok := stateFields[removed]; ok {
			t.Fatalf("backup state still carries removed gate field %q: %s", removed, stateRaw)
		}
	}
	if stateFields["workspaceID"] == "" {
		t.Fatalf("backup state lost workspaceID: %s", stateRaw)
	}
	rescueDir := filepath.Join(t.TempDir(), "rescue-out")
	rs, err := s.History().Export(t.Context(), session.ExportRequest{Mode: "rescue", TargetDir: rescueDir})
	if err != nil {
		t.Fatal(err)
	}
	rescueRaw, _ := os.ReadFile(filepath.Join(rescueDir, "history.jsonl"))
	_, resEntries, bad, err := history.DecodeLines(bytes.NewReader(rescueRaw))
	if err != nil || bad != int64(len(rescueRaw)) || len(resEntries) != rs.Entries {
		t.Fatalf("rescue native log invalid: %v %d %d", err, bad, len(resEntries))
	}
	// Rebind refuses open instances, wrong expectedCWD, and invalid new project
	// config without mutating Meta.CWD.
	newDir := t.TempDir()
	if err := r.Rebind(t.Context(), id, cwd, newDir); !errors.Is(err, session.ErrBusy) {
		t.Fatalf("Rebind while open err %v", err)
	}
	_ = s.Close(t.Context())
	if err := r.Rebind(t.Context(), id, filepath.Join(cwd, "wrong"), newDir); !errors.Is(err, session.ErrWorkspaceChanged) {
		t.Fatalf("Rebind wrong expectedCWD err %v", err)
	}
	badDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badDir, ".gax"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, ".gax", "config.yml"), []byte("approval_floor: nonsense\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Rebind(t.Context(), id, cwd, badDir); err == nil {
		t.Fatal("Rebind accepted invalid project config")
	}
	if err := r.Rebind(t.Context(), id, cwd, newDir); err != nil {
		t.Fatalf("Rebind with original expectedCWD after failed attempt: %v", err)
	}
	roCheck, err := r.Open(t.Context(), sdk.OpenOptions{Resume: id, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	roSnap, _ := roCheck.Observer().Snapshot(t.Context())
	if roSnap.CWD != newDir {
		t.Fatalf("rebound Meta snapshot %+v", roSnap)
	}
	_ = roCheck.Close(t.Context())
}
