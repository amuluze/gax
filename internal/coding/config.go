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
		confirmed := selection.TargetID != "" && selection.TargetID == next.TargetID
		if selection.TargetID != "" && !confirmed {
			return nil, session.ErrStale
		}
		out := make(chan reply[session.ConfigRevision], 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ModelProvider, m.ModelID = next.Provider, next.Model
			if confirmed {
				m.ConfirmedTargetID = next.TargetID
			} else {
				m.ConfirmedTargetID = ""
			}
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			c.model = session.ModelSelection{Provider: next.Provider, Model: next.Model}
			if confirmed {
				c.confirmedTargetID = next.TargetID
			} else {
				c.confirmedTargetID = ""
			}
			c.refreshModelTargets()
			rev := c.configDone()
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			c.publish(session.EventView, session.ViewEvent{Reason: "target_changed"})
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
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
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
			c.approvalMode = mode
			rev := c.configDone()
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}

func (s *Session) ConfirmTarget(ctx context.Context, expected string) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		c.refreshModelTargets()
		if expected == "" || expected != c.model.TargetID {
			return nil, session.ErrStale
		}
		out := make(chan reply[session.ConfigRevision], 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ConfirmedTargetID = expected
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			c.confirmedTargetID = expected
			c.refreshModelTargets()
			rev := c.configDone()
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}

func (s *Session) ConfirmSummaryTarget(ctx context.Context, expected string) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		c.refreshModelTargets()
		if expected == "" || expected != c.summaryTarget.TargetID {
			return nil, session.ErrStale
		}
		out := make(chan reply[session.ConfigRevision], 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ConfirmedSummaryTargetID = expected
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			c.confirmedSummaryTargetID = expected
			c.refreshModelTargets()
			rev := c.configDone()
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}

func (s *Session) SetWorkspaceEnabled(ctx context.Context, expectedWorkspaceID string, enabled bool) (session.ConfigRevision, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		if expectedWorkspaceID == "" || expectedWorkspaceID != c.workspaceID || !c.verifyWorkspace() {
			return nil, session.ErrWorkspaceChanged
		}
		c.workspaceEpoch++
		epoch := c.workspaceEpoch
		out := make(chan reply[session.ConfigRevision], 1)
		if enabled {
			// Remain fail-closed until manifest and Meta both confirm.
			c.enqueueWorkspaceWrite(nil,
				func(m *journal.Meta) { m.WorkspaceEnabled = true },
				func(m *journal.Manifest) { m.DenyExecution = false },
				true,
				func(c *coordinator, err error) {
					if err != nil {
						c.workspaceEnabled = false
						out <- reply[session.ConfigRevision]{err: err}
						return
					}
					if c.workspaceEpoch != epoch {
						// A later revocation/fence superseded this enable; never
						// let a late enable receipt reopen execution.
						c.workspaceEnabled = false
						c.revocationPending = true
						out <- reply[session.ConfigRevision]{err: session.ErrConflict}
						return
					}
					c.workspaceEnabled = true
					c.revocationPending = false
					rev := c.configDone()
					c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
					c.publish(session.EventView, session.ViewEvent{Reason: "workspace_changed"})
					out <- reply[session.ConfigRevision]{rev, nil}
				})
			return out, nil
		}
		// Revocation takes effect immediately, even before its marker is
		// durable. A later failure keeps the session fail-closed.
		c.workspaceEnabled = false
		c.revocationPending = true
		c.invalidateQuestions("workspace_disabled")
		c.publish(session.EventView, session.ViewEvent{Reason: "workspace_changed"})
		c.enqueueWorkspaceWrite(nil,
			func(m *journal.Meta) { m.WorkspaceEnabled = false },
			func(m *journal.Manifest) { m.DenyExecution = true },
			false,
			func(c *coordinator, err error) {
				if err != nil {
					c.workspaceEnabled = false
					c.revocationPending = true
					out <- reply[session.ConfigRevision]{err: err}
					return
				}
				c.workspaceEnabled = false
				if c.workspaceEpoch != epoch {
					c.revocationPending = true
					out <- reply[session.ConfigRevision]{value: c.configRevision}
					return
				}
				c.revocationPending = false
				rev := c.configDone()
				c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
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
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			return rev, nil
		})
		return rev, rerr
	}
	policy, err := loadConfig(info.cwd)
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
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[session.ConfigRevision], error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		floor := combineFloor(c.s.cfg.ApprovalFloor, policy.floor)
		nextMode := stricterApproval(c.approvalMode, floor)
		c.approvalFloor = floor
		c.configDeny = append([]string(nil), policy.denyPaths...)
		out := make(chan reply[session.ConfigRevision], 1)
		if nextMode == c.approvalMode {
			rev := c.configDone()
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			out <- reply[session.ConfigRevision]{rev, nil}
			return out, nil
		}
		// The floor tightening itself is already effective in C; the Meta
		// write records the stricter session selection without delaying the
		// fail-closed policy.
		c.approvalMode = nextMode
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.ApprovalMode = string(nextMode)
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[session.ConfigRevision]{err: err}
				return
			}
			rev := c.configDone()
			c.publish(session.EventConfig, session.ConfigEvent{Revision: rev})
			out <- reply[session.ConfigRevision]{rev, nil}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	return s.configReply(ctx, ch)
}
