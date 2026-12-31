package coding

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

const (
	maxInputBytes    = 256 << 10
	maxPendingBytes  = 4 << 20
	maxPromptTickets = 1024
	maxSteerQueue    = 32 // undelivered Steer groups owed to one Run
)

// A ticket's first receipt is immutable once ready closes. C updates current
// only in its mailbox loop and publishes the change.
type ticket struct {
	completeOnce   sync.Once
	evictable      atomic.Bool
	isCommand      bool
	derivedStaged  bool
	input          session.Input
	bytes          int
	slotHeld       bool
	ready          chan struct{}
	first, current session.Receipt
	err            error
	completed      bool
	canceled       bool // guarded by Session.gate
	decided        bool // guarded by Session.gate
}

type queuedInput struct {
	record   message.PendingRecord
	ticket   *ticket
	claiming bool
}

// pendingForRun counts the queued groups still owed to run. Groups belonging
// to another Run never consume this Run's Steer budget.
func (c *coordinator) pendingForRun(run message.RunID) int {
	n := 0
	for _, q := range c.pending {
		if q.ticket.input.Target == run {
			n++
		}
	}
	return n
}

type admissionPlan struct {
	ticket        *ticket
	input         session.Input
	record        message.PendingRecord
	hasRecord     bool
	startNew      bool
	targetRun     message.RunID
	newSettlement bool
	runSlotHeld   bool
	disposition   session.Disposition
	sourceStaged  bool
	clearDraft    bool
	continueRun   bool
}

func (t *ticket) wait(ctx context.Context, s *Session) (session.Receipt, error) {
	select {
	case <-t.ready:
		return t.first, t.err
	case <-s.done:
		select {
		case <-t.ready:
			return t.first, t.err
		default:
			return session.Receipt{}, session.ErrClosed
		}
	case <-ctx.Done():
		return session.Receipt{}, ctx.Err()
	}
}

func sameInput(a, b session.Input) bool {
	if a.Text != b.Text || a.Route != b.Route || a.Target != b.Target || a.Continue != b.Continue || a.OriginInputID != b.OriginInputID {
		return false
	}
	if (a.DraftRevision == nil) != (b.DraftRevision == nil) {
		return false
	}
	if a.DraftRevision != nil && *a.DraftRevision != *b.DraftRevision {
		return false
	}
	if len(a.Files) != len(b.Files) {
		return false
	}
	for i := range a.Files {
		if a.Files[i] != b.Files[i] {
			return false
		}
	}
	return true
}

func (s *Session) Submit(ctx context.Context, in session.Input) (session.Receipt, error) {
	if s.opts.ReadOnly {
		return session.Receipt{}, session.ErrReadOnly
	}
	if s.Disposed() {
		return session.Receipt{}, session.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return session.Receipt{}, err
	}
	if in.ID == "" || !utf8.ValidString(string(in.ID)) || !utf8.ValidString(in.Text) {
		return session.Receipt{}, session.ErrConflict
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		return session.Receipt{}, session.ErrConflict
	}
	if len(encoded) > maxInputBytes {
		return rejected(in, "input_too_large"), nil
	}
	if len(in.Files) > 0 {
		for _, b := range in.Files {
			if b.ID == "" || b.Size < 0 || !s.blobVisible(b) {
				return session.Receipt{}, session.ErrConflict
			}
		}
	}
	if in.Continue && (in.Text != "" || len(in.Files) > 0 || in.DraftRevision != nil || in.OriginInputID != "" || in.Target != "") {
		return rejected(in, "invalid_continue"), nil
	}
	if !in.Continue {
		if cmd, args, ok := s.lookupCommand(in.Text); ok {
			return s.submitCommand(ctx, in, cmd, args)
		}
	}
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return session.Receipt{}, ctx.Err()
	case <-s.dispose:
		return session.Receipt{}, session.ErrClosed
	}
	s.gate.Lock()
	if s.Disposed() || ctx.Err() != nil {
		s.gate.Unlock()
		<-s.slots
		if s.Disposed() {
			return session.Receipt{}, session.ErrClosed
		}
		return session.Receipt{}, ctx.Err()
	}
	if old := s.tickets[in.ID]; old != nil {
		s.gate.Unlock()
		<-s.slots
		if !sameInput(in, old.input) {
			return session.Receipt{}, session.ErrConflict
		}
		return old.wait(ctx, s)
	}
	if tok, ok := s.cold.known(in.ID); ok {
		s.gate.Unlock()
		<-s.slots
		return s.cold.resolve(ctx, tok, in)
	}
	s.evictTicketsLocked()
	if len(s.tickets) >= maxPromptTickets {
		s.gate.Unlock()
		<-s.slots
		return rejected(in, "queue_full"), nil
	}
	t := &ticket{input: in, bytes: len(encoded), ready: make(chan struct{}), slotHeld: true}
	s.tickets[in.ID] = t
	s.ordinary <- t
	s.gate.Unlock()
	return t.wait(ctx, s)
}

