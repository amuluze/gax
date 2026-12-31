package coding

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/internal/store"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// readLog records every ReadRange the live writer serves, so tests can assert
// that a cold read targets the entry's own journal range instead of scanning
// the log, and can make reads fail on demand.
type readLog struct {
	mu     sync.Mutex
	ranges []rangeRead
	fail   error
}

type rangeRead struct {
	gen      string
	from, to int64
}

func (l *readLog) record(r rangeRead) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ranges = append(l.ranges, r)
	return l.fail
}

func (l *readLog) reads() []rangeRead {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]rangeRead(nil), l.ranges...)
}

func (l *readLog) failWith(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail = err
}

type rangeStore struct {
	journal.MemoryBackend
	readLog
}

// fileRangeStore is a file backend whose writers report their ReadRange calls.
// Its ID counter spans every session opened on it, so an entry committed after
// a reopen never collides with a loaded ID.
type fileRangeStore struct {
	*store.Backend
	readLog
	ids atomic.Int64
}

func (f *fileRangeStore) newID(kind string) string { return fmt.Sprintf("%s%d", kind, f.ids.Add(1)) }

func wrapReader(l *readLog, w journal.Writer, err error) (journal.Writer, error) {
	if err != nil {
		return nil, err
	}
	return &rangeWriter{Writer: w, log: l}, nil
}

func (b *rangeStore) Create(ctx context.Context, sid message.SessionID, header []byte) (journal.Writer, error) {
	w, err := b.MemoryBackend.Create(ctx, sid, header)
	return wrapReader(&b.readLog, w, err)
}

func (b *rangeStore) Acquire(ctx context.Context, sid message.SessionID) (journal.Writer, error) {
	w, err := b.MemoryBackend.Acquire(ctx, sid)
	return wrapReader(&b.readLog, w, err)
}

func (b *fileRangeStore) Create(ctx context.Context, sid message.SessionID, header []byte) (journal.Writer, error) {
	w, err := b.Backend.Create(ctx, sid, header)
	return wrapReader(&b.readLog, w, err)
}

func (b *fileRangeStore) Acquire(ctx context.Context, sid message.SessionID) (journal.Writer, error) {
	w, err := b.Backend.Acquire(ctx, sid)
	return wrapReader(&b.readLog, w, err)
}

type rangeWriter struct {
	journal.Writer
	log *readLog
}

func (w *rangeWriter) ReadRange(ctx context.Context, pos journal.Position, n int64) (io.ReadCloser, error) {
	if err := w.log.record(rangeRead{gen: pos.Generation, from: pos.Offset, to: pos.Offset + n}); err != nil {
		return nil, err
	}
	return w.Writer.ReadRange(ctx, pos, n)
}

// gatedStore holds appends once armed so an entry can be kept unpersisted.
type gatedStore struct {
	journal.MemoryBackend
	armed   atomic.Bool
	entered chan struct{}
	gate    chan struct{}
}

func (b *gatedStore) Create(ctx context.Context, sid message.SessionID, header []byte) (journal.Writer, error) {
	w, err := b.MemoryBackend.Create(ctx, sid, header)
	if err != nil {
		return nil, err
	}
	return &gatedWriter{Writer: w, store: b}, nil
}

type gatedWriter struct {
	journal.Writer
	store *gatedStore
}

func (w *gatedWriter) Append(ctx context.Context, pos journal.Position, line []byte) (journal.Position, error) {
	if w.store.armed.Load() {
		select {
		case w.store.entered <- struct{}{}:
		default:
		}
		<-w.store.gate
	}
	return w.Writer.Append(ctx, pos, line)
}

func openLRUSession(t *testing.T, budget int64) (*Session, *rangeStore) {
	t.Helper()
	mem := journal.NewMemory()
	store := &rangeStore{MemoryBackend: mem}
	cfg := configuration(mem, providers.Demo{})
	cfg.Store = store
	s := openTest(t, cfg)
	s.priority <- func(c *coordinator) { c.s.bodies.limit = budget }
	return s, store
}

// openFileLRUSession opens (or resumes) a file-backed session in dir whose
// writers report ReadRange calls through fs.
func openFileLRUSession(t *testing.T, fs *fileRangeStore, budget int64, dir string, resume message.SessionID) *Session {
	t.Helper()
	cfg := configuration(fs, providers.Demo{})
	cfg.NewID = fs.newID
	s := openWith(t, cfg, OpenOptions{CWD: dir, Resume: resume})
	s.priority <- func(c *coordinator) { c.s.bodies.limit = budget }
	return s
}

func newFileRangeStore(t *testing.T) *fileRangeStore {
	t.Helper()
	backend, err := store.New(filepath.Join(t.TempDir(), "store"))
	if err != nil {
		t.Fatal(err)
	}
	return &fileRangeStore{Backend: backend}
}

