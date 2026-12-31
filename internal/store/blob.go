package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

func validMediaType(mediaType string) bool {
	kind, _, err := mime.ParseMediaType(mediaType)
	return err == nil && strings.Contains(kind, "/")
}

func validBlobID(id string) bool {
	if len(id) != 64 {
		return false
	}
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == sha256.Size
}

func (b *Backend) blobMetaPath(sid message.SessionID, id string) string {
	return b.blobMetaDir(sid) + "/" + id
}

func hashFile(f *os.File) (string, int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func (b *Backend) putBlobMeta(sid message.SessionID, id, mediaType string) error {
	return atomicWrite(b.blobMetaDir(sid), b.blobMetaPath(sid, id), []byte(mediaType))
}

func (b *Backend) verifyExistingBlob(sid message.SessionID, path string, ref message.Blob) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sum, n, err := hashFile(f)
	if err != nil {
		return err
	}
	if n != ref.Size || sum != ref.ID {
		return journal.ErrConflict
	}
	metaBytes, err := os.ReadFile(b.blobMetaPath(sid, ref.ID))
	if err == nil {
		if string(metaBytes) != ref.MediaType {
			return journal.ErrConflict
		}
	} else if os.IsNotExist(err) {
		if err := b.putBlobMeta(sid, ref.ID, ref.MediaType); err != nil {
			return err
		}
	} else {
		return err
	}
	syncDir(b.blobsDir(sid))
	return nil
}

func (b *Backend) Put(ctx context.Context, sid message.SessionID, mediaType string, src io.Reader) (message.Blob, error) {
	if err := ctx.Err(); err != nil {
		return message.Blob{}, err
	}
	if !validID(sid) || !validMediaType(mediaType) {
		return message.Blob{}, journal.ErrConflict
	}
	sessionDir := b.sessionDir(sid)
	if err := os.MkdirAll(sessionDir, dirPerm); err != nil {
		return message.Blob{}, err
	}
	blobsDir := b.blobsDir(sid)
	if err := os.MkdirAll(blobsDir, dirPerm); err != nil {
		return message.Blob{}, err
	}
	syncDir(sessionDir)
	syncDir(blobsDir)

	tmp, err := os.CreateTemp(blobsDir, ".tmp-*")
	if err != nil {
		return message.Blob{}, err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(filePerm); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return message.Blob{}, err
	}
	b.rs.mu.Lock()
	b.rs.temps[tmpName] = true
	b.rs.mu.Unlock()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
		b.rs.mu.Lock()
		delete(b.rs.temps, tmpName)
		b.rs.mu.Unlock()
	}
	defer func() {
		// Removes temp if still present; harmless after successful cleanup.
		b.rs.mu.Lock()
		delete(b.rs.temps, tmpName)
		b.rs.mu.Unlock()
	}()

	h := sha256.New()
	buf := make([]byte, 128*1024)
	n, err := io.CopyBuffer(io.MultiWriter(tmp, h), io.LimitReader(&ctxReader{ctx: ctx, r: src}, maxBlobBytes+1), buf)
	if err != nil {
		cleanup()
		return message.Blob{}, err
	}
	if n > maxBlobBytes {
		cleanup()
		return message.Blob{}, fmt.Errorf("journal: blob exceeds %d byte limit: %w", maxBlobBytes, journal.ErrConflict)
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return message.Blob{}, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return message.Blob{}, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return message.Blob{}, err
	}

	id := hex.EncodeToString(h.Sum(nil))
	ref := message.Blob{ID: id, Size: n, MediaType: mediaType}
	finalPath := blobsDir + "/" + id

	// Serialize quota accounting and publication for the canonical data root.
	// Counting published files under the lock recovers naturally after reopen
	// and keeps deduplicated hits from being charged twice.
	qlock, err := lockBlobQuota(b.root)
	if err != nil {
		cleanup()
		return message.Blob{}, err
	}
	defer unlockClose(qlock)

	if _, err := os.Stat(finalPath); err == nil {
		cleanup()
		if err := b.verifyExistingBlob(sid, finalPath, ref); err != nil {
			return message.Blob{}, err
		}
		return ref, nil
	} else if !os.IsNotExist(err) {
		cleanup()
		return message.Blob{}, err
	}

	sessUsed, err := sumPublishedBlobs(blobsDir)
	if err != nil {
		cleanup()
		return message.Blob{}, err
	}
	if b.sessionBlobQuota > 0 && sessUsed+n > b.sessionBlobQuota {
		cleanup()
		return message.Blob{}, fmt.Errorf("journal: session blob quota %d exceeded: %w", b.sessionBlobQuota, journal.ErrConflict)
	}
	if b.rootBlobQuota > 0 {
		rootUsed, err := sumRootPublishedBlobs(b)
		if err != nil {
			cleanup()
			return message.Blob{}, err
		}
		if rootUsed+n > b.rootBlobQuota {
			cleanup()
			return message.Blob{}, fmt.Errorf("journal: data-root blob quota %d exceeded: %w", b.rootBlobQuota, journal.ErrConflict)
		}
	}

	// Publish without overwriting an existing immutable object.
	err = os.Link(tmpName, finalPath)
	if err != nil {
		cleanup()
		if errors.Is(err, os.ErrExist) {
			if verr := b.verifyExistingBlob(sid, finalPath, ref); verr == nil {
				return ref, nil
			}
		}
		return message.Blob{}, err
	}
	os.Remove(tmpName)
	b.rs.mu.Lock()
	delete(b.rs.temps, tmpName)
	b.rs.mu.Unlock()
	if err := b.putBlobMeta(sid, id, mediaType); err != nil {
		os.Remove(finalPath)
		syncDir(blobsDir)
		return message.Blob{}, err
	}
	syncDir(blobsDir)
	syncDir(sessionDir)
	return ref, nil
}

