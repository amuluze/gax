package coding

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

// blockingStore holds the first log Append until released, so a queued write
// stays in flight and the metered queue bytes stay above the limit.
type blockingStore struct {
	journal.MemoryBackend
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingStore) Create(ctx context.Context, sid message.SessionID, header []byte) (journal.Writer, error) {
	w, err := b.MemoryBackend.Create(ctx, sid, header)
	if err != nil {
		return nil, err
	}
	return &blockingWriter{Writer: w, store: b}, nil
}

func (b *blockingStore) Acquire(ctx context.Context, sid message.SessionID) (journal.Writer, error) {
	w, err := b.MemoryBackend.Acquire(ctx, sid)
	if err != nil {
		return nil, err
	}
	return &blockingWriter{Writer: w, store: b}, nil
}

type blockingWriter struct {
	journal.Writer
	store *blockingStore
}

func (w *blockingWriter) Append(ctx context.Context, pos journal.Position, line []byte) (journal.Position, error) {
	w.store.once.Do(func() { close(w.store.entered) })
	<-w.store.release
	return w.Writer.Append(ctx, pos, line)
}

// probeTool records invocations so tests can observe whether a slot started.
type probeTool struct{ calls atomic.Int32 }

func (p *probeTool) Execute(_ context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
	p.calls.Add(1)
	return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: "probe ok"}, nil
}

func probeRegistration(p *probeTool) tool.Registration {
	return tool.Registration{
		Name: "probe", Schema: `{"type":"object"}`, Source: "test", Effect: tool.Read,
		New: func(message.SessionID) (tool.Tool, error) { return p, nil },
	}
}

// gatedProvider blocks the first Generate until released and answers with one
// tool call; later calls return a plain text final.
type gatedProvider struct {
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (g *gatedProvider) Generate(ctx context.Context, _ model.Request, _ func(model.Delta) error) (model.Final, error) {
	if g.calls.Add(1) == 1 {
		select {
		case g.started <- struct{}{}:
		default:
		}
		select {
		case <-g.release:
		case <-ctx.Done():
			return model.Final{}, ctx.Err()
		}
		return model.Final{
			Assistant: message.Message{Role: "assistant", Parts: []message.Part{
				message.Call{ID: "probe-1", Name: "probe", Arguments: "{}"},
			}},
			Stop: model.StopToolCalls, Attempts: 1,
		}, nil
	}
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("done")}},
		Stop:      model.StopEnd, Attempts: 1,
	}, nil
}

// TestWriteQueueBytesPauseDispatchAndKeepControlPlane meters the write queue in
// serialized bytes: an oversized in-flight write must pause dispatch while
// queries keep working, and dispatch must resume once the queue drains.
func TestWriteQueueBytesPauseDispatchAndKeepControlPlane(t *testing.T) {
	ctx := t.Context()
	mem := journal.NewMemory()
	bs := &blockingStore{MemoryBackend: mem, entered: make(chan struct{}), release: make(chan struct{})}
	cfg := configuration(mem, providers.Demo{})
	cfg.Store = bs
	cfg.Meta = mem
	cfg.Blobs = mem
	cfg.WriteQueueLimit = 4096
	s := openTest(t, cfg)

	enqueued := make(chan struct{})
	s.priority <- func(c *coordinator) {
		e := session.HistoryItem{
			ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf,
			At: c.s.cfg.Now().UTC(), Advance: true, OnPath: true, Type: "message",
			Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text(strings.Repeat("x", 64<<10))}},
		}
		c.stamp.View.Leaf = e.ID
		c.stamp.View.Revision++
		c.index[e.ID] = len(c.history)
		c.history = append(c.history, e)
		c.historyEvent(&e)
		c.enqueueWrite(&e, func(m *journal.Meta) { m.Leaf = e.ID; m.EntryCount = len(c.history) }, false, func(*coordinator, error) {})
		close(enqueued)
	}
	<-enqueued
	select {
	case <-bs.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("writer never reached Append")
	}

	if got := s.writeBytes.Load(); got < 64<<10 {
		t.Fatalf("write queue bytes = %d, want >= %d (serialized entry line)", got, 64<<10)
	}
	if !s.dispatchIsPaused() {
		t.Fatalf("dispatch must pause when write queue exceeds %d bytes", cfg.WriteQueueLimit)
	}

	// Control plane stays responsive while dispatch is paused.
	if _, err := s.Snapshot(ctx); err != nil {
		t.Fatalf("Snapshot during backpressure: %v", err)
	}
	if _, err := s.HistoryPage(ctx, "", 10); err != nil {
		t.Fatalf("HistoryPage during backpressure: %v", err)
	}

	// A worker waiting for dispatch must block and honour ctx cancellation.
	waitCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if err := s.waitDispatch(waitCtx); err == nil {
		t.Fatal("waitDispatch must block while the write queue is over its limit")
	}

	close(bs.release)
	deadline := time.Now().Add(10 * time.Second)
	for s.writeBytes.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("write queue did not drain: %d bytes", s.writeBytes.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s.waitDispatch(ctx); err != nil {
		t.Fatalf("waitDispatch after drain: %v", err)
	}
	if s.dispatchIsPaused() {
		t.Fatal("dispatch must resume once the write queue drains")
	}
}

