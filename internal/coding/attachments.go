package coding

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

const maxAttachmentBytes = 20 << 20

func (s *Session) blobVisible(b message.Blob) bool {
	if b.ID == "" {
		return false
	}
	s.blobMu.Lock()
	defer s.blobMu.Unlock()
	owned, ok := s.blobs[b.ID]
	return ok && owned == b
}

// PutAttachment publishes a durable object before returning its reference.
func (s *Session) PutAttachment(ctx context.Context, mediaType string, r io.Reader) (message.Blob, error) {
	if s.Disposed() {
		return message.Blob{}, session.ErrClosed
	}
	if r == nil {
		return message.Blob{}, session.ErrConflict
	}
	data, err := io.ReadAll(io.LimitReader(r, maxAttachmentBytes+1))
	if err != nil {
		return message.Blob{}, err
	}
	if len(data) > maxAttachmentBytes {
		return message.Blob{}, session.ErrConflict
	}
	if s.opts.ReadOnly {
		return message.Blob{}, session.ErrReadOnly
	}
	ref, err := s.cfg.Blobs.Put(ctx, s.id, mediaType, bytes.NewReader(data))
	if err != nil {
		if errors.Is(err, journal.ErrConflict) {
			return message.Blob{}, session.ErrConflict
		}
		return message.Blob{}, err
	}
	s.blobMu.Lock()
	s.blobs[ref.ID] = ref
	s.blobMu.Unlock()
	return ref, nil
}

func (s *Session) OpenAttachment(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
	if s.Disposed() {
		return nil, session.ErrClosed
	}
	if !s.blobVisible(b) {
		return nil, session.ErrConflict
	}
	r, err := s.cfg.Blobs.OpenBlob(ctx, s.id, b)
	if err != nil {
		if errors.Is(err, journal.ErrNotFound) {
			return nil, session.ErrConflict
		}
		return nil, err
	}
	return r, nil
}