func lockBlobQuota(root string) (*os.File, error) {
	path := filepath.Join(root, "locks", "blobs-quota.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func sumPublishedBlobs(dir string) (int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var total int64
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return 0, err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total, nil
}

func sumRootPublishedBlobs(b *Backend) (int64, error) {
	sessions, err := os.ReadDir(filepath.Join(b.root, "sessions"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	var total int64
	for _, e := range sessions {
		if !e.IsDir() {
			continue
		}
		used, err := sumPublishedBlobs(filepath.Join(b.root, "sessions", e.Name(), "blobs"))
		if err != nil {
			return 0, err
		}
		total += used
	}
	return total, nil
}

type blobStream struct {
	mu     sync.Mutex
	f      *os.File
	closed bool
	done   func()
}

func (s *blobStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}
	return s.f.Read(p)
}

func (s *blobStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	err := s.f.Close()
	if s.done != nil {
		s.done()
	}
	return err
}

func (b *Backend) OpenBlob(ctx context.Context, sid message.SessionID, ref message.Blob) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(sid) || !validBlobID(ref.ID) || ref.Size < 0 {
		return nil, journal.ErrNotFound
	}
	f, err := os.Open(b.blobsDir(sid) + "/" + ref.ID)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.ErrNotFound
		}
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || st.Size() != ref.Size {
		f.Close()
		return nil, journal.ErrNotFound
	}
	metaBytes, err := os.ReadFile(b.blobMetaPath(sid, ref.ID))
	if err == nil {
		if string(metaBytes) != ref.MediaType {
			f.Close()
			return nil, journal.ErrNotFound
		}
	} else if !os.IsNotExist(err) || !validMediaType(ref.MediaType) {
		f.Close()
		return nil, journal.ErrNotFound
	}
	sum, n, err := hashFile(f)
	if err != nil || n != ref.Size || sum != ref.ID {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, journal.ErrNotFound
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	b.retainRef(sid)
	return &blobStream{
		f: f,
		done: func() {
			b.releaseRef(sid)
		},
	}, nil
}

func (b *Backend) DeleteBlobs(ctx context.Context, sid message.SessionID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validID(sid) {
		return journal.ErrConflict
	}
	if err := os.RemoveAll(b.blobsDir(sid)); err != nil {
		return err
	}
	if err := os.RemoveAll(b.blobMetaDir(sid)); err != nil {
		return err
	}
	if _, err := os.Stat(b.sessionDir(sid)); err == nil {
		syncDir(b.sessionDir(sid))
	}
	return nil
}

func (b *Backend) Sweep(ctx context.Context, sid message.SessionID, keep map[string]struct{}) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validID(sid) {
		return journal.ErrConflict
	}
	blobsDir := b.blobsDir(sid)
	entries, err := os.ReadDir(blobsDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	removed := false
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := e.Name()
		full := blobsDir + "/" + name
		if strings.HasPrefix(name, ".tmp-") {
			b.rs.mu.Lock()
			active := b.rs.temps[full]
			b.rs.mu.Unlock()
			if active {
				continue
			}
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
			removed = true
			continue
		}
		if _, ok := keep[name]; ok {
			continue
		}
		if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
			return err
		}
		os.Remove(b.blobMetaPath(sid, name))
		removed = true
	}
	// Clean orphaned metadata for objects that are no longer present.
	metaDir := b.blobMetaDir(sid)
	if metas, err := os.ReadDir(metaDir); err == nil {
		for _, m := range metas {
			id := m.Name()
			if _, ok := keep[id]; !ok {
				os.Remove(metaDir + "/" + id)
			}
		}
	}
	if removed {
		syncDir(blobsDir)
	}
	return nil
}
