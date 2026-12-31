package coding

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"sort"
	"sync"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// defaultBodyCacheLimit is the go-kernel §5.2 per-session body hot cache
// budget: confirmed entry bodies beyond it are evicted byte-LRU and re-read on
// demand through Reader.ReadRange.
const defaultBodyCacheLimit = 32 << 20

// bodyLocation is the compact-index record of one confirmed entry line: the
// journal range [pos.Offset, pos.Offset+length) in generation pos.Generation.
type bodyLocation struct {
	pos     journal.Position
	length  int64
	hasBody bool // the entry carried a Message when its write was confirmed
}

// cutFacts are the body-derived facts cut resolution (G38) needs. They are
// extracted once per entry, so CanNavigate/CanBranch/CanFork stay exact after
// the body has been evicted.
type cutFacts struct {
	user      bool
	isResult  bool
	resultFor message.CallID
	calls     []message.CallID
}

// factsOfBody mirrors history.isUserMessage / isToolResultEntry / hasCalls.
func factsOfBody(m *message.Message) cutFacts {
	var f cutFacts
	if m == nil {
		return f
	}
	hasResult := false
	for _, p := range m.Parts {
		switch v := p.(type) {
		case message.Call:
			f.calls = append(f.calls, v.ID)
		case message.Result:
			if !hasResult {
				hasResult, f.resultFor = true, v.For
			}
		}
	}
	f.user = m.Role == "user" && !hasResult
	f.isResult = m.Role == "tool" && hasResult
	return f
}

// readRange is one recorded cold read [from, to).
type readRange struct{ from, to int64 }

type bodyNode struct {
	id         message.EntryID
	bytes      int64
	prev, next *bodyNode
}

// bodyCache is the §5.2 body hot cache. Only C mutates it; caller goroutines
// cold-read through coldBody and post refills via s.priority.
//
// Residency classes:
//   - the unpersisted tail (no location yet) and every entry on the active
//     leaf path are never evicted: projectHistory, compaction and ResolveCut
//     read them synchronously on C, and Navigate relies on that invariant;
//   - confirmed off-path bodies within the budget live in the byte LRU;
//   - a body larger than the whole budget is never cached, only streamed;
//   - held bodies were refilled by residentPath for a pending Navigate/Branch
//     and are reconciled by the next path sync.
//
// The compact index (locations, cut facts, flags, children, path) is kept for
// every entry and never holds body content.
type bodyCache struct {
	limit  int64
	reader journal.Reader // live Reader; C installs it from the writer's attach command

	loc   map[message.EntryID]bodyLocation
	facts map[message.EntryID]*cutFacts
	flags map[message.EntryID]uint8
	held  map[message.EntryID]int64

	lru        map[message.EntryID]*bodyNode
	head, tail *bodyNode // oldest / newest evictable body
	bytes      int64     // evictable resident bytes
	evictions  uint64

	// children indexes advancing children by physical position; scanned is
	// the prefix of c.history already indexed.
	children map[message.EntryID][]int
	scanned  int
	// path is the active leaf chain root→leaf; pathPos maps id→position.
	path    []message.EntryID
	pathPos map[message.EntryID]int
	leaf    message.EntryID
	// adopted is set once the first path sync ran with a live Reader: until
	// then located bodies (the prefix loaded at open) are not admitted.
	adopted bool

	readMu sync.Mutex
	reads  []readRange // most recent cold reads, for diagnostics and tests
}

// locate records the journal range of a confirmed entry. Only C calls it.
func (b *bodyCache) locate(id message.EntryID, loc bodyLocation) {
	if b.loc == nil {
		b.loc = make(map[message.EntryID]bodyLocation)
	}
	b.loc[id] = loc
}

func (b *bodyCache) budget() int64 {
	if b.limit > 0 {
		return b.limit
	}
	return defaultBodyCacheLimit
}

func (b *bodyCache) onPath(id message.EntryID) bool {
	_, ok := b.pathPos[id]
	return ok
}

func (b *bodyCache) lruPush(id message.EntryID, n int64) {
	if b.lru == nil {
		b.lru = make(map[message.EntryID]*bodyNode)
	}
	node := &bodyNode{id: id, bytes: n, prev: b.tail}
	if b.tail != nil {
		b.tail.next = node
	} else {
		b.head = node
	}
	b.tail = node
	b.lru[id] = node
	b.bytes += n
}

