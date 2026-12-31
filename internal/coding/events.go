package coding

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

const (
	maxEventBytes     = 256 << 10
	historyEventLimit = 1024
	historyByteLimit  = 4 << 20
	liveEventLimit    = 256
	liveByteLimit     = 1 << 20
)

// C is the only publisher. Subscriptions are independent cursors into one
// immutable ring, so neither replay nor a stalled reader needs a delivery worker.
type eventLog struct {
	mu            sync.Mutex
	ring          [historyEventLimit]*loggedEvent
	evicted, tail uint64 // retained interval (evicted, tail]
	bytes         int
	written       uint64 // cumulative encoded bytes, including evicted events
	changed       chan struct{}
	closed        bool
}

type loggedEvent struct {
	event session.Event
	size  int
}

type eventSubscription struct {
	log   *eventLog
	after uint64
	// Live backlog starts at the registration cut, not the replay cursor.
	liveSeq, liveBytes uint64
	done               chan struct{}
	err                error
}

func (l *eventLog) subscribe(after uint64) (session.Subscription, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, session.ErrClosed
	}
	if after < l.evicted {
		return nil, session.ErrGap
	}
	return &eventSubscription{
		log: l, after: after, liveSeq: l.tail, liveBytes: l.written, done: make(chan struct{}),
	}, nil
}

func (l *eventLog) publish(e session.Event) {
	e = cloneEvent(e)
	size := eventSize(e)
	if size > maxEventBytes {
		ref := session.ReferenceEvent{Original: e.Kind}
		switch p := e.Payload.(type) {
		case session.MessageEvent:
			ref.Entry = p.Entry
		case session.HistoryEvent:
			ref.Entry = p.EntryID
		case session.InteractionEvent:
			ref.RequestID = p.Interaction.ID
		}
		e.Kind, e.Payload = session.EventReference, ref
		size = eventSize(e)
	}
	item := &loggedEvent{event: e, size: size}
	l.mu.Lock()
	defer l.mu.Unlock()
	for l.tail > l.evicted && (l.tail-l.evicted == historyEventLimit || l.bytes+size > historyByteLimit) {
		l.evicted++
		i := l.evicted % historyEventLimit
		l.bytes -= l.ring[i].size
		l.ring[i] = nil
	}
	l.tail = e.Stamp.At.Seq
	l.ring[l.tail%historyEventLimit] = item
	l.bytes += size
	l.written += uint64(size)
	l.wake()
}

func eventSize(e session.Event) int {
	data, err := json.Marshal(e)
	if err != nil {
		panic(err)
	} // closed set of JSON-safe display values
	return len(data)
}

func cloneEvent(e session.Event) session.Event {
	switch p := e.Payload.(type) {
	case session.RunEvent:
		if p.Result != nil {
			result := *p.Result
			p.Result = &result
			e.Payload = p
		}
	case session.ToolEvent:
		if p.Result != nil {
			r := *p.Result
			r.Images = slices.Clone(r.Images)
			r.Artifacts = slices.Clone(r.Artifacts)
			if r.RawBlob != nil {
				b := *r.RawBlob
				r.RawBlob = &b
			}
			p.Result = &r
			e.Payload = p
		}
	case session.MessageEvent:
		if p.Final != nil {
			m := p.Final.Clone()
			m.Parts = slices.DeleteFunc(m.Parts, func(part message.Part) bool {
				switch part.(type) {
				case message.Opaque, *message.Opaque:
					return true
				}
				return false
			})
			p.Final = &m
			e.Payload = p
		}
	}
	return e
}

func (l *eventLog) wake() {
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
}

func (l *eventLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	clear(l.ring[:])
	l.wake()
}

func (s *eventSubscription) Close() error {
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	if s.err == nil {
		s.err = session.ErrClosed
		close(s.done)
	}
	return nil
}

func (s *eventSubscription) Next(ctx context.Context) (session.Event, error) {
	l := s.log
	for {
		if err := ctx.Err(); err != nil {
			return session.Event{}, err
		}
		l.mu.Lock()
		// With no reader, lag can only grow: testing at dequeue is equivalent
		// to marking overflow on publish, without walking all subscribers.
		if s.err == nil {
			switch {
			case l.closed:
				s.err = session.ErrClosed
			case s.after < l.evicted || l.tail-s.liveSeq > liveEventLimit || l.written-s.liveBytes > liveByteLimit:
				s.err = session.ErrGap
			}
		}
		if s.err != nil {
			l.mu.Unlock()
			return session.Event{}, s.err
		}
		if s.after < l.tail {
			s.after++
			item := l.ring[s.after%historyEventLimit]
			if s.after > s.liveSeq {
				s.liveSeq = s.after
				s.liveBytes += uint64(item.size)
			}
			l.mu.Unlock()
			return cloneEvent(item.event), nil
		}
		if l.changed == nil {
			l.changed = make(chan struct{})
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return session.Event{}, ctx.Err()
		case <-s.done:
			return session.Event{}, session.ErrClosed
		case <-changed:
		}
	}
}