func rejected(in session.Input, why string) session.Receipt {
	return session.Receipt{ID: in.ID, Disposition: session.Rejected, Outcome: session.OutcomeRejected, Reason: why}
}

func (s *Session) LookupInput(ctx context.Context, id message.PromptID) (session.Receipt, error) {
	type hot struct {
		receipt session.Receipt
		found   bool
	}
	// C answers only the hot question; the cold index is consulted on the
	// caller goroutine and never on the coordinator.
	cur, err := call(ctx, s, func(c *coordinator) (hot, error) {
		s.gate.Lock()
		t := s.tickets[id]
		s.gate.Unlock()
		if t == nil {
			return hot{}, nil
		}
		select {
		case <-t.ready:
			return hot{receipt: t.current, found: true}, t.err
		default:
			return hot{}, session.ErrBusy
		}
	})
	if err != nil || cur.found {
		return cur.receipt, err
	}
	s.gate.Lock()
	tok, ok := s.cold.known(id)
	s.gate.Unlock()
	if !ok {
		return session.Receipt{}, session.ErrOutcomeUnknown
	}
	return s.cold.receipt(ctx, tok)
}

func (s *Session) CancelAdmission(ctx context.Context, id message.PromptID) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.gate.Lock()
	t := s.tickets[id]
	switch {
	case s.Disposed():
		s.gate.Unlock()
		return session.ErrClosed
	case t == nil:
		s.gate.Unlock()
		return session.ErrStale
	case t.decided && !t.canceled:
		s.gate.Unlock()
		return session.ErrConflict
	}
	t.canceled = true
	s.gate.Unlock()
	_, err := t.wait(ctx, s)
	return err
}

func (c *coordinator) complete(t *ticket, r session.Receipt, err error) {
	t.completeOnce.Do(func() {
		t.completed = true
		t.first = r
		t.current = r
		t.err = err
		c.publish(session.EventInput, session.InputEvent{Receipt: r})
		close(t.ready)
		if r.Disposition == session.Rejected || r.Disposition == session.Handled || t.isCommand {
			t.evictable.Store(true)
		}
		c.s.releaseSlot(t)
	})
}

func (c *coordinator) reject(t *ticket, reason string) {
	c.s.gate.Lock()
	if t.canceled {
		reason = "admission_canceled"
	}
	t.decided = true
	c.s.gate.Unlock()
	c.complete(t, rejected(t.input, reason), nil)
}

func (c *coordinator) rejectAdmission(t *ticket, reason string) {
	plan := c.admission
	c.admission = nil
	c.s.gate.Lock()
	if t.canceled {
		reason = "admission_canceled"
	}
	t.decided = true
	c.s.gate.Unlock()
	if plan != nil && plan.runSlotHeld {
		<-c.s.cfg.Runs
	}
	c.complete(t, rejected(t.input, reason), nil)
	c.inboxEvent()
	if plan != nil && plan.newSettlement {
		c.markSettled(t.input.ID)
	}
}