func evictionsOf(ctx context.Context, t *testing.T, s *Session) uint64 {
	t.Helper()
	n, err := call(ctx, s, func(c *coordinator) (uint64, error) { return c.s.bodies.evictions, nil })
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// assertColdRead pins that the reader served id exactly over its recorded
// journal range and that the returned body is the committed one.
func assertColdRead(t *testing.T, fs *fileRangeStore, ctx context.Context, s *Session, want session.HistoryItem) session.HistoryItem {
	t.Helper()
	loc := stateOf(ctx, t, s, want.ID).loc
	before := len(fs.reads())
	got, err := s.Observer().HistoryEntry(ctx, cutAt(t, s, want.ID).View, want.ID)
	if err != nil || !reflect.DeepEqual(got.Message, want.Message) {
		t.Fatalf("HistoryEntry(%s) after eviction: %+v %v", want.ID, got, err)
	}
	reads := fs.reads()[before:]
	if len(reads) != 1 || reads[0].from != loc.pos.Offset || reads[0].to != loc.pos.Offset+loc.length || reads[0].gen != loc.pos.Generation {
		t.Fatalf("cold read of %s at %+v went through %+v", want.ID, loc, reads)
	}
	if reads[0].from == 0 {
		t.Fatal("cold read scanned from offset 0")
	}
	return got
}

// TestHistoryLRUReopenAdoptsPersistedPrefix pins the reopen path (G96): the
// prefix loaded at reopen is confirmed and located, so off-path prefix bodies
// are evicted down to the budget and read back through Reader.ReadRange at
// their recorded ranges, while the active path stays resident.
func TestHistoryLRUReopenAdoptsPersistedPrefix(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	fs := newFileRangeStore(t)
	s := openFileLRUSession(t, fs, 1<<20, dir, "")
	q1, r1, q2, r2 := pad("q1"), pad("r1"), pad("q2"), pad("r2")
	u1 := commitEntry(t, s, textEntry("user", q1), true)
	a1 := commitEntry(t, s, textEntry("assistant", r1), true)
	u2 := commitEntry(t, s, textEntry("user", q2), true)
	a2 := commitEntry(t, s, textEntry("assistant", r2), true)
	var sib []session.HistoryItem
	for i := range 3 {
		sib = append(sib, commitEntry(t, s, textEntry("assistant", fmt.Sprintf("sib-%d-%s", i, strings.Repeat("s", 2000))), false))
	}
	if evictionsOf(ctx, t, s) != 0 || len(fs.reads()) != 0 {
		t.Fatal("a prefix within the budget must not be evicted or cold-read before reopen")
	}
	id := s.ID()
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}

	const budget = 5 << 10
	s = openFileLRUSession(t, fs, budget, dir, id)
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	all := append([]session.HistoryItem{u1, a1, u2, a2}, sib...)
	// The first confirmed write after reopen runs after the writer attached
	// its Reader, so the loaded prefix has been adopted by then.
	all = append(all, commitEntry(t, s, textEntry("assistant", "tick"), false))
	if got := cacheBytes(ctx, t, s); got > budget {
		t.Fatalf("after reopen: evictable bytes %d exceed budget %d", got, budget)
	}
	if stateOf(ctx, t, s, sib[0].ID).resident {
		t.Fatal("oldest off-path prefix entry should be evicted after reopen")
	}
	if !stateOf(ctx, t, s, sib[1].ID).resident || !stateOf(ctx, t, s, sib[2].ID).resident {
		t.Fatal("the budget still fits the two newer off-path entries")
	}
	for _, e := range []session.HistoryItem{u1, a1, u2, a2} {
		if st := stateOf(ctx, t, s, e.ID); !st.resident || !st.onPath {
			t.Fatalf("active path entry %s must stay resident after reopen: %+v", e.ID, st)
		}
	}
	if len(fs.reads()) != 0 {
		t.Fatalf("resident entries must not be cold-read: %+v", fs.reads())
	}
	// The evicted prefix entry reads back whole, through its own range.
	assertColdRead(t, fs, ctx, s, sib[0])
	// (b) Navigate makes more of the prefix off-path: it is evicted in turn.
	if _, err := navigate(t, s, u2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Observer().HistoryEntry(ctx, cutAt(t, s, u1.ID).View, u1.ID); err != nil {
		t.Fatal(err)
	}
	if got := cacheBytes(ctx, t, s); got > budget {
		t.Fatalf("after navigate: evictable bytes %d exceed budget %d", got, budget)
	}
	for _, e := range []session.HistoryItem{u1, a1} {
		if st := stateOf(ctx, t, s, e.ID); !st.resident || !st.onPath {
			t.Fatalf("active path entry %s must stay resident: %+v", e.ID, st)
		}
	}
	evicted := 0
	for _, e := range all {
		if !stateOf(ctx, t, s, e.ID).resident {
			evicted++
			assertColdRead(t, fs, ctx, s, e)
		}
	}
	if evicted == 0 {
		t.Fatal("expected prefix entries to be evicted once off-path")
	}
	for _, it := range allPages(t, s) {
		want := u1
		for _, e := range all {
			if e.ID == it.ID {
				want = e
			}
		}
		if !reflect.DeepEqual(it.Message, want.Message) {
			t.Fatalf("paging lost the body of %s: got %+v, want role %q with %d parts", it.ID, it.Message, want.Message.Role, len(want.Message.Parts))
		}
	}
}

// TestHistoryLRUReopenKeepsResidentSetWithinBudget pins that a reopen with
// everything inside the budget changes nothing: no eviction, no cold read.
func TestHistoryLRUReopenKeepsResidentSetWithinBudget(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	fs := newFileRangeStore(t)
	s := openFileLRUSession(t, fs, 1<<20, dir, "")
	onPath := []session.HistoryItem{
		commitEntry(t, s, textEntry("user", pad("q1")), true),
		commitEntry(t, s, textEntry("assistant", pad("r1")), true),
		commitEntry(t, s, textEntry("user", pad("q2")), true),
		commitEntry(t, s, textEntry("assistant", pad("r2")), true),
	}
	var offPath []session.HistoryItem
	for i := range 3 {
		offPath = append(offPath, commitEntry(t, s, textEntry("assistant", fmt.Sprintf("sib-%d-%s", i, strings.Repeat("s", 2000))), false))
	}
	before := cacheBytes(ctx, t, s)
	residentBefore := residentSet(ctx, t, s, append(append([]session.HistoryItem(nil), onPath...), offPath...))
	if evictionsOf(ctx, t, s) != 0 {
		t.Fatal("nothing exceeds the budget before reopen")
	}
	id := s.ID()
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}

	s = openFileLRUSession(t, fs, 1<<20, dir, id)
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	tick := commitEntry(t, s, textEntry("assistant", "tick"), false)
	all := append(append([]session.HistoryItem(nil), onPath...), offPath...)
	if residentAfter := residentSet(ctx, t, s, all); !reflect.DeepEqual(residentAfter, residentBefore) {
		t.Fatalf("reopen changed the resident set: before %v after %v", residentBefore, residentAfter)
	}
	if got, want := cacheBytes(ctx, t, s), before+stateOf(ctx, t, s, tick.ID).loc.length; got != want {
		t.Fatalf("evictable bytes: %d after reopen, want %d (same prefix plus the new entry)", got, want)
	}
	if evictionsOf(ctx, t, s) != 0 || len(fs.reads()) != 0 {
		t.Fatalf("reopen within budget evicted (%d) or cold-read (%+v)", evictionsOf(ctx, t, s), fs.reads())
	}
}

