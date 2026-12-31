package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

func hdr(sid message.SessionID, gen string) []byte {
	return []byte(fmt.Sprintf(`{"type":"session","format":"gax","version":1,"id":%q,"generation":%q}`, sid, gen) + "\n")
}

func mustCreate(t *testing.T, b *Backend, sid message.SessionID, gen string) journal.Writer {
	t.Helper()
	w, err := b.Create(t.Context(), sid, hdr(sid, gen))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return w
}

func markReady(t *testing.T, b *Backend, sid message.SessionID) journal.Manifest {
	t.Helper()
	m, err := b.LoadManifest(t.Context(), sid)
	if errors.Is(err, journal.ErrNotFound) {
		rev, err := b.SaveManifest(t.Context(), 0, journal.Manifest{Session: sid, State: journal.Creating})
		if err != nil {
			t.Fatalf("reserve manifest: %v", err)
		}
		m = journal.Manifest{Session: sid, State: journal.Creating, Revision: rev}
	} else if err != nil {
		t.Fatal(err)
	}
	m.State = journal.Ready
	rev, err := b.SaveManifest(t.Context(), m.Revision, m)
	if err != nil {
		t.Fatalf("publish ready: %v", err)
	}
	m.Revision = rev
	return m
}

func readAllClose(t *testing.T, r io.ReadCloser) []byte {
	t.Helper()
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	return data
}

