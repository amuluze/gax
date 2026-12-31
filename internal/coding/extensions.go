package coding

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/amu/gax/internal/skills"
	"github.com/amu/gax/sdk/extension"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

var errHookIsolationFull = errors.New("hook isolation budget exhausted")

// runHookIsolated executes an untrusted callback on a worker goroutine with
// timeout and panic recovery. The Runtime-wide semaphore slot is acquired
// non-blockingly (fail fast instead of queueing behind runaway callbacks) and is
// only released when the callback goroutine ACTUALLY exits — timeouts do not
// reclaim a still-running callback's isolation budget.
func runHookIsolated(ctx context.Context, slots chan struct{}, timeout time.Duration, fn func(context.Context) error) error {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if slots != nil {
		select {
		case slots <- struct{}{}:
		default:
			return errHookIsolationFull
		}
	}
	release := func() {
		if slots != nil {
			<-slots
		}
	}
	hctx, cancel := context.WithTimeout(ctx, timeout)
	done := make(chan error, 1)
	go func() {
		defer release() // released only on actual callback exit, never on timeout
		defer func() {
			if r := recover(); r != nil {
				done <- errors.New("hook callback panic")
			}
		}()
		done <- fn(hctx)
	}()
	defer cancel()
	select {
	case err := <-done:
		return err
	case <-hctx.Done():
		return hctx.Err()
	}
}

func (s *Session) hookTimeout(configured, fallback time.Duration) time.Duration {
	if configured > 0 {
		return configured
	}
	return fallback
}

func (s *Session) initExtensions(cfg Config, cwd string) error {
	cmds, err := validateCommandDefs(cfg.Commands)
	if err != nil {
		return err
	}
	s.commands = cmds
	s.ensureHookSlots(&cfg)
	s.cfg.HookSlots = cfg.HookSlots
	if !cfg.Offline {
		s.rebuildSkills(context.Background(), cwd)
	}
	s.startOnEventHookDispatcher()
	return nil
}

func (s *Session) ensureHookSlots(cfg *Config) {
	if cfg.HookSlots == nil {
		cfg.HookSlots = make(chan struct{}, 8)
	}
}

// runBeforeRequestAppends runs configured BeforeRequest hooks sequentially and
// returns appended system blocks (non-strict failures ignored) or an error when
// StrictBeforeRequest vetoes the request. Caller must be on L (not C).
func (s *Session) runBeforeRequestAppends(ctx context.Context, runID message.RunID, modelID string, rev uint64, system []string) ([]string, error) {
	hooks := s.cfg.Hooks.BeforeRequest
	if len(hooks) == 0 {
		return nil, nil
	}
	var extra []string
	to := s.hookTimeout(s.cfg.HookBeforeTimeout, 3*time.Second)
	for _, h := range hooks {
		if h.Run == nil {
			continue
		}
		run := h.Run
		info := extension.RequestInfo{
			Session: s.id, Run: runID, Model: modelID, Revision: rev,
			System: slices.Clone(system),
		}
		var patch extension.RequestPatch
		err := runHookIsolated(ctx, s.cfg.HookSlots, to, func(hctx context.Context) error {
			p, err := run(hctx, info)
			patch = p
			return err
		})
		if err != nil {
			if s.cfg.Hooks.StrictBeforeRequest {
				return nil, &reasonCodedError{code: "hook_vetoed", err: err}
			}
			continue
		}
		for _, block := range patch.ExtraSystem {
			if strings.TrimSpace(block) != "" {
				extra = append(extra, block)
			}
		}
	}
	return extra, nil
}