func (c *coordinator) admit(t *ticket) {
	in := t.input
	if c.navInFlight {
		c.reject(t, "nav_in_progress")
		return
	}
	if c.active == nil && c.compact != nil {
		c.reject(t, "compact_in_progress")
		return
	}
	if c.s.Disposed() {
		c.reject(t, "session_closed")
		return
	}
	if c.saveErr != nil {
		c.reject(t, "save_failed")
		return
	}
	if in.Route != session.Prompt && in.Route != session.Steer && !(in.Continue && in.Route == 0) {
		c.reject(t, "invalid_route")
		return
	}
	if in.Continue {
		if in.Route == session.Steer || in.Text != "" || len(in.Files) != 0 || in.DraftRevision != nil || in.OriginInputID != "" || in.Target != "" {
			c.reject(t, "invalid_continue")
			return
		}
		if c.active != nil {
			c.reject(t, "run_active")
			return
		}
		if len(c.history) == 0 {
			c.reject(t, "empty_history")
			return
		}
	} else if strings.TrimSpace(in.Text) == "" && len(in.Files) == 0 {
		c.reject(t, "empty_input")
		return
	}
	var targetRun message.RunID
	if c.active != nil {
		if in.Continue {
			c.reject(t, "run_active")
			return
		}
		if in.Route == session.Prompt {
			c.reject(t, "run_active_use_steer")
			return
		}
		if in.Target != c.active.id {
			c.reject(t, "invalid_target")
			return
		}
		if c.pendingForRun(c.active.id) >= maxSteerQueue {
			c.reject(t, "queue_full")
			return
		}
		targetRun = c.active.id
	} else {
		if in.Target != "" {
			c.reject(t, "invalid_target")
			return
		}
	}
	if !in.Continue {
		if in.OriginInputID != "" {
			found := false
			for _, staged := range c.meta.Staged {
				if staged.InputID == in.OriginInputID {
					if staged.Text != in.Text || !sameBlobs(staged.Files, in.Files) {
						c.reject(t, "staged_mismatch")
						return
					}
					found = true
					break
				}
			}
			if !found {
				c.reject(t, "staged_not_found")
				return
			}
		}
	}
	plan := &admissionPlan{ticket: t, input: in, startNew: c.active == nil, targetRun: targetRun}
	if plan.startNew {
		// Continue does not create a durable Pending record; its note still
		// needs a reserved Run before it is published.
		select {
		case c.s.cfg.Runs <- struct{}{}:
			plan.runSlotHeld = true
		default:
			c.reject(t, "runtime_busy")
			return
		}
		plan.newSettlement = true
	}
	if !in.Continue {
		plan.hasRecord = true
		plan.record = message.PendingRecord{InputID: message.InputID(c.s.cfg.NewID("input")), Prompt: in.ID, Text: in.Text, Files: append([]message.Blob(nil), in.Files...)}
		var maxOrder uint64
		var used int
		for _, p := range c.meta.Pending {
			if p.Order > maxOrder {
				maxOrder = p.Order
			}
			raw, _ := json.Marshal(p)
			used += len(raw)
		}
		plan.record.Order = maxOrder + 1
		raw, _ := json.Marshal(plan.record)
		if len(raw) > maxInputBytes {
			if plan.runSlotHeld {
				<-c.s.cfg.Runs
			}
			c.reject(t, "input_too_large")
			return
		}
		if used+len(raw) > maxPendingBytes {
			if plan.runSlotHeld {
				<-c.s.cfg.Runs
			}
			c.reject(t, "queue_full")
			return
		}
		if in.Route == session.Steer && c.active != nil {
			plan.disposition = session.Queued
		} else {
			plan.disposition = session.Accepted
		}
		if in.OriginInputID != "" {
			plan.sourceStaged = true
		}
		if in.DraftRevision != nil {
			plan.clearDraft = true
		}
	} else {
		plan.continueRun = true
		plan.disposition = session.Accepted
	}
	c.admission = plan
	if plan.newSettlement {
		c.newSettlement()
	}
	c.inboxEvent()

	if in.Continue {
		// Continue has no Pending record. Its note write is the admission CAS
		// boundary; once dispatched, cancellation can no longer withdraw it.
		e := session.HistoryItem{ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf, At: c.s.cfg.Now().UTC(), Type: "note", Summary: "continue", Advance: false}
		c.index[e.ID] = len(c.history)
		c.history = append(c.history, e)
		c.stamp.View.Revision++
		c.historyEvent(&e)
		c.s.gate.Lock()
		if t.canceled || c.s.Disposed() {
			t.decided = true
			c.s.gate.Unlock()
			c.rejectAdmission(t, "admission_canceled")
			return
		}
		t.decided = true
		c.s.gate.Unlock()
		c.enqueueWrite(&e, func(m *journal.Meta) {
			m.EntryCount = len(c.history)
		}, true, func(c *coordinator, err error) {
			if err != nil {
				c.rejectAdmission(t, "save_failed")
				return
			}
			c.admission = nil
			c.startNewRun(plan, nil, nil)
		})
		return
	}

	mutate := func(m *journal.Meta) {
		m.Pending = append(m.Pending, plan.record)
		if plan.clearDraft && in.DraftRevision != nil && m.Draft.Revision == *in.DraftRevision {
			m.Draft = message.DraftState{Revision: m.Draft.Revision + 1}
		}
		if plan.sourceStaged {
			for i, s := range m.Staged {
				if s.InputID == in.OriginInputID {
					m.Staged = append(m.Staged[:i:i], m.Staged[i+1:]...)
					break
				}
			}
		}
	}
	c.s.gate.Lock()
	if t.canceled || c.s.Disposed() {
		t.decided = true
		// CAS was never dispatched, so nothing was consumed.
		c.s.gate.Unlock()
		c.rejectAdmission(t, "admission_canceled")
		return
	}
	c.s.gate.Unlock()
	c.enqueueWrite(nil, mutate, true, func(c *coordinator, err error) {
		c.afterPending(plan, err)
	})
}

