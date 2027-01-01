package coding

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/providers"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

type pausedStore struct {
	journal.MemoryBackend
	pending, release chan struct{}
	syncAt, resume   chan struct{}
}

func (b *pausedStore) SaveMeta(ctx context.Context, v uint64, m journal.Meta) (uint64, error) {
	if len(m.Pending) > 0 && b.pending != nil {
		close(b.pending)
		<-b.release
	}
	return b.MemoryBackend.SaveMeta(ctx, v, m)
}

type pausedWriter struct {
	journal.Writer
	b    *pausedStore
	once sync.Once
}

func (w *pausedWriter) Sync(ctx context.Context, p journal.Position) error {
	if w.b.syncAt != nil {
		w.once.Do(func() { close(w.b.syncAt); <-w.b.resume })
	}
	return w.Writer.Sync(ctx, p)
}
func (b *pausedStore) Create(ctx context.Context, id message.SessionID, h []byte) (journal.Writer, error) {
	w, err := b.MemoryBackend.Create(ctx, id, h)
	if err != nil {
		return nil, err
	}
	return &pausedWriter{Writer: w, b: b}, nil
}
func configuration(b journal.MemoryBackend, d providers.Demo) Config {
	var n atomic.Int64
	model := session.ModelSelection{Provider: "demo", Model: "offline", TargetID: "demo/offline"}
	return Config{Now: time.Now, NewID: func(kind string) string { return fmt.Sprint(kind, n.Add(1)) }, Store: b, Runs: make(chan struct{}, 16), Loop: agent.Loop{Provider: d, Slots: make(chan struct{}, 32), MaxTurns: 64, MaxGenerates: 128, MaxTokens: 1000000}, DefaultModel: model, Models: []session.ModelSelection{model}, ApprovalFloor: session.ApprovalYolo}
}
func openTest(t *testing.T, c Config) *Session {
	t.Helper()
	s, e := Open(t.Context(), c, OpenOptions{CWD: "/demo"}, func(message.SessionID) {})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close(context.Background()) })
	return s
}

var prompt = session.Input{Route: session.Prompt, ID: "1", Text: "hello"}

