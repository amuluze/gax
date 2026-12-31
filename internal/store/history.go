package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

type headerInfo struct {
	Generation string            `json:"generation"`
	ID         message.SessionID `json:"id"`
	Version    *int              `json:"version"`
}

// parseHistory validates complete JSONL data whose first line is a JSON object
// header with a non-empty generation. Rest is non-nil when tail must be checked.
func parseHistory(sid message.SessionID, data []byte) (string, error) {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return "", journal.ErrConflict
	}
	lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
	for _, l := range lines {
		if len(l) == 0 || !json.Valid(l) {
			return "", journal.ErrConflict
		}
	}
	trimmed := bytes.TrimSpace(lines[0])
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return "", journal.ErrConflict
	}
	var h headerInfo
	if err := json.Unmarshal(lines[0], &h); err != nil || h.Generation == "" {
		return "", journal.ErrConflict
	}
	if h.ID != "" && h.ID != sid {
		return "", journal.ErrConflict
	}
	return h.Generation, nil
}

func readHeader(f *os.File) (headerInfo, error) {
	r := bufio.NewReader(f)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return headerInfo{}, journal.ErrConflict
	}
	if !json.Valid(line) || len(bytes.TrimSpace(line)) == 0 || bytes.TrimSpace(line)[0] != '{' {
		return headerInfo{}, journal.ErrConflict
	}
	var h headerInfo
	if err := json.Unmarshal(line, &h); err != nil || h.Generation == "" {
		return headerInfo{}, journal.ErrConflict
	}
	return h, nil
}

func readDiskGeneration(path string, sid message.SessionID) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h, err := readHeader(f)
	if err != nil {
		return "", err
	}
	if h.ID != "" && h.ID != sid {
		return "", journal.ErrConflict
	}
	return h.Generation, nil
}

// leaseHandle holds both the in-process writer registration and OS flock on
// history.lease. history.lease itself is never renamed or removed on Close.
var (
	_ journal.Writer = (*writer)(nil)
	_ journal.Reader = (*reader)(nil)
)

type leaseHandle struct {
	once sync.Once
	f    *os.File
	path string
	rs   *rootState
	err  error
}

func (l *leaseHandle) Close() error {
	l.once.Do(func() {
		l.rs.mu.Lock()
		defer l.rs.mu.Unlock()
		l.err = unlockClose(l.f)
		delete(l.rs.writers, l.path)
	})
	return l.err
}

func (b *Backend) acquireLease(sid message.SessionID) (*leaseHandle, error) {
	path := b.leasePath(sid)
	b.rs.mu.Lock()
	defer b.rs.mu.Unlock()
	if b.rs.writers[path] {
		return nil, journal.ErrLeaseBusy
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.ErrNotFound
		}
		return nil, err
	}
	if err := lockFile(f, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if isFlockBusy(err) {
			return nil, journal.ErrLeaseBusy
		}
		return nil, err
	}
	b.rs.writers[path] = true
	return &leaseHandle{f: f, path: path, rs: b.rs}, nil
}

func (b *Backend) Create(ctx context.Context, sid message.SessionID, header []byte) (journal.Writer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(sid) {
		return nil, journal.ErrConflict
	}
	gen, err := parseHistory(sid, header)
	if err != nil {
		return nil, err
	}
	exists, err := b.hasUnreadyOrExisting(sid)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, journal.ErrExists
	}
	if err := os.MkdirAll(b.sessionDir(sid), dirPerm); err != nil {
		return nil, err
	}
	syncDir(b.sessionDir(sid))
	syncDir(filepath.Join(b.root, "sessions"))

	lease, err := b.acquireLease(sid)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			lease.Close()
		}
	}()
	// Re-check under the write lease.
	exists, err = b.hasUnreadyOrExisting(sid)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, journal.ErrExists
	}

	tmp, err := os.CreateTemp(b.sessionDir(sid), ".history-*.tmp")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	if err := writeAll(tmp, header); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return nil, err
	}
	if err := os.Rename(tmpName, b.historyPath(sid)); err != nil {
		os.Remove(tmpName)
		return nil, err
	}
	syncDir(b.sessionDir(sid))

	f, err := os.OpenFile(b.historyPath(sid), os.O_RDWR, filePerm)
	if err != nil {
		return nil, err
	}
	diskGen, err := readHeaderOnFile(f)
	if err != nil || diskGen != gen {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, journal.ErrConflict
	}
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		f.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	b.retainRef(sid)
	ok = true
	return &writer{
		b:      b,
		sid:    sid,
		f:      f,
		lease:  lease,
		gen:    diskGen,
		offset: offset,
		synced: offset,
	}, nil
}

