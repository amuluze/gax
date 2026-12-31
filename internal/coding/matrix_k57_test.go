package coding

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

type metaGateCall struct {
	meta    journal.Meta
	release chan struct{}
}

type gateMetaStore struct {
	journal.MemoryBackend
	mu    sync.Mutex
	match func(journal.Meta) bool
	calls chan metaGateCall
}

func (g *gateMetaStore) arm(match func(journal.Meta) bool) {
	g.mu.Lock()
	g.match = match
	g.mu.Unlock()
}

func (g *gateMetaStore) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	g.mu.Lock()
	match := g.match
	g.mu.Unlock()
	if match != nil && match(m) {
		call := metaGateCall{meta: m, release: make(chan struct{})}
		g.calls <- call
		<-call.release
	}
	return g.MemoryBackend.SaveMeta(ctx, expected, m)
}

func TestK57LateEnableCannotOverrideQueuedRevocation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	g := &gateMetaStore{MemoryBackend: journal.NewMemory(), calls: make(chan metaGateCall)}
	s := openWith(t, scriptedConfig(g, &queuedProvider{}, nil), OpenOptions{CWD: dir})
	snap, _ := s.Snapshot(ctx)
	id := snap.WorkspaceID
	sub, err := s.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Block the enable write before its Meta CAS lands.
	g.arm(func(journal.Meta) bool { return true })
	enableDone := make(chan error, 1)
	go func() {
		_, err := s.SetWorkspaceEnabled(ctx, id, true)
		enableDone <- err
	}()
	call1 := <-g.calls
	if !call1.meta.WorkspaceEnabled {
		t.Fatal("expected blocked enable write")
	}

	// Request revocation while the enable is still persisting. Its immediate
	// event publishes the fail-closed state.
	disableDone := make(chan error, 1)
	go func() {
		_, err := s.SetWorkspaceEnabled(ctx, id, false)
		disableDone <- err
	}()
	waitViewReason(t, sub, "workspace_changed")
	snapNow, _ := s.Snapshot(ctx)
	if snapNow.WorkspaceEnabled || !snapNow.RevocationPending {
		t.Fatalf("revocation did not immediately freeze: %+v", snapNow)
	}

	close(call1.release)
	if err := <-enableDone; !errors.Is(err, session.ErrConflict) {
		t.Fatalf("late enable result err = %v, want ErrConflict", err)
	}
	call2 := <-g.calls
	if call2.meta.WorkspaceEnabled {
		t.Fatal("expected queued revocation write")
	}
	snapMid, _ := s.Snapshot(ctx)
	if snapMid.WorkspaceEnabled || !snapMid.RevocationPending {
		t.Fatalf("late enable reopened execution while revocation pending: %+v", snapMid)
	}
	close(call2.release)
	if err := <-disableDone; err != nil {
		t.Fatal(err)
	}
	snapAfter, _ := s.Snapshot(ctx)
	if snapAfter.WorkspaceEnabled || snapAfter.RevocationPending || snapAfter.WorkspaceSavedEnabled {
		t.Fatalf("revocation did not settle: %+v", snapAfter)
	}

	// After the revocation fully settles, an explicit new enable works.
	g.arm(nil)
	if _, err := s.SetWorkspaceEnabled(ctx, id, true); err != nil {
		t.Fatalf("explicit re-enable failed: %v", err)
	}
	snapRe, _ := s.Snapshot(ctx)
	if !snapRe.WorkspaceEnabled || snapRe.RevocationPending {
		t.Fatalf("explicit re-enable not effective: %+v", snapRe)
	}
}

func waitViewReason(t *testing.T, sub session.Subscription, reason string) {
	t.Helper()
	for {
		ev, err := sub.Next(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := ev.Payload.(session.ViewEvent); ok && v.Reason == reason {
			return
		}
	}
}

func TestK57FenceClearFailureReopensFailClosed(t *testing.T) {
	for _, mode := range []string{"manifest", "meta"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			base := journal.NewMemory()
			var cfg Config
			var failManifest func(bool)
			var failMeta func(bool)
			if mode == "manifest" {
				b := &failManifestStore{MemoryBackend: base}
				failManifest = func(v bool) { b.failManifest.Store(v) }
				cfg = scriptedConfig(b, &queuedProvider{}, nil)
			} else {
				b := &failMetaStore{MemoryBackend: base}
				failMeta = func(v bool) { b.fail.Store(v) }
				cfg = scriptedConfig(b, &queuedProvider{}, nil)
			}
			s := openWith(t, cfg, OpenOptions{CWD: dir})
			snap, _ := s.Snapshot(ctx)
			id := snap.WorkspaceID
			if _, err := s.SetWorkspaceEnabled(ctx, id, true); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SetWorkspaceEnabled(ctx, id, false); err != nil {
				t.Fatal(err)
			}
			if mode == "manifest" {
				failManifest(true)
			} else {
				failMeta(true)
			}
			if _, err := s.SetWorkspaceEnabled(ctx, id, true); err == nil {
				t.Fatalf("re-enable with %s failure succeeded", mode)
			}
			afterFail, _ := s.Snapshot(ctx)
			if afterFail.WorkspaceEnabled {
				t.Fatalf("failed re-enable reported enabled: %+v", afterFail)
			}
			sid := s.ID()
			if err := s.Close(ctx); err == nil {
				t.Fatalf("Close did not surface %s failure", mode)
			}
			if mode == "manifest" {
				failManifest(false)
			} else {
				failMeta(false)
			}
			// Reopen through the same wrapped store: the persisted fence/meta
			// must keep execution disabled until an explicit enable succeeds.
			cfg2 := cfg
			cfg2.NewID = cfg.NewID // remain deterministic
			re, err := Open(ctx, cfg2, OpenOptions{CWD: dir, Resume: sid}, func(message.SessionID) {})
			if err != nil {
				t.Fatal(err)
			}
			defer re.Close(context.Background())
			reSnap, _ := re.Snapshot(ctx)
			if reSnap.WorkspaceEnabled {
				t.Fatalf("reopen enabled after failed fence clear: %+v", reSnap)
			}
			if _, err := re.SetWorkspaceEnabled(ctx, reSnap.WorkspaceID, true); err != nil {
				t.Fatalf("explicit re-enable after reopen failed: %v", err)
			}
			reAfter, _ := re.Snapshot(ctx)
			if !reAfter.WorkspaceEnabled || reAfter.RevocationPending {
				t.Fatalf("reopen re-enable not effective: %+v", reAfter)
			}
		})
	}
}