func (b *bodyCache) lruRemove(id message.EntryID) {
	node, ok := b.lru[id]
	if !ok {
		return
	}
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		b.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		b.tail = node.prev
	}
	delete(b.lru, id)
	b.bytes -= node.bytes
}

func (b *bodyCache) lruTouch(id message.EntryID) {
	node, ok := b.lru[id]
	if !ok || node == b.tail {
		return
	}
	b.lruRemove(id)
	b.lruPush(id, node.bytes)
}

func (b *bodyCache) logRead(from, to int64) {
	b.readMu.Lock()
	if b.reads == nil {
		b.reads = make([]readRange, 0, 64)
	}
	if len(b.reads) == cap(b.reads) {
		copy(b.reads, b.reads[1:])
		b.reads = b.reads[:len(b.reads)-1]
	}
	b.reads = append(b.reads, readRange{from: from, to: to})
	b.readMu.Unlock()
}

func (b *bodyCache) readLog() []readRange {
	b.readMu.Lock()
	defer b.readMu.Unlock()
	return slices.Clone(b.reads)
}

// bodyConfirmed records the journal location of a written entry once its
// line is appended and synced, then admits an off-path body into the LRU.
// Only C calls it, from the write completion.
func (c *coordinator) bodyConfirmed(id message.EntryID, loc bodyLocation) {
	loc.hasBody = c.history[c.index[id]].Message != nil
	c.s.bodies.locate(id, loc)
	c.syncPath()
	c.admitBody(id)
}

// admitBody makes a located, resident body that is off the active path
// evictable. Idempotent: a body already tracked by the LRU is left alone.
func (c *coordinator) admitBody(id message.EntryID) {
	b := &c.s.bodies
	loc, ok := b.loc[id]
	if !ok || !loc.hasBody || b.onPath(id) {
		return
	}
	if _, tracked := b.lru[id]; tracked {
		return
	}
	c.cacheBody(c.index[id], loc)
}

// evictBody drops the body of c.history[i] and keeps its compact index record.
func (c *coordinator) evictBody(i int) {
	b := &c.s.bodies
	id := c.history[i].ID
	c.factsOf(i)
	c.history[i].Message = nil
	b.lruRemove(id)
	b.evictions++
}

// cacheBody admits a confirmed off-path body into the LRU, or drops it at
// once when it exceeds the whole budget (streamed on demand, never cached).
// Without a live Reader nothing is dropped: the body stays resident until the
// writer attaches and a path sync admits it.
func (c *coordinator) cacheBody(i int, loc bodyLocation) {
	b := &c.s.bodies
	if b.reader == nil {
		return
	}
	if loc.length > b.budget() {
		c.evictBody(i)
		return
	}
	b.lruPush(c.history[i].ID, loc.length)
	c.trimBodies()
}

func (c *coordinator) trimBodies() {
	b := &c.s.bodies
	if b.reader == nil {
		return
	}
	for b.bytes > b.budget() && b.head != nil {
		c.evictBody(c.index[b.head.id])
	}
}

// bodyRefill installs a cold-read body on C. Held refills (Navigate/Branch)
// are never evicted until the next path sync; plain refills re-enter the LRU.
func (c *coordinator) bodyRefill(id message.EntryID, m *message.Message, hold bool) {
	b := &c.s.bodies
	i := c.index[id]
	if c.history[i].Message == nil {
		c.history[i].Message = m
	} else if !hold {
		b.lruTouch(id)
		return
	}
	if hold {
		b.lruRemove(id)
		if b.held == nil {
			b.held = make(map[message.EntryID]int64)
		}
		b.held[id] = b.loc[id].length
		return
	}
	c.admitBody(id)
}

func (c *coordinator) syncCutIndex() {
	b := &c.s.bodies
	if b.children == nil {
		b.children = make(map[message.EntryID][]int)
	}
	for i := b.scanned; i < len(c.history); i++ {
		if e := &c.history[i]; e.Advance {
			b.children[e.ParentID] = append(b.children[e.ParentID], i)
		}
	}
	b.scanned = len(c.history)
}

