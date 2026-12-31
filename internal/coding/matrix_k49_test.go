package coding

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

type failConversionMeta struct {
	journal.MemoryBackend
	fail atomic.Bool
}

func (b *failConversionMeta) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	if b.fail.Load() && len(m.Pending) == 0 && len(m.Staged) > 0 {
		return 0, errors.New("injected conversion staging failure")
	}
	return b.MemoryBackend.SaveMeta(ctx, expected, m)
}

func TestK49ConversionFailureRecoveredOnReopen(t *testing.T) {
	ctx := t.Context()
	fm := &failConversionMeta{MemoryBackend: journal.NewMemory()}
	b := &pausedStore{MemoryBackend: fm, pending: make(chan struct{}), release: make(chan struct{})}
	called := make(chan struct{}, 1)
	dir := t.TempDir()
	s, err := Open(ctx, configuration(b, providers.Demo{Started: called}), OpenOptions{CWD: dir}, func(message.SessionID) {})
	if err != nil {
		t.Fatal(err)
	}
	ctxCancel := ctx
	result := make(chan session.Receipt, 1)
	errCh := make(chan error, 1)
	go func() {
		r, err := s.Submit(ctxCancel, prompt)
		result <- r
		errCh <- err
	}()
	<-b.pending
	canceled := make(chan error, 1)
	go func() { canceled <- s.CancelAdmission(ctxCancel, prompt.ID) }()
	// Wait on the ticket's synchronized cancellation flag so the goroutine has
	// actually registered cancellation before the Pending CAS gate is released;
	// starting the goroutine alone is only an invocation, not a linearization point.
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.gate.Lock()
		tk := s.tickets[prompt.ID]
		marked := tk != nil && tk.canceled
		s.gate.Unlock()
		if marked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("CancelAdmission did not mark ticket before CAS release")
		}
		runtime.Gosched()
	}
	fm.fail.Store(true)
	close(b.release)
	if err := <-canceled; err == nil {
		// The receipt may carry the conversion write error; either way CancelAdmission
		// must reflect the conversion failure explicitly.
		t.Fatal("CancelAdmission swallowed conversion failure")
	}
	r := <-result
	submitErr := <-errCh
	if r.Disposition != session.Rejected || r.Reason != "admission_canceled" {
		t.Fatalf("receipt = %+v", r)
	}
	if submitErr == nil {
		t.Fatal("Submit did not surface conversion failure")
	}
	if len(called) != 0 {
		t.Fatal("model started after canceled admission")
	}
	snap, _ := s.Snapshot(ctx)
	if snap.LastRun != nil || snap.SaveErr == "" {
		t.Fatalf("snapshot = %+v", snap)
	}
	id := s.ID()
	if err := s.Close(ctx); err == nil {
		t.Fatal("Close must retain the pending save error")
	}
	// Reopen reconciles the persisted Pending record into exactly one staged input.
	fm.fail.Store(false)
	cfg2 := configuration(fm, providers.Demo{Started: called})
	re, err := Open(ctx, cfg2, OpenOptions{CWD: dir, Resume: id}, func(message.SessionID) {})
	if err != nil {
		t.Fatal(err)
	}
	defer re.Close(context.Background())
	rs, err := re.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs.Staged) != 1 || rs.Staged[0].Text != prompt.Text || rs.Staged[0].InputID != r.InputID || len(called) != 0 {
		t.Fatalf("reopened staged = %+v called=%d", rs.Staged, len(called))
	}
	if len(rs.Pending) != 0 {
		t.Fatalf("pending not reconciled: %+v", rs.Pending)
	}
}