// applyAfterToolHooks runs AfterTool hooks after tool completion and before the
// toolResult is persisted. On text change the original text is preserved as an
// audit rawBlob reference. Failures/timeouts keep the original result.
func (s *Session) applyAfterToolHooks(ctx context.Context, name string, res message.Result) message.Result {
	hooks := s.cfg.Hooks.AfterTool
	if len(hooks) == 0 {
		return res
	}
	// Detach from canceled tool ctx but bound every hook by its own timeout.
	baseCtx := context.WithoutCancel(ctx)
	to := s.hookTimeout(s.cfg.HookAfterTimeout, 2*time.Second)
	origText := res.Text
	changed := false
	for _, h := range hooks {
		if h.Run == nil {
			continue
		}
		run := h.Run
		info := extension.AfterToolInfo{Session: s.id, Name: name, Status: res.Status, Text: res.Text}
		var patch extension.ToolResultPatch
		err := runHookIsolated(baseCtx, s.cfg.HookSlots, to, func(hctx context.Context) error {
			p, err := run(hctx, info)
			patch = p
			return err
		})
		if err != nil {
			continue
		}
		// Patch.Text non-empty replaces model-visible text; empty patch keeps current.
		if patch.Text != "" && patch.Text != res.Text {
			res.Text = patch.Text
			changed = true
		}
	}
	if changed && origText != "" && s.cfg.Blobs != nil {
		bctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		b, err := s.cfg.Blobs.Put(bctx, s.id, "text/plain; charset=utf-8", strings.NewReader(origText))
		cancel()
		if err == nil {
			rb := b
			res.RawBlob = &rb
		}
	}
	return res
}

func (s *Session) startOnEventHookDispatcher() {
	if len(s.cfg.Hooks.OnEvent) == 0 {
		return
	}
	s.hookQueue = make(chan session.Event, 64)
	s.hookStop = make(chan struct{})
	go func() {
		to := s.hookTimeout(s.cfg.HookEventTimeout, 3*time.Second)
		for {
			select {
			case <-s.hookStop:
				return
			case ev := <-s.hookQueue:
				for _, h := range s.cfg.Hooks.OnEvent {
					if h.Run == nil {
						continue
					}
					run := h.Run
					// Detach from session lifetime so Close does not wedge, but still bounded.
					_ = runHookIsolated(context.Background(), s.cfg.HookSlots, to, func(hctx context.Context) error {
						return run(hctx, ev)
					})
				}
			}
		}
	}()
}

func (s *Session) stopOnEventHookDispatcher() {
	s.hookStopOnce.Do(func() {
		if s.hookStop != nil {
			close(s.hookStop)
		}
	})
}

// tapOnEvent is called from c.publish on C; it must never block C.
func (s *Session) tapOnEvent(ev session.Event) {
	if s.hookQueue == nil {
		return
	}
	if me, ok := ev.Payload.(session.MessageEvent); ok {
		if me.Final != nil {
			// Strip private blocks defensively before handing to extensions.
			cp := stripMessageOpaque(*me.Final)
			me.Final = &cp
			ev.Payload = me
		}
	}
	select {
	case s.hookQueue <- ev:
	default:
		s.hookDropped.Add(1)
	}
}

func stripMessageOpaque(m message.Message) message.Message {
	out := m.Clone()
	filtered := out.Parts[:0]
	for _, p := range out.Parts {
		if _, ok := p.(message.Opaque); ok {
			continue
		}
		filtered = append(filtered, p)
	}
	out.Parts = filtered
	return out
}

func (s *Session) rebuildSkills(ctx context.Context, cwd string) []skills.Diagnostic {
	if s.cfg.Offline {
		return nil
	}
	ix, diags := skills.Build(ctx, skills.Options{
		WorkspaceCWD: cwd,
		Sources:      s.cfg.SkillSources,
		ScanTimeout:  s.hookTimeout(s.cfg.HookBeforeTimeout, 3*time.Second),
	})
	s.skillsIndex.Store(ix)
	s.setSkillDiagnostics(diags)
	return diags
}

func (s *Session) readSkillVirtual(ctx context.Context, path string) (string, error) {
	ix := s.skillsIndex.Load()
	if ix == nil {
		return "", errors.New("skill index not loaded")
	}
	return ix.Read(ctx, path)
}
