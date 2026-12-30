package ui

import "sync"

// UIDelivery is the K18 per-window delivery pump helper. Every callback is
// scheduled exclusively through post (in desktop wiring: target Window's
// Engine().Post), never the process-level ui.Post. PostLatest merges replaceable
// complete values only within one barrier interval on pre-registered fixed slots
// with at most one in-flight closure per slot. Release makes all queued and late
// closures no-ops. No Signal.Set is ever performed here (apply runs on UI thread).
type UIDelivery struct {
	mu       sync.Mutex
	post     func(func()) bool
	slots    map[string]*latestSlot
	barrier  uint64
	closed   bool
	released bool
}

type latestSlot struct {
	name            string
	inflight        bool
	inflightBarrier uint64
	pending         bool
	value           any
	barrier         uint64
}

// NewUIDelivery creates a delivery bound to one target window engine's Post
// method with its fixed set of PostLatest slot names pre-registered.
func NewUIDelivery(post func(func()) bool, slotNames ...string) *UIDelivery {
	d := &UIDelivery{
		post:  post,
		slots: make(map[string]*latestSlot, len(slotNames)),
	}
	for _, name := range slotNames {
		if name != "" {
			d.slots[name] = &latestSlot{name: name}
		}
	}
	return d
}

// Post schedules a non-mergeable ordered closure on the target window engine.
// Returns false and stops delivery when the engine rejects the post or the
// delivery has been released/closed.
func (d *UIDelivery) Post(apply func()) bool {
	if apply == nil {
		return false
	}
	d.mu.Lock()
	if d.closed || d.released {
		d.mu.Unlock()
		return false
	}
	d.mu.Unlock()
	ok := d.post(func() {
		d.mu.Lock()
		stopped := d.closed || d.released
		d.mu.Unlock()
		if stopped {
			return
		}
		apply()
	})
	if !ok {
		d.MarkClosed()
		return false
	}
	return true
}

// BeginBarrier advances the barrier interval. Pending PostLatest values queued
// under earlier barriers are invalidated and never applied after the barrier.
func (d *UIDelivery) BeginBarrier() {
	d.mu.Lock()
	d.barrier++
	d.mu.Unlock()
}

// Barrier returns the current barrier interval id.
func (d *UIDelivery) Barrier() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.barrier
}

// PostLatest stores a replaceable complete value into a pre-registered slot.
// At most one closure is in flight per slot; values merge only inside the same
// barrier interval. Unknown slots are rejected (returns false).
func (d *UIDelivery) PostLatest(slotName string, value any, apply func(any)) bool {
	if apply == nil {
		return false
	}
	d.mu.Lock()
	s, ok := d.slots[slotName]
	if !ok || d.closed || d.released {
		d.mu.Unlock()
		return false
	}
	// Merge only within the same barrier interval. When barrier advanced since an
	// older closure was scheduled, schedule a fresh closure in FIFO position for
	// the new barrier so it never reorders ahead of intervening Post callbacks.
	s.value = value
	s.pending = true
	s.barrier = d.barrier
	needPost := !s.inflight || s.inflightBarrier != d.barrier
	if needPost {
		s.inflight = true
		s.inflightBarrier = d.barrier
	}
	cbBarrier := s.inflightBarrier
	d.mu.Unlock()
	if needPost {
		if !d.postSlot(s, cbBarrier, apply) {
			return false
		}
	}
	return true
}

func (d *UIDelivery) postSlot(s *latestSlot, cbBarrier uint64, apply func(any)) bool {
	ok := d.post(func() {
		d.mu.Lock()
		if d.closed || d.released {
			if s.inflightBarrier == cbBarrier {
				s.pending = false
				s.inflight = false
			}
			d.mu.Unlock()
			return
		}
		// A newer barrier already owns a later closure in the queue: old closure
		// exits without touching newer pending value or inflight marker.
		if s.inflightBarrier != cbBarrier || s.barrier != cbBarrier || cbBarrier != d.barrier {
			d.mu.Unlock()
			return
		}
		v := s.value
		s.pending = false
		d.mu.Unlock()

		apply(v) // executes on the engine/UI thread; s.inflight stays true during apply

		d.mu.Lock()
		more := s.pending && s.barrier == cbBarrier && s.inflightBarrier == cbBarrier && !d.closed && !d.released
		if !more {
			s.inflight = false
		}
		d.mu.Unlock()
		if more {
			d.postSlot(s, cbBarrier, apply)
		}
	})
	if !ok {
		d.mu.Lock()
		s.pending = false
		if s.inflightBarrier == cbBarrier {
			s.inflight = false
		}
		d.closed = true
		d.mu.Unlock()
		return false
	}
	return true
}

// InFlight reports how many closures are currently scheduled/in-flight for slot
// (0 or 1 for registered slots, used by tests and diagnostics).
func (d *UIDelivery) InFlight(slotName string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, ok := d.slots[slotName]; ok && s.inflight {
		return 1
	}
	return 0
}

// Release invalidates every pending and in-flight slot closure and prevents any
// future application. Idempotent.
func (d *UIDelivery) Release() {
	d.mu.Lock()
	d.released = true
	d.closed = true
	for _, s := range d.slots {
		s.pending = false
	}
	d.mu.Unlock()
}

// MarkClosed stops all future posts (engine returned false or owner shutting down).
func (d *UIDelivery) MarkClosed() {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
}

// IsClosed reports whether delivery has stopped or been released.
func (d *UIDelivery) IsClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed || d.released
}
