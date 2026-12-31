package ui

import (
	"sync"
	"testing"
)

type fakePoster struct {
	mu     sync.Mutex
	queue  []func()
	closed bool
	calls  int
}

func (f *fakePoster) post(fn func()) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.closed {
		return false
	}
	f.queue = append(f.queue, fn)
	return true
}

func (f *fakePoster) drain() {
	for {
		f.mu.Lock()
		if len(f.queue) == 0 {
			f.mu.Unlock()
			return
		}
		fn := f.queue[0]
		f.queue = f.queue[1:]
		f.mu.Unlock()
		fn()
	}
}

func (f *fakePoster) pendingCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queue)
}

func TestUIDeliveryFixedSlotsAtMostOneInFlightAndLatestWithinBarrier(t *testing.T) {
	fp := &fakePoster{}
	d := NewUIDelivery(fp.post, "stream", "terminal")
	applied := []string{}
	apply := func(v any) { applied = append(applied, v.(string)) }

	for i := 0; i < 200; i++ {
		if !d.PostLatest("stream", string(rune('a'+i%26)), apply) {
			t.Fatal("PostLatest failed")
		}
	}
	if got := d.InFlight("stream"); got != 1 {
		t.Fatalf("in-flight closures = %d, want 1", got)
	}
	if got := fp.pendingCount(); got != 1 {
		t.Fatalf("queued closures = %d, want 1", got)
	}
	fp.drain()
	if len(applied) != 1 {
		t.Fatalf("200 merged updates applied %d times, want 1", len(applied))
	}
	if d.InFlight("stream") != 0 {
		t.Fatal("inflight should clear after apply")
	}
	// Unregistered slot rejected.
	if d.PostLatest("unknown", "x", apply) {
		t.Fatal("unregistered slot must be rejected")
	}
	_ = d
}

func TestUIDeliveryReleaseInvalidatesLateClosuresAndPostFalseStopsPump(t *testing.T) {
	fp := &fakePoster{}
	d := NewUIDelivery(fp.post, "s")
	called := 0
	d.PostLatest("s", 1, func(any) { called++ })
	d.Post(func() { called++ })
	d.Release()
	fp.drain()
	if called != 0 {
		t.Fatalf("late closures ran after Release: %d", called)
	}
	if d.Post(func() {}) || d.PostLatest("s", 2, func(any) {}) {
		t.Fatal("Post must return false after Release")
	}

	// Engine closed -> post returns false -> delivery closes (pump exit signal).
	fp.closed = true
	d2 := NewUIDelivery(fp.post, "s")
	if d2.Post(func() {}) {
		t.Fatal("Post should fail when engine post returns false")
	}
	if !d2.IsClosed() {
		t.Fatal("delivery must be closed after engine post false")
	}
	if d2.PostLatest("s", 1, func(any) {}) {
		t.Fatal("PostLatest must fail after closed")
	}
}

func TestK18Stream10Approval11Stream12BarrierAndPostOrder(t *testing.T) {
	fp := &fakePoster{}
	d := NewUIDelivery(fp.post, "stream")
	var order []string

	// Stream block 10 delivered first via PostLatest within its barrier.
	d.PostLatest("stream", "block10", func(v any) { order = append(order, v.(string)) })
	fp.drain()

	// Approval 11 is a non-droppable barrier: advance barrier and Post ordered approval.
	d.BeginBarrier()
	d.Post(func() { order = append(order, "approval11") })
	// Stream block 12 arrives in the new barrier before approval closure pumped.
	d.PostLatest("stream", "block12", func(v any) { order = append(order, v.(string)) })
	fp.drain()

	if len(order) != 3 || order[0] != "block10" || order[1] != "approval11" || order[2] != "block12" {
		t.Fatalf("order = %v, want [block10 approval11 block12]", order)
	}

	// If block10 is still queued when barrier advances, it must never cross the barrier after approval,
	// and approval11 must never be dropped or merged.
	fp2 := &fakePoster{}
	d2 := NewUIDelivery(fp2.post, "stream")
	var order2 []string
	d2.PostLatest("stream", "block10", func(v any) { order2 = append(order2, v.(string)) }) // not pumped yet
	d2.BeginBarrier()
	d2.Post(func() { order2 = append(order2, "approval11") })
	d2.PostLatest("stream", "block12", func(v any) { order2 = append(order2, v.(string)) })
	fp2.drain()
	if len(order2) != 2 || order2[0] != "approval11" || order2[1] != "block12" {
		t.Fatalf("stale barrier must not cross: got %v, want [approval11 block12]", order2)
	}
}
