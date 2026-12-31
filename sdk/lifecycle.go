package sdk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"

	"github.com/amu/gax/internal/coding"
	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func busyErr(err error) error {
	if errors.Is(err, journal.ErrLeaseBusy) {
		return session.ErrBusy
	}
	return err
}

func cleanupPendingErr(err error) error {
	if err == nil {
		return session.ErrCleanupPending
	}
	return errors.Join(session.ErrCleanupPending, err)
}

func (r *runtime) Archive(ctx context.Context, id message.SessionID, archived bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return session.ErrClosed
	}
	r.mu.Unlock()
	handles := r.openHandles(id)
	var writable *coding.Session
	for _, s := range handles {
		snap, err := s.Snapshot(ctx)
		if err != nil {
			if errors.Is(err, session.ErrClosed) {
				continue
			}
			return err
		}
		if snap.State != session.StateIdle || len(snap.Pending) != 0 {
			return session.ErrBusy
		}
		if !snap.ReadOnly && writable == nil {
			writable = s
		}
	}
	if writable != nil {
		return writable.ArchiveMeta(ctx, archived)
	}
	guard, err := r.cfg.Store.Guard(ctx, id, true)
	if err != nil {
		return busyErr(err)
	}
	defer guard.Close()
	manifest, err := r.cfg.Meta.LoadManifest(ctx, id)
	if err != nil {
		return err
	}
	if manifest.State != journal.Ready || (archived && len(manifest.Claims) != 0) {
		return session.ErrBusy
	}
	m, err := r.cfg.Meta.LoadMeta(ctx, id)
	if err != nil {
		return err
	}
	m.Archived = archived
	_, err = r.cfg.Meta.SaveMeta(ctx, m.MetaCASRevision, m)
	return busyErr(err)
}

func (r *runtime) Rebind(ctx context.Context, id message.SessionID, expectedCWD, newCWD string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return session.ErrClosed
	}
	r.mu.Unlock()
	if len(r.openHandles(id)) != 0 {
		return session.ErrBusy
	}
	guard, err := r.cfg.Store.Guard(ctx, id, true)
	if err != nil {
		return busyErr(err)
	}
	defer guard.Close()
	manifest, err := r.cfg.Meta.LoadManifest(ctx, id)
	if err != nil {
		return err
	}
	if manifest.State != journal.Ready || len(manifest.Claims) != 0 {
		return session.ErrBusy
	}
	m, err := r.cfg.Meta.LoadMeta(ctx, id)
	if err != nil {
		return err
	}
	if !sameCleanPath(expectedCWD, m.CWD) {
		return session.ErrWorkspaceChanged
	}
	if !filepath.IsAbs(newCWD) {
		abs, err := filepath.Abs(newCWD)
		if err != nil {
			return err
		}
		newCWD = abs
	}
	newCWD = filepath.Clean(newCWD)
	if !r.cfg.Offline {
		if err := coding.ValidateProjectConfig(newCWD); err != nil {
			return err
		}
	} else if filepath.Clean(newCWD) == "." || newCWD == "" {
		return session.ErrWorkspaceChanged
	}
	w, err := r.cfg.Store.Acquire(ctx, id)
	if err != nil {
		return busyErr(err)
	}
	defer w.Close()
	if err := w.Sync(ctx, m.Position); err != nil {
		return err
	}
	m.CWD = newCWD
	m.WorkspaceID = coding.CanonicalWorkspaceID(newCWD)
	m.WorkspaceEnabled = false
	m.ApprovalMode = ""
	m.ConfirmedTargetID = ""
	m.ConfirmedSummaryTargetID = ""
	_, err = r.cfg.Meta.SaveMeta(ctx, m.MetaCASRevision, m)
	return busyErr(err)
}

func (r *runtime) Delete(ctx context.Context, id message.SessionID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return session.ErrClosed
	}
	r.mu.Unlock()
	guard, err := r.cfg.Store.Guard(ctx, id, true)
	if err != nil {
		if errors.Is(err, journal.ErrLeaseBusy) {
			// Preserve read-only / writer / stream occupancy semantics even if
			// another Runtime instance owns the handle.
			return session.ErrBusy
		}
		return err
	}
	defer guard.Close()
	manifest, err := r.cfg.Meta.LoadManifest(ctx, id)
	if err != nil {
		return err
	}
	switch manifest.State {
	case journal.Deleted:
		return nil
	case journal.Deleting:
		// Resume a partially completed cleanup for the exact same identity.
	default:
		if manifest.State != journal.Ready || len(manifest.Claims) != 0 {
			return session.ErrBusy
		}
		m, err := r.cfg.Meta.LoadMeta(ctx, id)
		if err != nil {
			if errors.Is(err, journal.ErrNotFound) {
				return err
			}
			return err
		}
		if !m.Archived {
			return session.ErrBusy
		}
		manifest.State = journal.Deleting
		manifest, err = saveManifestCAS(ctx, r.cfg.Meta, manifest)
		if err != nil {
			return busyErr(err)
		}
	}
	if err := r.cfg.Blobs.DeleteBlobs(ctx, id); err != nil {
		return cleanupPendingErr(err)
	}
	if err := r.cfg.Meta.DeleteMeta(ctx, id); err != nil {
		return cleanupPendingErr(err)
	}
	if err := r.cfg.Store.Delete(ctx, id); err != nil {
		return cleanupPendingErr(err)
	}
	manifest.State = journal.Deleted
	manifest.Claims = nil
	if _, err := r.cfg.Meta.SaveManifest(ctx, manifest.Revision, manifest); err != nil {
		return cleanupPendingErr(err)
	}
	return nil
}

func saveManifestCAS(ctx context.Context, ms journal.MetaStore, m journal.Manifest) (journal.Manifest, error) {
	rev, err := ms.SaveManifest(ctx, m.Revision, m)
	if err != nil {
		return journal.Manifest{}, err
	}
	m.Revision = rev
	return m, nil
}

func (r *runtime) CollectBlobs(ctx context.Context, id message.SessionID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return session.ErrClosed
	}
	r.mu.Unlock()
	guard, err := r.cfg.Store.Guard(ctx, id, true)
	if err != nil {
		return busyErr(err)
	}
	defer guard.Close()
	manifest, err := r.cfg.Meta.LoadManifest(ctx, id)
	if err != nil {
		return err
	}
	if manifest.State != journal.Ready || len(manifest.Claims) != 0 {
		return session.ErrBusy
	}
	reader, err := r.cfg.Store.Open(ctx, id)
	if err != nil {
		return busyErr(err)
	}
	stream, _, err := reader.Snapshot(ctx)
	if err != nil {
		_ = reader.Close()
		return err
	}
	data, readErr := io.ReadAll(stream)
	_ = stream.Close()
	_ = reader.Close()
	if readErr != nil {
		return readErr
	}
	_, entries, badOffset, err := history.DecodeLines(bytes.NewReader(data))
	if err != nil || badOffset != int64(len(data)) {
		if err != nil {
			return err
		}
		return session.ErrConflict
	}
	m, err := r.cfg.Meta.LoadMeta(ctx, id)
	if err != nil {
		return err
	}
	keep := coding.ReferencedBlobIDs(m, entries)
	return r.cfg.Blobs.Sweep(ctx, id, keep)
}

func sameCleanPath(a, b string) bool {
	ca, errA := filepath.Abs(filepath.Clean(a))
	cb, errB := filepath.Abs(filepath.Clean(b))
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}
