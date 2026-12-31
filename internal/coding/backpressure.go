package coding

import (
	"context"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/session"
)

// defaultWriteQueueLimit is the go-kernel §5.2 per-session log write queue cap,
// metered in serialized bytes.
const defaultWriteQueueLimit = 8 << 20

// writeEnvelopeBytes bounds the per-write meta/manifest envelope that is not
// part of the encoded log line; entry lines are metered exactly.
const writeEnvelopeBytes = 2048

func (s *Session) writeQueueLimitBytes() int64 {
	if s.cfg.WriteQueueLimit > 0 {
		return s.cfg.WriteQueueLimit
	}
	return defaultWriteQueueLimit
}

func (s *Session) dispatchIsPaused() bool {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	return s.dispatchPaused
}

// waitDispatch blocks a worker goroutine (never C) while the session write
// queue is at its byte limit. It honours ctx and session shutdown; the control
// plane is unaffected because C never waits here.
func (s *Session) waitDispatch(ctx context.Context) error {
	for {
		s.dispatchMu.Lock()
		paused, ch := s.dispatchPaused, s.dispatchResume
		s.dispatchMu.Unlock()
		if !paused {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return session.ErrClosed
		}
	}
}

func (c *coordinator) addWriteBytes(n int64) {
	if n == 0 {
		return
	}
	c.s.writeBytes.Add(n)
	c.refreshDispatchPause()
}

func (c *coordinator) subWriteBytes(n int64) {
	if n == 0 {
		return
	}
	c.s.writeBytes.Add(-n)
	c.refreshDispatchPause()
}

// refreshDispatchPause publishes the pause state from the metered queue bytes.
// Only C calls it; workers observe it through waitDispatch.
func (c *coordinator) refreshDispatchPause() {
	s := c.s
	over := s.writeBytes.Load() >= s.writeQueueLimitBytes()
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	switch {
	case over && !s.dispatchPaused:
		s.dispatchPaused = true
		s.dispatchResume = make(chan struct{})
	case !over && s.dispatchPaused:
		s.dispatchPaused = false
		close(s.dispatchResume)
		s.dispatchResume = nil
	}
}

// writePayload pre-encodes the log line so the queue is metered in serialized
// bytes and the writer never encodes twice. Entries are immutable once appended
// to c.history, so freezing the bytes at enqueue equals encoding at write time;
// an encode failure leaves line nil so the writer still reports it.
func writePayload(item *session.HistoryItem, raw *history.Entry) (line []byte, n int64) {
	switch {
	case raw != nil:
		if b, err := history.EncodeEntry(*raw); err == nil {
			line = append(b, '\n')
		}
	case item != nil:
		if b, err := encode(*item); err == nil {
			line = b
		}
	}
	if line != nil {
		n = int64(len(line))
	}
	return line, n + writeEnvelopeBytes
}
