package coding

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/ai"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

// loopProviderFunc adapts Loop.Send into a single-attempt model.Provider for ai.Caller.
type reasonCodedError struct {
	code string
	err  error
}

func (e *reasonCodedError) Error() string { return e.code }
func (e *reasonCodedError) Unwrap() error { return e.err }
func (e *reasonCodedError) ReasonCode() string {
	return e.code
}

type loopProviderFunc struct {
	loop        agent.Loop
	physical    *atomic.Int32
	attemptBase int
	onStart     func(attempt int)
	reissueAtt  func(attempt int, old model.AttachmentReader) model.AttachmentReader
}

func (p loopProviderFunc) Generate(ctx context.Context, req model.Request, emit func(model.Delta) error) (model.Final, error) {
	if p.physical != nil {
		p.physical.Add(1)
	}
	if p.onStart != nil {
		p.onStart(p.attemptBase + req.Attempt)
	}
	if p.reissueAtt != nil {
		req.Attachments = p.reissueAtt(p.attemptBase+req.Attempt, req.Attachments)
	}
	return p.loop.Send(ctx, req, emit)
}

// generateWithRecovery runs one logical Turn's model request with internal/ai
// bounded retry (shared physical attempt budget across any single overflow
// compaction retry) and TargetID/Budget hooks.
func (s *Session) generateWithRecovery(ctx context.Context, r *run, gen uint64, turn loopTurn) (model.Final, error) {
	if extra, herr := s.runBeforeRequestAppends(ctx, r.id, turn.request.Model, turn.revision, turn.request.System); herr != nil {
		return model.Final{}, herr
	} else if len(extra) > 0 {
		turn.request.System = append(append([]string(nil), turn.request.System...), extra...)
	}
	turn.request.System = append(turn.request.System, tailSystemBlock(s.opts.CWD))
	loopCfg := s.cfg.Loop
	loopCfg.Provider = turn.provider
	var physical atomic.Int32
	maxAttempts := s.cfg.Retry.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}

	attemptStart := func(co *deltaCoalescer, attempt int) {
		// Reset accumulated preview text at the start of each real attempt so
		// retried attempts never concatenate failed previews. The reset is a
		// non-mergeable boundary: flush the previous attempt's buffered tail.
		co.flush()
		ack := make(chan struct{}, 1)
		select {
		case s.priority <- func(c *coordinator) {
			// C flushes this request's buffered text before any boundary event.
			c.activeDelta = co
			if attempt > 1 {
				r.resetPreview()
				r.version++
				c.publish(session.EventMessage, session.MessageEvent{Kind: "reset"})
			}
			ack <- struct{}{}
		}:
		case <-ctx.Done():
			return
		}
		select {
		case <-ack:
		case <-ctx.Done():
		}
	}

	targetID := turn.targetID
	if targetID == "" {
		targetID = turn.request.Model
	}
	hooks := ai.CallHooks{
		CheckRoute: func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			ok, err := call(cctx, s, func(c *coordinator) (bool, error) {
				c.refreshModelTargets()
				return c.active == r && !r.ending && r.policy == 0 && !s.Disposed() &&
					c.model.TargetID == targetID &&
					c.targetIDFor(c.model.Provider, c.model.Model) == targetID, nil
			})
			if err != nil || !ok {
				return &model.Error{Category: model.ErrorUnsafeReplay, Replayable: false}
			}
			return nil
		},
		BudgetOK: func() bool {
			if ctx.Err() != nil {
				return false
			}
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			ok, err := call(cctx, s, func(c *coordinator) (bool, error) {
				windowTokens := r.tokensUsed - r.budgetTokenStart + r.inflightTokens
				return c.active == r && !r.ending && r.policy == 0 &&
					windowTokens < c.s.cfg.Loop.MaxTokens && r.generations-r.budgetGenStart < c.s.cfg.Loop.MaxGenerates, nil
			})
			return err == nil && ok
		},
		// K42: an attempt's reported usage counts against the Run budget as
		// soon as the attempt returns, so the retry decision that follows sees
		// it (generated() commits the summed usage and clears the counter).
		OnAttemptUsage: func(_ int, u model.Usage) {
			var n int64
			if u.Input != nil {
				n += *u.Input
			}
			if u.Output != nil {
				n += *u.Output
			}
			if n == 0 {
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			_, _ = call(cctx, s, func(c *coordinator) (struct{}, error) {
				if c.active == r {
					r.inflightTokens += n
				}
				return struct{}{}, nil
			})
		},
	}

	runOnce := func(callerCfg ai.Config, baseAttempt int, req model.Request) ai.Outcome {
		// One coalescer per logical request: its tail is flushed before the
		// final (or overflow retry) is handed back to C.
		co := s.newDeltaCoalescer(ctx, r, gen, turn.turn)
		defer co.close()
		var curAtt model.AttachmentReader = req.Attachments
		p := loopProviderFunc{
			loop: loopCfg, physical: &physical, attemptBase: baseAttempt, onStart: func(attempt int) { attemptStart(co, attempt) },
			reissueAtt: func(localAttempt int, _ model.AttachmentReader) model.AttachmentReader {
				if localAttempt <= 1 {
					return curAtt
				}
				cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				fresh, err := call(cctx, s, func(c *coordinator) (*scopedAttachments, error) {
					msgs, e := projectHistory(c.history, c.stamp.View.Leaf)
					if e != nil {
						return nil, e
					}
					return c.requestAttachmentReader(msgs), nil
				})
				cancel()
				if oldSA, ok := curAtt.(*scopedAttachments); ok && oldSA != nil {
					oldSA.closeAll()
				}
				if err != nil {
					curAtt = nil
					return nil
				}
				curAtt = fresh
				return curAtt
			},
		}
		caller := ai.New(callerCfg)
		out := caller.Send(ctx, p, req, co.emit, hooks)
		if sa, ok := curAtt.(*scopedAttachments); ok && sa != nil {
			sa.closeAll()
		}
		return out
	}

	if err := s.waitDispatch(ctx); err != nil {
		return model.Final{}, err
	}
	out := runOnce(s.cfg.Retry, 0, turn.request)
	usedAttempts := int(physical.Load())
	if usedAttempts < out.Attempts {
		usedAttempts = out.Attempts
	}
	if out.Usage.Input != nil {
		out.Final.Usage.Input = out.Usage.Input
	}
	if out.Usage.Output != nil {
		out.Final.Usage.Output = out.Usage.Output
	}

	final, err := out.Final, out.Err
	var pe *model.Error
	if err != nil && errors.As(err, &pe) && pe.Category == model.ErrorContextOverflow && pe.Replayable && ctx.Err() == nil {
		// Overflow compaction runs at most once with the shared physical ledger.
		if cs, perr := s.prepareInlineCompact(ctx, r); perr == nil {
			if rec, cerr := s.runInlineCompact(ctx, cs); cerr == nil && rec.Written && ctx.Err() == nil {
				remaining := maxAttempts - usedAttempts
				if remaining > 0 {
					cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					newTurn, rerr := call(cctx, s, func(c *coordinator) (loopTurn, error) {
						c.refreshModelTargets()
						if c.model.TargetID != targetID {
							return loopTurn{}, session.ErrConflict
						}
						msgs, e := projectHistory(c.history, c.stamp.View.Leaf)
						if e != nil {
							return loopTurn{}, e
						}
						nt := turn
						nt.request.History = msgs
						nt.attachments = c.requestAttachmentReader(msgs)
						return nt, nil
					})
					cancel()
					if rerr == nil {
						if turn.attachments != nil {
							turn.attachments.closeAll()
						}
						base := usedAttempts
						if derr := s.waitDispatch(ctx); derr != nil {
							return model.Final{}, derr
						}
						out2 := runOnce(ai.Config{MaxAttempts: remaining, Window: s.cfg.Retry.Window, BackoffBase: s.cfg.Retry.BackoffBase, BackoffMax: s.cfg.Retry.BackoffMax}, base, newTurn.request)
						final, err = out2.Final, out2.Err
						if out2.Usage.Input != nil {
							final.Usage.Input = out2.Usage.Input
						}
						if out2.Usage.Output != nil {
							final.Usage.Output = out2.Usage.Output
						}
						// Also include first attempt's usage (out.Usage / out.Final.Usage) so
						// failed attempts' tokens aren't lost after compact retry.
						final.Usage = sumUsage(out.Final.Usage, out2.Final.Usage)
					}
				}
			}
		}
	}
	return final, err
}

func sumUsage(a, b model.Usage) model.Usage {
	sumP := func(x, y *int64) *int64 {
		if x == nil && y == nil {
			return nil
		}
		var v int64
		if x != nil {
			v += *x
		}
		if y != nil {
			v += *y
		}
		return &v
	}
	return model.Usage{Input: sumP(a.Input, b.Input), Output: sumP(a.Output, b.Output), CacheRead: sumP(a.CacheRead, b.CacheRead), CacheWrite: sumP(a.CacheWrite, b.CacheWrite)}
}