// TestToolSlotWaitsWhileWriteQueuePaused proves the pause reaches tool slot
// dispatch: the slot must not start while the queue is over its limit.
func TestToolSlotWaitsWhileWriteQueuePaused(t *testing.T) {
	ctx := t.Context()
	probe := &probeTool{}
	gp := &gatedProvider{started: make(chan struct{}, 1), release: make(chan struct{})}
	cfg := scriptedConfig(journal.NewMemory(), gp, []tool.Registration{probeRegistration(probe)})
	s := openWith(t, cfg, OpenOptions{CWD: t.TempDir()})

	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWorkspaceEnabled(ctx, snap.WorkspaceID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "go"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gp.started:
	case <-time.After(10 * time.Second):
		t.Fatal("provider never started")
	}

	paused := make(chan bool, 1)
	s.priority <- func(c *coordinator) {
		c.s.writeBytes.Store(c.s.writeQueueLimitBytes())
		c.refreshDispatchPause()
		paused <- c.s.dispatchIsPaused()
	}
	if !<-paused {
		t.Fatal("dispatch should be paused")
	}
	close(gp.release)

	time.Sleep(300 * time.Millisecond)
	if n := probe.calls.Load(); n != 0 {
		t.Fatalf("tool slot started while dispatch paused: %d calls", n)
	}
	if _, err := s.Snapshot(ctx); err != nil {
		t.Fatalf("Snapshot during backpressure: %v", err)
	}

	s.priority <- func(c *coordinator) {
		c.s.writeBytes.Store(0)
		c.refreshDispatchPause()
	}
	deadline := time.Now().Add(15 * time.Second)
	for probe.calls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("tool slot did not start after dispatch resumed")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// failingMetaStore fails the next SaveMeta after it is armed, so an in-flight
// write fails after its line was already appended.
type failingMetaStore struct {
	journal.MemoryBackend
	fail atomic.Bool
}

func (b *failingMetaStore) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	if b.fail.Swap(false) {
		return 0, errors.New("injected SaveMeta failure")
	}
	return b.MemoryBackend.SaveMeta(ctx, expected, m)
}

// bigEntry builds and indexes one oversized assistant entry on C without
// enqueueing it; the caller picks the enqueue variant.
func bigEntry(c *coordinator) session.HistoryItem {
	e := session.HistoryItem{
		ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf,
		At: c.s.cfg.Now().UTC(), Advance: true, OnPath: true, Type: "message",
		Message: &message.Message{Role: "assistant", Parts: []message.Part{message.Text(strings.Repeat("x", 64<<10))}},
	}
	c.stamp.View.Leaf = e.ID
	c.stamp.View.Revision++
	c.index[e.ID] = len(c.history)
	c.history = append(c.history, e)
	c.historyEvent(&e)
	return e
}

// TestWriteQueueBytesPairOnFailurePaths proves the byte meter is released on
// both failure exits: a validation failure on C and an in-flight writer
// failure. A leaked count above the limit would pause dispatch forever.
func TestWriteQueueBytesPairOnFailurePaths(t *testing.T) {
	mem := journal.NewMemory()
	ms := &failingMetaStore{MemoryBackend: mem}
	cfg := configuration(mem, providers.Demo{})
	cfg.Store = mem
	cfg.Meta = ms
	cfg.Blobs = mem
	cfg.WriteQueueLimit = 4096
	s := openTest(t, cfg)

	// onC runs f on C and returns only after f has executed (a plain
	// `s.priority <- f` returns at handoff, before C runs f).
	onC := func(f func(*coordinator)) {
		done := make(chan struct{})
		s.priority <- func(c *coordinator) {
			f(c)
			close(done)
		}
		<-done
	}

	// Validation failure: pumpWrites drops the head of the queue on C.
	onC(func(c *coordinator) {
		e := bigEntry(c)
		c.enqueueValidatedWrite(&e, func(*journal.Meta) error { return errors.New("injected validation failure") }, nil, false, false, func(*coordinator, error) {})
	})
	waitDrained(t, s, "validation failure")

	// Writer failure: the line is appended, SaveMeta fails, the writer reports.
	ms.fail.Store(true)
	onC(func(c *coordinator) {
		e := bigEntry(c)
		c.enqueueWrite(&e, func(m *journal.Meta) { m.Leaf = e.ID; m.EntryCount = len(c.history) }, false, func(*coordinator, error) {})
	})
	waitDrained(t, s, "write failure")
}

func waitDrained(t *testing.T, s *Session, path string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for s.writeBytes.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("write queue bytes not released after %s: %d", path, s.writeBytes.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.dispatchIsPaused() {
		t.Fatalf("dispatch must not stay paused after %s", path)
	}
}
