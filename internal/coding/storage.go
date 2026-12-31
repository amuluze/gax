package coding

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// Creation owns the lifecycle guard until the ready manifest is published.
// Once handed off, only the writer goroutine touches the lease or its offset.
func create(ctx context.Context, c Config, params OpenOptions) (journal.Writer, journal.Meta, journal.Manifest, error) {
	id := message.SessionID(c.NewID("session"))
	gen := c.NewID("generation")
	now := c.Now().UTC()
	store := c.Store
	db := c.Meta
	lock, err := store.Guard(ctx, id, true)
	if err != nil {
		return nil, journal.Meta{}, journal.Manifest{}, err
	}
	defer lock.Close()
	manifest := journal.Manifest{Session: id, State: journal.Creating}
	rev, err := db.SaveManifest(ctx, 0, manifest)
	if err != nil {
		return nil, journal.Meta{}, journal.Manifest{}, err
	}
	header, err := history.NewHeader(string(id), gen, params.CWD, now)
	if err != nil {
		return nil, journal.Meta{}, journal.Manifest{}, err
	}
	header = append(header, '\n')
	ctx = context.Background()
	w, err := store.Create(ctx, id, header)
	if err != nil {
		return nil, journal.Meta{}, journal.Manifest{}, err
	}
	meta := journal.Meta{
		Session: id, CWD: params.CWD, CreatedAt: now, UpdatedAt: now,
		Position:    journal.Position{Generation: gen, Offset: int64(len(header))},
		WorkspaceID: c.workspaceID, ModelProvider: c.DefaultModel.Provider, ModelID: c.DefaultModel.Model,
	}
	autoConfirm := true
	if c.ResolveModel != nil {
		if _, desc, fromCat, ok := c.ResolveModel(c.DefaultModel.Provider, c.DefaultModel.Model); ok && fromCat && desc.Protocol != "demo" {
			autoConfirm = false
		}
	}
	if c.DefaultModel.TargetID != "" && autoConfirm {
		meta.ConfirmedTargetID = c.DefaultModel.TargetID
	}
	if err = w.Sync(ctx, meta.Position); err == nil {
		meta.MetaCASRevision, err = db.SaveMeta(ctx, 0, meta)
	}
	if err == nil {
		manifest.State = journal.Ready
		manifest.Revision, err = db.SaveManifest(ctx, rev, manifest)
	}
	if err != nil {
		w.Close()
		return nil, journal.Meta{}, journal.Manifest{}, err
	}
	return w, meta, manifest, nil
}

type writeIntent struct {
	meta             journal.Meta
	manifest         *journal.Manifest
	manifestExpected uint64
	critical         bool
	syncBeforeMeta   bool
	entry            *session.HistoryItem
	rawEntry         *history.Entry
	line             []byte
	bytes            int64
	loc              bodyLocation // journal range of the entry line, set once appended and synced
	finish           func(*coordinator, error)
}

// entryID is the history entry this intent persists, if any.
func (x *writeIntent) entryID() message.EntryID {
	switch {
	case x.entry != nil:
		return x.entry.ID
	case x.rawEntry != nil:
		return x.rawEntry.ID
	}
	return ""
}

type storage struct {
	db     journal.MetaStore
	lease  journal.Writer
	reader journal.Reader
	pos    journal.Position
	guard  io.Closer
}

