package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sync"

	"github.com/amu/gax/sdk/message"
)

// A published prefix is immutable. Append only writes past its end and
// Replace installs a new backing array, so readers never copy the journal.
type memoryView struct {
	generation string
	data       []byte
}

func (v memoryView) position() Position {
	return Position{Generation: v.generation, Offset: int64(len(v.data))}
}

func parseHistory(sid message.SessionID, data []byte) (memoryView, error) {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return memoryView{}, ErrConflict
	}
	line, rest, _ := bytes.Cut(data, []byte{'\n'})
	var h struct {
		Generation string            `json:"generation"`
		ID         message.SessionID `json:"id"`
	}
	if json.Unmarshal(line, &h) != nil || h.Generation == "" || (h.ID != "" && h.ID != sid) || (len(rest) > 0 && !completeRecords(rest)) {
		return memoryView{}, ErrConflict
	}
	return memoryView{generation: h.Generation, data: data}, nil
}

func completeRecords(data []byte) bool {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return false
	}
	for line := range bytes.Lines(data) {
		if !json.Valid(line) {
			return false
		}
	}
	return true
}

type memoryReader struct {
	store   *memory
	session *memorySession
	view    *memoryView // fixed at Open; writers point to the current session history
	closed  bool
}

type memoryWriter struct{ *memoryReader }

func (b *memory) writer(s *memorySession) *memoryWriter {
	s.refs++
	s.writing = true
	return &memoryWriter{&memoryReader{store: b, session: s, view: &s.history}}
}

func (b *memory) Create(ctx context.Context, sid message.SessionID, data []byte) (Writer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := b.sessions[sid]
	if s != nil && (s.history.data != nil || s.manifest.State == Deleted) {
		return nil, ErrExists
	}
	if !s.writable() || !s.exclusive {
		return nil, ErrConflict
	}
	v, err := parseHistory(sid, data)
	if err != nil {
		return nil, err
	}
	v.data = bytes.Clone(data)
	s.history = v
	s.generations = map[string]struct{}{v.generation: {}}
	return b.writer(s), nil
}

func (b *memory) Acquire(ctx context.Context, sid message.SessionID) (Writer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := b.sessions[sid]
	if !s.ready() {
		return nil, ErrNotFound
	}
	if s.writing {
		return nil, ErrLeaseBusy
	}
	return b.writer(s), nil
}

func (b *memory) Open(ctx context.Context, sid message.SessionID) (Reader, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := b.sessions[sid]
	if !s.ready() {
		return nil, ErrNotFound
	}
	s.refs++
	view := s.history
	return &memoryReader{store: b, session: s, view: &view}, nil
}

func (b *memory) Delete(ctx context.Context, sid message.SessionID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s := b.sessions[sid]
	if err := s.deleting(); err != nil {
		return err
	}
	s.history = memoryView{}
	s.synced = 0
	s.generations = nil
	return nil
}

func (r *memoryReader) Close() error {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if !r.closed {
		r.closed = true
		if r.view == &r.session.history {
			r.session.writing = false
		}
		r.session.refs--
		r.view = nil
	}
	return nil
}

func (r *memoryReader) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.closed {
		return io.ErrClosedPipe
	}
	return nil
}

// A stream owns its own reference even if opened during exclusive creation.
type memoryStream struct {
	mu    sync.Mutex
	data  bytes.Reader
	guard memoryGuard
}

func (b *memory) stream(s *memorySession, data []byte) io.ReadCloser {
	s.refs++
	stream := &memoryStream{guard: memoryGuard{store: b, sid: s.manifest.Session}}
	stream.data.Reset(data)
	return stream
}

func (r *memoryStream) Read(data []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.guard.closed {
		return 0, io.ErrClosedPipe
	}
	return r.data.Read(data)
}

func (r *memoryStream) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data.Reset(nil)
	return r.guard.Close()
}

func (r *memoryReader) Snapshot(ctx context.Context) (io.ReadCloser, Position, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if err := r.check(ctx); err != nil {
		return nil, Position{}, err
	}
	return r.store.stream(r.session, r.view.data), r.view.position(), nil
}

func (r *memoryReader) ReadRange(ctx context.Context, p Position, n int64) (io.ReadCloser, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	if err := r.check(ctx); err != nil {
		return nil, err
	}
	v := r.view
	if p.Generation != v.generation || p.Offset < 0 || n < 0 || n > int64(len(v.data))-p.Offset {
		return nil, ErrConflict
	}
	return r.store.stream(r.session, v.data[p.Offset:p.Offset+n]), nil
}

func (w *memoryWriter) checkTail(ctx context.Context, p Position) error {
	if err := w.check(ctx); err != nil {
		return err
	}
	if p != w.view.position() {
		return ErrConflict
	}
	return nil
}

func (w *memoryWriter) Append(ctx context.Context, p Position, data []byte) (Position, error) {
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	if err := w.checkTail(ctx, p); err != nil {
		return Position{}, err
	}
	if !completeRecords(data) {
		return Position{}, ErrConflict
	}
	w.view.data = append(w.view.data, data...)
	return w.view.position(), nil
}

func (w *memoryWriter) Replace(ctx context.Context, p Position, src io.Reader) (Position, error) {
	w.store.mu.Lock()
	err := w.checkTail(ctx, p)
	sid := w.session.manifest.Session
	w.store.mu.Unlock()
	if err != nil {
		return Position{}, err
	}
	data, err := io.ReadAll(src)
	if err != nil {
		return Position{}, err
	}
	v, err := parseHistory(sid, data)
	if err != nil {
		return Position{}, err
	}
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	if err := w.checkTail(ctx, p); err != nil {
		return Position{}, err
	}
	if _, used := w.session.generations[v.generation]; used {
		return Position{}, ErrConflict
	}
	w.session.generations[v.generation] = struct{}{}
	*w.view = v
	w.session.synced = v.position().Offset
	return v.position(), nil
}

func (w *memoryWriter) Sync(ctx context.Context, p Position) error {
	w.store.mu.Lock()
	defer w.store.mu.Unlock()
	if err := w.check(ctx); err != nil {
		return err
	}
	if p.Generation != w.view.generation || p.Offset < 0 || p.Offset > int64(len(w.view.data)) {
		return ErrConflict
	}
	w.session.synced = max(w.session.synced, p.Offset)
	return nil
}