func (b *Backend) hasUnreadyOrExisting(sid message.SessionID) (bool, error) {
	m, err := b.LoadManifest(context.Background(), sid)
	if err != nil && !errors.Is(err, journal.ErrNotFound) {
		return false, err
	}
	if err == nil && m.State != journal.Creating {
		return true, nil
	}
	_, err = os.Stat(b.historyPath(sid))
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func readHeaderOnFile(f *os.File) (string, error) {
	_, err := f.Seek(0, io.SeekStart)
	if err != nil {
		return "", err
	}
	h, err := readHeader(f)
	if err != nil {
		return "", err
	}
	return h.Generation, nil
}

func (b *Backend) Acquire(ctx context.Context, sid message.SessionID) (journal.Writer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(sid) {
		return nil, journal.ErrNotFound
	}
	m, err := b.LoadManifest(ctx, sid)
	if err != nil {
		return nil, err // ErrNotFound for unknown sessions
	}
	if m.State == journal.Deleting {
		return nil, journal.ErrLeaseBusy
	}
	if m.State != journal.Ready {
		return nil, journal.ErrNotFound
	}
	if _, err := os.Stat(b.historyPath(sid)); err != nil {
		if os.IsNotExist(err) {
			return nil, journal.ErrNotFound
		}
		return nil, err
	}
	lease, err := b.acquireLease(sid)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(b.historyPath(sid), os.O_RDWR, filePerm)
	if err != nil {
		lease.Close()
		if os.IsNotExist(err) {
			return nil, journal.ErrNotFound
		}
		return nil, err
	}
	h, err := readHeader(f)
	if err != nil {
		f.Close()
		lease.Close()
		return nil, err
	}
	if h.ID != "" && h.ID != sid {
		f.Close()
		lease.Close()
		return nil, journal.ErrConflict
	}
	if h.Version != nil && *h.Version > 1 {
		f.Close()
		lease.Close()
		return nil, journal.ErrUnsupported
	}
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		f.Close()
		lease.Close()
		return nil, err
	}
	b.retainRef(sid)
	return &writer{
		b:      b,
		sid:    sid,
		f:      f,
		lease:  lease,
		gen:    h.Generation,
		offset: offset,
		synced: offset,
	}, nil
}

func (b *Backend) Open(ctx context.Context, sid message.SessionID) (journal.Reader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(sid) {
		return nil, journal.ErrNotFound
	}
	f, err := os.Open(b.historyPath(sid))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, journal.ErrNotFound
		}
		return nil, err
	}
	h, err := readHeader(f)
	if err != nil || (h.ID != "" && h.ID != sid) {
		f.Close()
		return nil, journal.ErrConflict
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	b.retainRef(sid)
	return &reader{
		b:     b,
		sid:   sid,
		f:     f,
		gen:   h.Generation,
		end:   st.Size(),
		fixed: true,
	}, nil
}