func (w *storage) save(x *writeIntent) error {
	if w.lease == nil {
		return session.ErrReadOnly
	}
	ctx := context.Background()
	if x.entry != nil || x.rawEntry != nil {
		line := x.line
		if line == nil {
			if x.rawEntry != nil {
				b, err := history.EncodeEntry(*x.rawEntry)
				if err != nil {
					return err
				}
				line = append(b, '\n')
			} else {
				var err error
				line, err = encode(*x.entry)
				if err != nil {
					return err
				}
			}
		}
		// Append returns the new tail, so the line occupies [tail, tail+len).
		start := w.pos
		pos, err := w.lease.Append(ctx, w.pos, line)
		if err != nil {
			return err
		}
		w.pos = pos
		if err = w.lease.Sync(ctx, pos); err != nil {
			return err
		}
		x.meta.Position = w.pos
		x.loc = bodyLocation{pos: start, length: int64(len(line))}
	}
	if x.syncBeforeMeta {
		if err := w.lease.Sync(ctx, x.meta.Position); err != nil {
			return err
		}
	}
	if x.manifest != nil {
		rev, err := w.db.SaveManifest(ctx, x.manifestExpected, *x.manifest)
		if err != nil {
			return err
		}
		x.manifest.Revision = rev
	}
	rev, err := w.db.SaveMeta(ctx, x.meta.MetaCASRevision, x.meta)
	if err == nil {
		x.meta.MetaCASRevision = rev
	}
	return err
}
func (w *storage) run(s *Session) {
	// The live lease is the cold-read Reader for the body cache (G96): its
	// ReadRange serves any generation-current range, including later appends.
	// C installs it through the command queue, ahead of every completion, so
	// the first path sync can adopt the persisted prefix; a session disposed
	// before C takes the command is closing and needs no reader.
	var reader journal.Reader
	if w.reader != nil {
		reader = w.reader
	} else if w.lease != nil {
		reader = w.lease
	}
	if reader != nil {
		attach := func(c *coordinator) {
			c.s.bodies.reader = reader
			c.syncPath()
		}
		select {
		case s.priority <- attach:
		case <-s.dispose:
		}
	}
	for x := range s.writes {
		err := w.save(&x)
		s.priority <- func(c *coordinator) {
			c.writing = false
			c.subWriteBytes(x.bytes)
			if err == nil {
				c.meta = x.meta
				if id := x.entryID(); id != "" {
					c.bodyConfirmed(id, x.loc)
				}
			}
			if x.manifest != nil && x.manifest.Revision > x.manifestExpected {
				c.manifest = *x.manifest
			}
			if err != nil && x.critical {
				c.saveErr = err
				c.historyEvent(nil)
				c.notifySaveError()
			}
			c.doneWriteSeq = c.activeWriteSeq
			x.finish(c, err)
			c.pumpWrites()
			c.releaseFlush()
			c.checkDrain()
		}
	}
	if w.lease != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := w.lease.Sync(ctx, w.pos)
		s.closeErr = errors.Join(s.closeErr, err, w.lease.Close())
	}
	if w.reader != nil {
		s.closeErr = errors.Join(s.closeErr, w.reader.Close())
	}
	if w.guard != nil {
		s.closeErr = errors.Join(s.closeErr, w.guard.Close())
	}
	close(s.writerDone)
}

type pendingWrite struct {
	validate       func(*journal.Meta) error
	mutate         func(*journal.Meta)
	manifestMutate func(*journal.Manifest)
	critical       bool
	syncBeforeMeta bool
	entry          *session.HistoryItem
	rawEntry       *history.Entry
	line           []byte
	bytes          int64
	finish         func(*coordinator, error)
}

// enqueueWrite registers a field-level intent. It is applied to the last
// confirmed Meta only when it reaches the head of the FIFO, never to a stale
// snapshot captured while another write was in flight.
func (c *coordinator) enqueueWrite(entry *session.HistoryItem, mutate func(*journal.Meta), critical bool, finish func(*coordinator, error)) {
	line, n := writePayload(entry, nil)
	c.writeSeq++
	c.writeQueue = append(c.writeQueue, pendingWrite{mutate: mutate, critical: critical, entry: entry, line: line, bytes: n, finish: finish})
	c.addWriteBytes(n)
	c.pumpWrites()
}

