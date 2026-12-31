package store

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

const (
	dirPerm      = 0o700
	filePerm     = 0o600
	maxBlobBytes = 20 << 20

	defaultSessionBlobQuota = int64(512 << 20)
	defaultRootBlobQuota    = int64(4 << 30)
)

// Backend is a filesystem implementation of the journal Store, MetaStore and
// BlobStore ports rooted at a single data directory.
type Backend struct {
	root             string
	rs               *rootState
	sessionBlobQuota int64
	rootBlobQuota    int64
}

var (
	_ journal.Store         = (*Backend)(nil)
	_ journal.MetaStore     = (*Backend)(nil)
	_ journal.BlobStore     = (*Backend)(nil)
	_ journal.MemoryBackend = (*Backend)(nil)
)

type guardCounts struct {
	shared    int
	exclusive bool
	refs      int // open handles and streams that pin deletion
}

// rootState is shared by all Backend instances in this process that resolve to
// the same canonical root. OS flock protects across processes.
type rootState struct {
	mu      sync.Mutex
	guards  map[message.SessionID]*guardCounts
	writers map[string]bool // canonical history.lease path -> held here
	temps   map[string]bool // in-flight blob temp paths
}

var processRoots sync.Map // canonical root string -> *rootState

func New(root string) (*Backend, error) {
	if root == "" {
		return nil, errors.New("store: empty root")
	}
	if err := os.MkdirAll(root, dirPerm); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	for _, sub := range []string{"sessions", "manifests", "locks"} {
		p := filepath.Join(abs, sub)
		if err := os.MkdirAll(p, dirPerm); err != nil {
			return nil, err
		}
		syncDir(p)
	}
	syncDir(abs)

	rs := &rootState{
		guards:  make(map[message.SessionID]*guardCounts),
		writers: make(map[string]bool),
		temps:   make(map[string]bool),
	}
	actual, _ := processRoots.LoadOrStore(abs, rs)
	return &Backend{root: abs, rs: actual.(*rootState), sessionBlobQuota: defaultSessionBlobQuota, rootBlobQuota: defaultRootBlobQuota}, nil
}

func (b *Backend) sessionDir(sid message.SessionID) string {
	return filepath.Join(b.root, "sessions", string(sid))
}

// SessionDir returns the per-session directory holding history.jsonl,
// history.lease and blobs. coding uses it only for its instance-private,
// discardable cold receipt index; journal files are never written through it.
func (b *Backend) SessionDir(sid message.SessionID) string {
	return b.sessionDir(sid)
}

func (b *Backend) historyPath(sid message.SessionID) string {
	return filepath.Join(b.sessionDir(sid), "history.jsonl")
}

func (b *Backend) leasePath(sid message.SessionID) string {
	return filepath.Join(b.sessionDir(sid), "history.lease")
}

func (b *Backend) statePath(sid message.SessionID) string {
	return filepath.Join(b.sessionDir(sid), "state.json")
}

func (b *Backend) blobsDir(sid message.SessionID) string {
	return filepath.Join(b.sessionDir(sid), "blobs")
}

func (b *Backend) blobMetaDir(sid message.SessionID) string {
	return filepath.Join(b.root, "blobmeta", string(sid))
}

func (b *Backend) manifestPath(sid message.SessionID) string {
	return filepath.Join(b.root, "manifests", string(sid)+".json")
}

func (b *Backend) guardLockPath(sid message.SessionID) string {
	return filepath.Join(b.root, "locks", string(sid)+".lock")
}

func (b *Backend) casLockPath(sid message.SessionID) string {
	return filepath.Join(b.root, "locks", string(sid)+".cas")
}

func validID(sid message.SessionID) bool {
	s := string(sid)
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}

func lockFile(f *os.File, how int) error {
	return syscall.Flock(int(f.Fd()), how)
}

func isFlockBusy(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}

// flockPath opens path and takes a non-blocking flock.
func flockPath(path string, how int) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f, how|syscall.LOCK_NB); err != nil {
		f.Close()
		if isFlockBusy(err) {
			return nil, journal.ErrLeaseBusy
		}
		return nil, err
	}
	return f, nil
}

func unlockClose(f *os.File) error {
	err1 := lockFile(f, syscall.LOCK_UN)
	err2 := f.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

func (b *Backend) addRefLocked(sid message.SessionID) {
	g := b.rs.guards[sid]
	if g == nil {
		g = &guardCounts{}
		b.rs.guards[sid] = g
	}
	g.refs++
}

func (b *Backend) releaseRef(sid message.SessionID) {
	b.rs.mu.Lock()
	if g := b.rs.guards[sid]; g != nil {
		if g.refs > 0 {
			g.refs--
		}
	}
	b.rs.mu.Unlock()
}

func (b *Backend) retainRef(sid message.SessionID) {
	b.rs.mu.Lock()
	b.addRefLocked(sid)
	b.rs.mu.Unlock()
}

type guardHandle struct {
	once sync.Once
	f    *os.File
	rs   *rootState
	sid  message.SessionID
	excl bool
}

func (g *guardHandle) Close() error {
	g.once.Do(func() {
		g.rs.mu.Lock()
		defer g.rs.mu.Unlock()
		unlockClose(g.f)
		if c := g.rs.guards[g.sid]; c != nil {
			if g.excl {
				c.exclusive = false
			} else if c.shared > 0 {
				c.shared--
			}
		}
	})
	return nil
}

func (b *Backend) Guard(ctx context.Context, sid message.SessionID, exclusive bool) (io.Closer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validID(sid) {
		return nil, journal.ErrConflict
	}
	b.rs.mu.Lock()
	defer b.rs.mu.Unlock()

	c := b.rs.guards[sid]
	if c != nil {
		if c.exclusive || (exclusive && (c.shared > 0 || c.refs > 0)) {
			return nil, journal.ErrLeaseBusy
		}
	}
	f, err := flockPath(b.guardLockPath(sid), lockHow(exclusive))
	if err != nil {
		return nil, err
	}
	if c == nil {
		c = &guardCounts{}
		b.rs.guards[sid] = c
	}
	if exclusive {
		c.exclusive = true
	} else {
		c.shared++
	}
	return &guardHandle{f: f, rs: b.rs, sid: sid, excl: exclusive}, nil
}

func lockHow(exclusive bool) int {
	if exclusive {
		return syscall.LOCK_EX
	}
	return syscall.LOCK_SH
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func atomicWrite(dir, target string, data []byte) (err error) {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if err = writeAll(tmp, data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, target); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}