func residentSet(ctx context.Context, t *testing.T, s *Session, items []session.HistoryItem) []bool {
	t.Helper()
	out := make([]bool, len(items))
	for i, e := range items {
		out[i] = stateOf(ctx, t, s, e.ID).resident
	}
	return out
}

// commitEntry commits one advancing child of the current leaf through C the
// way a run commit does and returns once its line is confirmed. onPath moves
// the leaf onto it; otherwise it is abandoned-branch content from the start.
func commitEntry(t *testing.T, s *Session, e session.HistoryItem, onPath bool) session.HistoryItem {
	t.Helper()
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
			t.Fatalf("commit %s: %v", e.ID, err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("write was not confirmed")
	}
	return e
}

func textEntry(role, text string) session.HistoryItem {
	return session.HistoryItem{Message: &message.Message{Role: role, Parts: []message.Part{message.Text(text)}}}
}

func pad(s string) string { return s + strings.Repeat(s[1:2], 2000) }

type bodyState struct {
	resident bool
	onPath   bool
	loc      bodyLocation
}

func stateOf(ctx context.Context, t *testing.T, s *Session, id message.EntryID) bodyState {
	t.Helper()
	st, err := call(ctx, s, func(c *coordinator) (bodyState, error) {
		i := c.index[id]
		return bodyState{resident: c.history[i].Message != nil, onPath: c.s.bodies.onPath(id), loc: c.s.bodies.loc[id]}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func cacheBytes(ctx context.Context, t *testing.T, s *Session) int64 {
	t.Helper()
	n, err := call(ctx, s, func(c *coordinator) (int64, error) { return c.s.bodies.bytes, nil })
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func leafOf(ctx context.Context, t *testing.T, s *Session) message.EntryID {
	t.Helper()
	leaf, err := call(ctx, s, func(c *coordinator) (message.EntryID, error) { return c.stamp.View.Leaf, nil })
	if err != nil {
		t.Fatal(err)
	}
	return leaf
}

// core strips the per-view fields so a projection compares equal to the item
// stored at commit time.
func core(it session.HistoryItem) session.HistoryItem {
	it.Children, it.OnPath, it.CanNavigate, it.CanBranch, it.CanFork = 0, false, false, false, false
	return it
}

func pageItem(t *testing.T, page session.Page, id message.EntryID) session.HistoryItem {
	t.Helper()
	for _, it := range page.Entries {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("entry %s missing from page", id)
	return session.HistoryItem{}
}

func allPages(t *testing.T, s session.Session) []session.HistoryItem {
	t.Helper()
	obs := s.Observer()
	p, err := obs.HistoryPage(t.Context(), "", 1000)
	if err != nil {
		t.Fatal(err)
	}
	out := append([]session.HistoryItem(nil), p.Entries...)
	for p.Next != "" {
		if p, err = obs.HistoryPage(t.Context(), p.Next, 1000); err != nil {
			t.Fatal(err)
		}
		out = append(out, p.Entries...)
	}
	return out
}

func projectedTexts(ctx context.Context, t *testing.T, s *Session) []string {
	t.Helper()
	msgs, err := call(ctx, s, func(c *coordinator) ([]message.Message, error) { return projectHistory(c.history, c.stamp.View.Leaf) })
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range msgs {
		for _, p := range m.Parts {
			if txt, ok := p.(message.Text); ok {
				out = append(out, string(txt))
			}
		}
	}
	return out
}

// navigate cuts to entry with the current view, preserving the draft.
func navigate(t *testing.T, s *Session, entry message.EntryID) (session.Draft, error) {
	t.Helper()
	snap, err := s.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s.Tree().Navigate(t.Context(), session.Cut{View: snap.View, Entry: entry}, session.DraftDecision{ExpectedRevision: snap.Draft.Revision, Action: "preserve"})
}

func cutAt(t *testing.T, s *Session, entry message.EntryID) session.Cut {
	t.Helper()
	snap, err := s.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return session.Cut{View: snap.View, Entry: entry}
}

// TestHistoryLRUEvictsConfirmedOffPathBodiesAndColdReadsThem pins the §5.2
// body cache: with a small budget, confirmed off-path bodies are evicted
// byte-LRU down to the budget, and the evicted entry is still returned by
// HistoryEntry and paging with the identical projection, read through
// Reader.ReadRange at exactly the entry's recorded journal range.
func TestHistoryLRUEvictsConfirmedOffPathBodiesAndColdReadsThem(t *testing.T) {
	ctx := t.Context()
	const budget = 4096
	s, store := openLRUSession(t, budget)

	var committed []session.HistoryItem
	for i := range 3 {
		e := commitEntry(t, s, textEntry("assistant", fmt.Sprintf("branch-%d-%s", i, strings.Repeat("x", 3000))), false)
		committed = append(committed, e)
		if got := cacheBytes(ctx, t, s); got > budget {
			t.Fatalf("after commit %d: evictable bytes %d exceed budget %d", i, got, budget)
		}
	}
	st := []bodyState{stateOf(ctx, t, s, committed[0].ID), stateOf(ctx, t, s, committed[1].ID), stateOf(ctx, t, s, committed[2].ID)}
	if st[0].resident || st[1].resident || !st[2].resident {
		t.Fatalf("LRU order: resident = %v %v %v, want oldest two evicted", st[0].resident, st[1].resident, st[2].resident)
	}
	for i := range st {
		if st[i].onPath || st[i].loc.pos.Offset == 0 || st[i].loc.length <= 3000 {
			t.Fatalf("entry %d: onPath=%v loc=%+v", i, st[i].onPath, st[i].loc)
		}
	}

	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.HistoryPage(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range committed {
		got, err := s.Observer().HistoryEntry(ctx, snap.View, want.ID)
		if err != nil {
			t.Fatalf("HistoryEntry(%d): %v", i, err)
		}
		if !reflect.DeepEqual(core(got), core(want)) || !reflect.DeepEqual(got.Message, want.Message) {
			t.Fatalf("HistoryEntry(%d) projection drifted:\n got %+v\nwant %+v", i, got, want)
		}
		if pg := pageItem(t, page, want.ID); !reflect.DeepEqual(pg, got) {
			t.Fatalf("HistoryEntry and page disagree for %d:\n entry %+v\n page  %+v", i, got, pg)
		}
	}
	// Reads made the entries hot again; the budget still holds.
	if got := cacheBytes(ctx, t, s); got > budget {
		t.Fatalf("after cold reads: evictable bytes %d exceed budget %d", got, budget)
	}

	reads := store.reads()
	if len(reads) < 3 {
		t.Fatalf("expected ranged cold reads, got %+v", reads)
	}
	byOffset := map[int64]rangeRead{}
	for _, r := range reads {
		byOffset[r.from] = r
		if r.from == 0 {
			t.Fatalf("cold read scanned from offset 0: %+v", r)
		}
	}
	for i := range 3 {
		loc := st[i].loc
		r, ok := byOffset[loc.pos.Offset]
		if !ok || r.gen != loc.pos.Generation || r.to-r.from != loc.length {
			t.Fatalf("entry %d at %+v was not read through its own range: reads %+v", i, loc, reads)
		}
	}
	logged := s.bodies.readLog()
	if len(logged) != len(reads) {
		t.Fatalf("recorded %d reads, reader saw %d", len(logged), len(reads))
	}
	for _, r := range logged {
		if rr, ok := byOffset[r.from]; !ok || rr.to != r.to {
			t.Fatalf("recorded range %+v does not match a reader read %+v", r, reads)
		}
	}
}

// TestHistoryLRUNeverEvictsUnpersistedTail pins that only confirmed bodies
// are evictable: an entry whose line is still in flight keeps its body even
// while the budget is exceeded, and a page shows it without any cold read.
func TestHistoryLRUNeverEvictsUnpersistedTail(t *testing.T) {
	ctx := t.Context()
	const budget = 4096
	mem := journal.NewMemory()
	gs := &gatedStore{MemoryBackend: mem, entered: make(chan struct{}, 1), gate: make(chan struct{})}
	cfg := configuration(mem, providers.Demo{})
	cfg.Store = gs
	s := openTest(t, cfg)
	s.priority <- func(c *coordinator) { c.s.bodies.limit = budget }

	a := commitEntry(t, s, textEntry("assistant", "A"+strings.Repeat("a", 3000)), false)
	b := commitEntry(t, s, textEntry("assistant", "B"+strings.Repeat("b", 3000)), false)
	if stateOf(ctx, t, s, a.ID).resident || !stateOf(ctx, t, s, b.ID).resident {
		t.Fatal("expected A evicted by B's confirmation")
	}

	// Hold the third append so the entry stays unpersisted while A is read hot.
	gs.armed.Store(true)
	c := make(chan message.EntryID, 1)
	confirmed := make(chan error, 1)
	s.priority <- func(co *coordinator) {
		e := textEntry("assistant", "C"+strings.Repeat("c", 3000))
		e.ID = message.EntryID(co.s.cfg.NewID("entry"))
		e.ParentID = co.stamp.View.Leaf
		e.At = co.s.cfg.Now().UTC()
		e.Advance, e.Type = true, "message"
		co.index[e.ID] = len(co.history)
		co.history = append(co.history, e)
		co.stamp.View.Revision++
		co.historyEvent(&e)
		count := len(co.history)
		co.enqueueWrite(&e, func(m *journal.Meta) { m.EntryCount = count }, true, func(_ *coordinator, err error) { confirmed <- err })
		c <- e.ID
	}
	id := <-c
	select {
	case <-gs.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("writer never reached the held Append")
	}
	if st := stateOf(ctx, t, s, id); !st.resident || st.loc.length != 0 {
		t.Fatalf("unpersisted tail must stay resident and unlocated: %+v", st)
	}
	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Observer().HistoryEntry(ctx, snap.View, a.ID); err != nil {
		t.Fatal(err)
	}
	// A refilled plus B exceeds the budget: B goes, the unpersisted C stays.
	if !stateOf(ctx, t, s, a.ID).resident || stateOf(ctx, t, s, b.ID).resident {
		t.Fatalf("expected A hot again and B evicted: A=%+v B=%+v", stateOf(ctx, t, s, a.ID), stateOf(ctx, t, s, b.ID))
	}
	if st := stateOf(ctx, t, s, id); !st.resident {
		t.Fatalf("unpersisted tail was evicted: %+v", st)
	}
	page, err := s.HistoryPage(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if it := pageItem(t, page, id); it.Message == nil {
		t.Fatalf("unpersisted entry lost its body: %+v", it)
	}
	// Only confirmed bodies (A, B) were ever cold-read; C was served from memory.
	locA, locB := stateOf(ctx, t, s, a.ID).loc.pos.Offset, stateOf(ctx, t, s, b.ID).loc.pos.Offset
	for _, r := range s.bodies.readLog() {
		if r.from != locA && r.from != locB {
			t.Fatalf("unexpected cold read %+v", r)
		}
	}
	close(gs.gate)
	select {
	case err := <-confirmed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("held write never confirmed")
	}
	if got := cacheBytes(ctx, t, s); got > budget {
		t.Fatalf("evictable bytes %d exceed budget %d after confirmation", got, budget)
	}
}

// TestHistoryLRUStaleOnCutLeafAndGenerationChange pins the G89 refusal: after
// a cut the pre-cut view is ErrStale, and a cold read whose location is not
// in the view's generation — or conflicts at the reader — is ErrStale instead
// of a bodyless or wrong entry.
func TestHistoryLRUStaleOnCutLeafAndGenerationChange(t *testing.T) {
	ctx := t.Context()
	s, store := openLRUSession(t, 1024)
	commitEntry(t, s, textEntry("user", pad("q1")), true)
	commitEntry(t, s, textEntry("assistant", pad("r1")), true)
	u2 := commitEntry(t, s, textEntry("user", pad("q2")), true)
	a2 := commitEntry(t, s, textEntry("assistant", pad("r2")), true)
	before, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := navigate(t, s, u2.ID); err != nil {
		t.Fatal(err)
	}
	allPages(t, s) // path sync releases the abandoned branch; the budget evicts it
	if st := stateOf(ctx, t, s, a2.ID); st.resident || st.onPath {
		t.Fatalf("a2 should be evicted off-path: %+v", st)
	}
	if _, err := s.Observer().HistoryEntry(ctx, before.View, a2.ID); !errors.Is(err, session.ErrStale) {
		t.Fatalf("pre-cut view: %v, want ErrStale", err)
	}
	after, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if it, err := s.Observer().HistoryEntry(ctx, after.View, a2.ID); err != nil || it.Message == nil {
		t.Fatalf("post-cut view on evicted entry: %+v %v", it, err)
	}

	loc := stateOf(ctx, t, s, a2.ID).loc
	// Location from another generation: refused before any read.
	relocate(t, s, a2.ID, func(loc *bodyLocation) { loc.pos.Generation = "gen-old" })
	reads := len(store.reads())
	if _, err := s.Observer().HistoryEntry(ctx, after.View, a2.ID); !errors.Is(err, session.ErrStale) {
		t.Fatalf("cross-generation location: %v, want ErrStale", err)
	}
	if len(store.reads()) != reads {
		t.Fatal("a cross-generation location must not reach the reader")
	}
	s.priority <- func(c *coordinator) { c.s.bodies.loc[a2.ID] = loc }
	// View of another generation: refused before any read.
	s.priority <- func(c *coordinator) { c.stamp.View.Generation = "gen-view" }
	if _, err := s.Observer().HistoryEntry(ctx, after.View, a2.ID); !errors.Is(err, session.ErrStale) {
		t.Fatalf("view of another generation: %v, want ErrStale", err)
	}
	if len(store.reads()) != reads {
		t.Fatal("a view of another generation must not reach the reader")
	}
	s.priority <- func(c *coordinator) { c.stamp.View.Generation = after.View.Generation }
	// Reader conflict (range no longer valid): ErrStale, not a bodyless item.
	relocate(t, s, a2.ID, func(loc *bodyLocation) { loc.pos.Offset = 1 << 40 })
	if _, err := s.Observer().HistoryEntry(ctx, after.View, a2.ID); !errors.Is(err, session.ErrStale) {
		t.Fatalf("reader conflict: %v, want ErrStale", err)
	}
	relocate(t, s, a2.ID, func(l *bodyLocation) { *l = loc })
	if _, err := s.Observer().HistoryEntry(ctx, after.View, a2.ID); err != nil {
		t.Fatalf("restored location: %v", err)
	}
}

// TestHistoryLRUOversizedBodyIsStreamedNotCached pins the single-object rule:
// a body larger than the whole budget is evicted as soon as it is confirmed,
// reads correctly on demand, and never enters the cache.
func TestHistoryLRUOversizedBodyIsStreamedNotCached(t *testing.T) {
	ctx := t.Context()
	s, _ := openLRUSession(t, 4096)
	big := commitEntry(t, s, textEntry("assistant", strings.Repeat("z", 8192)), false)
	st := stateOf(ctx, t, s, big.ID)
	if st.resident || st.loc.length <= 4096 {
		t.Fatalf("oversized body must be evicted on confirmation: %+v", st)
	}
	snap, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		it, err := s.Observer().HistoryEntry(ctx, snap.View, big.ID)
		if err != nil || !reflect.DeepEqual(it.Message, big.Message) {
			t.Fatalf("oversized read: %+v %v", it, err)
		}
		if stateOf(ctx, t, s, big.ID).resident || cacheBytes(ctx, t, s) != 0 {
			t.Fatalf("oversized body must not be cached: %+v", stateOf(ctx, t, s, big.ID))
		}
	}
	page, err := s.HistoryPage(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if it := pageItem(t, page, big.ID); !reflect.DeepEqual(it.Message, big.Message) {
		t.Fatalf("oversized page read: %+v", it)
	}
	if stateOf(ctx, t, s, big.ID).resident {
		t.Fatal("a page read must not cache an oversized body")
	}
}

// TestHistoryLRUNavigateBackToEvictedPath pins the Navigate invariant: the cut
// target and the new leaf's whole path are made resident before the leaf
// switch, so the draft text and the model projection keep the evicted bodies,
// and the compact index keeps the per-view projection of a branching tree.
func TestHistoryLRUNavigateBackToEvictedPath(t *testing.T) {
	ctx := t.Context()
	s, _ := openLRUSession(t, 1024)
	q1, r1, q2, r2 := pad("q1"), pad("r1"), pad("q2"), pad("r2")
	u1 := commitEntry(t, s, textEntry("user", q1), true)
	a1 := commitEntry(t, s, textEntry("assistant", r1), true)
	u2 := commitEntry(t, s, textEntry("user", q2), true)
	a2 := commitEntry(t, s, textEntry("assistant", r2), true)
	if _, err := navigate(t, s, u2.ID); err != nil {
		t.Fatal(err)
	}
	n1 := commitEntry(t, s, textEntry("user", pad("n1")), true)
	page, err := s.HistoryPage(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []message.EntryID{u2.ID, a2.ID} {
		if st := stateOf(ctx, t, s, id); st.resident || st.onPath {
			t.Fatalf("%s should be evicted off-path: %+v", id, st)
		}
	}
	// onPath, CanNavigate, CanBranch, CanFork, Children per entry.
	want := map[message.EntryID][5]int{
		u1.ID: {1, 1, 1, 1, 1}, a1.ID: {1, 1, 0, 1, 2}, u2.ID: {0, 1, 1, 1, 1}, a2.ID: {0, 1, 0, 1, 0}, n1.ID: {1, 1, 1, 1, 0},
	}
	for _, it := range page.Entries {
		w := want[it.ID]
		got := [5]int{b2i(it.OnPath), b2i(it.CanNavigate), b2i(it.CanBranch), b2i(it.CanFork), it.Children}
		if got != w {
			t.Fatalf("%s: onPath/navigate/branch/fork/children = %v, want %v", it.ID, got, w)
		}
	}
	// Navigate onto the evicted branch: its whole path comes back hot first.
	if _, err := navigate(t, s, a2.ID); err != nil {
		t.Fatal(err)
	}
	allPages(t, s)
	if st := stateOf(ctx, t, s, a2.ID); !st.resident || !st.onPath {
		t.Fatalf("a2 must be back on the resident path: %+v", st)
	}
	if got := projectedTexts(ctx, t, s); !reflect.DeepEqual(got, []string{q1, r1, q2, r2}) {
		t.Fatalf("projection after navigate-back lost evicted text: %q", got)
	}

	// Back off the branch again; the abandoned bodies are evicted once more.
	if _, err := navigate(t, s, u2.ID); err != nil {
		t.Fatal(err)
	}
	allPages(t, s)
	if st := stateOf(ctx, t, s, u2.ID); st.resident {
		t.Fatalf("u2 should be evicted again: %+v", st)
	}
	commitEntry(t, s, textEntry("user", pad("n2")), true)
	// The cut target itself is evicted: its draft text is cold-read before C.
	if draft, err := navigate(t, s, u2.ID); err != nil || draft.Text != q2 {
		t.Fatalf("draft from evicted target: %+v %v", draft, err)
	}
	if leafOf(ctx, t, s) != a1.ID {
		t.Fatalf("leaf = %s, want a1", leafOf(ctx, t, s))
	}
}

// relocate rewrites the recorded location of an entry on C.
func relocate(t *testing.T, s *Session, id message.EntryID, f func(*bodyLocation)) {
	t.Helper()
	s.priority <- func(c *coordinator) {
		loc := c.s.bodies.loc[id]
		f(&loc)
		c.s.bodies.loc[id] = loc
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestHistoryLRUBranchForkExportCarryFullBodiesWithoutCaching pins the copy
// paths: Branch refills what its capture copies, Fork and Export cold-read
// into the copy only, and the original session's cache is unchanged by them.
func TestHistoryLRUBranchForkExportCarryFullBodiesWithoutCaching(t *testing.T) {
	ctx := t.Context()
	s, _ := openLRUSession(t, 1024)
	q1, r1, q2, r2 := pad("q1"), pad("r1"), pad("q2"), pad("r2")
	u1 := commitEntry(t, s, textEntry("user", q1), true)
	a1 := commitEntry(t, s, textEntry("assistant", r1), true)
	u2 := commitEntry(t, s, textEntry("user", q2), true)
	a2 := commitEntry(t, s, textEntry("assistant", r2), true)
	if _, err := navigate(t, s, u2.ID); err != nil {
		t.Fatal(err)
	}
	allPages(t, s)
	if stateOf(ctx, t, s, u2.ID).resident || stateOf(ctx, t, s, a2.ID).resident {
		t.Fatal("abandoned branch should be evicted")
	}
	evicted := func() bool {
		return !stateOf(ctx, t, s, u2.ID).resident && !stateOf(ctx, t, s, a2.ID).resident
	}

	// Full-tree Fork: bodies travel in the copy, never into the cache.
	fork, err := s.Tree().Fork(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fork.Close(context.Background()) })
	if !evicted() {
		t.Fatal("Fork must not pin history in the cache")
	}
	forked := allPages(t, fork)
	if len(forked) != 4 {
		t.Fatalf("fork copied %d entries", len(forked))
	}
	for _, want := range []session.HistoryItem{u1, a1, u2, a2} {
		if it := pageItem(t, session.Page{Entries: forked}, want.ID); !reflect.DeepEqual(it.Message, want.Message) {
			t.Fatalf("fork copy of %s lost its body: %+v", want.ID, it)
		}
	}

	// Branch at the evicted user message: draft text and copied prefix are full.
	branch, draft, err := s.Tree().Branch(ctx, cutAt(t, s, u2.ID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { branch.Close(context.Background()) })
	if draft.Text != q2 {
		t.Fatalf("branch draft %q", draft.Text)
	}
	branched := allPages(t, branch)
	if len(branched) != 2 {
		t.Fatalf("branch copied %d entries, want the prefix before u2", len(branched))
	}
	for _, want := range []session.HistoryItem{u1, a1} {
		if it := pageItem(t, session.Page{Entries: branched}, want.ID); !reflect.DeepEqual(it.Message, want.Message) {
			t.Fatalf("branch copy of %s lost its body: %+v", want.ID, it)
		}
	}
	// Held refills are released again by the next path sync.
	allPages(t, s)
	if !evicted() {
		t.Fatal("held refills must be released again once off-path")
	}

	// Export reads the evicted bodies into its copy.
	dir := t.TempDir()
	share := filepath.Join(dir, "share")
	if _, err := s.Export(ctx, session.ExportRequest{Mode: "share", TargetDir: share}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(share, "transcript.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{q1, r1, q2, r2} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("share export lacks %q: %s", want[:2], data)
		}
	}
	rescue := filepath.Join(dir, "rescue")
	if _, err := s.Export(ctx, session.ExportRequest{Mode: "rescue", TargetDir: rescue}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(rescue, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_, entries, _, err := history.DecodeLines(strings.NewReader(string(data)))
	if err != nil || len(entries) != 4 {
		t.Fatalf("rescue export: %d entries, %v", len(entries), err)
	}
	for i, want := range []session.HistoryItem{u1, a1, u2, a2} {
		if entries[i].ID != want.ID || !reflect.DeepEqual(entries[i].Message, want.Message) {
			t.Fatalf("rescue copy of %s lost its body: %+v", want.ID, entries[i])
		}
	}
	if !evicted() {
		t.Fatal("Export must not pin history in the cache")
	}
}

// TestHistoryLRUColdReadFailureFailsOperations pins that a failing cold read
// fails the operation with the read's error (ErrStale for a conflict) rather
// than letting it proceed with bodyless entries.
func TestHistoryLRUColdReadFailureFailsOperations(t *testing.T) {
	ctx := t.Context()
	s, store := openLRUSession(t, 1024)
	commitEntry(t, s, textEntry("user", pad("q1")), true)
	commitEntry(t, s, textEntry("assistant", pad("r1")), true)
	u2 := commitEntry(t, s, textEntry("user", pad("q2")), true)
	a2 := commitEntry(t, s, textEntry("assistant", pad("r2")), true)
	if _, err := navigate(t, s, u2.ID); err != nil {
		t.Fatal(err)
	}
	allPages(t, s)
	leaf := leafOf(ctx, t, s)

	// I/O failure of the reader: the caller sees that error.
	ioErr := errors.New("disk gone")
	store.failWith(ioErr)
	if _, err := s.Observer().HistoryEntry(ctx, cutAt(t, s, a2.ID).View, a2.ID); !errors.Is(err, ioErr) {
		t.Fatalf("HistoryEntry on I/O failure: %v, want %v", err, ioErr)
	}
	if _, err := navigate(t, s, a2.ID); !errors.Is(err, ioErr) {
		t.Fatalf("Navigate on I/O failure: %v, want %v", err, ioErr)
	}
	if _, err := s.Tree().Fork(ctx, nil); !errors.Is(err, ioErr) {
		t.Fatalf("Fork on I/O failure: %v, want %v", err, ioErr)
	}
	if _, err := s.Export(ctx, session.ExportRequest{TargetDir: filepath.Join(t.TempDir(), "share")}); !errors.Is(err, ioErr) {
		t.Fatalf("Export on I/O failure: %v, want %v", err, ioErr)
	}
	if cur := leafOf(ctx, t, s); cur != leaf {
		t.Fatalf("a failed Navigate moved the leaf to %s", cur)
	}
	store.failWith(nil)

	// A location the reader refuses (conflict) is ErrStale for every reader.
	relocate(t, s, a2.ID, func(loc *bodyLocation) { loc.pos.Offset = 1 << 40 })
	if _, err := navigate(t, s, a2.ID); !errors.Is(err, session.ErrStale) {
		t.Fatalf("Navigate on conflict: %v, want ErrStale", err)
	}
	if _, err := s.Tree().Fork(ctx, nil); !errors.Is(err, session.ErrStale) {
		t.Fatalf("Fork on conflict: %v, want ErrStale", err)
	}
	if _, err := s.Export(ctx, session.ExportRequest{TargetDir: filepath.Join(t.TempDir(), "share2")}); !errors.Is(err, session.ErrStale) {
		t.Fatalf("Export on conflict: %v, want ErrStale", err)
	}
	if page, err := s.HistoryPage(ctx, "", 10); !errors.Is(err, session.ErrStale) {
		t.Fatalf("HistoryPage on conflict: %+v %v, want ErrStale", page, err)
	}
}