func (c *coordinator) afterPending(plan *admissionPlan, err error) {
	t := plan.ticket
	c.admission = nil
	if err != nil {
		c.s.gate.Lock()
		t.decided = true
		c.s.gate.Unlock()
		if plan.runSlotHeld {
			<-c.s.cfg.Runs
		}
		c.complete(t, rejected(t.input, "save_failed"), err)
		if plan.newSettlement {
			c.markSettled(t.input.ID)
		}
		if c.active != nil {
			c.stop(c.active, session.Interrupt, "save_failed")
			c.endRun(c.active, false, "save_failed")
		}
		return
	}
	c.s.gate.Lock()
	canceled := t.canceled || c.s.Disposed()
	t.decided = true
	c.s.gate.Unlock()
	if canceled {
		c.convertCanceledAdmission(plan)
		return
	}
	if c.active != nil && c.active.id == plan.targetRun {
		r := c.active
		q := &queuedInput{record: plan.record, ticket: t}
		c.pending = append(c.pending, q)
		rec := session.Receipt{InputID: plan.record.InputID, ID: t.input.ID, Disposition: plan.disposition, Run: r.id, Outcome: session.OutcomePending}
		c.complete(t, rec, nil)
		c.lastInput = t.input.ID
		c.inboxEvent()
		if c.state == session.StateWaiting && !r.loopRunning {
			c.wakeWaiting(r)
		}
		return
	}
	if !plan.startNew {
		// The target Run ended while the Pending CAS was in flight.
		c.convertCanceledAdmission(plan)
		return
	}
	q := &queuedInput{record: plan.record, ticket: t}
	c.pending = append(c.pending, q)
	rec := session.Receipt{InputID: plan.record.InputID, ID: t.input.ID, Disposition: session.Accepted, Run: "", Outcome: session.OutcomePending}
	// Receiver below fills Run after creating it; first receipt must include it.
	c.startNewRun(plan, q, &rec)
}

func (c *coordinator) convertCanceledAdmission(plan *admissionPlan) {
	t := plan.ticket
	var rec session.Receipt
	if plan.hasRecord {
		rec = session.Receipt{InputID: plan.record.InputID, ID: t.input.ID, Disposition: session.Rejected, Outcome: session.OutcomeRejected, Reason: "admission_canceled"}
	}
	c.s.gate.Lock()
	t.decided = true
	c.s.gate.Unlock()
	mutate := func(m *journal.Meta) {
		if plan.hasRecord {
			for i, p := range m.Pending {
				if p.InputID == plan.record.InputID {
					m.Pending = append(m.Pending[:i:i], m.Pending[i+1:]...)
					break
				}
			}
			m.Staged = append(m.Staged, message.StagedInput{InputID: plan.record.InputID, OriginPromptID: plan.record.Prompt, Text: plan.record.Text, Files: append([]message.Blob(nil), plan.record.Files...), Revision: 1})
		}
	}
	c.enqueueWrite(nil, mutate, true, func(c *coordinator, err error) {
		// The conversion is final even if the follow-up write failed: preserve
		// Pending, expose SaveErr, and never start a model for this input.
		if plan.runSlotHeld {
			<-c.s.cfg.Runs
		}
		c.complete(t, rec, err)
		if err != nil {
			c.saveErr = err
		}
		if plan.newSettlement {
			c.markSettled(t.input.ID)
		}
		c.inboxEvent()
	})
}

func sameBlobs(a, b []message.Blob) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