func TestCancelAdmission(t *testing.T) {
	for _, phase := range []string{"before-dispatch", "pending-CAS"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				b := &pausedStore{MemoryBackend: journal.NewMemory(), pending: make(chan struct{}), release: make(chan struct{})}
				called := make(chan struct{}, 1)
				s := openTest(t, configuration(b, providers.Demo{Started: called}))
				defer s.Close(context.Background())
				if phase == "before-dispatch" {
					s.priority <- func(*coordinator) { <-b.release }
				}
				result := make(chan session.Receipt, 1)
				go func() {
					r, err := s.Submit(ctx, prompt)
					if err != nil {
						t.Error(err)
					}
					result <- r
				}()
				synctest.Wait()
				if phase == "pending-CAS" {
					<-b.pending
				}
				canceled := make(chan error, 1)
				go func() { canceled <- s.CancelAdmission(ctx, prompt.ID) }()
				synctest.Wait()
				close(b.release)
				if err := <-canceled; err != nil {
					t.Fatal(err)
				}
				r := <-result
				if r.Disposition != session.Rejected || r.Reason != "admission_canceled" || r.Run != "" {
					t.Fatal(r)
				}
				if err := s.CancelAdmission(ctx, prompt.ID); err != nil {
					t.Fatal(err)
				}
				snap, err := s.Snapshot(ctx)
				if err != nil || len(called) != 0 || snap.LastRun != nil || snap.Revision != 0 {
					t.Fatal(snap, err)
				}
				if phase == "pending-CAS" {
					if len(snap.Staged) != 1 || snap.Staged[0].InputID != r.InputID {
						t.Fatal(snap)
					}
				} else {
					if len(snap.Staged) != 0 || r.InputID != "" {
						t.Fatal(snap, r)
					}
				}
			})
		})
	}
}
func TestPendingCancel(t *testing.T) {
	ctx := t.Context()
	b := &pausedStore{MemoryBackend: journal.NewMemory(), pending: make(chan struct{}), release: make(chan struct{})}
	called := make(chan struct{}, 1)
	s := openTest(t, configuration(b, providers.Demo{Started: called}))
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	back := make(chan error, 1)
	go func() { _, err := s.Submit(waiting, prompt); back <- err }()
	<-b.pending
	cancel()
	if err := <-back; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(ctx)
	if err != nil || len(snap.Admitting) != 1 || snap.Admitting[0] != prompt.ID {
		t.Fatal(snap, err)
	}
	if _, err := s.LookupInput(ctx, prompt.ID); !errors.Is(err, session.ErrBusy) {
		t.Fatal(err)
	}
	canceled := make(chan error, 1)
	go func() { canceled <- s.CancelAdmission(ctx, prompt.ID) }()
	// The first closing call freezes any admission before we let CAS return.
	s.BeginDispose()
	close(b.release)
	if err := <-canceled; err != nil && !errors.Is(err, session.ErrClosed) {
		t.Fatal(err)
	}
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m, err := b.LoadMeta(ctx, s.ID())
	if err != nil || len(m.Staged) != 1 || m.Staged[0].Text != prompt.Text || len(m.Pending) != 0 || len(called) != 0 || m.EntryCount != 0 {
		t.Fatal(m, err)
	}
}
func TestCommitThenDisposeK07(t *testing.T) {
	ctx := t.Context()
	b := &pausedStore{MemoryBackend: journal.NewMemory()}
	s := openTest(t, configuration(b, providers.Demo{}))
	b.syncAt = make(chan struct{})
	b.resume = make(chan struct{})
	r, err := s.Submit(ctx, prompt)
	if err != nil {
		t.Fatal(err)
	}
	<-b.syncAt
	if got, err := s.LookupInput(ctx, prompt.ID); err != nil || got.Run != r.Run || got.Outcome != session.OutcomeCommitted {
		t.Fatal(got, err)
	}
	if err := s.CancelAdmission(ctx, prompt.ID); !errors.Is(err, session.ErrConflict) {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Close(ctx) }()
	exp, stop := context.WithDeadline(ctx, time.Unix(1, 0))
	defer stop()
	if err := s.Close(exp); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := s.Submit(ctx, prompt); !errors.Is(err, session.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := b.Acquire(ctx, s.ID()); !errors.Is(err, journal.ErrLeaseBusy) {
		t.Fatal(err)
	}
	close(b.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	w, err := b.Acquire(ctx, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
}
func TestSharedCapacityAndStopK01K29(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{}, 17)
	release := make(chan struct{})
	cfg := configuration(journal.NewMemory(), providers.Demo{Started: started, Release: release})
	first := openTest(t, cfg)
	const n = 20
	ch := make(chan session.Receipt, n)
	for range n {
		go func() {
			r, err := first.Submit(ctx, prompt)
			if err != nil {
				t.Error(err)
			}
			ch <- r
		}()
	}
	r := <-ch
	for range n - 1 {
		if a := <-ch; a != r {
			t.Fatal(r, a)
		}
	}
	<-started
	if got, err := first.LookupInput(ctx, prompt.ID); err != nil || got.Outcome != session.OutcomeDurable {
		t.Fatal(got, err)
	}
	if got, err := first.Submit(ctx, session.Input{ID: "2", Text: "more", Route: session.Prompt}); err != nil || got.Reason != "run_active_use_steer" {
		t.Fatal(got, err)
	}
	for range 15 {
		s := openTest(t, cfg)
		if _, err := s.Submit(ctx, prompt); err != nil {
			t.Fatal(err)
		}
		<-started
	}
	last := openTest(t, cfg)
	if got, err := last.Submit(ctx, prompt); err != nil || got.Reason != "runtime_busy" {
		t.Fatal(got, err)
	}
	if _, err := first.Abort(ctx, r.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	result, err := first.WaitRun(ctx, r.Run)
	if err != nil || result.Outcome != session.RunStopped {
		t.Fatal(result, err)
	}
	r2, err := first.Submit(ctx, session.Input{ID: "3", Text: "again", Route: session.Prompt})
	if err != nil || r2.Disposition != session.Accepted {
		t.Fatal(r2, err)
	}
	<-started
	if _, err := first.Abort(ctx, r.Run, session.Interrupt); err != nil {
		t.Fatal(err)
	}
	close(release)
	result, err = first.WaitRun(ctx, r2.Run)
	if err != nil || result.Outcome != session.RunCompleted {
		t.Fatal(result, err)
	}
}