func (b *Backend) Delete(ctx context.Context, sid message.SessionID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validID(sid) {
		return journal.ErrConflict
	}
	m, err := b.LoadManifest(ctx, sid)
	if err != nil {
		if errors.Is(err, journal.ErrNotFound) {
			if _, serr := os.Stat(b.sessionDir(sid)); os.IsNotExist(serr) {
				return nil
			}
			return journal.ErrNotFound
		}
		return err
	}
	b.rs.mu.Lock()
	c := b.rs.guards[sid]
	busy := c != nil && (c.shared > 0 || c.refs > 0)
	localExcl := c != nil && c.exclusive
	b.rs.mu.Unlock()
	if busy {
		return journal.ErrLeaseBusy
	}
	if m.State != journal.Deleting {
		if m.State == journal.Deleted {
			if err := os.RemoveAll(b.sessionDir(sid)); err != nil {
				return err
			}
			syncDir(filepath.Join(b.root, "sessions"))
			return nil
		}
		return journal.ErrConflict
	}

	var held []*os.File
	release := func() {
		for _, f := range held {
			unlockClose(f)
		}
	}
	defer release()

	// Cross-process active writers are excluded by history.lease itself.
	if _, err := os.Stat(b.leasePath(sid)); err == nil {
		lf, err := flockPath(b.leasePath(sid), syscall.LOCK_EX)
		if err != nil {
			if errors.Is(err, journal.ErrLeaseBusy) {
				return journal.ErrLeaseBusy
			}
			return err
		}
		held = append(held, lf)
	}
	if !localExcl {
		gf, err := flockPath(b.guardLockPath(sid), syscall.LOCK_EX)
		if err != nil {
			if errors.Is(err, journal.ErrLeaseBusy) {
				return journal.ErrLeaseBusy
			}
			return err
		}
		held = append(held, gf)
	}
	// Re-check in-process references after taking OS locks.
	b.rs.mu.Lock()
	if c := b.rs.guards[sid]; c != nil && (c.shared > 0 || c.refs > 0) {
		b.rs.mu.Unlock()
		return journal.ErrLeaseBusy
	}
	b.rs.mu.Unlock()

	if err := os.RemoveAll(b.sessionDir(sid)); err != nil {
		return err
	}
	os.RemoveAll(b.blobMetaDir(sid))
	syncDir(filepath.Join(b.root, "sessions"))
	return nil
}

type stream struct {
	mu      sync.Mutex
	f       *os.File
	r       io.Reader
	closed  bool
	onClose func()
}

func (s *stream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}
	return s.r.Read(p)
}

func (s *stream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	err := s.f.Close()
	if s.onClose != nil {
		s.onClose()
	}
	return err
}

func (b *Backend) newStream(sid message.SessionID, src *os.File, off, n int64) (io.ReadCloser, error) {
	fd, err := syscall.Dup(int(src.Fd()))
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "journal-stream")
	if f == nil {
		syscall.Close(fd)
		return nil, os.ErrInvalid
	}
	b.retainRef(sid)
	return &stream{
		f: f,
		r: io.NewSectionReader(f, off, n),
		onClose: func() {
			b.releaseRef(sid)
		},
	}, nil
}

// reader serves Open handles. fixed is always true for Open: Snapshot and
// ReadRange refer to the captured prefix.
type reader struct {
	mu     sync.Mutex
	b      *Backend
	sid    message.SessionID
	f      *os.File
	gen    string
	end    int64
	fixed  bool
	closed bool
}

func (r *reader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	err := r.f.Close()
	r.b.releaseRef(r.sid)
	return err
}

func (r *reader) Snapshot(ctx context.Context) (io.ReadCloser, journal.Position, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, journal.Position{}, err
	}
	if r.closed {
		return nil, journal.Position{}, io.ErrClosedPipe
	}
	s, err := r.b.newStream(r.sid, r.f, 0, r.end)
	if err != nil {
		return nil, journal.Position{}, err
	}
	return s, journal.Position{Generation: r.gen, Offset: r.end}, nil
}

func (r *reader) ReadRange(ctx context.Context, pos journal.Position, n int64) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if r.closed {
		return nil, io.ErrClosedPipe
	}
	if pos.Generation != r.gen || pos.Offset < 0 || n < 0 || pos.Offset > r.end || n > r.end-pos.Offset {
		return nil, journal.ErrConflict
	}
	return r.b.newStream(r.sid, r.f, pos.Offset, n)
}

type writer struct {
	mu     sync.Mutex
	b      *Backend
	sid    message.SessionID
	f      *os.File
	lease  *leaseHandle
	gen    string
	offset int64
	synced int64
	closed bool
}

