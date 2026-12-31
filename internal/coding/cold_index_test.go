package coding

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

// countingProvider answers every request with a plain final and counts calls,
// so tests can prove an input never executed twice.
type countingProvider struct{ calls atomic.Int32 }

func (p *countingProvider) Generate(context.Context, model.Request, func(model.Delta) error) (model.Final, error) {
	p.calls.Add(1)
	return model.Final{
		Assistant: message.Message{Role: "assistant", Parts: []message.Part{message.Text("ok")}},
		Stop:      model.StopEnd, Attempts: 1,
	}, nil
}

// coldFileConfig returns a file-backed configuration plus the workspace dir.
func coldFileConfig(t *testing.T, prov model.Provider) (*store.Backend, Config, string) {
	t.Helper()
	backend, err := store.New(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	return backend, scriptedConfig(backend, prov, nil), t.TempDir()
}

func coldOpen(t *testing.T, cfg Config, dir string, resume message.SessionID) *Session {
	t.Helper()
	s, err := Open(t.Context(), cfg, OpenOptions{CWD: dir, Resume: resume}, func(message.SessionID) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	return s
}

func coldIndexPath(backend *store.Backend, sid message.SessionID) string {
	return filepath.Join(backend.SessionDir(sid), "cold.index")
}

// padHotLocked fills the hot map with stand-in tickets up to
// maxPromptTickets; evictable ones are terminal (ready closed, evictable
// set). Caller holds s.gate.
func padHotLocked(s *Session, next *int, evictable bool) {
	for len(s.tickets) < maxPromptTickets {
		id := message.PromptID(fmt.Sprintf("stand-in-%d", *next))
		*next++
		t := &ticket{input: session.Input{ID: id, Route: session.Prompt, Text: "stand-in"}, ready: make(chan struct{})}
		if evictable {
			t.current = session.Receipt{ID: id, Disposition: session.Handled, Outcome: session.OutcomeDelivered}
			close(t.ready)
			t.evictable.Store(true)
		}
		s.tickets[id] = t
	}
}

// evictFromHot drives the real eviction path until every id has left the hot
// map for the cold index: each round pads the hot map back to maxPromptTickets
// with non-evictable stand-ins, so only the completed prompts under test can be
// evicted.
func evictFromHot(t *testing.T, s *Session, ids ...message.PromptID) {
	t.Helper()
	next := 0
	deadline := time.Now().Add(10 * time.Second)
	for {
		left := 0
		_, err := call(t.Context(), s, func(c *coordinator) (struct{}, error) {
			s.gate.Lock()
			defer s.gate.Unlock()
			padHotLocked(s, &next, false)
			s.evictTicketsLocked()
			for _, id := range ids {
				if s.tickets[id] != nil {
					left++
				}
			}
			return struct{}{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d prompt(s) never became evictable", left)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitColdIndex returns the index bytes once every id has been flushed to it.
func waitColdIndex(t *testing.T, path string, ids ...message.PromptID) []byte {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, err := os.ReadFile(path)
		ok := err == nil
		for _, id := range ids {
			ok = ok && bytes.Contains(b, []byte(`"`+string(id)+`"`))
		}
		if ok {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("cold index never recorded %v: %v", ids, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestColdIndexDiskDeduplicatesAcrossReopen pins G97 for file-backed sessions:
// prompts evicted past the hot limit are still answered with their original
// receipt from the disk index, the same PromptID with different content
// conflicts, and a crash that leaves the index behind is revalidated on reopen
// (torn tail dropped) without executing anything again.
func TestColdIndexDiskDeduplicatesAcrossReopen(t *testing.T) {
	ctx := t.Context()
	prov := &countingProvider{}
	backend, cfg, dir := coldFileConfig(t, prov)
	s := coldOpen(t, cfg, dir, "")
	sid := s.ID()
	index := coldIndexPath(backend, sid)

	type prompt struct {
		in      session.Input
		receipt session.Receipt
	}
	var prompts []prompt
	for _, p := range []struct{ id, text string }{{"p1", "one"}, {"p2", "two"}, {"p3", "three"}} {
		in := session.Input{ID: message.PromptID(p.id), Route: session.Prompt, Text: p.text}
		r, err := s.Submit(ctx, in)
		if err != nil || r.Disposition != session.Accepted {
			t.Fatalf("submit %s: %+v %v", p.id, r, err)
		}
		if res, err := s.Control().WaitRun(ctx, r.Run); err != nil || res.Outcome != session.RunCompleted {
			t.Fatalf("run %s: %+v %v", p.id, res, err)
		}
		final, err := s.LookupInput(ctx, in.ID)
		if err != nil || final.Outcome != session.OutcomeDelivered {
			t.Fatalf("lookup %s: %+v %v", p.id, final, err)
		}
		prompts = append(prompts, prompt{in: in, receipt: final})
	}
	if n := prov.calls.Load(); n != 3 {
		t.Fatalf("provider calls = %d, want 3", n)
	}

	evictFromHot(t, s, "p1", "p2", "p3")

	// Evicted prompts replay with their original receipt and are not run again.
	for _, p := range prompts {
		if r, err := s.Submit(ctx, p.in); err != nil || r != p.receipt {
			t.Fatalf("cold replay %s: %+v %v, want %+v", p.in.ID, r, err, p.receipt)
		}
		if r, err := s.LookupInput(ctx, p.in.ID); err != nil || r != p.receipt {
			t.Fatalf("cold lookup %s: %+v %v, want %+v", p.in.ID, r, err, p.receipt)
		}
	}
	if r, err := s.Submit(ctx, session.Input{ID: "p1", Route: session.Prompt, Text: "different content"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("same PromptID with different content: %+v %v, want ErrConflict", r, err)
	}
	if n := prov.calls.Load(); n != 3 {
		t.Fatalf("cold replay executed the model: %d calls", n)
	}

	// A crash leaves the index exactly as flushed; keep a copy across the clean
	// Close, then put it back with a torn tail (a frame whose write did not
	// complete) to reopen over it.
	indexBytes := waitColdIndex(t, index, "p1", "p2", "p3")
	torn := append(append([]byte(nil), indexBytes...), 0x40, 0x00, 0x00)
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(index); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cold index must be removed on Close: %v", err)
	}
	if err := os.WriteFile(index, torn, 0o600); err != nil {
		t.Fatal(err)
	}

	s = coldOpen(t, cfg, dir, sid)
	if st, err := os.Stat(index); err != nil || st.Size() != int64(len(indexBytes)) {
		t.Fatalf("reopen must drop the torn tail: size=%v err=%v, want %d bytes", st, err, len(indexBytes))
	}
	for _, p := range prompts {
		if r, err := s.Submit(ctx, p.in); err != nil || r != p.receipt {
			t.Fatalf("replay after reopen %s: %+v %v, want %+v", p.in.ID, r, err, p.receipt)
		}
	}
	if r, err := s.LookupInput(ctx, "p3"); err != nil || r != prompts[2].receipt {
		t.Fatalf("lookup after reopen: %+v %v, want %+v", r, err, prompts[2].receipt)
	}
	if r, err := s.Submit(ctx, session.Input{ID: "p2", Route: session.Prompt, Text: "other"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("different content after reopen: %+v %v, want ErrConflict", r, err)
	}
	if n := prov.calls.Load(); n != 3 {
		t.Fatalf("reopened cold index re-executed the model: %d calls", n)
	}
	// The reopened session still admits brand-new prompts.
	r, err := s.Submit(ctx, session.Input{ID: "p4", Route: session.Prompt, Text: "four"})
	if err != nil || r.Disposition != session.Accepted {
		t.Fatalf("new prompt after reopen: %+v %v", r, err)
	}
	if _, err := s.Control().WaitRun(ctx, r.Run); err != nil {
		t.Fatal(err)
	}
	if n := prov.calls.Load(); n != 4 {
		t.Fatalf("provider calls = %d, want 4", n)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(index); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cold index must be removed on Close: %v", err)
	}
}

// TestColdIndexFileLifecycle pins where the index lives and when it goes away:
// a file-backed session keeps it beside history.lease with mode 0600 and
// removes it on Close; OfflineDemo never creates one, even over a file store
// and under eviction pressure.
func TestColdIndexFileLifecycle(t *testing.T) {
	ctx := t.Context()
	t.Run("file", func(t *testing.T) {
		prov := &countingProvider{}
		backend, cfg, dir := coldFileConfig(t, prov)
		s := coldOpen(t, cfg, dir, "")
		index := coldIndexPath(backend, s.ID())
		st, err := os.Stat(index)
		if err != nil {
			t.Fatalf("cold index must exist under the session data dir: %v", err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("cold index mode = %o, want 600", st.Mode().Perm())
		}
		if err := s.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(index); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cold index must be removed on Close: %v", err)
		}
	})
	t.Run("offline", func(t *testing.T) {
		backend, err := store.New(filepath.Join(t.TempDir(), "store"))
		if err != nil {
			t.Fatal(err)
		}
		cfg := configuration(backend, providers.Demo{})
		cfg.Offline = true
		s := openWith(t, cfg, OpenOptions{CWD: t.TempDir()})
		index := coldIndexPath(backend, s.ID())
		in := session.Input{ID: "p1", Route: session.Prompt, Text: "hello"}
		r, err := s.Submit(ctx, in)
		if err != nil || r.Disposition != session.Accepted {
			t.Fatalf("submit: %+v %v", r, err)
		}
		if _, err := s.Control().WaitRun(ctx, r.Run); err != nil {
			t.Fatal(err)
		}
		evictFromHot(t, s, "p1")
		final, err := s.LookupInput(ctx, "p1")
		if err != nil {
			t.Fatal(err)
		}
		if r, err := s.Submit(ctx, in); err != nil || r != final {
			t.Fatalf("OfflineDemo cold replay: %+v %v, want %+v", r, err, final)
		}
		if _, err := os.Stat(index); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("OfflineDemo must not create a cold index file: %v", err)
		}
	})
	t.Run("memory", func(t *testing.T) {
		s := openTest(t, configuration(journal.NewMemory(), providers.Demo{}))
		if s.cold.file != nil || s.cold.path != "" {
			t.Fatalf("memory backend must keep the in-process cold index: file=%v path=%q", s.cold.file, s.cold.path)
		}
	})
}

// TestColdIndexMemoryQuotaRejectsNewIDs pins the memory-backend behaviour G97
// keeps: the in-process cold index is bounded by maxColdTickets, and once it
// is full a brand-new PromptID is rejected queue_full while every accepted
// identity still replays with its original receipt.
func TestColdIndexMemoryQuotaRejectsNewIDs(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, configuration(journal.NewMemory(), providers.Demo{}))
	var oldest session.Input
	next := 0
	if _, err := call(ctx, s, func(c *coordinator) (struct{}, error) {
		s.gate.Lock()
		defer s.gate.Unlock()
		for i := range maxColdTickets {
			in := session.Input{ID: message.PromptID(fmt.Sprintf("cold-%d", i)), Route: session.Prompt, Text: "payload"}
			if i == 0 {
				oldest = in
			}
			s.cold.put(in.ID, coldRecord{ID: in.ID, Hash: coldHash(in), Receipt: session.Receipt{ID: in.ID, Disposition: session.Handled, Outcome: session.OutcomeDelivered}})
		}
		padHotLocked(s, &next, true)
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Submit(ctx, session.Input{ID: "brand-new", Route: session.Prompt, Text: "payload"}); err != nil || r.Disposition != session.Rejected || r.Reason != "queue_full" {
		t.Fatalf("new PromptID with a full cold index: %+v %v, want rejected(queue_full)", r, err)
	}
	if r, err := s.Submit(ctx, oldest); err != nil || r.Disposition != session.Handled || r.Outcome != session.OutcomeDelivered {
		t.Fatalf("accepted identity must still replay: %+v %v", r, err)
	}
	if r, err := s.LookupInput(ctx, oldest.ID); err != nil || r.Outcome != session.OutcomeDelivered {
		t.Fatalf("lookup of accepted identity: %+v %v", r, err)
	}
	if r, err := s.Submit(ctx, session.Input{ID: oldest.ID, Route: session.Prompt, Text: "different"}); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("different content under a cold PromptID: %+v %v, want ErrConflict", r, err)
	}
}

// TestColdIndexToleratesCorruptFile pins the discard contract of the reopen
// path: reopen never fails on a bad file. A foreign layout is replaced by a
// fresh index, a corrupt frame costs only the records from it on, and a
// read-only handle reads the file without ever removing it.
func TestColdIndexToleratesCorruptFile(t *testing.T) {
	ctx := t.Context()
	prov := &countingProvider{}
	backend, cfg, dir := coldFileConfig(t, prov)
	s := coldOpen(t, cfg, dir, "")
	sid := s.ID()
	index := coldIndexPath(backend, sid)
	type prompt struct {
		in      session.Input
		receipt session.Receipt
	}
	var prompts []prompt
	for _, p := range []struct{ id, text string }{{"p1", "one"}, {"p2", "two"}} {
		in := session.Input{ID: message.PromptID(p.id), Route: session.Prompt, Text: p.text}
		r, err := s.Submit(ctx, in)
		if err != nil || r.Disposition != session.Accepted {
			t.Fatalf("submit %s: %+v %v", p.id, r, err)
		}
		if _, err := s.Control().WaitRun(ctx, r.Run); err != nil {
			t.Fatal(err)
		}
		final, err := s.LookupInput(ctx, in.ID)
		if err != nil {
			t.Fatal(err)
		}
		prompts = append(prompts, prompt{in: in, receipt: final})
	}
	evictFromHot(t, s, "p1", "p2")
	indexBytes := waitColdIndex(t, index, "p1", "p2")
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	p1 := prompts[0]
	unknown := func(t *testing.T, s *Session, id message.PromptID) {
		t.Helper()
		if r, err := s.LookupInput(ctx, id); !errors.Is(err, session.ErrOutcomeUnknown) {
			t.Fatalf("lookup %s on a lost record: %+v %v, want ErrOutcomeUnknown", id, r, err)
		}
	}

	t.Run("foreign layout", func(t *testing.T) {
		if err := os.WriteFile(index, []byte("not a cold index at all\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := coldOpen(t, cfg, dir, sid)
		unknown(t, s, "p1")
		if b, err := os.ReadFile(index); err != nil || string(b) != coldMagic {
			t.Fatalf("reopen must replace a foreign file with a fresh index: %q %v", b, err)
		}
	})

	t.Run("corrupt middle frame", func(t *testing.T) {
		// p1 | p2 with a flipped payload byte | p3: p1 survives, the rest is cut.
		// Eviction follows map order, so first tell the two frames apart.
		n1 := int(binary.LittleEndian.Uint32(indexBytes[len(coldMagic):]))
		frames := [][]byte{
			append([]byte(nil), indexBytes[len(coldMagic):len(coldMagic)+coldFrameHeader+n1]...),
			append([]byte(nil), indexBytes[len(coldMagic)+coldFrameHeader+n1:]...),
		}
		if !bytes.Contains(frames[0], []byte(`"id":"p1"`)) {
			frames[0], frames[1] = frames[1], frames[0]
		}
		frames[1][len(frames[1])-1] ^= 0xff
		frame3 := encodeColdFrame(coldRecord{ID: "p3", Hash: coldHash(session.Input{ID: "p3", Route: session.Prompt, Text: "three"}), Receipt: session.Receipt{ID: "p3", Disposition: session.Handled, Outcome: session.OutcomeDelivered}})
		file := append(append(append(append([]byte(nil), coldMagic...), frames[0]...), frames[1]...), frame3...)
		if err := os.WriteFile(index, file, 0o600); err != nil {
			t.Fatal(err)
		}
		s := coldOpen(t, cfg, dir, sid)
		if r, err := s.LookupInput(ctx, "p1"); err != nil || r != p1.receipt {
			t.Fatalf("record before the corrupt frame must survive: %+v %v, want %+v", r, err, p1.receipt)
		}
		unknown(t, s, "p2")
		unknown(t, s, "p3")
		if st, err := os.Stat(index); err != nil || st.Size() != int64(len(coldMagic)+len(frames[0])) {
			t.Fatalf("reopen must cut at the corrupt frame: size=%v err=%v, want %d", st, err, len(coldMagic)+len(frames[0]))
		}
	})

	t.Run("read-only keeps the file", func(t *testing.T) {
		if err := os.WriteFile(index, indexBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		ro, err := Open(ctx, cfg, OpenOptions{CWD: dir, Resume: sid, ReadOnly: true}, func(message.SessionID) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ro.Close(context.Background()) })
		for _, p := range prompts {
			if r, err := ro.LookupInput(ctx, p.in.ID); err != nil || r != p.receipt {
				t.Fatalf("read-only lookup %s: %+v %v, want %+v", p.in.ID, r, err, p.receipt)
			}
		}
		if err := ro.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(index); err != nil {
			t.Fatalf("a read-only handle must not remove the index: %v", err)
		}
	})
}

// TestColdIndexRecordPaths pins the file-mode record path itself, without the
// flusher goroutine: records resolve from the unflushed tail and, once
// flushed, from the file; different content conflicts; a failed append turns
// the index full without losing the evicted identities.
func TestColdIndexRecordPaths(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "cold.index")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write([]byte(coldMagic)); err != nil {
		t.Fatal(err)
	}
	var gate sync.Mutex
	x := &coldIndex{gate: &gate, dir: make(map[message.PromptID]int64), size: int64(len(coldMagic)), file: f, path: path}

	inA := session.Input{ID: "a", Route: session.Prompt, Text: "same"}
	otherA := session.Input{ID: "a", Route: session.Prompt, Text: "different"}
	inB := session.Input{ID: "b", Route: session.Prompt, Text: "bbb"}
	recA := coldRecord{ID: "a", Hash: coldHash(inA), Receipt: session.Receipt{ID: "a", Disposition: session.Handled, Outcome: session.OutcomeDelivered}}
	recB := coldRecord{ID: "b", Hash: coldHash(inB), Receipt: session.Receipt{ID: "b", Disposition: session.Handled, Outcome: session.OutcomeDelivered}}
	x.put("a", recA)
	x.put("b", recB)
	tokA, _ := x.known("a")
	tokB, _ := x.known("b")

	// Unflushed: both resolve from the tail, and only the exact content hits.
	if r, err := x.resolve(ctx, tokA, inA); err != nil || r != recA.Receipt {
		t.Fatalf("tail resolve: %+v %v", r, err)
	}
	if r, err := x.resolve(ctx, tokA, otherA); !errors.Is(err, session.ErrConflict) {
		t.Fatalf("different content: %+v %v, want ErrConflict", r, err)
	}
	if x.full() {
		t.Fatal("index must not be full before an append fails")
	}
	x.flush()
	if len(x.tail) != 0 || x.size != int64(len(coldMagic)+len(encodeColdFrame(recA))+len(encodeColdFrame(recB))) {
		t.Fatalf("flush left tail=%d size=%d", len(x.tail), x.size)
	}
	if r, err := x.resolve(ctx, tokB, inB); err != nil || r != recB.Receipt {
		t.Fatalf("file resolve: %+v %v", r, err)
	}
	if r, err := x.receipt(ctx, tokA); err != nil || r != recA.Receipt {
		t.Fatalf("file receipt: %+v %v", r, err)
	}

	// Disk full: a record evicted after a failed append stays resolvable from
	// the tail and the index reports full so eviction stops.
	ro, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	x.file = ro
	inC := session.Input{ID: "c", Route: session.Prompt, Text: "ccc"}
	recC := coldRecord{ID: "c", Hash: coldHash(inC), Receipt: session.Receipt{ID: "c", Disposition: session.Handled, Outcome: session.OutcomeDelivered}}
	x.put("c", recC)
	x.flush()
	x.file = f
	ro.Close()
	if !x.full() {
		t.Fatal("a failed append must turn the index full")
	}
	tokC, _ := x.known("c")
	if r, err := x.resolve(ctx, tokC, inC); err != nil || r != recC.Receipt {
		t.Fatalf("record after a failed append must stay resolvable: %+v %v", r, err)
	}
}

func coldHash(in session.Input) []byte {
	h := inputHash(in)
	return h[:]
}
