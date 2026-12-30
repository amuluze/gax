package coding

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/amu/gax/sdk/message"
)

type scopedAttachments struct {
	mu    sync.Mutex
	sid   message.SessionID
	store interface {
		OpenBlob(context.Context, message.SessionID, message.Blob) (io.ReadCloser, error)
	}
	allowed map[string]message.Blob
	open    map[*trackedBlobStream]struct{}
	closed  bool
}

type trackedBlobStream struct {
	io.ReadCloser
	owner *scopedAttachments
	once  sync.Once
}

func (s *trackedBlobStream) Close() error {
	var err error
	s.once.Do(func() {
		err = s.ReadCloser.Close()
		s.owner.mu.Lock()
		delete(s.owner.open, s)
		s.owner.mu.Unlock()
	})
	return err
}

func (a *scopedAttachments) Open(ctx context.Context, b message.Blob) (io.ReadCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, errors.New("attachment reader expired")
	}
	want, ok := a.allowed[b.ID]
	a.mu.Unlock()
	if !ok || want.Size != b.Size || want.MediaType != b.MediaType {
		return nil, errors.New("attachment not visible in this request")
	}
	rc, err := a.store.OpenBlob(ctx, a.sid, want)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		_ = rc.Close()
		return nil, errors.New("attachment reader expired")
	}
	ts := &trackedBlobStream{ReadCloser: rc, owner: a}
	if a.open == nil {
		a.open = make(map[*trackedBlobStream]struct{})
	}
	a.open[ts] = struct{}{}
	a.mu.Unlock()
	return ts, nil
}

func (a *scopedAttachments) closeAll() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.closed = true
	streams := make([]*trackedBlobStream, 0, len(a.open))
	for ts := range a.open {
		streams = append(streams, ts)
	}
	a.mu.Unlock()
	for _, ts := range streams {
		_ = ts.Close()
	}
}

func (c *coordinator) requestAttachmentReader(msgs []message.Message) *scopedAttachments {
	allowed := make(map[string]message.Blob)
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch v := p.(type) {
			case message.Attachment:
				if c.s.blobVisible(v.Ref) {
					allowed[v.Ref.ID] = v.Ref
				}
			case message.Result:
				for _, im := range v.Images {
					if c.s.blobVisible(im.Ref) {
						allowed[im.Ref.ID] = im.Ref
					}
				}
			}
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	return &scopedAttachments{sid: c.s.id, store: c.s.cfg.Blobs, allowed: allowed}
}
