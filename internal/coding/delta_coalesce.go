package coding

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

// go-kernel §5.2 / §6: high-frequency EventMessage text fragments of one model
// request are merged per (turn, attempt, block) and flushed once per window or
// byte budget. Every other event is a non-mergeable boundary: C publishes the
// buffered text first (flushActiveDelta), so no EventMessage straddles a
// boundary and a Seq is never rewritten once published.
const (
	deltaFlushWindow = 16 * time.Millisecond
	deltaFlushBytes  = 512
)

// deltaStream is the merge key of a text fragment: fragments of different
// blocks or kinds never share one event.
type deltaStream struct {
	block int
	kind  string
}

// deltaBatch is one merged EventMessage swapped out of the open buffer.
type deltaBatch struct {
	key  deltaStream
	text string
}

// deltaCoalescer buffers the text fragments of one model request on the
// request goroutine; only C publishes them. co.mu guards pure memory: a
// worker never holds it across a channel operation, a clock read or a timer
// callback body, so C can swap the buffer out without waiting on a worker
// parked on s.priority.
type deltaCoalescer struct {
	s       *Session
	ctx     context.Context
	r       *run
	gen     uint64
	turn    uint64
	now     func() time.Time
	drain   command // worker signal: publish the sealed batches
	release command // request end: publish the tail, then drop C's registration

	mu     sync.Mutex
	open   strings.Builder // accumulating batch
	key    deltaStream     // stream of the open batch
	start  time.Time       // window start of the open batch
	window uint64          // generation of the armed timer; a stale callback is a no-op
	timer  *time.Timer
	sealed []deltaBatch // swapped out, awaiting C in order
	closed bool
}

func (s *Session) newDeltaCoalescer(ctx context.Context, r *run, gen, turn uint64) *deltaCoalescer {
	co := &deltaCoalescer{s: s, ctx: ctx, r: r, gen: gen, turn: turn, now: s.cfg.Now}
	co.drain = func(c *coordinator) { c.flushDelta(co, false) }
	co.release = func(c *coordinator) {
		c.flushDelta(co, true)
		if c.activeDelta == co {
			c.activeDelta = nil
		}
	}
	return co
}

// emit merges d into the open batch. A fragment of another block or kind, an
// elapsed window or a full byte budget seals the batch first; a non-text delta
// is sealed alone, so the published stream is the same text in the same order
// as unmerged deltas. Each seal is handed to C after co.mu is released.
func (co *deltaCoalescer) emit(d model.Delta) error {
	if err := co.ctx.Err(); err != nil {
		return err
	}
	now, key := co.now(), deltaStream{block: d.Block, kind: d.Kind}
	co.mu.Lock()
	merge := !co.closed && d.Fragment != "" && (d.Kind == "text" || d.Kind == "reasoning")
	if merge {
		if co.open.Len() > 0 && (co.key != key || now.Sub(co.start) >= deltaFlushWindow) {
			co.sealOpenLocked()
		}
		if co.open.Len() == 0 {
			co.key, co.start = key, now
			co.window++
			window := co.window
			co.timer = time.AfterFunc(deltaFlushWindow, func() { co.expire(window) })
		}
		co.open.WriteString(d.Fragment)
		if co.open.Len() >= deltaFlushBytes {
			co.sealOpenLocked()
		}
	} else {
		co.sealOpenLocked()
		co.sealed = append(co.sealed, deltaBatch{key: key, text: d.Fragment})
	}
	pending := len(co.sealed) > 0
	co.mu.Unlock()
	if pending {
		co.signal(co.drain)
	}
	return nil
}

// expire is the window timer: it seals the batch it was armed for; a callback
// that outlived its batch (already sealed, re-armed or closed) does nothing.
func (co *deltaCoalescer) expire(window uint64) {
	co.mu.Lock()
	if co.closed || window != co.window || co.open.Len() == 0 {
		co.mu.Unlock()
		return
	}
	co.sealOpenLocked()
	co.mu.Unlock()
	co.signal(co.drain)
}

// flush seals the open batch now; a retry's reset is a boundary, so the
// previous attempt's tail never survives into the next one.
func (co *deltaCoalescer) flush() {
	co.mu.Lock()
	co.sealOpenLocked()
	pending := len(co.sealed) > 0
	co.mu.Unlock()
	if pending {
		co.signal(co.drain)
	}
}

// close ends the request: C publishes the tail before the caller hands the
// final back, then drops its registration. The signal ignores ctx (it may
// already be cancelled) and is bounded by session close.
func (co *deltaCoalescer) close() {
	co.mu.Lock()
	co.sealOpenLocked()
	co.closed = true
	co.mu.Unlock()
	co.signal(co.release)
}

// sealOpenLocked swaps the open batch out to sealed and disarms its timer.
func (co *deltaCoalescer) sealOpenLocked() {
	if co.timer != nil {
		co.timer.Stop()
		co.timer = nil
	}
	if co.open.Len() == 0 {
		return
	}
	co.sealed = append(co.sealed, deltaBatch{key: co.key, text: co.open.String()})
	co.open.Reset()
}

// signal hands a C command; it never runs under co.mu.
func (co *deltaCoalescer) signal(cmd command) {
	select {
	case co.s.priority <- cmd:
	case <-co.s.dispose:
	case <-co.s.done:
	}
}

// flushDelta runs on C and publishes co's sealed batches inline, sealing the
// open batch as well for a boundary or the request end (all). The swap is pure
// memory under co.mu, so C never waits on a worker parked on s.priority.
func (c *coordinator) flushDelta(co *deltaCoalescer, all bool) {
	co.mu.Lock()
	if all {
		co.sealOpenLocked()
	}
	batches := co.sealed
	co.sealed = nil
	co.mu.Unlock()
	r := co.r
	if c.active != r || !r.loopRunning || r.loopGen != co.gen || r.turn != co.turn {
		return
	}
	for _, b := range batches {
		if b.text != "" {
			r.text.WriteString(b.text)
		}
		r.version++
		r.addPreview(model.Delta{Kind: b.key.kind, Block: b.key.block, Fragment: b.text})
		c.publish(session.EventMessage, session.MessageEvent{Kind: b.key.kind, Block: b.key.block, Version: r.version, Fragment: b.text})
	}
}

// flushActiveDelta is the §6 boundary hook on C: before a non-mergeable event
// is published, every fragment emitted so far is published first. Callers
// publishing EventMessage skip it, so the flush cannot recurse.
func (c *coordinator) flushActiveDelta() {
	if co := c.activeDelta; co != nil {
		c.flushDelta(co, true)
	}
}
