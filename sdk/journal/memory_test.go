package journal_test

import (
	"context"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

const header = "{\"generation\":\"g1\"}\n"

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func contents(t *testing.T, r io.ReadCloser, want string) {
	t.Helper()
	data, err := io.ReadAll(r)
	check(t, err)
	check(t, r.Close())
	if string(data) != want {
		t.Fatalf("got %q, want %q", data, want)
	}
}

func newSession(t *testing.T, b journal.MemoryBackend, sid message.SessionID) (journal.Writer, journal.Position) {
	t.Helper()
	ctx := t.Context()
	guard, err := b.Guard(ctx, sid, true)
	check(t, err)
	m := journal.Manifest{Session: sid, State: journal.Creating}
	rev, err := b.SaveManifest(ctx, 0, m)
	check(t, err)
	w, err := b.Create(ctx, sid, []byte(header))
	check(t, err)
	t.Cleanup(func() { check(t, w.Close()) })
	stream, pos, err := w.Snapshot(ctx)
	check(t, err)
	contents(t, stream, header)
	if pos.Generation != "g1" || pos.Offset != int64(len(header)) {
		t.Fatal(pos)
	}
	check(t, w.Sync(ctx, pos))
	_, err = b.SaveMeta(ctx, 0, journal.Meta{Session: sid, CWD: "/src", Position: pos})
	check(t, err)
	list, err := b.ListMeta(ctx, journal.MetaFilter{})
	check(t, err)
	for _, row := range list {
		if row.Session == sid {
			t.Fatalf("unpublished session %q is visible", sid)
		}
	}
	_, err = b.Open(ctx, sid)
	wantError(t, err, journal.ErrNotFound)
	m.State = journal.Ready
	_, err = b.SaveManifest(ctx, rev, m)
	check(t, err)
	check(t, guard.Close())
	return w, pos
}

func TestMemoryJournalViews(t *testing.T) {
	ctx := t.Context()
	b := journal.NewMemory()
	w, start := newSession(t, b, "s")
	_, err := b.Acquire(ctx, "s")
	wantError(t, err, journal.ErrLeaseBusy)
	r, err := b.Open(ctx, "s")
	check(t, err)
	if _, err = w.Append(ctx, start, []byte("{}")); err == nil {
		t.Fatal("accepted incomplete record")
	}
	data := []byte("{}\n")
	end, err := w.Append(ctx, start, data)
	check(t, err)
	data[0] = '!'
	_, err = w.Append(ctx, start, []byte("{}\n"))
	wantError(t, err, journal.ErrConflict)
	for _, bad := range []struct{ offset, n int64 }{{-1, 1}, {0, -1}, {1, math.MaxInt64}, {start.Offset, 1}} {
		_, err = r.ReadRange(ctx, journal.Position{Generation: "g1", Offset: bad.offset}, bad.n)
		wantError(t, err, journal.ErrConflict)
	}
	snap, got, err := w.Snapshot(ctx)
	check(t, err)
	if got != end {
		t.Fatal(got)
	}
	span, err := w.ReadRange(ctx, start, 3)
	check(t, err)
	replacement := "{\"generation\":\"g2\"}\n"
	next, err := w.Replace(ctx, end, strings.NewReader(replacement))
	check(t, err)
	if next.Generation != "g2" {
		t.Fatal(next)
	}
	wantError(t, w.Sync(ctx, end), journal.ErrConflict)
	_, err = b.SaveMeta(ctx, 1, journal.Meta{Session: "s", Position: end})
	wantError(t, err, journal.ErrConflict)
	_, err = w.ReadRange(ctx, start, 0)
	wantError(t, err, journal.ErrConflict)
	old, got, err := r.Snapshot(ctx)
	check(t, err)
	if got != start {
		t.Fatal(got)
	}
	check(t, r.Close())
	check(t, w.Close())
	contents(t, old, header)
	contents(t, snap, header+"{}\n")
	contents(t, span, "{}\n")
	w2, err := b.Acquire(ctx, "s")
	check(t, err)
	defer w2.Close()
	stream, got, err := w2.Snapshot(ctx)
	check(t, err)
	if got != next {
		t.Fatal(got)
	}
	contents(t, stream, replacement)
	_, err = w.Append(ctx, next, []byte("{}\n"))
	wantError(t, err, io.ErrClosedPipe)
}

type firstRead struct {
	io.Reader
	before func()
}

func (r *firstRead) Read(data []byte) (int, error) {
	if r.before != nil {
		r.before()
		r.before = nil
	}
	return r.Reader.Read(data)
}

func TestMemoryReplaceRechecksTailAfterReading(t *testing.T) {
	ctx := t.Context()
	b := journal.NewMemory()
	w, pos := newSession(t, b, "s")
	src := &firstRead{Reader: strings.NewReader("{\"generation\":\"g2\"}\n"), before: func() {
		_, err := w.Append(ctx, pos, []byte("{}\n"))
		check(t, err)
	}}
	_, err := w.Replace(ctx, pos, src)
	wantError(t, err, journal.ErrConflict)
	snap, tail, err := w.Snapshot(ctx)
	check(t, err)
	contents(t, snap, header+"{}\n")
	_, err = b.SaveMeta(ctx, 1, journal.Meta{Session: "s", Position: tail})
	wantError(t, err, journal.ErrConflict)
	check(t, w.Sync(ctx, tail))
	_, err = b.SaveMeta(ctx, 1, journal.Meta{Session: "s", Position: tail})
	check(t, err)
}

func TestMemoryCreationFailure(t *testing.T) {
	ctx := t.Context()
	b := journal.NewMemory()
	guard, err := b.Guard(ctx, "s", true)
	check(t, err)
	defer guard.Close()
	m := journal.Manifest{Session: "s", State: journal.Creating}
	rev, err := b.SaveManifest(ctx, 0, m)
	check(t, err)
	for _, bad := range []string{"{}\n", strings.TrimSuffix(header, "\n"), header + "{"} {
		if _, err := b.Create(ctx, "s", []byte(bad)); err == nil {
			t.Fatal("accepted invalid header", bad)
		}
	}
	m.State = journal.Ready
	_, err = b.SaveManifest(ctx, rev, m)
	wantError(t, err, journal.ErrConflict)
	_, err = b.Put(ctx, "s", "text/plain", strings.NewReader("partial"))
	check(t, err)
	m.State = journal.Deleting
	rev, err = b.SaveManifest(ctx, rev, m)
	check(t, err)
	m.State = journal.Deleted
	_, err = b.SaveManifest(ctx, rev, m)
	wantError(t, err, journal.ErrConflict)
	check(t, b.DeleteBlobs(ctx, "s"))
	check(t, b.DeleteMeta(ctx, "s"))
	check(t, b.Delete(ctx, "s"))
	_, err = b.SaveManifest(ctx, rev, m)
	check(t, err)
}

func TestMemoryCASAndIsolation(t *testing.T) {
	ctx := t.Context()
	b := journal.NewMemory()
	_, pos := newSession(t, b, "s")
	files := []message.Blob{{ID: "saved"}}
	staged := []message.StagedInput{{Files: files}}
	m := journal.Meta{Session: "s", Position: pos, Archived: true, Title: "title", CWD: "/src", Draft: message.DraftState{Files: files}, Pending: []message.PendingRecord{{Files: files}}, Staged: staged, Restores: []message.RestoreBatch{{Items: staged}}}
	rev, err := b.SaveMeta(ctx, 1, m)
	check(t, err)
	files[0].ID = "modified"
	m.Staged[0].Text = "modified"
	_, err = b.SaveMeta(ctx, 1, m)
	wantError(t, err, journal.ErrConflict)
	for range 2 {
		got, err := b.LoadMeta(ctx, "s")
		check(t, err)
		if got.MetaCASRevision != rev || got.Staged[0].Text != "" {
			t.Fatal(got)
		}
		for _, f := range [][]message.Blob{got.Pending[0].Files, got.Draft.Files, got.Staged[0].Files, got.Restores[0].Items[0].Files} {
			if f[0].ID != "saved" {
				t.Fatal(f)
			}
			f[0].ID = "changed"
		}
	}
	for _, filter := range []journal.MetaFilter{{}, {CWD: "/other", IncludeArchived: true}} {
		list, err := b.ListMeta(ctx, filter)
		check(t, err)
		if len(list) != 0 {
			t.Fatal(list)
		}
	}
	list, err := b.ListMeta(ctx, journal.MetaFilter{CWD: "/src", IncludeArchived: true})
	check(t, err)
	if len(list) != 1 || list[0].Title != "title" {
		t.Fatal(list)
	}
	manifest, err := b.LoadManifest(ctx, "s")
	check(t, err)
	manifest.Claims = []journal.ProcessClaim{{JobID: "job"}}
	_, err = b.SaveManifest(ctx, manifest.Revision, manifest)
	check(t, err)
	manifest.Claims[0].JobID = "modified"
	_, err = b.SaveManifest(ctx, manifest.Revision, manifest)
	wantError(t, err, journal.ErrConflict)
	all, err := b.ListManifests(ctx, journal.Ready)
	check(t, err)
	if len(all) != 1 || all[0].Claims[0].JobID != "job" {
		t.Fatal(all)
	}
	all[0].Claims[0].JobID = "changed"
	manifest, err = b.LoadManifest(ctx, "s")
	check(t, err)
	if manifest.Claims[0].JobID != "job" {
		t.Fatal(manifest)
	}
}

func TestMemoryDeletionAndStreamGuards(t *testing.T) {
	ctx := t.Context()
	b := journal.NewMemory()
	w, pos := newSession(t, b, "s")
	shared, err := b.Guard(ctx, "s", false)
	check(t, err)
	stream, err := w.ReadRange(ctx, pos, 0)
	check(t, err)
	wantError(t, b.Delete(ctx, "s"), journal.ErrLeaseBusy)
	for _, handle := range []io.Closer{w, shared, stream} {
		_, err = b.Guard(ctx, "s", true)
		wantError(t, err, journal.ErrLeaseBusy)
		check(t, handle.Close())
		check(t, handle.Close())
	}
	guard, err := b.Guard(ctx, "s", true)
	check(t, err)
	defer guard.Close()
	_, err = b.Guard(ctx, "s", false)
	wantError(t, err, journal.ErrLeaseBusy)
	manifest, err := b.LoadManifest(ctx, "s")
	check(t, err)
	manifest.State = journal.Deleting
	rev, err := b.SaveManifest(ctx, manifest.Revision, manifest)
	check(t, err)
	list, err := b.ListMeta(ctx, journal.MetaFilter{})
	check(t, err)
	if len(list) != 0 {
		t.Fatal(list)
	}
	for range 2 {
		check(t, b.DeleteBlobs(ctx, "s"))
		check(t, b.DeleteMeta(ctx, "s"))
		check(t, b.Delete(ctx, "s"))
	}
	manifest.State = journal.Deleted
	_, err = b.SaveManifest(ctx, rev, manifest)
	check(t, err)
	manifest.State = journal.Creating
	_, err = b.SaveManifest(ctx, 0, manifest)
	wantError(t, err, journal.ErrConflict)
	tombstone, err := b.LoadManifest(ctx, "s")
	check(t, err)
	if tombstone.State != journal.Deleted {
		t.Fatal(tombstone)
	}
}

func TestMemoryBlobOwnership(t *testing.T) {
	ctx := t.Context()
	b := journal.NewMemory()
	w, _ := newSession(t, b, "s")
	newSession(t, b, "other")
	blob, err := b.Put(ctx, "s", "text/plain", strings.NewReader("abc"))
	check(t, err)
	if blob.ID != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || blob.Size != 3 {
		t.Fatal(blob)
	}
	_, err = b.Put(ctx, "s", "text/plain", iotest.ErrReader(io.ErrUnexpectedEOF))
	wantError(t, err, io.ErrUnexpectedEOF)
	_, err = b.OpenBlob(ctx, "other", blob)
	wantError(t, err, journal.ErrNotFound)
	forged := blob
	forged.MediaType = "image/png"
	if _, err = b.OpenBlob(ctx, "s", forged); err == nil {
		t.Fatal("accepted changed media type")
	}
	stream, err := b.OpenBlob(ctx, "s", blob)
	check(t, err)
	check(t, w.Close())
	_, err = b.Guard(ctx, "s", true)
	wantError(t, err, journal.ErrLeaseBusy)
	contents(t, stream, "abc")
	extra, err := b.Put(ctx, "s", "text/plain", strings.NewReader("other"))
	check(t, err)
	guard, err := b.Guard(ctx, "s", true)
	check(t, err)
	check(t, b.Sweep(ctx, "s", map[string]struct{}{blob.ID: {}}))
	check(t, guard.Close())
	_, err = b.OpenBlob(ctx, "s", extra)
	wantError(t, err, journal.ErrNotFound)
	kept, err := b.OpenBlob(ctx, "s", blob)
	check(t, err)
	contents(t, kept, "abc")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = b.Guard(canceled, "s", true)
	wantError(t, err, context.Canceled)
}
