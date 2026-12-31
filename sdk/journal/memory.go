package journal

import (
	"context"
	"io"
	"slices"
	"sync"

	"github.com/amu/gax/sdk/message"
)

// NewMemory shares lifecycle, history and objects across all three ports.
// Sync only confirms publication within this process.
func NewMemory() MemoryBackend {
	return &memory{sessions: make(map[message.SessionID]*memorySession)}
}

// mu serializes short state changes across ports. No caller-supplied I/O runs
// under it. A guard is a reservation, not a held mutex.
type memory struct {
	mu        sync.Mutex
	sessions  map[message.SessionID]*memorySession
	blobBytes int64
}

type memorySession struct {
	exclusive   bool
	refs        int // shared guards, handles, live streams and in-flight puts
	writing     bool
	manifest    Manifest
	meta        Meta
	history     memoryView
	synced      int64
	generations map[string]struct{}
	blobs       map[string]memoryBlob
	blobBytes   int64
}

type memoryGuard struct {
	store     *memory
	sid       message.SessionID
	exclusive bool
	closed    bool
}

func (b *memory) Guard(ctx context.Context, sid message.SessionID, exclusive bool) (io.Closer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sid == "" {
		return nil, ErrConflict
	}
	s := b.sessions[sid]
	if s == nil {
		s = &memorySession{}
		b.sessions[sid] = s
	}
	if s.exclusive || (exclusive && s.refs != 0) {
		return nil, ErrLeaseBusy
	}
	if exclusive {
		s.exclusive = true
	} else {
		s.refs++
	}
	return &memoryGuard{store: b, sid: sid, exclusive: exclusive}, nil
}

func (g *memoryGuard) Close() error {
	b := g.store
	b.mu.Lock()
	defer b.mu.Unlock()
	if !g.closed {
		g.closed = true
		s := b.sessions[g.sid]
		if g.exclusive {
			s.exclusive = false
		} else {
			s.refs--
		}
		if s.manifest.Revision == 0 && s.refs == 0 {
			delete(b.sessions, g.sid)
		}
	}
	return nil
}

func (s *memorySession) ready() bool { return s != nil && s.manifest.State == Ready }
func (s *memorySession) writable() bool {
	return s.ready() || (s != nil && s.exclusive && s.manifest.State == Creating)
}

func (s *memorySession) requireExclusive() error {
	if s == nil || s.manifest.Revision == 0 {
		return ErrNotFound
	}
	if !s.exclusive || s.refs != 0 {
		return ErrLeaseBusy
	}
	return nil
}

func (s *memorySession) deleting() error {
	if err := s.requireExclusive(); err != nil {
		return err
	}
	if s.manifest.State != Deleting {
		return ErrConflict
	}
	return nil
}

func cloneManifest(m Manifest) Manifest { m.Claims = slices.Clone(m.Claims); return m }

func (b *memory) LoadManifest(ctx context.Context, sid message.SessionID) (Manifest, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	s := b.sessions[sid]
	if s == nil || s.manifest.Revision == 0 {
		return Manifest{}, ErrNotFound
	}
	return cloneManifest(s.manifest), nil
}

func (b *memory) SaveManifest(ctx context.Context, expected uint64, m Manifest) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s := b.sessions[m.Session]
	if s == nil || s.manifest.Revision != expected {
		return 0, ErrConflict
	}
	old := s.manifest.State
	switch m.State {
	case Creating:
		if expected != 0 || !s.exclusive {
			return 0, ErrConflict
		}
	case Ready:
		if old != Ready && !(old == Creating && s.exclusive && s.meta.MetaCASRevision != 0 && s.meta.Position == s.history.position()) {
			return 0, ErrConflict
		}
	case Deleting:
		if old != Creating && old != Ready {
			return 0, ErrConflict
		}
		if err := s.requireExclusive(); err != nil {
			return 0, err
		}
		if len(s.manifest.Claims) != 0 {
			return 0, ErrConflict
		}
	case Deleted:
		if err := s.deleting(); err != nil {
			return 0, err
		}
		if s.meta.MetaCASRevision != 0 || s.history.data != nil || len(s.blobs) != 0 {
			return 0, ErrConflict
		}
		m = Manifest{Session: m.Session, State: Deleted}
	default:
		return 0, ErrConflict
	}
	m.Revision = expected + 1
	s.manifest = cloneManifest(m)
	return m.Revision, nil
}

func (b *memory) ListManifests(ctx context.Context, state Lifecycle) ([]Manifest, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []Manifest
	for _, s := range b.sessions {
		if s.manifest.Revision != 0 && (state == "" || s.manifest.State == state) {
			list = append(list, cloneManifest(s.manifest))
		}
	}
	return list, nil
}

func cloneStaged(items []message.StagedInput) []message.StagedInput {
	out := slices.Clone(items)
	for i := range out {
		out[i].Files = slices.Clone(out[i].Files)
	}
	return out
}

func cloneMeta(m Meta) Meta {
	m.Draft.Files = slices.Clone(m.Draft.Files)
	m.Staged = cloneStaged(m.Staged)
	m.Pending = slices.Clone(m.Pending)
	for i := range m.Pending {
		m.Pending[i].Files = slices.Clone(m.Pending[i].Files)
	}
	m.Restores = slices.Clone(m.Restores)
	for i := range m.Restores {
		m.Restores[i].Items = cloneStaged(m.Restores[i].Items)
	}
	return m
}

func (b *memory) LoadMeta(ctx context.Context, sid message.SessionID) (Meta, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Meta{}, err
	}
	s := b.sessions[sid]
	if !s.ready() {
		return Meta{}, ErrNotFound
	}
	return cloneMeta(s.meta), nil
}

func (b *memory) SaveMeta(ctx context.Context, expected uint64, m Meta) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s := b.sessions[m.Session]
	if !s.writable() {
		return 0, ErrNotFound
	}
	p := m.Position
	if s.meta.MetaCASRevision != expected || p.Generation != s.history.generation || p.Offset <= 0 || p.Offset > s.synced || s.history.data[p.Offset-1] != '\n' {
		return 0, ErrConflict
	}
	m.MetaCASRevision = expected + 1
	s.meta = cloneMeta(m)
	return m.MetaCASRevision, nil
}

func (b *memory) ListMeta(ctx context.Context, f MetaFilter) ([]Summary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var list []Summary
	for _, s := range b.sessions {
		m := &s.meta
		if !s.ready() || (m.Archived && !f.IncludeArchived) || (f.CWD != "" && f.CWD != m.CWD) {
			continue
		}
		list = append(list, Summary{Session: m.Session, CWD: m.CWD, Title: m.Title, Archived: m.Archived, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt, EntryCount: m.EntryCount, ModelProvider: m.ModelProvider, ModelID: m.ModelID})
	}
	return list, nil
}

func (b *memory) DeleteMeta(ctx context.Context, sid message.SessionID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s := b.sessions[sid]
	if err := s.deleting(); err != nil {
		return err
	}
	s.meta = Meta{}
	return nil
}