// leafChain returns the root→leaf chain of leaf, or nothing when an ancestor
// is unknown or the chain cycles (mirroring history.Graph.Path).
func (c *coordinator) leafChain(leaf message.EntryID) ([]message.EntryID, map[message.EntryID]int) {
	var rev []message.EntryID
	for cur := leaf; cur != ""; {
		if len(rev) > len(c.history) {
			return nil, nil
		}
		i, ok := c.index[cur]
		if !ok {
			return nil, nil
		}
		rev = append(rev, cur)
		cur = c.history[i].ParentID
	}
	path := make([]message.EntryID, len(rev))
	pos := make(map[message.EntryID]int, len(rev))
	for k, id := range rev {
		path[len(rev)-1-k] = id
		pos[id] = len(rev) - 1 - k
	}
	return path, pos
}

// syncPath maintains the active leaf chain and the children index: bodies that
// left the path become evictable, bodies that joined it are pinned again, and
// held refills are reconciled. A pure append extends the chain in O(1); a
// Navigate recomputes it in O(depth). The first sync with a live Reader also
// adopts the located prefix loaded at open, oldest first.
func (c *coordinator) syncPath() {
	b := &c.s.bodies
	c.syncCutIndex()
	leaf := c.stamp.View.Leaf
	defer c.trimBodies()
	settled := len(b.held) == 0 && (b.adopted || b.reader == nil)
	if leaf == b.leaf {
		if settled {
			return
		}
	} else if settled && len(b.path) > 0 {
		if i, ok := c.index[leaf]; ok && c.history[i].ParentID == b.leaf {
			b.path = append(b.path, leaf)
			b.pathPos[leaf] = len(b.path) - 1
			b.leaf = leaf
			return
		}
	}
	old := b.path
	path, pos := c.leafChain(leaf)
	b.path, b.pathPos, b.leaf = path, pos, leaf
	for _, id := range path {
		b.lruRemove(id) // joiners are path-pinned, never LRU-tracked
	}
	for _, id := range old {
		c.admitBody(id) // leavers become evictable
	}
	for id := range b.held {
		delete(b.held, id)
		c.admitBody(id)
	}
	if !b.adopted && b.reader != nil {
		b.adopted = true
		for i := range c.history {
			c.admitBody(c.history[i].ID)
		}
	}
}

func (c *coordinator) factsOf(i int) *cutFacts {
	b := &c.s.bodies
	id := c.history[i].ID
	if f, ok := b.facts[id]; ok {
		return f
	}
	f := factsOfBody(c.history[i].Message)
	if b.facts == nil {
		b.facts = make(map[message.EntryID]*cutFacts)
	}
	b.facts[id] = &f
	return &f
}

const (
	canNavigateFlag = 1 << iota
	canBranchFlag
	canForkFlag
)

// cutFlags reports history.ResolveCut's Navigate/Branch/Fork validity for
// c.history[i] from the compact index. Entries are immutable and parents
// precede children, so the result is fixed once the entry exists: it is
// computed once per entry instead of rebuilding the graph on every read.
func (c *coordinator) cutFlags(i int) uint8 {
	b := &c.s.bodies
	id := c.history[i].ID
	if f, ok := b.flags[id]; ok {
		return f
	}
	var flags uint8
	if e := &c.history[i]; e.Advance {
		if c.factsOf(i).user {
			if c.pathClosed(e.ParentID) {
				flags |= canNavigateFlag | canBranchFlag
			}
		} else if c.pathClosed(id) {
			flags |= canNavigateFlag
		}
		if c.pathClosed(id) {
			flags |= canForkFlag
		}
	}
	if b.flags == nil {
		b.flags = make(map[message.EntryID]uint8)
	}
	b.flags[id] = flags
	return flags
}

// pathClosed mirrors the ancestor validation of history.ResolveCut for x:
// every link advances, only messages (or visible job notes) advance, and every
// Call on the chain is paired with a Result of the same batch.
func (c *coordinator) pathClosed(x message.EntryID) bool {
	if x == "" {
		return true
	}
	var chain []int
	for cur := x; cur != ""; {
		if len(chain) > len(c.history) {
			return false
		}
		i, ok := c.index[cur]
		if !ok {
			return false
		}
		chain = append(chain, i)
		cur = c.history[i].ParentID
	}
	results := map[uint64]map[message.CallID]int{}
	for _, i := range chain {
		e := &c.history[i]
		if !e.Advance {
			return false
		}
		if e.Type != "message" {
			continue
		}
		if f := c.factsOf(i); f.isResult {
			if results[e.Batch] == nil {
				results[e.Batch] = map[message.CallID]int{}
			}
			results[e.Batch][f.resultFor]++
		}
	}
	for _, i := range chain {
		e := &c.history[i]
		if e.Type != "message" && !(e.Type == "note" && e.Source == "job_result" && e.ModelVisible) {
			return false
		}
		f := c.factsOf(i)
		if len(f.calls) == 0 {
			continue
		}
		want := make(map[message.CallID]int, len(f.calls))
		for _, id := range f.calls {
			want[id]++
		}
		got := results[e.Batch]
		if len(want) != len(got) {
			return false
		}
		for id, n := range want {
			if got[id] != n {
				return false
			}
		}
	}
	return true
}

