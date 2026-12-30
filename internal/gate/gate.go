// Package gate provides cross-session, context-cancellable workspace and
// canonical-path resource reservations for concurrent tool and bash slots.
package gate

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/amu/gax/sdk/tool"
)

type request struct {
	root     string
	effect   tool.Effect
	unknown  bool
	paths    []string
	done     chan struct{}
	granted  bool
	released bool
}

// Gate grants whole resource sets atomically. Requests acquire every resource
// together or wait in FIFO order, so partial lock holding and lock-order
// inversion cannot occur. No slot semaphore is held while waiting here.
type Gate struct {
	mu     sync.Mutex
	active []*request
	queue  []*request
}

func New() *Gate { return &Gate{} }

// NewSpec classifies a tool call's resources. unknown=true when Registration.Resources
// was nil, failed, or returned no path resources.
func NewSpec(root string, effect tool.Effect, resources []tool.Resource, known bool) request {
	if effect == 0 {
		effect = tool.Exec
	}
	r := request{root: cleanRoot(root), effect: effect}
	var paths []string
	for _, res := range resources {
		if res.Kind != "" && res.Kind != "path" {
			continue
		}
		if res.Key == "" {
			continue
		}
		paths = append(paths, canonicalPath(res.Key))
	}
	if !known || len(paths) == 0 {
		r.unknown = true
	} else {
		r.paths = dedupeSorted(paths)
	}
	return r
}

func cleanRoot(root string) string {
	if root == "" {
		return ""
	}
	return canonicalPath(root)
}

func canonicalPath(p string) string {
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	} else if parent, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(parent, filepath.Base(p))
	}
	return p
}

func dedupeSorted(in []string) []string {
	sort.Strings(in)
	out := in[:0]
	for _, s := range in {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

func rootsOverlap(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	return pathWithin(a, b) || pathWithin(b, a)
}

func pathsOverlap(a, b string) bool {
	return pathWithin(a, b) || pathWithin(b, a)
}

func pathWithin(child, parent string) bool {
	if child == parent {
		return true
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (r *request) isExclusive() bool {
	if r.unknown {
		// Unknown Read is not exclusive; unknown Write and Exec are.
		return r.effect != tool.Read
	}
	return r.effect == tool.Exec
}

func (r *request) isUnknownRead() bool {
	return r.unknown && r.effect == tool.Read
}

// conflicts implements the G07 / architecture 3x3 matrix plus path locks:
//   - unknown Write and ordinary Exec (finite bash included) are workspace-exclusive;
//   - unknown Read conflicts with any Write/Exec and shares with any Read;
//   - known Reads share workspace and path locks; known Writes share workspace with
//     non-overlapping paths and lock their canonical paths exclusively.
func (r *request) conflicts(o *request) bool {
	if !rootsOverlap(r.root, o.root) {
		return false
	}
	if r.isExclusive() || o.isExclusive() {
		return true
	}
	if r.isUnknownRead() && o.effect != tool.Read {
		return true
	}
	if o.isUnknownRead() && r.effect != tool.Read {
		return true
	}
	// Both are non-exclusive here. Check concrete path read/write locks.
	for _, pa := range r.paths {
		for _, pb := range o.paths {
			if pathsOverlap(pa, pb) && (r.effect == tool.Write || o.effect == tool.Write) {
				return true
			}
		}
	}
	return false
}

// Acquire blocks until this entire resource set is granted or ctx ends. The
// returned release function is idempotent and safe to transfer to a background job.
func (g *Gate) Acquire(ctx context.Context, root string, effect tool.Effect, resources []tool.Resource, known bool) (func(), error) {
	spec := NewSpec(root, effect, resources, known)
	spec.done = make(chan struct{})
	r := &spec
	g.mu.Lock()
	g.queue = append(g.queue, r)
	g.pumpLocked()
	g.mu.Unlock()

	select {
	case <-r.done:
		var once sync.Once
		return func() {
			once.Do(func() { g.release(r) })
		}, nil
	case <-ctx.Done():
		// Resolve grant-vs-cancel race under the mutex; never leak a grant.
		g.mu.Lock()
		if r.granted {
			if !r.released {
				r.released = true
				g.removeActiveLocked(r)
				g.pumpLocked()
			}
			g.mu.Unlock()
			return nil, ctx.Err()
		}
		g.removeQueuedLocked(r)
		g.pumpLocked()
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (g *Gate) pumpLocked() {
	// `blockers` holds active reservations plus earlier still-queued reservations.
	// A later request can bypass only a queued request with which it does NOT
	// conflict, giving FIFO order per conflict domain without stalling disjoint work.
	blockers := append([]*request(nil), g.active...)
	kept := g.queue[:0]
	for _, r := range g.queue {
		if r.granted || r.released {
			continue
		}
		blocked := false
		for _, b := range blockers {
			if r.conflicts(b) {
				blocked = true
				break
			}
		}
		if !blocked {
			r.granted = true
			g.active = append(g.active, r)
			blockers = append(blockers, r)
			close(r.done)
		} else {
			kept = append(kept, r)
			blockers = append(blockers, r)
		}
	}
	g.queue = kept
}

func (g *Gate) release(r *request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.released {
		return
	}
	r.released = true
	g.removeActiveLocked(r)
	g.pumpLocked()
}

func (g *Gate) removeActiveLocked(r *request) {
	for i, a := range g.active {
		if a == r {
			g.active = append(g.active[:i:i], g.active[i+1:]...)
			return
		}
	}
}

func (g *Gate) removeQueuedLocked(r *request) {
	for i, q := range g.queue {
		if q == r {
			g.queue = append(g.queue[:i:i], g.queue[i+1:]...)
			return
		}
	}
}
