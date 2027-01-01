package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

func messageID(s string) message.SessionID { return message.SessionID(s) }

func TestBlobQuotaSessionRootDedupAndReopenK29(t *testing.T) {
	if defaultSessionBlobQuota != 512<<20 || defaultRootBlobQuota != 4<<30 {
		t.Fatalf("default quotas wrong: %d %d", defaultSessionBlobQuota, defaultRootBlobQuota)
	}
	root := t.TempDir()
	b, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	b.sessionBlobQuota, b.rootBlobQuota = 100, 200
	ctx := t.Context()
	sid1, sid2 := messageID("s1"), messageID("s2")
	mk := func(ch byte, n int) *bytes.Reader { return bytes.NewReader(bytes.Repeat([]byte{ch}, n)) }

	first, err := b.Put(ctx, sid1, "text/plain", mk('a', 60))
	if err != nil {
		t.Fatal(err)
	}
	// Dedup hit does not charge the session quota again.
	if _, err := b.Put(ctx, sid1, "text/plain", mk('a', 60)); err != nil {
		t.Fatalf("dedup hit failed: %v", err)
	}
	if _, err := b.Put(ctx, sid1, "text/plain", mk('b', 41)); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("session over-quota err = %v", err)
	}
	if _, err := b.Put(ctx, sid1, "text/plain", mk('c', 40)); err != nil {
		t.Fatalf("exact session quota boundary rejected: %v", err)
	}
	if _, err := b.Put(ctx, sid2, "text/plain", mk('d', 50)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Put(ctx, sid2, "text/plain", mk('e', 50)); err != nil {
		t.Fatalf("exact root quota boundary rejected: %v", err)
	}
	if _, err := b.Put(ctx, sid2, "text/plain", mk('f', 1)); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("root over-quota err = %v", err)
	}
	// No failed temp file remains behind.
	entries, _ := os.ReadDir(b.blobsDir(sid1))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp blob %s", e.Name())
		}
	}

	// Reopened Backend recovers usage by scanning published files.
	b2, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	b2.sessionBlobQuota, b2.rootBlobQuota = 100, 200
	if _, err := b2.Put(ctx, sid2, "text/plain", mk('g', 1)); !errors.Is(err, journal.ErrConflict) {
		t.Fatalf("reopened quota not recovered: %v", err)
	}
	// Deleting session objects returns their real space.
	if err := b2.DeleteBlobs(ctx, sid2); err != nil {
		t.Fatal(err)
	}
	if _, err := b2.Put(ctx, sid2, "text/plain", mk('h', 50)); err != nil {
		t.Fatalf("freed quota not reusable: %v", err)
	}
	_ = first
}

func TestBlobQuotaConcurrentPublishTwoBackendsK29(t *testing.T) {
	root := t.TempDir()
	b1, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	b1.sessionBlobQuota, b1.rootBlobQuota = 1000, 100
	b2.sessionBlobQuota, b2.rootBlobQuota = 1000, 100
	ctx := t.Context()
	var ok atomic.Int32
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b := b1
			if i%2 == 1 {
				b = b2
			}
			payload := fmt.Sprintf("%030d", i) // 30 bytes each
			_, err := b.Put(ctx, messageID(fmt.Sprintf("s%d", i%4)), "text/plain", bytes.NewBufferString(payload))
			if err == nil {
				ok.Add(1)
			} else if !errors.Is(err, journal.ErrConflict) {
				t.Errorf("unexpected Put err %v", err)
			}
		}(i)
	}
	wg.Wait()
	if ok.Load() != 3 {
		t.Fatalf("succeeded puts = %d, want exactly 3 under 100B root quota", ok.Load())
	}
	used, err := sumRootPublishedBlobs(b1)
	if err != nil || used != 90 {
		t.Fatalf("published bytes = %d err=%v, want 90", used, err)
	}
}