func (c *coordinator) enqueueRawWrite(item *session.HistoryItem, raw *history.Entry, mutate func(*journal.Meta), manifestMutate func(*journal.Manifest), critical bool, finish func(*coordinator, error)) {
	line, n := writePayload(item, raw)
	c.writeSeq++
	c.writeQueue = append(c.writeQueue, pendingWrite{rawEntry: raw, mutate: mutate, manifestMutate: manifestMutate, critical: critical, entry: item, line: line, bytes: n, finish: finish})
	c.addWriteBytes(n)
	c.pumpWrites()
}
func (c *coordinator) enqueueWorkspaceWrite(entry *session.HistoryItem, mutate func(*journal.Meta), manifestMutate func(*journal.Manifest), critical bool, finish func(*coordinator, error)) {
	line, n := writePayload(entry, nil)
	c.writeSeq++
	c.writeQueue = append(c.writeQueue, pendingWrite{mutate: mutate, manifestMutate: manifestMutate, critical: critical, entry: entry, line: line, bytes: n, finish: finish})
	c.addWriteBytes(n)
	c.pumpWrites()
}
func (c *coordinator) enqueueValidatedWrite(entry *session.HistoryItem, validate func(*journal.Meta) error, mutate func(*journal.Meta), critical, syncBeforeMeta bool, finish func(*coordinator, error)) {
	line, n := writePayload(entry, nil)
	c.writeSeq++
	c.writeQueue = append(c.writeQueue, pendingWrite{validate: validate, mutate: mutate, critical: critical, syncBeforeMeta: syncBeforeMeta, entry: entry, line: line, bytes: n, finish: finish})
	c.addWriteBytes(n)
	c.pumpWrites()
}
func (c *coordinator) pumpWrites() {
	if c.writing || len(c.writeQueue) == 0 {
		return
	}
	p := c.writeQueue[0]
	c.writeQueue = c.writeQueue[1:]
	m := cloneMeta(c.meta)
	m.UpdatedAt = c.s.cfg.Now().UTC()
	if p.validate != nil {
		if err := p.validate(&m); err != nil {
			c.activeWriteSeq = c.writeSeq - uint64(len(c.writeQueue))
			c.doneWriteSeq = c.activeWriteSeq
			c.subWriteBytes(p.bytes)
			p.finish(c, err)
			c.releaseFlush()
			c.checkDrain()
			c.pumpWrites()
			return
		}
	}
	if p.mutate != nil {
		p.mutate(&m)
	}
	var manifest *journal.Manifest
	var manifestRev uint64
	if p.manifestMutate != nil {
		cp := c.manifest
		cp.Claims = slices.Clone(c.manifest.Claims)
		p.manifestMutate(&cp)
		manifest = &cp
		manifestRev = c.manifest.Revision
	}
	c.activeWriteSeq = c.writeSeq - uint64(len(c.writeQueue))
	c.writing = true
	c.s.writes <- writeIntent{meta: m, manifest: manifest, manifestExpected: manifestRev, critical: p.critical, syncBeforeMeta: p.syncBeforeMeta, entry: p.entry, rawEntry: p.rawEntry, line: p.line, bytes: p.bytes, finish: p.finish}
}
func (c *coordinator) drainWrites(fn func()) {
	if !c.writing && len(c.writeQueue) == 0 && c.doneWriteSeq == c.writeSeq {
		fn()
		return
	}
	c.drainQueue = append(c.drainQueue, fn)
}
func (c *coordinator) checkDrain() {
	if c.writing || len(c.writeQueue) != 0 || c.doneWriteSeq != c.writeSeq {
		return
	}
	q := c.drainQueue
	c.drainQueue = nil
	for _, f := range q {
		f()
	}
}

func cloneMeta(src journal.Meta) journal.Meta {
	dst := src
	dst.Pending = slices.Clone(src.Pending)
	for i := range dst.Pending {
		dst.Pending[i].Files = slices.Clone(src.Pending[i].Files)
	}
	dst.Staged = slices.Clone(src.Staged)
	for i := range dst.Staged {
		dst.Staged[i].Files = slices.Clone(src.Staged[i].Files)
	}
	dst.Restores = slices.Clone(src.Restores)
	for i := range dst.Restores {
		dst.Restores[i].Items = slices.Clone(src.Restores[i].Items)
		for j := range dst.Restores[i].Items {
			dst.Restores[i].Items[j].Files = slices.Clone(src.Restores[i].Items[j].Files)
		}
	}
	dst.Draft.Files = slices.Clone(src.Draft.Files)
	return dst
}

func encode(e session.HistoryItem) ([]byte, error) {
	line, err := history.EncodeEntry(history.FromHistoryItem(e))
	if err != nil {
		return nil, err
	}
	return append(line, '\n'), nil
}
