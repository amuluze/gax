package termhost

import (
	"context"
	"sync"
)

// Pool keeps one user PTY session per workspace path. Sessions are independent
// of any Agent session lifecycle and persist across UI rail collapse/expand.
type Pool struct {
	mu   sync.Mutex
	cfg  func(cwd string) Config
	byWD map[string]*Session
}

// NewPool creates a workspace-keyed terminal pool. cfgFor may return a custom
// shell (used by tests); nil uses default login shell settings.
func NewPool(cfgFor func(cwd string) Config) *Pool {
	if cfgFor == nil {
		cfgFor = func(cwd string) Config { return Config{CWD: cwd} }
	}
	return &Pool{cfg: cfgFor, byWD: map[string]*Session{}}
}

// Get returns the existing session for cwd or creates and starts one.
func (p *Pool) Get(cwd string) (*Session, error) {
	p.mu.Lock()
	if s, ok := p.byWD[cwd]; ok {
		p.mu.Unlock()
		return s, nil
	}
	p.mu.Unlock()

	cfg := p.cfg(cwd)
	cfg.CWD = cwd
	s, err := New(cfg)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if existing, ok := p.byWD[cwd]; ok {
		p.mu.Unlock()
		_ = s.Close(context.Background())
		return existing, nil
	}
	p.byWD[cwd] = s
	p.mu.Unlock()
	return s, nil
}

// Peek returns the session for cwd without creating one.
func (p *Pool) Peek(cwd string) *Session {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.byWD[cwd]
}

// RemoveWorkspace terminates and drops only the user terminal for cwd.
func (p *Pool) RemoveWorkspace(ctx context.Context, cwd string) error {
	p.mu.Lock()
	s, ok := p.byWD[cwd]
	delete(p.byWD, cwd)
	p.mu.Unlock()
	if !ok {
		return nil
	}
	return s.Close(ctx)
}

// CloseAll terminates every user PTY session and clears the pool.
func (p *Pool) CloseAll(ctx context.Context) {
	p.mu.Lock()
	list := make([]*Session, 0, len(p.byWD))
	for _, s := range p.byWD {
		list = append(list, s)
	}
	p.byWD = map[string]*Session{}
	p.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range list {
		wg.Add(1)
		go func(s *Session) {
			defer wg.Done()
			_ = s.Close(ctx)
		}(s)
	}
	wg.Wait()
}
