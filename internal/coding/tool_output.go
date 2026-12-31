package coding

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// go-kernel §5.2 tool output / completion buffer limits: a slot retains at most
// 8 MiB of output (beyond it spills to a Blob or is truncated explicitly) and
// a session reserves 32 MiB for the completions of the slots it may dispatch,
// so at most four slots are outstanding; a further slot waits on its worker
// until a completion is committed. Control messages never pass through this
// buffer.
const (
	toolOutputSlotLimit    = 8 << 20
	toolOutputSessionLimit = 32 << 20
)

// toolBlobPublishTimeout bounds the Blob publish that spills an oversized slot
// output. It runs on the slot's worker goroutine, never on C.
const toolBlobPublishTimeout = 5 * time.Second

// completionBudget is the per-session ledger of outstanding slot reservations.
type completionBudget struct {
	mu      sync.Mutex
	used    int64         // reserved bytes; guarded by mu
	resume  chan struct{} // non-nil while the budget is full; closed when a reservation frees
	waiting atomic.Int64  // workers parked in reserveCompletion
}

// reserveCompletion reserves one slot's worth of the session completion buffer
// for a slot about to be dispatched. It blocks the calling worker while the
// budget is full (the §5.2 "stop new dispatch" behaviour) and honours ctx and
// session close; C never calls it, so the control plane stays responsive.
func (s *Session) reserveCompletion(ctx context.Context) (*toolHold, error) {
	for {
		s.completionBuf.mu.Lock()
		if s.completionBuf.used+toolOutputSlotLimit <= toolOutputSessionLimit {
			s.completionBuf.used += toolOutputSlotLimit
			s.completionBuf.mu.Unlock()
			return &toolHold{releaseFn: s.releaseCompletion}, nil
		}
		ch := s.completionBuf.resume
		if ch == nil {
			ch = make(chan struct{})
			s.completionBuf.resume = ch
		}
		s.completionBuf.mu.Unlock()
		s.completionBuf.waiting.Add(1)
		var err error
		select {
		case <-ch:
		case <-ctx.Done():
			err = ctx.Err()
		case <-s.done:
			err = session.ErrClosed
		}
		s.completionBuf.waiting.Add(-1)
		if err != nil {
			return nil, err
		}
	}
}

// releaseCompletion frees one reservation and wakes every parked worker; each
// re-checks the budget under the lock, so only as many as fit proceed.
func (s *Session) releaseCompletion() {
	s.completionBuf.mu.Lock()
	s.completionBuf.used -= toolOutputSlotLimit
	ch := s.completionBuf.resume
	s.completionBuf.resume = nil
	s.completionBuf.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// completionReserved reports reserved bytes and parked workers for diagnostics.
func (s *Session) completionReserved() (used int64, waiting int64) {
	s.completionBuf.mu.Lock()
	defer s.completionBuf.mu.Unlock()
	return s.completionBuf.used, s.completionBuf.waiting.Load()
}

// boundToolOutput enforces the per-slot cap on a slot's retained output. Text
// beyond toolOutputSlotLimit is published through the Blob path as an Artifact
// the model can page through, and the model-visible Text becomes an explicit
// truncation marker (with the true byte counts) followed by a bounded head;
// without a Blob store the marker alone remains. Status is never altered, so an
// overflow neither fabricates success or failure nor drops output silently.
func (s *Session) boundToolOutput(ctx context.Context, res message.Result) message.Result {
	total := len(res.Text)
	if total <= toolOutputSlotLimit {
		return res
	}
	marker := fmt.Sprintf("[output truncated: %d bytes produced, slot limit %d", total, toolOutputSlotLimit)
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), toolBlobPublishTimeout)
	defer cancel()
	if b, err := s.publishOutputBlob(bctx, s.id, strings.NewReader(res.Text)); err == nil {
		res.Artifacts = append(res.Artifacts, b)
		marker += fmt.Sprintf("; full output in Artifacts blob %s]", b.ID)
	} else {
		marker += "; full output not retained]"
	}
	keep := toolOutputSlotLimit - len(marker) - 1
	if keep < 0 {
		keep = 0
	}
	res.Text = marker + "\n" + utf8Prefix(res.Text, keep)
	return res
}

// utf8Prefix returns the first n bytes of s cut back to a rune boundary.
func utf8Prefix(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
