package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

type failAfterReader struct {
	data []byte
	sent bool
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.data)
		return n, nil
	}
	return 0, errors.New("injected stream failure before end")
}

func publishedBlobFiles(t *testing.T, root string, sid message.SessionID) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "sessions", string(sid), "blobs"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") && !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestK50BlobPutFailuresLeaveNoPublishedReferenceAndRetry(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	b, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	const sid message.SessionID = "s-k50"

	// Stream failure before content verification/publish leaves no object.
	if _, err := b.Put(ctx, sid, "text/plain", &failAfterReader{data: []byte("partial-body")}); err == nil {
		t.Fatal("stream failure Put succeeded")
	}
	if got := publishedBlobFiles(t, root, sid); len(got) != 0 {
		t.Fatalf("stream failure published objects: %v", got)
	}

	content := []byte("durable k50 content")
	sum := sha256.Sum256(content)
	id := hex.EncodeToString(sum[:])

	// Inject a failure after os.Link publication (during blob metadata publish)
	// by making the per-session blobmeta directory unwritable.
	metaDir := b.blobMetaDir(sid)
	if err := os.MkdirAll(filepath.Dir(metaDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(metaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(metaDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(metaDir, 0o700) })
	if _, err := b.Put(ctx, sid, "text/plain", bytes.NewReader(content)); err == nil {
		t.Fatal("post-link metadata failure did not fail Put")
	}
	if got := publishedBlobFiles(t, root, sid); len(got) != 0 {
		t.Fatalf("failed post-link publish left object: %v", got)
	}
	if _, err := os.Stat(filepath.Join(b.blobsDir(sid), id)); !os.IsNotExist(err) {
		t.Fatalf("dangling blob reference remained: %v", err)
	}

	// A retry after the fault clears recovers the exact bytes.
	if err := os.Chmod(metaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ref, err := b.Put(ctx, sid, "text/plain", bytes.NewReader(content))
	if err != nil {
		t.Fatalf("retry Put failed: %v", err)
	}
	if ref.ID != id || ref.Size != int64(len(content)) || ref.MediaType != "text/plain" {
		t.Fatalf("retry ref = %+v", ref)
	}
	rc, err := b.OpenBlob(ctx, sid, ref)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("recovered bytes = %q err=%v", got, err)
	}

	// Dedup verification failure (content/metadata conflict) never overwrites
	// the existing immutable object or publishes a duplicate.
	if err := os.WriteFile(b.blobMetaPath(sid, id), []byte("application/json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Put(ctx, sid, "text/plain", bytes.NewReader(content)); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("dedup metadata conflict err = %v, want ErrConflict", err)
	}
	if got := publishedBlobFiles(t, root, sid); len(got) != 1 || got[0] != id {
		t.Fatalf("dedup conflict changed published objects: %v", got)
	}
	// Restore correct metadata and ensure the source object remains readable.
	if err := b.putBlobMeta(sid, id, "text/plain"); err != nil {
		t.Fatal(err)
	}
	rc, err = b.OpenBlob(ctx, sid, ref)
	if err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, content) {
		t.Fatal("source object changed after failed dedup")
	}
}
