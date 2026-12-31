package coding

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func (s *Session) SaveDraft(ctx context.Context, draft message.DraftState) (uint64, error) {
	if s.opts.ReadOnly {
		return 0, session.ErrReadOnly
	}
	if s.Disposed() {
		return 0, session.ErrClosed
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return 0, session.ErrConflict
	}
	if len(raw) > maxInputBytes {
		return 0, session.ErrConflict
	}
	if len(draft.Files) > 0 {
		for _, b := range draft.Files {
			if b.ID == "" || !s.blobVisible(b) {
				return 0, session.ErrConflict
			}
		}
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[uint64], error) {
		if c.navInFlight {
			return nil, session.ErrBusy
		}
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		if c.meta.Draft.Revision != draft.Revision {
			return nil, session.ErrConflict
		}
		next := draft
		next.Files = slices.Clone(draft.Files)
		next.Revision = c.meta.Draft.Revision + 1
		out := make(chan reply[uint64], 1)
		var newRev uint64
		c.enqueueValidatedWrite(nil, func(m *journal.Meta) error {
			if m.Draft.Revision != draft.Revision {
				return session.ErrConflict
			}
			return nil
		}, func(m *journal.Meta) {
			next.Revision = m.Draft.Revision + 1
			newRev = next.Revision
			m.Draft = next
		}, false, false, func(c *coordinator, err error) {
			if err == nil {
				c.inboxEvent()
				out <- reply[uint64]{newRev, nil}
			} else {
				out <- reply[uint64]{err: err}
			}
		})
		return out, nil
	})
	if err != nil {
		return 0, err
	}
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func (s *Session) RemoveStaged(ctx context.Context, id message.InputID) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan error, error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		idx := -1
		for i, staged := range c.meta.Staged {
			if staged.InputID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil // idempotent removal of an already absent item
		}
		out := make(chan error, 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			for i, staged := range m.Staged {
				if staged.InputID == id {
					m.Staged = append(m.Staged[:i:i], m.Staged[i+1:]...)
					break
				}
			}
		}, false, func(c *coordinator, err error) {
			if err != nil {
				out <- err
				return
			}
			c.inboxEvent()
			out <- nil
		})
		return out, nil
	})
	if err != nil || ch == nil {
		return err
	}
	select {
	case e := <-ch:
		return e
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) ResolveRestore(ctx context.Context, id string, resolution session.RestoreResolution) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	if !resolution.ToStaged && len(resolution.Draft.Files) > 0 {
		for _, b := range resolution.Draft.Files {
			if b.ID == "" || !s.blobVisible(b) {
				return session.ErrConflict
			}
		}
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan error, error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		idx := -1
		for i, batch := range c.meta.Restores {
			if batch.ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return nil, nil
		}
		if c.navInFlight && !resolution.ToStaged {
			return nil, session.ErrBusy
		}
		if !resolution.ToStaged && resolution.Draft.Revision != c.meta.Draft.Revision {
			return nil, session.ErrConflict
		}
		out := make(chan error, 1)
		c.enqueueValidatedWrite(nil, func(m *journal.Meta) error {
			if !resolution.ToStaged && m.Draft.Revision != resolution.Draft.Revision {
				return session.ErrConflict
			}
			return nil
		}, func(m *journal.Meta) {
			for i, batch := range m.Restores {
				if batch.ID == id {
					if resolution.ToStaged {
						for _, item := range batch.Items {
							item.Files = slices.Clone(item.Files)
							m.Staged = append(m.Staged, item)
						}
					} else {
						next := resolution.Draft
						next.Files = slices.Clone(resolution.Draft.Files)
						next.Revision = m.Draft.Revision + 1
						m.Draft = next
					}
					m.Restores = append(m.Restores[:i:i], m.Restores[i+1:]...)
					break
				}
			}
		}, false, false, func(c *coordinator, err error) {
			if err != nil {
				out <- err
				return
			}
			c.inboxEvent()
			out <- nil
		})
		return out, nil
	})
	if err != nil || ch == nil {
		return err
	}
	select {
	case e := <-ch:
		return e
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) CancelInput(ctx context.Context, id message.PromptID, toStaged bool) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan error, error) {
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		if c.admission != nil && c.admission.ticket.input.ID == id {
			return nil, session.ErrBusy
		}
		idx := -1
		for i, q := range c.pending {
			if q.ticket.input.ID == id && q.ticket.input.Route == session.Steer {
				if q.claiming {
					return nil, session.ErrBusy
				}
				idx = i
				break
			}
		}
		if idx < 0 {
			s.gate.Lock()
			t := s.tickets[id]
			s.gate.Unlock()
			if t != nil {
				select {
				case <-t.ready:
					switch t.current.Outcome {
					case session.OutcomePending, session.OutcomeCommitted:
						return nil, session.ErrBusy
					case session.OutcomeDurable, session.OutcomeDelivered:
						return nil, session.ErrConflict
					default:
						return nil, nil
					}
				default:
					return nil, session.ErrBusy
				}
			}
			return nil, session.ErrConflict
		}
		q := c.pending[idx]
		// Freeze the item out of the claim/finalize queue while its CAS is
		// outstanding. The run boundary drains writes before deciding.
		c.pending = append(c.pending[:idx:idx], c.pending[idx+1:]...)
		out := make(chan error, 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			for i, p := range m.Pending {
				if p.InputID == q.record.InputID {
					m.Pending = append(m.Pending[:i:i], m.Pending[i+1:]...)
					break
				}
			}
			if toStaged {
				m.Staged = append(m.Staged, message.StagedInput{InputID: q.record.InputID, OriginPromptID: q.record.Prompt, Text: q.record.Text, Files: append([]message.Blob(nil), q.record.Files...), Revision: 1})
			}
		}, false, func(c *coordinator, err error) {
			if err != nil {
				// Restore the frozen item in order on failure.
				c.pending = append(c.pending, q)
				slices.SortStableFunc(c.pending, func(a, b *queuedInput) int {
					if a.record.Order < b.record.Order {
						return -1
					}
					if a.record.Order > b.record.Order {
						return 1
					}
					return 0
				})
				out <- err
				return
			}
			q.ticket.current.Outcome = session.OutcomeWithdrawn
			q.ticket.current.Reason = "user_canceled"
			c.publish(session.EventInput, session.InputEvent{Receipt: q.ticket.current})
			c.inboxEvent()
			out <- nil
		})
		return out, nil
	})
	if err != nil || ch == nil {
		return err
	}
	select {
	case e := <-ch:
		return e
	case <-ctx.Done():
		return ctx.Err()
	}
}