func (c *coordinator) childCount(id message.EntryID, rev uint64) int {
	list := c.s.bodies.children[id]
	return sort.Search(len(list), func(k int) bool { return uint64(list[k]) >= rev })
}

// onPathOf reports whether id lies on the ancestor chain of leaf. Paging
// tokens and views carry the PathEpoch they were captured at, so a leaf that
// is still valid is the active leaf or one of its ancestors.
func (c *coordinator) onPathOf(id, leaf message.EntryID) bool {
	if leaf == "" {
		return false
	}
	pos := c.s.bodies.pathPos
	bound, ok := pos[leaf]
	if !ok {
		return false
	}
	p, ok := pos[id]
	return ok && p <= bound
}

// fillPlan tells a caller goroutine which captured bodyless entries to
// cold-read (locs, valid only in gen) and which were refilled since the
// capture (resident, returned by C directly).
type fillPlan struct {
	gen      string
	locs     map[message.EntryID]bodyLocation
	resident map[message.EntryID]*message.Message
}

func (c *coordinator) planFill(ids []message.EntryID) fillPlan {
	b := &c.s.bodies
	var p fillPlan
	for _, id := range ids {
		i := c.index[id]
		if m := c.history[i].Message; m != nil {
			if p.resident == nil {
				p.resident = make(map[message.EntryID]*message.Message)
			}
			cp := m.Clone()
			p.resident[id] = &cp
			continue
		}
		loc, ok := b.loc[id]
		if !ok || !loc.hasBody {
			continue // never had a body, or still unpersisted (hence resident)
		}
		if p.locs == nil {
			p.locs = make(map[message.EntryID]bodyLocation)
			p.gen = c.stamp.View.Generation
		}
		p.locs[id] = loc
	}
	return p
}

func coldReadErr(err error) error {
	switch {
	case errors.Is(err, journal.ErrConflict):
		return session.ErrStale
	case errors.Is(err, io.ErrClosedPipe):
		return session.ErrClosed
	}
	return err
}

// coldBody reads the body of entry id through Reader.ReadRange on the caller
// goroutine, exactly over its recorded range, and logs that range. A
// cross-generation location, a reader conflict or a line that is not the
// expected entry surfaces as session.ErrStale.
func (s *Session) coldBody(ctx context.Context, gen string, id message.EntryID, loc bodyLocation) (*message.Message, error) {
	if loc.pos.Generation != gen {
		return nil, session.ErrStale
	}
	stream, err := s.bodies.reader.ReadRange(ctx, loc.pos, loc.length)
	if err != nil {
		return nil, coldReadErr(err)
	}
	data, err := io.ReadAll(io.LimitReader(stream, loc.length))
	closeErr := stream.Close()
	if err != nil {
		return nil, coldReadErr(err)
	}
	if closeErr != nil {
		return nil, coldReadErr(closeErr)
	}
	s.bodies.logRead(loc.pos.Offset, loc.pos.Offset+loc.length)
	if int64(len(data)) != loc.length {
		return nil, session.ErrStale
	}
	e, err := history.DecodeEntry(bytes.TrimSpace(data))
	if err != nil {
		return nil, err
	}
	if e.ID != id {
		return nil, session.ErrStale
	}
	return e.Message, nil
}

