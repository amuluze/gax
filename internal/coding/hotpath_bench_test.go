package coding

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// The helpers in history_cache_test.go and write_queue_backpressure_test.go
// take *testing.T, so the same setup is mirrored here for *testing.B. Nothing
// here asserts on time: the benchmarks only build state and measure.

// openBenchSession opens a memory-backed session whose writers report their
// ReadRange calls, mirroring openLRUSession. budget <= 0 keeps the default
// body cache budget.
func openBenchSession(b *testing.B, budget int64) (*Session, *rangeStore) {
	b.Helper()
	mem := journal.NewMemory()
	store := &rangeStore{MemoryBackend: mem}
	cfg := configuration(mem, providers.Demo{})
	cfg.Store = store
	s, err := Open(b.Context(), cfg, OpenOptions{CWD: "/demo"}, func(message.SessionID) {})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close(context.Background()) })
	if budget > 0 {
		s.priority <- func(c *coordinator) { c.s.bodies.limit = budget }
	}
	return s, store
}

// benchCommitEntry mirrors commitEntry: it commits one advancing child of the
// current leaf through C and returns once its line is confirmed.
func benchCommitEntry(b *testing.B, s *Session, e session.HistoryItem, onPath bool) session.HistoryItem {
	b.Helper()
	done := make(chan error, 1)
	s.priority <- func(c *coordinator) {
		e.ID = message.EntryID(c.s.cfg.NewID("entry"))
		e.ParentID = c.stamp.View.Leaf
		e.At = c.s.cfg.Now().UTC()
		e.Advance, e.Type = true, "message"
		c.index[e.ID] = len(c.history)
		c.history = append(c.history, e)
		c.stamp.View.Revision++
		if onPath {
			c.stamp.View.Leaf = e.ID
		}
		c.historyEvent(&e)
		count, leaf := len(c.history), e.ID
		c.enqueueWrite(&e, func(m *journal.Meta) {
			m.EntryCount = count
			if onPath {
				m.Leaf = leaf
			}
		}, true, func(_ *coordinator, err error) { done <- err })
	}
	select {
	case err := <-done:
		if err != nil {
			b.Fatalf("commit %s: %v", e.ID, err)
		}
	case <-time.After(30 * time.Second):
		b.Fatal("write was not confirmed")
	}
	return e
}

// benchHistory commits n entries with bodyText-sized bodies and returns their
// IDs in commit order.
func benchHistory(b *testing.B, s *Session, n, bodyBytes int, onPath bool) []message.EntryID {
	b.Helper()
	ids := make([]message.EntryID, 0, n)
	for i := range n {
		e := benchCommitEntry(b, s, textEntry("assistant", fmt.Sprintf("entry-%d-%s", i, strings.Repeat("x", bodyBytes))), onPath)
		ids = append(ids, e.ID)
	}
	return ids
}

// benchEvict drops the body of id on C so the next read is a cold read.
func benchEvict(b *testing.B, s *Session, id message.EntryID) {
	b.Helper()
	done := make(chan struct{})
	s.priority <- func(c *coordinator) {
		c.evictBody(c.index[id])
		close(done)
	}
	<-done
}

// benchOnC runs f on the coordinator goroutine and waits for it.
func benchOnC(b *testing.B, s *Session, f func(*coordinator)) {
	b.Helper()
	done := make(chan struct{})
	s.priority <- func(c *coordinator) {
		defer close(done)
		f(c)
	}
	<-done
}

// BenchmarkHistoryEntry measures the read paths that must go through the
// compact index: a single entry of a long history, the same entry after its
// body was evicted (cold read through Reader.ReadRange), and one page of the
// same history.
func BenchmarkHistoryEntry(b *testing.B) {
	const entries = 512

	b.Run("inpath", func(b *testing.B) {
		s, _ := openBenchSession(b, 0)
		ids := benchHistory(b, s, entries, 200, true)
		ctx := b.Context()
		snap, err := s.Snapshot(ctx)
		if err != nil {
			b.Fatal(err)
		}
		target := ids[len(ids)/2]
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := s.Observer().HistoryEntry(ctx, snap.View, target); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("cold", func(b *testing.B) {
		const budget = 4096
		s, store := openBenchSession(b, budget)
		ids := benchHistory(b, s, entries, 2000, false)
		ctx := b.Context()
		snap, err := s.Snapshot(ctx)
		if err != nil {
			b.Fatal(err)
		}
		target := ids[len(ids)/2]
		benchEvict(b, s, target)
		if _, err := s.Observer().HistoryEntry(ctx, snap.View, target); err != nil {
			b.Fatal(err)
		}
		if len(store.reads()) == 0 {
			b.Fatal("setup did not produce a cold read")
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			benchEvict(b, s, target)
			b.StartTimer()
			if _, err := s.Observer().HistoryEntry(ctx, snap.View, target); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("page", func(b *testing.B) {
		s, _ := openBenchSession(b, 0)
		benchHistory(b, s, entries, 200, true)
		ctx := b.Context()
		if _, err := s.Snapshot(ctx); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := s.HistoryPage(ctx, "", 100); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkWriteQueueEnqueueMetering measures the G94 enqueue metering: the
// entry line is encoded once and its serialized size is accounted into the
// metered queue bytes. Both writePayload branches are covered; the bytes are
// added and subtracted per iteration so the queue stays balanced and no write
// is pumped.
func BenchmarkWriteQueueEnqueueMetering(b *testing.B) {
	s, _ := openBenchSession(b, 0)
	item := textEntry("assistant", strings.Repeat("x", 2000))
	item.ID, item.Type, item.Advance = "entry-bench", "message", true
	item.At = time.Now().UTC()
	raw := history.FromHistoryItem(item)

	for _, tc := range []struct {
		name string
		item *session.HistoryItem
		raw  *history.Entry
	}{
		{name: "item", item: &item},
		{name: "raw", raw: &raw},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			benchOnC(b, s, func(c *coordinator) {
				for range b.N {
					line, n := writePayload(tc.item, tc.raw)
					if line == nil {
						b.Error("encode failed")
						return
					}
					c.addWriteBytes(n)
					c.subWriteBytes(n)
				}
			})
		})
	}
}

// BenchmarkHistoryCacheTrim measures the G96 LRU trim: every iteration
// re-admits a full set of confirmed off-path bodies (untimed) and then trims
// them back down to a budget that keeps only a few, so each trim really
// evicts.
func BenchmarkHistoryCacheTrim(b *testing.B) {
	const (
		entries   = 64
		bodyBytes = 2000
		budget    = 8 * bodyBytes
	)
	s, _ := openBenchSession(b, 0)
	ids := benchHistory(b, s, entries, bodyBytes, false)

	refill := func(c *coordinator) {
		bodies := &c.s.bodies
		bodies.limit = budget
		for _, id := range ids {
			c.admitBody(id)
		}
	}
	// Dry run: the refill must exceed the budget so the trim evicts.
	benchOnC(b, s, refill)
	var before, after uint64
	benchOnC(b, s, func(c *coordinator) { before = c.s.bodies.evictions })
	benchOnC(b, s, func(c *coordinator) { c.trimBodies() })
	benchOnC(b, s, func(c *coordinator) { after = c.s.bodies.evictions })
	if after == before {
		b.Fatal("setup trim evicted nothing")
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		benchOnC(b, s, refill)
		b.StartTimer()
		benchOnC(b, s, func(c *coordinator) { c.trimBodies() })
	}
}