func (w *writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	err1 := w.f.Close()
	err2 := w.lease.Close()
	w.b.releaseRef(w.sid)
	if err1 != nil {
		return err1
	}
	return err2
}

func (w *writer) checkPos(p journal.Position) error {
	if w.closed {
		return io.ErrClosedPipe
	}
	if p.Generation != w.gen || p.Offset != w.offset {
		return journal.ErrConflict
	}
	st, err := w.f.Stat()
	if err != nil {
		return err
	}
	if st.Size() != w.offset {
		return journal.ErrConflict
	}
	return nil
}

func (w *writer) Append(ctx context.Context, pos journal.Position, data []byte) (journal.Position, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return journal.Position{}, err
	}
	if err := w.checkPos(pos); err != nil {
		return journal.Position{}, err
	}
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return journal.Position{}, journal.ErrConflict
	}
	for _, l := range bytes.Split(data[:len(data)-1], []byte{'\n'}) {
		if len(l) == 0 || !json.Valid(l) {
			return journal.Position{}, journal.ErrConflict
		}
	}
	for off := 0; off < len(data); {
		n, err := w.f.WriteAt(data[off:], w.offset+int64(off))
		if err != nil {
			return journal.Position{}, err
		}
		off += n
	}
	w.offset += int64(len(data))
	return journal.Position{Generation: w.gen, Offset: w.offset}, nil
}

func (w *writer) Replace(ctx context.Context, pos journal.Position, src io.Reader) (journal.Position, error) {
	w.mu.Lock()
	if err := ctx.Err(); err != nil {
		w.mu.Unlock()
		return journal.Position{}, err
	}
	if err := w.checkPos(pos); err != nil {
		w.mu.Unlock()
		return journal.Position{}, err
	}
	w.mu.Unlock()

	data, err := io.ReadAll(&ctxReader{ctx: ctx, r: src})
	if err != nil {
		return journal.Position{}, err
	}
	newGen, err := parseHistory(w.sid, data)
	if err != nil {
		return journal.Position{}, err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.checkPos(pos); err != nil {
		return journal.Position{}, err
	}

	tmp, err := os.CreateTemp(w.b.sessionDir(w.sid), ".replace-*.tmp")
	if err != nil {
		return journal.Position{}, err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if err := writeAll(tmp, data); err != nil {
		cleanup()
		return journal.Position{}, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return journal.Position{}, err
	}
	if err := os.Rename(tmpName, w.b.historyPath(w.sid)); err != nil {
		cleanup()
		return journal.Position{}, err
	}
	syncDir(w.b.sessionDir(w.sid))
	old := w.f
	w.f = tmp
	w.gen = newGen
	w.offset = int64(len(data))
	w.synced = w.offset
	old.Close()
	return journal.Position{Generation: w.gen, Offset: w.offset}, nil
}

func (w *writer) Sync(ctx context.Context, pos journal.Position) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.closed {
		return io.ErrClosedPipe
	}
	if pos.Generation != w.gen || pos.Offset < 0 || pos.Offset > w.offset {
		return journal.ErrConflict
	}
	if err := w.f.Sync(); err != nil {
		return err
	}
	if pos.Offset > w.synced {
		w.synced = pos.Offset
	}
	return nil
}

func (w *writer) Snapshot(ctx context.Context) (io.ReadCloser, journal.Position, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, journal.Position{}, err
	}
	if w.closed {
		return nil, journal.Position{}, io.ErrClosedPipe
	}
	s, err := w.b.newStream(w.sid, w.f, 0, w.offset)
	if err != nil {
		return nil, journal.Position{}, err
	}
	return s, journal.Position{Generation: w.gen, Offset: w.offset}, nil
}

func (w *writer) ReadRange(ctx context.Context, pos journal.Position, n int64) (io.ReadCloser, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if w.closed {
		return nil, io.ErrClosedPipe
	}
	if pos.Generation != w.gen || pos.Offset < 0 || n < 0 || pos.Offset > w.offset || n > w.offset-pos.Offset {
		return nil, journal.ErrConflict
	}
	return w.b.newStream(w.sid, w.f, pos.Offset, n)
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
