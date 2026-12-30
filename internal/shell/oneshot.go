package shell

import (
	"context"
	"sync"
	"time"
)

const oneShotDrainWindow = 40 * time.Millisecond

type oneShot struct {
	sup   *supRef
	ident ProcessIdentity

	mu     sync.Mutex
	stdout []byte
	stderr []byte
	trunc  bool
	wg     sync.WaitGroup

	doneCh chan OneShotResult

	killOnce sync.Once
	killDone chan struct{}
	killErr  error
}

// supRef alias avoids exposing supervisor internals; alias to local type.
type supRef = supervisor

func StartOneShot(ctx context.Context, opts OneShotOptions) (OneShot, error) {
	sup, err := spawnAndGate(ctx, opts.SpawnOptions, helperConfig{Command: opts.Command}, false)
	if err != nil {
		return nil, err
	}
	o := &oneShot{
		sup:      sup,
		ident:    sup.ident,
		doneCh:   make(chan OneShotResult, 1),
		killDone: make(chan struct{}),
	}
	o.wg.Add(2)
	go o.drain(sup.outR, true)
	go o.drain(sup.errR, false)
	go o.waitExit()
	return o, nil
}

func (o *oneShot) drain(f interface{ Read([]byte) (int, error) }, isOut bool) {
	defer o.wg.Done()
	buf := make([]byte, 16384)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			o.mu.Lock()
			dst := &o.stdout
			if !isOut {
				dst = &o.stderr
			}
			remaining := maxCaptureBytes - len(*dst)
			if remaining <= 0 {
				o.trunc = true
			} else if len(buf[:n]) > remaining {
				*dst = append(*dst, buf[:remaining]...)
				o.trunc = true
			} else {
				*dst = append(*dst, buf[:n]...)
			}
			o.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (o *oneShot) waitExit() {
	<-o.sup.exited
	// Bounded convergence window for readers to drain final pipe bytes; never waits for
	// stdout/stderr EOF (background grandchildren may inherit them, though helper also kills group).
	t := time.NewTimer(oneShotDrainWindow)
	<-t.C
	_ = o.sup.outR.Close()
	_ = o.sup.errR.Close()
	o.wg.Wait()

	code, reaped, _ := o.sup.exitStatus()
	o.doneCh <- OneShotResult{ExitCode: code, Reaped: reaped}
	close(o.doneCh)
	_ = o.sup.liveW.Close()
	_ = o.sup.cmdW.Close()
}

func (o *oneShot) Identity() ProcessIdentity { return o.ident }

func (o *oneShot) Done() <-chan OneShotResult { return o.doneCh }

func (o *oneShot) Output() (string, string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.stdout), string(o.stderr), o.trunc
}

func (o *oneShot) Kill(ctx context.Context) error {
	o.killOnce.Do(func() {
		go func() {
			cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := o.sup.kill(cctx)
			cancel()
			o.sup.closeGate()
			_ = o.sup.liveW.Close()
			_ = o.sup.cmdW.Close()
			o.killErr = err
			close(o.killDone)
		}()
	})
	select {
	case <-o.killDone:
		return o.killErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
