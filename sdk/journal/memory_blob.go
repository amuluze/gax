package journal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"strings"

	"github.com/amu/gax/sdk/message"
)

const (
	sessionBlobLimit = 512 << 20
	storeBlobLimit   = 4 << 30
)

type memoryBlob struct {
	ref  message.Blob
	data []byte
}

// Reserve while streaming, before retaining any bytes. Reservations and
// published bytes share the same counters so concurrent puts cannot overbook.
type memoryUpload struct {
	ctx     context.Context
	store   *memory
	session *memorySession
	data    []byte
}

func (u *memoryUpload) Write(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	n := int64(len(p))
	b, s := u.store, u.session
	b.mu.Lock()
	if n > sessionBlobLimit-s.blobBytes || n > storeBlobLimit-b.blobBytes {
		b.mu.Unlock()
		return 0, fmt.Errorf("journal: blob quota exceeded: %w", ErrConflict)
	}
	b.blobBytes += n
	s.blobBytes += n
	b.mu.Unlock()
	u.data = append(u.data, p...)
	return len(p), nil
}

func (b *memory) Put(ctx context.Context, sid message.SessionID, mediaType string, src io.Reader) (message.Blob, error) {
	if err := ctx.Err(); err != nil {
		return message.Blob{}, err
	}
	kind, _, err := mime.ParseMediaType(mediaType)
	if err != nil || !strings.Contains(kind, "/") {
		return message.Blob{}, ErrConflict
	}
	b.mu.Lock()
	s := b.sessions[sid]
	if !s.writable() {
		b.mu.Unlock()
		return message.Blob{}, ErrNotFound
	}
	s.refs++
	b.mu.Unlock()

	upload := memoryUpload{ctx: ctx, store: b, session: s}
	_, err = io.Copy(&upload, src)
	size := int64(len(upload.data))
	var ref message.Blob
	if err == nil {
		sum := sha256.Sum256(upload.data)
		ref = message.Blob{ID: hex.EncodeToString(sum[:]), Size: size, MediaType: mediaType}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s.refs--
	if err == nil {
		err = ctx.Err()
	}
	old, exists := s.blobs[ref.ID]
	if err != nil || exists {
		b.blobBytes -= size
		s.blobBytes -= size
		if err != nil {
			return message.Blob{}, err
		}
		if old.ref != ref {
			return message.Blob{}, ErrConflict
		}
		return old.ref, nil
	}
	if s.blobs == nil {
		s.blobs = make(map[string]memoryBlob)
	}
	s.blobs[ref.ID] = memoryBlob{ref: ref, data: upload.data}
	return ref, nil
}

func (b *memory) OpenBlob(ctx context.Context, sid message.SessionID, ref message.Blob) (io.ReadCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := b.sessions[sid]
	if !s.ready() {
		return nil, ErrNotFound
	}
	blob, ok := s.blobs[ref.ID]
	if !ok || blob.ref != ref {
		return nil, ErrNotFound
	}
	return b.stream(s, blob.data), nil
}

func (b *memory) DeleteBlobs(ctx context.Context, sid message.SessionID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s := b.sessions[sid]
	if err := s.deleting(); err != nil {
		return err
	}
	b.blobBytes -= s.blobBytes
	s.blobBytes = 0
	s.blobs = nil
	return nil
}

func (b *memory) Sweep(ctx context.Context, sid message.SessionID, keep map[string]struct{}) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s := b.sessions[sid]
	if !s.ready() {
		return ErrNotFound
	}
	if err := s.requireExclusive(); err != nil {
		return err
	}
	if len(s.manifest.Claims) != 0 {
		return ErrConflict
	}
	for id, blob := range s.blobs {
		if _, ok := keep[id]; !ok {
			delete(s.blobs, id)
			s.blobBytes -= blob.ref.Size
			b.blobBytes -= blob.ref.Size
		}
	}
	return nil
}