func TestGuardLifecycleAndCrossInstance(t *testing.T) {
	root := t.TempDir()
	b1, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const sid message.SessionID = "s-guard"

	// Guard is not a write lease: shared guards coexist across instances.
	g1, err := b1.Guard(ctx, sid, false)
	if err != nil {
		t.Fatal(err)
	}
	g2, err := b2.Guard(ctx, sid, false)
	if err != nil {
		t.Fatalf("second shared guard: %v", err)
	}
	if _, err := b2.Guard(ctx, sid, true); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("exclusive under shared = %v, want ErrLeaseBusy", err)
	}
	if err := g1.Close(); err != nil {
		t.Fatal(err)
	}
	if err := g1.Close(); err != nil {
		t.Fatal(err) // idempotent
	}
	if _, err := b1.Guard(ctx, sid, true); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("exclusive with remaining shared = %v", err)
	}
	g2.Close()

	ex1, err := b2.Guard(ctx, sid, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b1.Guard(ctx, sid, true); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("second exclusive = %v", err)
	}
	if _, err := b1.Guard(ctx, sid, false); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("shared under exclusive = %v", err)
	}
	lockPath := filepath.Join(root, "locks", string(sid)+".lock")
	stBefore, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("guard lock file missing: %v", err)
	}
	ex1.Close()

	// Deleting and recreating session directory never replaces the stable lock inode.
	if err := os.MkdirAll(filepath.Join(root, "sessions", string(sid)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(root, "sessions", string(sid))); err != nil {
		t.Fatal(err)
	}
	ex2, err := b1.Guard(ctx, sid, true)
	if err != nil {
		t.Fatal(err)
	}
	ex2.Close()
	stAfter, err := os.Stat(lockPath)
	if err != nil || !os.SameFile(stBefore, stAfter) {
		t.Fatalf("guard lock inode changed: %v", err)
	}

	// Shared guard must not hold the write lease.
	w := mustCreate(t, b1, sid, "g1")
	w.Close()
	m := markReady(t, b1, sid)
	_ = m
	sh, err := b1.Guard(ctx, sid, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	aw, err := b2.Acquire(ctx, sid)
	if err != nil {
		t.Fatalf("Acquire blocked by shared lifecycle guard: %v", err)
	}
	aw.Close()
}

func TestCreateAtomicLeaseAndAppend(t *testing.T) {
	root := t.TempDir()
	b1, _ := New(root)
	b2, _ := New(root)
	ctx := t.Context()
	const sid message.SessionID = "s-create"

	// Invalid headers never publish partial files.
	for i, bad := range [][]byte{
		[]byte(`{"generation":"g1"}`), // missing LF
		[]byte("[1,2]\n"),
		[]byte(`{"type":"session"}` + "\n"),
		[]byte("{broken\n"),
	} {
		if w, err := b1.Create(ctx, sid, bad); err == nil {
			w.Close()
			t.Fatalf("case %d: expected header error", i)
		}
		if _, err := os.Stat(filepath.Join(root, "sessions", string(sid), "history.jsonl")); !os.IsNotExist(err) {
			t.Fatalf("case %d: partial history published", i)
		}
	}

	if _, err := b1.SaveManifest(ctx, 0, journal.Manifest{Session: sid, State: journal.Creating}); err != nil {
		t.Fatal(err)
	}
	w, err := b1.Create(ctx, sid, hdr(sid, "g1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "sessions", string(sid), "history.lease")); err != nil {
		t.Fatalf("history.lease missing: %v", err)
	}
	// Second Create rejected while manifest exists or history exists.
	if w2, err := b1.Create(ctx, sid, hdr(sid, "g2")); !errors.Is(err, journal.ErrExists) {
		t.Fatalf("second Create = %v, want ErrExists (w=%v)", err, w2 != nil)
	}
	// Cross-instance write lease held until Creator closes writer.
	if aw, err := b2.Acquire(ctx, sid); err == nil {
		aw.Close()
		t.Fatal("Acquire succeeded while creator holds lease")
	} else if !errors.Is(err, journal.ErrLeaseBusy) && !errors.Is(err, journal.ErrNotFound) {
		t.Fatalf("Acquire while creator holds lease = %v", err)
	}

	pos0 := journal.Position{Generation: "g1", Offset: int64(len(hdr(sid, "g1")))}

	// Publish ready manifest while creator writer is still open; Acquire must now fail with ErrLeaseBusy.
	markReady(t, b1, sid)
	if _, err := b2.Acquire(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Acquire on ready with active creator = %v, want ErrLeaseBusy", err)
	}

	// Conditional append failures leave no half-record.
	for _, tc := range []struct {
		p    journal.Position
		data string
	}{
		{journal.Position{Generation: "other", Offset: pos0.Offset}, "{\"n\":1}\n"},
		{journal.Position{Generation: "g1", Offset: pos0.Offset + 1}, "{\"n\":1}\n"},
		{pos0, "{\"n\":1}"},          // no LF
		{pos0, "{\"n\":1}\n{\"n\":"}, // torn tail line
		{pos0, "not-json\n"},
	} {
		if np, err := w.Append(ctx, tc.p, []byte(tc.data)); !errors.Is(err, journal.ErrConflict) {
			t.Fatalf("bad Append(%q) = %v, %v; want ErrConflict", tc.data, np, err)
		}
	}
	s1, _, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(readAllClose(t, s1)); int64(got) != pos0.Offset {
		t.Fatalf("failed appends modified file: len=%d want %d", got, pos0.Offset)
	}

	row1 := []byte("{\"id\":\"e1\"}\n")
	p1, err := w.Append(ctx, pos0, row1)
	if err != nil || p1.Offset != pos0.Offset+int64(len(row1)) || p1.Generation != "g1" {
		t.Fatalf("Append 1 = %v, %v", p1, err)
	}
	// Capture snapshot before later appends: stream is capped at capture position.
	snap, snapPos, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snapPos != p1 {
		t.Fatalf("snapshot pos %v want %v", snapPos, p1)
	}
	row2 := []byte("{\"id\":\"e2\"}\n")
	p2, err := w.Append(ctx, p1, row2)
	if err != nil {
		t.Fatal(err)
	}
	got := readAllClose(t, snap)
	if int64(len(got)) != snapPos.Offset || bytes.Contains(got, []byte("e2")) {
		t.Fatalf("snapshot saw later append: %q", got)
	}

	// ReadRange on fixed same-generation slice.
	rng, err := w.ReadRange(ctx, journal.Position{Generation: "g1", Offset: p1.Offset}, int64(len(row2)))
	if err != nil {
		t.Fatal(err)
	}
	if got := readAllClose(t, rng); !bytes.Equal(got, row2) {
		t.Fatalf("ReadRange = %q want %q", got, row2)
	}
	if _, err := w.ReadRange(ctx, journal.Position{Generation: "g2", Offset: p1.Offset}, 1); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("ReadRange wrong gen = %v", err)
	}

	if err := w.Sync(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if err := w.Sync(ctx, journal.Position{Generation: "g1", Offset: p2.Offset + 1}); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("Sync past written offset = %v", err)
	}
	w.Close()
	w.Close()

	aw, err := b2.Acquire(ctx, sid)
	if err != nil {
		t.Fatalf("Acquire after Close: %v", err)
	}
	s, pos, err := aw.Snapshot(ctx)
	if err != nil || pos.Offset != p2.Offset {
		t.Fatalf("Acquire did not seek real end: %v, pos=%v want %v", err, pos, p2)
	}
	if got := readAllClose(t, s); !bytes.Contains(got, []byte("e2")) {
		t.Fatalf("reopened content missing row2: %q", got)
	}
	aw.Close()
	if _, err := os.Stat(filepath.Join(root, "sessions", string(sid), "history.lease")); err != nil {
		t.Fatalf("history.lease removed on writer Close: %v", err)
	}
}

func TestReplaceGenerationAndSnapshotIsolation(t *testing.T) {
	root := t.TempDir()
	b, _ := New(root)
	ctx := t.Context()
	const sid message.SessionID = "s-replace"

	w := mustCreate(t, b, sid, "g1")
	oldHdr := hdr(sid, "g1")
	p0 := journal.Position{Generation: "g1", Offset: int64(len(oldHdr))}
	p1, err := w.Append(ctx, p0, []byte("{\"old\":true}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Sync(ctx, p1); err != nil {
		t.Fatal(err)
	}
	// Open a read-only handle and snapshot stream before Replace.
	ro, err := b.Open(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	oldStream, oldPos, err := ro.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Failed Replace keeps original history bytes and generation.
	before, _ := os.ReadFile(filepath.Join(root, "sessions", string(sid), "history.jsonl"))
	if _, err := w.Replace(ctx, p1, strings.NewReader("{\"generation\":\"g2\"}\n{\"broken\"")); err == nil {
		t.Fatal("invalid Replace succeeded")
	}
	after, _ := os.ReadFile(filepath.Join(root, "sessions", string(sid), "history.jsonl"))
	if !bytes.Equal(before, after) {
		t.Fatalf("failed Replace modified file: %q -> %q", before, after)
	}

	newData := append(hdr(sid, "g2"), []byte("{\"fresh\":1}\n")...)
	np, err := w.Replace(ctx, p1, bytes.NewReader(newData))
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	if np.Generation != "g2" || np.Offset != int64(len(newData)) {
		t.Fatalf("Replace returned %v", np)
	}
	// Conditional write against old generation now conflicts.
	if _, err := w.Append(ctx, p1, []byte("{\"x\":1}\n")); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("Append with stale generation after Replace = %v", err)
	}
	// Pre-Replace stream still serves old inode content.
	if got := readAllClose(t, oldStream); !bytes.Contains(got, []byte("{\"old\":true}")) || int64(len(got)) != oldPos.Offset {
		t.Fatalf("pre-Replace stream content changed: %q", got)
	}
	// Read-only Open handle is fixed to open-time prefix and generation.
	rop, _, err := ro.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rop.Close()
	if _, pos, _ := ro.Snapshot(ctx); pos.Generation != "g1" {
		t.Fatalf("Open reader generation drifted: %v", pos)
	}

	// Original lease survives rename; Acquire blocked until writer Close.
	markReady(t, b, sid)
	if _, err := b.Acquire(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Acquire during Replace writer = %v", err)
	}
	w.Close()
	aw, err := b.Acquire(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	s, pos, err := aw.Snapshot(ctx)
	if err != nil || pos.Generation != "g2" || !bytes.Equal(readAllClose(t, s), newData) {
		t.Fatalf("Acquire after Replace snapshot mismatch: pos=%v err=%v", pos, err)
	}
	aw.Close()
}

func TestManifestMetaCASAndListMeta(t *testing.T) {
	root := t.TempDir()
	b, _ := New(root)
	b2, _ := New(root)
	ctx := t.Context()

	// SaveManifest CAS and permanent tombstone.
	sid := message.SessionID("m1")
	rev1, err := b.SaveManifest(ctx, 0, journal.Manifest{Session: sid, State: journal.Creating, Claims: []journal.ProcessClaim{{JobID: "j1"}}})
	if err != nil || rev1 != 1 {
		t.Fatalf("SaveManifest create rev=%d err=%v", rev1, err)
	}
	if _, err := b.SaveManifest(ctx, 0, journal.Manifest{Session: sid, State: journal.Creating}); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("expected=0 on existing manifest = %v", err)
	}
	if _, err := b2.SaveManifest(ctx, 1, journal.Manifest{Session: sid, State: journal.Ready}); err != nil {
		t.Fatalf("cross-instance CAS expected=1 failed: %v", err)
	}

	// Concurrent CAS: exactly one of 8 contenders wins.
	csid := message.SessionID("m-cas")
	crev, err := b.SaveManifest(ctx, 0, journal.Manifest{Session: csid, State: journal.Ready})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var wins int32
	var mu sync.Mutex
	for i := range 8 {
		wg.Go(func() {
			_, err := b2.SaveManifest(ctx, crev, journal.Manifest{Session: csid, State: journal.Ready, DenyExecution: i%2 == 0})
			mu.Lock()
			if err == nil {
				wins++
			} else if !errors.Is(err, journal.ErrConflict) {
				t.Errorf("CAS contender err = %v", err)
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("concurrent CAS winners = %d, want 1", wins)
	}

	// Full Meta roundtrip with nested slices, draft, staged, pending, restores.
	m1w := mustCreate(t, b, "s-meta", "gm1")
	m1w.Sync(ctx, journal.Position{Generation: "gm1", Offset: int64(len(hdr("s-meta", "gm1")))})
	m1w.Close()
	now := time.Date(2026, 12, 30, 8, 9, 10, 123, time.UTC)
	meta := journal.Meta{
		Session:                  "s-meta",
		Position:                 journal.Position{Generation: "gm1", Offset: int64(len(hdr("s-meta", "gm1")))},
		Leaf:                     "leaf-1",
		WorkspaceID:              "ws-1",
		WorkspaceEnabled:         true,
		ConfirmedTargetID:        "prov/model",
		ConfirmedSummaryTargetID: "prov/sum",
		Pending:                  []message.PendingRecord{{InputID: "in1", Prompt: "p1", Order: 3, Text: "hi", Files: []message.Blob{{ID: "b1", MediaType: "text/plain", Size: 2}}}},
		Restores:                 []message.RestoreBatch{{ID: "rb1", Items: []message.StagedInput{{InputID: "in2", OriginPromptID: "p0", Text: "st", Files: []message.Blob{{ID: "b2", MediaType: "image/png", Size: 4}}, Revision: 2}}}},
		Archived:                 false,
		Draft:                    message.DraftState{Text: "draft", Files: []message.Blob{{ID: "b3", Size: 5}}, Revision: 7},
		Staged:                   []message.StagedInput{{InputID: "in3", Text: "stage", Files: []message.Blob{{ID: "b4", Size: 6}}, Revision: 1}},
		ModelProvider:            "prov",
		ModelID:                  "prov/m1",
		ThinkingLevel:            "high",
		ThinkingBudgetTokens:     2048,
		ApprovalMode:             "always-ask",
		CWD:                      "/work/a",
		Title:                    "Title A",
		EntryCount:               5,
		CreatedAt:                now.Add(-time.Hour),
		UpdatedAt:                now,
	}
	rev, err := b.SaveMeta(ctx, 0, meta)
	if err != nil || rev != 1 {
		t.Fatalf("SaveMeta initial = %d, %v", rev, err)
	}
	stateRaw, _ := os.ReadFile(filepath.Join(root, "sessions", "s-meta", "state.json"))
	if !bytes.Contains(stateRaw, []byte(`"metaRevision":1`)) {
		t.Fatalf("state.json missing metaRevision tag: %s", stateRaw)
	}
	loaded, err := b.LoadMeta(ctx, "s-meta")
	if err != nil {
		t.Fatal(err)
	}
	wantMeta := meta
	wantMeta.MetaCASRevision = 1
	if !reflect.DeepEqual(loaded, wantMeta) {
		t.Fatalf("LoadMeta roundtrip mismatch:\ngot  %+v\nwant %+v", loaded, wantMeta)
	}
	if _, err := b.SaveMeta(ctx, 0, meta); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("SaveMeta expected 0 existing = %v", err)
	}
	stale := meta
	stale.Position.Generation = "wrong-gen"
	if _, err := b.SaveMeta(ctx, 1, stale); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("SaveMeta stale generation = %v", err)
	}
	meta.Archived = true
	meta.UpdatedAt = now.Add(-2 * time.Hour) // earlier than B's? set explicitly below
	meta.UpdatedAt = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	rev, err = b.SaveMeta(ctx, 1, meta)
	if err != nil || rev != 2 {
		t.Fatalf("SaveMeta CAS 1 -> %d, %v", rev, err)
	}
	loaded2, _ := b.LoadMeta(ctx, "s-meta")
	if loaded2.MetaCASRevision != 2 || !loaded2.Archived || !loaded2.UpdatedAt.Equal(meta.UpdatedAt) {
		t.Fatalf("reloaded updated meta = %+v", loaded2)
	}
	markReady(t, b, "s-meta")

	// Another ready session with same CWD and earlier UpdatedAt.
	m2w := mustCreate(t, b, "s-meta2", "gm2")
	m2w.Close()
	m2 := journal.Meta{Session: "s-meta2", Position: journal.Position{Generation: "gm2", Offset: int64(len(hdr("s-meta2", "gm2")))}, CWD: "/work/a", Title: "B", UpdatedAt: time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC), CreatedAt: now}
	if _, err := b.SaveMeta(ctx, 0, m2); err != nil {
		t.Fatal(err)
	}
	markReady(t, b, "s-meta2")

	// Creating-only session with meta must NOT appear in ListMeta.
	m3w := mustCreate(t, b, "s-creating", "gm3")
	m3w.Close()
	if _, err := b.SaveManifest(ctx, 0, journal.Manifest{Session: "s-creating", State: journal.Creating}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveMeta(ctx, 0, journal.Meta{Session: "s-creating", Position: journal.Position{Generation: "gm3", Offset: int64(len(hdr("s-creating", "gm3")))}, CWD: "/work/a", Title: "C", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}

	list, err := b.ListMeta(ctx, journal.MetaFilter{CWD: "/work/a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Session != "s-meta2" {
		t.Fatalf("ListMeta default filter = %+v, want only s-meta2", list)
	}
	all, err := b.ListMeta(ctx, journal.MetaFilter{CWD: "/work/a", IncludeArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Session != "s-meta2" || all[1].Session != "s-meta" {
		t.Fatalf("ListMeta IncludeArchived order = %+v", all)
	}
	cwdOther, _ := b.ListMeta(ctx, journal.MetaFilter{CWD: "/work", IncludeArchived: true})
	if len(cwdOther) != 0 {
		t.Fatalf("CWD prefix matched exact filter: %+v", cwdOther)
	}
	mans, err := b.ListManifests(ctx, journal.Creating)
	if err != nil || len(mans) != 1 || mans[0].Session != "s-creating" {
		t.Fatalf("ListManifests(Creating) = %+v, %v", mans, err)
	}

	// Tombstone prevents identity reuse; manifest and lock files outlive Delete.
	if err := b.DeleteMeta(ctx, "s-creating"); err != nil {
		t.Fatal(err)
	}
	if err := b.DeleteMeta(ctx, "s-creating"); err != nil {
		t.Fatal(err) // idempotent
	}
	mcur, _ := b.LoadManifest(ctx, "s-creating")
	mcur.State = journal.Deleting
	drev, err := b.SaveManifest(ctx, mcur.Revision, mcur)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Delete(ctx, "s-creating"); err != nil {
		t.Fatalf("Delete deleting session: %v", err)
	}
	trev, err := b.SaveManifest(ctx, drev, journal.Manifest{Session: "s-creating", State: journal.Deleted})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.SaveManifest(ctx, 0, journal.Manifest{Session: "s-creating", State: journal.Creating}); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("reusing tombstoned ID = %v", err)
	}
	if _, err := b.SaveManifest(ctx, trev, journal.Manifest{Session: "s-creating", State: journal.Ready}); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("resurrecting Deleted manifest = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "manifests", "s-creating.json")); err != nil {
		t.Fatal("manifest removed by Delete")
	}
	if _, err := os.Stat(filepath.Join(root, "locks", "s-creating.lock")); err != nil {
		t.Fatal("lifecycle lock removed by Delete")
	}
	if err := b.Delete(ctx, "s-creating"); err != nil {
		t.Fatalf("idempotent Delete on Deleted manifest: %v", err)
	}
}

func TestBlobStoreDurabilityForgeryAndSweep(t *testing.T) {
	root := t.TempDir()
	b1, _ := New(root)
	b2, _ := New(root)
	ctx := t.Context()
	const sid message.SessionID = "s-blob"

	if _, err := b1.Put(ctx, sid, "not-a-type", strings.NewReader("abc")); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("invalid mediaType = %v", err)
	}

	// Over-limit stream is never published and leaves no partial objects.
	tooBig := strings.NewReader(strings.Repeat("x", maxBlobBytes+1))
	if _, err := b1.Put(ctx, sid, "application/octet-stream", tooBig); err == nil {
		t.Fatal("over-limit Put succeeded")
	}
	entries, _ := os.ReadDir(filepath.Join(root, "sessions", string(sid), "blobs"))
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("over-limit Put left published file %s", e.Name())
		}
	}

	content := []byte("hello blob content")
	ref, err := b1.Put(ctx, sid, "text/plain", bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if ref.Size != int64(len(content)) || ref.MediaType != "text/plain" || len(ref.ID) != 64 {
		t.Fatalf("Put ref = %+v", ref)
	}
	// Dedup from another Backend instance.
	ref2, err := b2.Put(ctx, sid, "text/plain", bytes.NewReader(content))
	if err != nil || ref2 != ref {
		t.Fatalf("dedup Put = %+v, %v", ref2, err)
	}
	entries, _ = os.ReadDir(filepath.Join(root, "sessions", string(sid), "blobs"))
	if len(entries) != 1 {
		t.Fatalf("dedup published duplicate files: %d", len(entries))
	}

	// Valid open via other instance.
	rc, err := b2.OpenBlob(ctx, sid, ref)
	if err != nil {
		t.Fatal(err)
	}
	if got := readAllClose(t, rc); !bytes.Equal(got, content) {
		t.Fatalf("OpenBlob content = %q", got)
	}

	// Forged descriptors all fail.
	wrongType := ref
	wrongType.MediaType = "application/json"
	wrongSize := ref
	wrongSize.Size++
	wrongID := ref
	wrongID.ID = strings.Repeat("0", 64)
	traversal := ref
	traversal.ID = "../../etc/passwd"
	for name, bad := range map[string]message.Blob{"type": wrongType, "size": wrongSize, "id": wrongID, "traversal": traversal} {
		r, err := b1.OpenBlob(ctx, sid, bad)
		if err == nil {
			r.Close()
			t.Fatalf("OpenBlob accepted forged %s: %+v", name, bad)
		}
	}

	// Second blob to sweep; orphan temp file swept while keep entries survive.
	refB, err := b1.Put(ctx, sid, "text/plain", strings.NewReader("unreferenced"))
	if err != nil {
		t.Fatal(err)
	}
	orphanTmp := filepath.Join(root, "sessions", string(sid), "blobs", ".tmp-orphan")
	if err := os.WriteFile(orphanTmp, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	keep := map[string]struct{}{ref.ID: {}}
	if err := b1.Sweep(ctx, sid, keep); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphanTmp); !os.IsNotExist(err) {
		t.Fatalf("Sweep left orphan temp: %v", err)
	}
	if r, err := b1.OpenBlob(ctx, sid, refB); err == nil {
		r.Close()
		t.Fatal("Sweep failed to delete unkept blob")
	}
	if r, err := b1.OpenBlob(ctx, sid, ref); err != nil {
		t.Fatalf("Sweep deleted kept blob: %v", err)
	} else {
		r.Close()
	}

	// OpenBlob stream pins deletion until closed.
	markReady(t, b1, sid)
	bm, _ := b1.LoadManifest(ctx, sid)
	bm.State = journal.Deleting
	if _, err := b1.SaveManifest(ctx, bm.Revision, bm); err != nil {
		t.Fatal(err)
	}
	openBlob, err := b1.OpenBlob(ctx, sid, ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := b1.Delete(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Delete with open blob stream = %v, want ErrLeaseBusy", err)
	}
	openBlob.Close()
	openBlob.Close()
	if err := b1.DeleteBlobs(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if err := b1.DeleteBlobs(ctx, sid); err != nil {
		t.Fatal(err) // idempotent
	}
	if err := b1.Delete(ctx, sid); err != nil {
		t.Fatalf("Delete after stream close: %v", err)
	}
}

func TestDeleteBlockedByActiveStreamsAndWriter(t *testing.T) {
	root := t.TempDir()
	b1, _ := New(root)
	b2, _ := New(root)
	ctx := t.Context()
	const sid message.SessionID = "s-del"

	w := mustCreate(t, b1, sid, "gd")
	markReady(t, b1, sid)

	// Active write lease in this and other instances blocks Delete.
	if err := b2.Delete(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Delete with active writer = %v, want ErrLeaseBusy", err)
	}
	w.Close()
	// Ready session without active writers cannot be deleted until deleting.
	if err := b1.Delete(ctx, sid); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("Delete on ready session = %v, want ErrConflict", err)
	}
	// Cross-instance writer lease blocks Delete too.
	aw, err := b2.Acquire(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := b1.LoadManifest(ctx, sid)
	m.State = journal.Deleting
	if _, err := b1.SaveManifest(ctx, m.Revision, m); err != nil {
		t.Fatal(err)
	}
	if err := b1.Delete(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Delete with cross-instance writer = %v, want ErrLeaseBusy", err)
	}
	aw.Close()

	// Open a Snapshot stream from a reader, close the reader first: the stream
	// must remain readable and keep blocking Delete until its own Close.
	ro, err := b1.Open(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	st, pos, err := ro.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pos.Generation != "gd" {
		t.Fatalf("snapshot gen = %s", pos.Generation)
	}
	ro.Close()
	if data, err := io.ReadAll(st); err != nil || len(data) != int(pos.Offset) {
		t.Fatalf("stream died after reader close: %d bytes err=%v", len(data), err)
	}
	if err := b1.Delete(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Delete with live stream = %v, want ErrLeaseBusy", err)
	}
	st.Close()

	// Shared lifecycle guard from another instance also blocks exclusive guard / deletion.
	sh, err := b2.Guard(ctx, sid, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := b1.Delete(ctx, sid); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatalf("Delete under cross-instance shared guard = %v", err)
	}
	sh.Close()

	// Also test Delete while caller holds its own exclusive lifecycle guard.
	ex, err := b1.Guard(ctx, sid, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := b1.Delete(ctx, sid); err != nil {
		t.Fatalf("Delete while caller holds exclusive guard: %v", err)
	}
	ex.Close() // idempotent after internal cleanup even if already closed

	if _, err := os.Stat(filepath.Join(root, "sessions", string(sid))); !os.IsNotExist(err) {
		t.Fatalf("session directory still present after Delete: %v", err)
	}
	if err := b1.Delete(ctx, sid); err != nil {
		t.Fatalf("repeated Delete should be idempotent: %v", err)
	}
}

func TestBackupCorruptAndAtomicVisibility(t *testing.T) {
	root := t.TempDir()
	b, _ := New(root)
	ctx := t.Context()
	const sid message.SessionID = "s-bak"
	w := mustCreate(t, b, sid, "gb")
	w.Close()
	orig, _ := os.ReadFile(filepath.Join(root, "sessions", string(sid), "history.jsonl"))

	if _, err := b.BackupCorrupt(ctx, sid, nil); err == nil {
		t.Fatal("empty BackupCorrupt succeeded")
	}
	corrupt := append(bytes.Clone(orig), []byte("{\"half\":")...)
	p1, err := b.BackupCorrupt(ctx, sid, corrupt)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := b.BackupCorrupt(ctx, sid, corrupt)
	if err != nil || p1 == p2 {
		t.Fatalf("backups must have unique paths: %q %q %v", p1, p2, err)
	}
	if filepath.Base(p1) == "history.jsonl" || !strings.HasPrefix(filepath.Base(p1), "history.corrupt-") || !strings.HasSuffix(p1, ".jsonl") {
		t.Fatalf("unexpected backup name: %s", p1)
	}
	got, _ := os.ReadFile(p1)
	if !bytes.Equal(got, corrupt) {
		t.Fatal("backup bytes differ")
	}
	nowOrig, _ := os.ReadFile(filepath.Join(root, "sessions", string(sid), "history.jsonl"))
	if !bytes.Equal(nowOrig, orig) {
		t.Fatal("BackupCorrupt modified original history")
	}

	// No stray temporary files after Create/Meta/Blob operations.
	dirtyDirs := []string{filepath.Join(root, "sessions", string(sid)), filepath.Join(root, "manifests")}
	for _, d := range dirtyDirs {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), ".tmp-") || strings.HasPrefix(e.Name(), ".history-") {
				t.Fatalf("leftover temp file %s in %s", e.Name(), d)
			}
		}
	}
	var v any
	if err := json.Unmarshal(orig, &v); err != nil {
		t.Fatal(err)
	}
}