func (s *Session) completeFill(ctx context.Context, plan fillPlan) (map[message.EntryID]*message.Message, error) {
	out := plan.resident
	if len(plan.locs) == 0 {
		return out, nil
	}
	if out == nil {
		out = make(map[message.EntryID]*message.Message, len(plan.locs))
	}
	for id, loc := range plan.locs {
		m, err := s.coldBody(ctx, plan.gen, id, loc)
		if err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, nil
}

// postBodies hands cold-read bodies to C. Held refills stay resident until the
// next path sync; plain refills re-enter the LRU after a path sync, so an
// entry the leaf moved onto is never evictable.
func (s *Session) postBodies(ctx context.Context, msgs map[message.EntryID]*message.Message, hold bool) error {
	select {
	case s.priority <- func(c *coordinator) {
		c.syncPath()
		for id, m := range msgs {
			c.bodyRefill(id, m, hold)
		}
	}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
		return session.ErrClosed
	}
}

// resident makes the listed entries' bodies resident on C before the caller
// posts a state change that reads them: each evicted body is cold-read here
// and posted back as held. A failed read fails the operation instead of
// letting C see a bodyless entry.
func (s *Session) resident(ctx context.Context, ids []message.EntryID) error {
	plan, err := call(ctx, s, func(c *coordinator) (fillPlan, error) { return c.planFill(ids), nil })
	if err != nil || len(plan.locs) == 0 {
		return err
	}
	msgs, err := s.completeFill(ctx, plan)
	if err != nil {
		return err
	}
	return s.postBodies(ctx, msgs, true)
}

// residentPath makes the cut target and its whole ancestor chain resident
// before a Navigate/Branch: the draft text comes from the target's Message and
// the new leaf's path is read by projectHistory, compaction and ResolveCut on
// C afterwards.
func (s *Session) residentPath(ctx context.Context, target message.EntryID) error {
	ids, err := call(ctx, s, func(c *coordinator) ([]message.EntryID, error) {
		path, _ := c.leafChain(target)
		return path, nil
	})
	if err != nil {
		return err
	}
	return s.resident(ctx, ids)
}

// residentEntry makes one entry's body resident before a C-side read of it.
func (s *Session) residentEntry(ctx context.Context, id message.EntryID) error {
	return s.resident(ctx, []message.EntryID{id})
}

// completeItems finishes a captured page on the caller goroutine: evicted
// bodies are cold-read, returned items own their bodies, and bodies within
// the budget are posted back so they become hot again.
func (s *Session) completeItems(ctx context.Context, plan fillPlan, items []session.HistoryItem) error {
	if len(plan.locs) == 0 && len(plan.resident) == 0 {
		return nil
	}
	msgs, err := s.completeFill(ctx, plan)
	if err != nil {
		return err
	}
	for i := range items {
		if m, ok := msgs[items[i].ID]; ok && m != nil {
			items[i].Message = m
		}
	}
	if len(plan.locs) == 0 {
		return nil
	}
	clones := make(map[message.EntryID]*message.Message, len(plan.locs))
	for id := range plan.locs {
		cp := msgs[id].Clone()
		clones[id] = &cp
	}
	_ = s.postBodies(ctx, clones, false)
	return nil
}

// fillItems completes the evicted bodies of a captured copy on the caller
// goroutine. Nothing enters the cache: a whole-history copy must not pin the
// budget (§5.2).
func (s *Session) fillItems(ctx context.Context, items []session.HistoryItem) ([]session.HistoryItem, error) {
	ids := make([]message.EntryID, 0, len(items))
	for i := range items {
		if items[i].Message == nil {
			ids = append(ids, items[i].ID)
		}
	}
	plan, err := call(ctx, s, func(c *coordinator) (fillPlan, error) { return c.planFill(ids), nil })
	if err != nil {
		return nil, err
	}
	msgs, err := s.completeFill(ctx, plan)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if m, ok := msgs[items[i].ID]; ok && m != nil {
			items[i].Message = m
		}
	}
	return items, nil
}

// fillEntries is fillItems for codec entries (tree copies).
func (s *Session) fillEntries(ctx context.Context, entries []history.Entry) ([]history.Entry, error) {
	ids := make([]message.EntryID, 0, len(entries))
	for i := range entries {
		if entries[i].Message == nil {
			ids = append(ids, entries[i].ID)
		}
	}
	plan, err := call(ctx, s, func(c *coordinator) (fillPlan, error) { return c.planFill(ids), nil })
	if err != nil {
		return nil, err
	}
	msgs, err := s.completeFill(ctx, plan)
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if m, ok := msgs[entries[i].ID]; ok && m != nil {
			entries[i].Message = m
		}
	}
	return entries, nil
}
