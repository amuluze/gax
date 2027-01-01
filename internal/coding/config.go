package coding

import (
	"context"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func (s *Session) configReply(ctx context.Context, ch <-chan reply[session.ConfigRevision]) (session.ConfigRevision, error) {
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (c *coordinator) configDone() session.ConfigRevision {
	c.configRevision++
	return c.configRevision
}

func (s *Session) SetModel(ctx context.Context, selection session.ModelSelection) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		c.refreshModelTargets()
		if !c.modelKnown(selection.Provider, selection.Model) {
			return nil, session.ErrConflict
		}
		next := session.ModelSelection{Provider: selection.Provider, Model: selection.Model, TargetID: c.targetIDFor(selection.Provider, selection.Model)}
		out := make(chan reply[session.ConfigRevision], 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ModelProvider, m.ModelID = next.Provider, next.Model
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			c.model = session.ModelSelection{Provider: next.Provider, Model: next.Model}
			c.refreshModelTargets()
			rev := c.configDone()
			c.publish(session.EventConfig, c.configEvent(rev))
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}

func (s *Session) SetThinking(ctx context.Context, thinking model.ThinkingConfig) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	switch thinking.Level {
	case "", "off", "low", "medium", "high":
	default:
		return 0, session.ErrConflict
	}
	if thinking.BudgetTokens < 0 {
		return 0, session.ErrConflict
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		out := make(chan reply[session.ConfigRevision], 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ThinkingLevel = thinking.Level
			m.ThinkingBudgetTokens = thinking.BudgetTokens
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			c.thinking = thinking
			rev := c.configDone()
			c.publish(session.EventConfig, c.configEvent(rev))
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}

func (s *Session) SetApprovalMode(ctx context.Context, mode session.ApprovalMode) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	if !validMode(mode) {
		return 0, session.ErrConflict
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		if approvalStrict(mode) < approvalStrict(c.approvalFloor) {
			return nil, session.ErrConflict
		}
		out := make(chan reply[session.ConfigRevision], 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ApprovalMode = string(mode)
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			// An explicit choice supersedes any per-open override so a later
			// Reload cannot resurrect it.
			c.approvalOverride = ""
			c.approvalMode = mode
			rev := c.configDone()
			c.publish(session.EventConfig, c.configEvent(rev))
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}

type reloadProjectState struct {
	cwd     string
	offline bool
}

func (s *Session) Reload(ctx context.Context, scope session.ReloadScope) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	if scope != session.ReloadConfig && scope != session.ReloadSkills {
		return 0, session.ErrUnsupported
	}
	info, err := call(ctx, s, func(c *coordinator) (reloadProjectState, error) {
		return reloadProjectState{cwd: c.meta.CWD, offline: c.s.cfg.Offline}, nil
	})
	if err != nil {
		return 0, err
	}
	if info.offline {
		// G91 forbids OfflineDemo from touching project configuration even
		// when the host supplies a real path.
		return 0, session.ErrUnsupported
	}
	if scope == session.ReloadSkills {
		// Rescan read-only Skill sources outside C, then publish new index snapshot.
		s.rebuildSkills(ctx, info.cwd)
		rev, rerr := call(ctx, s, func(c *coordinator) (session.ConfigRevision, error) {
			rev := c.configDone()
			c.publish(session.EventConfig, c.configEvent(rev))
			return rev, nil
		})
		return rev, rerr
	}
	policy, err := loadConfig(s.cfg.GlobalConfig, info.cwd)
	if err != nil {
		// Parse/validation happened outside C; a failure leaves the active
		// snapshot and project policy unchanged.
		return 0, err
	}
	if s.cfg.ReloadModels != nil {
		if err := s.cfg.ReloadModels(ctx); err != nil {
			return 0, err
		}
	}
	s.reloadProjectNotes(info.cwd, policy.denyPaths)
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		floor := combineFloor(c.s.cfg.ApprovalFloor, policy.floor)
		c.approvalFloor = floor
		c.approvalDefault = approvalModeName(policy.mode)
		c.configDeny = append([]string(nil), policy.denyPaths...)
		// The new policy is effective in C at once: a session without a
		// stored choice follows the reloaded default, a stored choice is only
		// clamped by the floor.
		c.approvalMode = c.resolveApprovalMode()
		// Only a stored selection that is invalid or wider than the floor is
		// backfilled; derived and per-open values are never persisted here.
		stored := session.ApprovalMode(c.meta.ApprovalMode)
		backfill := ""
		if stored != "" {
			if !validMode(stored) {
				backfill = string(c.approvalMode)
			} else if tighter := stricterApproval(stored, floor); tighter != stored {
				backfill = string(tighter)
			}
		}
		out := make(chan reply[session.ConfigRevision], 1)
		if backfill == "" {
			rev := c.configDone()
			c.publish(session.EventConfig, c.configEvent(rev))
			out <- reply[session.ConfigRevision]{rev, nil}
			return out, nil
		}
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ApprovalMode = backfill
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			rev := c.configDone()
			c.publish(session.EventConfig, c.configEvent(rev))
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}
