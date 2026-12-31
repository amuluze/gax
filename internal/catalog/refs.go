package catalog

import (
	"context"
	"sync"
	"time"

	"github.com/amu/gax/sdk/model"
)

func retireLeaseMap(m map[string]*providerLease) {
	if len(m) == 0 {
		return
	}
	for _, l := range m {
		if l != nil {
			l.retire()
		}
	}
}

// CloseOwned retires all current Runtime-owned factory provider leases and waits
// for idle ones to close (and active ones to release then close) within ctx.
// Borrowed Options.Providers bindings are never part of lease maps.
func (c *Catalog) CloseOwned(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	leases := c.leases
	c.leases = map[string]*providerLease{}
	c.mu.Unlock()
	dones := make([]<-chan struct{}, 0, len(leases))
	for _, l := range leases {
		if l != nil {
			dones = append(dones, l.retire())
		}
	}
	for _, d := range dones {
		select {
		case <-d:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// discardProvider retires a factory-created provider that was never published.
// ManagedProvider instances release their resources in the background.
func discardProvider(p model.Provider) {
	if p == nil {
		return
	}
	newProviderLease(p).retire()
}

// providerLease tracks active borrows of one Runtime-owned factory Provider
// instance. Retirement stops future catalog routing; already-issued references
// (in-flight Generate) finish before ManagedProvider.Close runs once.
type providerLease struct {
	prov model.Provider

	mu      sync.Mutex
	active  int
	retired bool
	closing bool
	closed  bool
	done    chan struct{}
}

func newProviderLease(p model.Provider) *providerLease {
	return &providerLease{prov: p, done: make(chan struct{})}
}

func (l *providerLease) begin() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.closing {
		return false
	}
	l.active++
	return true
}

func (l *providerLease) end() {
	l.mu.Lock()
	if l.active > 0 {
		l.active--
	}
	shouldClose := l.retired && l.active == 0 && !l.closing && !l.closed
	if shouldClose {
		l.closing = true
	}
	l.mu.Unlock()
	if shouldClose {
		go l.closeNow()
	}
}

// retire marks lease closed for new borrows; returns a channel closed after
// underlying Close completes (or immediately once already closed).
func (l *providerLease) retire() <-chan struct{} {
	l.mu.Lock()
	l.retired = true
	shouldClose := l.active == 0 && !l.closing && !l.closed
	if shouldClose {
		l.closing = true
	}
	l.mu.Unlock()
	if shouldClose {
		go l.closeNow()
	}
	return l.done
}

func (l *providerLease) closeNow() {
	if mp, ok := l.prov.(model.ManagedProvider); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		done := make(chan struct{})
		go func() {
			defer func() { _ = recover() }()
			_ = mp.Close(ctx)
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
		}
		cancel()
	}
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	close(l.done)
}

// leaseProvider wraps factory-owned Provider with borrow refcounting.
type leaseProvider struct{ lease *providerLease }

func (p *leaseProvider) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	if !p.lease.begin() {
		return model.Final{}, &model.Error{Category: model.ErrorModelUnavailable, Replayable: false}
	}
	defer p.lease.end()
	return p.lease.prov.Generate(ctx, req, emit)
}
