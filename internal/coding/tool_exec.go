package coding

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

type toolHold struct {
	once        sync.Once
	releaseFn   func()
	transferred atomic.Bool
}

func (h *toolHold) release() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		if h.releaseFn != nil {
			h.releaseFn()
		}
	})
}

func slotKey(batch uint64, ordinal int) string {
	return strconv.FormatUint(batch, 10) + ":" + strconv.Itoa(ordinal)
}

func (s *Session) registerToolHold(batch uint64, ord int, h *toolHold) {
	s.holdsMu.Lock()
	if s.holds == nil {
		s.holds = make(map[string]*toolHold)
	}
	s.holds[slotKey(batch, ord)] = h
	s.holdsMu.Unlock()
}

func (s *Session) getToolHold(batch uint64, ord int) *toolHold {
	s.holdsMu.Lock()
	defer s.holdsMu.Unlock()
	return s.holds[slotKey(batch, ord)]
}

func (s *Session) removeToolHold(batch uint64, ord int) {
	s.holdsMu.Lock()
	delete(s.holds, slotKey(batch, ord))
	s.holdsMu.Unlock()
}

func (s *Session) limitSemaphore(name string, limit int) chan struct{} {
	if limit <= 0 {
		return nil
	}
	s.toolSemMu.Lock()
	defer s.toolSemMu.Unlock()
	if s.toolSems == nil {
		s.toolSems = make(map[string]chan struct{})
	}
	if sem := s.toolSems[name]; sem != nil {
		return sem
	}
	sem := make(chan struct{}, limit)
	s.toolSems[name] = sem
	return sem
}

func acquireChan(ctx context.Context, ch chan struct{}) error {
	if ch == nil {
		return nil
	}
	select {
	case ch <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseChan(ch chan struct{}) {
	if ch != nil {
		<-ch
	}
}

// executeToolBatch runs slots concurrently. Physical result Append order follows
// completion order; Batch+Ordinal metadata keeps model projection in declaration
// order. Every result is persisted (Append+Sync+Meta) before afterToolBatch runs.
func (c *coordinator) executeToolBatch(r *run, batch uint64, calls []message.Call) {
	defer func() {
		_ = recover() // individual tools are already guarded by safeExecute
		c.submitBackground(func(c *coordinator) {
			if c.active == r {
				c.afterToolBatch(r)
			}
		})
	}()
	var wg sync.WaitGroup
	for i, call := range calls {
		wg.Add(1)
		go func(ord int, call message.Call) {
			defer wg.Done()
			res, lateCh, buf := c.invokeToolConcurrent(r, batch, ord, call)
			entryID := c.recordToolResultSync(r, batch, ord, res)
			// The slot's result is committed (or the session closed): its
			// completion-buffer reservation is no longer owed.
			buf.release()
			if entryID != "" {
				c.s.recordWriteIntentForResult(r.ctx, call, batch, ord, entryID, res)
			}
			if lateCh != nil && entryID != "" {
				evID := "late-" + string(r.id) + "-" + strconv.Itoa(int(ord))
				s := c.s
				go func() {
					select {
					case late, ok := <-lateCh:
						if ok {
							if late.Status == "" {
								late.Status = message.ResultOK
							}
							late.For = call.ID
							s.recordLateToolEvidence(entryID, evID, late)
						}
					case <-s.done:
					}
				}()
			}
		}(i, call)
	}
	wg.Wait()
}

func (c *coordinator) recordToolResultSync(r *run, batch uint64, ordinal int, result message.Result) message.EntryID {
	type ack struct {
		id  message.EntryID
		err error
	}
	done := make(chan ack, 1)
	select {
	case c.s.priority <- func(c *coordinator) {
		if r.resultsRecorded == nil {
			r.resultsRecorded = make(map[int]message.EntryID)
		}
		if existing, ok := r.resultsRecorded[ordinal]; ok {
			// One immutable protocol result per (batch, ordinal) slot.
			done <- ack{id: existing}
			return
		}
		msg := &message.Message{Role: "tool", Parts: []message.Part{result}}
		e := session.HistoryItem{
			ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf,
			At: c.s.cfg.Now().UTC(), Advance: true, OnPath: true, Type: "message", Batch: batch, Ordinal: ordinal, Message: msg,
		}
		c.stamp.View.Leaf = e.ID
		c.stamp.View.Revision++
		c.index[e.ID] = len(c.history)
		c.history = append(c.history, e)
		c.historyEvent(&e)
		if ordinal >= 0 && ordinal < len(r.batchResults) {
			r.batchResults[ordinal] = result
		}
		r.resultsRecorded[ordinal] = e.ID
		c.updateCardStatus(r, ordinal, result)
		mutate := func(m *journal.Meta) {
			m.Leaf = e.ID
			m.EntryCount = len(c.history)
		}
		c.enqueueWrite(&e, mutate, true, func(c *coordinator, err error) {
			if err == nil {
				c.historyEvent(&e)
			} else if c.active == r {
				c.endRun(r, false, "save_failed")
			}
			done <- ack{id: e.ID, err: err}
		})
	}:
	case <-c.s.done:
		return ""
	}
	select {
	case a := <-done:
		return a.id
	case <-c.s.done:
		return ""
	}
}

// invokeToolConcurrent runs one slot on its worker goroutine and returns the
// slot's result, an optional late-evidence channel and the completion-buffer
// reservation the slot holds (nil when it never got one). The caller releases
// the reservation once the result is committed.
func (c *coordinator) invokeToolConcurrent(r *run, batch uint64, ordinal int, call message.Call) (result message.Result, lateCh <-chan message.Result, buf *toolHold) {
	result.For = call.ID
	defer func() {
		if rec := recover(); rec != nil {
			result.For = call.ID
			result.Status = message.ResultUnknown
			result.Text = "tool panicked"
		}
	}()
	entry, ok := c.tools.Lookup(call.Name)
	if !ok {
		result.Status = message.ResultError
		result.Text = "unknown_tool"
		return
	}
	if _, err := tools.DecodeArguments(call.Arguments); err != nil {
		result.Status = message.ResultError
		result.Text = "invalid_arguments"
		return
	}
	resources, known := c.tools.Resources(call)
	effect := entry.Registration.Effect
	if effect == 0 {
		effect = tool.Exec
	}
	// §5.2: no new side-effect slot is dispatched while the log write queue is
	// at its byte limit; slots already running may finish.
	if err := c.s.waitDispatch(r.ctx); err != nil {
		if r.ctx.Err() != nil {
			return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
		}
		return gatedResult(buf, result, message.ResultCanceled, "session_closed")
	}
	// §5.2: reserve completion-buffer space before the slot may proceed. The
	// worker waits while the session budget is full ("stop new dispatch");
	// ctx and session close unblock it and C is never involved.
	var err error
	if buf, err = c.s.reserveCompletion(r.ctx); err != nil {
		if r.ctx.Err() != nil {
			return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
		}
		return gatedResult(buf, result, message.ResultCanceled, "session_closed")
	}
	// Hard denials and workspace authorization are checked inside prepareToolGate.
	var approvedQuestion string
	approvedGate := toolGate{}
	for {
		gate, ok := c.askToolGate(r, call, resources, effect, &entry.Registration)
		if !ok {
			return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
		}
		if !gate.allow {
			return gatedResult(buf, result, gate.status, gate.reason)
		}
		if gate.questionID != "" {
			decision, status, reason := c.waitApproval(r, gate)
			if !decision {
				return gatedResult(buf, result, status, reason)
			}
			approvedQuestion = gate.questionID
		}
		second, ok := c.recheckToolSync(r, call, resources, effect, &entry.Registration, approvedQuestion != "")
		if !ok {
			return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
		}
		if !second.allow {
			if second.askAgain {
				approvedQuestion = ""
				continue
			}
			return gatedResult(buf, result, second.status, second.reason)
		}
		approvedGate = second
		break
	}

	serviceCall := isBashServiceCall(call)
	if !serviceCall && effect != tool.Read {
		if conflict, err := c.s.externalClaimConflict(r.ctx); err != nil || conflict != "" {
			reason := conflict
			if reason == "" {
				reason = "workspace_job_claim_busy"
			}
			return gatedResult(buf, result, message.ResultDenied, reason)
		}
	}
	hold := &toolHold{}
	holdG := c.s.cfg.Gate
	workspaceRoot := approvedGate.cwd
	if !serviceCall && holdG != nil {
		gateRes := resources
		if effect == tool.Exec {
			// Normal exec is workspace-exclusive unless explicitly known non-exec? Gate handles Exec exclusivity.
		}
		rel, err := holdG.Acquire(r.ctx, workspaceRoot, effect, gateRes, known)
		if err != nil {
			return gatedResult(buf, result, message.ResultCanceled, "resource_wait_canceled")
		}
		hold.releaseFn = rel
	}
	// Release resource gate when returning unless bash transferred ownership to a job.
	defer func() {
		if !hold.transferred.Load() {
			hold.release()
		}
	}()

	// Per-tool limit and session/runtime concurrency slots (never held while waiting approval/gate).
	limSem := c.s.limitSemaphore(call.Name, entry.Registration.Concurrency.Limit)
	if err := acquireChan(r.ctx, limSem); err != nil {
		return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
	}
	defer releaseChan(limSem)
	sessSem := c.s.toolSlots
	if err := acquireChan(r.ctx, sessSem); err != nil {
		return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
	}
	defer releaseChan(sessSem)
	rtSem := c.s.cfg.ToolRuntimeSlots
	if err := acquireChan(r.ctx, rtSem); err != nil {
		return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
	}
	defer releaseChan(rtSem)

	// Final authorization / revocation recheck after waiting on locks and slots.
	finalGate, ok := c.recheckToolSync(r, call, resources, effect, &entry.Registration, approvedQuestion != "")
	if !ok {
		return gatedResult(buf, result, message.ResultCanceled, "run_canceled")
	}
	if !finalGate.allow {
		return gatedResult(buf, result, finalGate.status, finalGate.reason)
	}
	cwd := finalGate.cwd

	c.s.registerToolHold(batch, ordinal, hold)
	defer c.s.removeToolHold(batch, ordinal)

	var sideStarted atomic.Bool
	inv := tool.Invocation{Call: call, CWD: cwd, SessionID: c.s.id, Batch: batch, Ordinal: ordinal, Resources: resources}
	type outcome struct {
		res message.Result
		err error
	}
	execCtx := r.ctx
	// settle normalizes a tool outcome and enforces the per-slot output cap
	// before the result can be retained by history, events or the model.
	settle := func(o outcome, ctxErr error) message.Result {
		return c.s.boundToolOutput(execCtx, normalizeToolOutcome(call.ID, o.res, o.err, ctxErr, sideStarted.Load()))
	}
	ch := make(chan outcome, 1)
	go func() {
		res, err := safeToolExec(entry.Tool, execCtx, inv, func(p tool.Progress) error {
			if p.SideEffectStarted {
				sideStarted.Store(true)
			}
			return nil
		})
		if len(c.s.cfg.Hooks.AfterTool) > 0 && err == nil {
			res = c.s.applyAfterToolHooks(execCtx, call.Name, normalizeToolOutcome(call.ID, res, nil, nil, sideStarted.Load()))
		}
		ch <- outcome{res: res, err: err}
	}()

	select {
	case o := <-ch:
		return settle(o, execCtx.Err()), nil, buf
	case <-execCtx.Done():
		// Give a cancel-aware tool a bounded chance to report its real terminal effect.
		timer := time.NewTimer(lateToolGrace(c.s.cfg.Now))
		defer timer.Stop()
		select {
		case o := <-ch:
			return settle(o, execCtx.Err()), nil, buf
		case <-timer.C:
		}
		// Slot closes once; any later physical completion becomes private late evidence.
		outLate := make(chan message.Result, 1)
		go func() {
			o := <-ch
			outLate <- settle(o, nil)
		}()
		status := message.ResultUnknown
		text := "tool outcome unknown after side effect started"
		if !sideStarted.Load() {
			status = message.ResultCanceled
			text = "run_canceled"
		}
		return message.Result{For: call.ID, Status: status, Text: text}, outLate, buf
	}
}

func lateToolGrace(now func() time.Time) time.Duration { return 150 * time.Millisecond }

func safeToolExec(t tool.Tool, ctx context.Context, inv tool.Invocation, progress func(tool.Progress) error) (result message.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("tool panic")
		}
	}()
	return t.Execute(ctx, inv, progress)
}

func normalizeToolOutcome(callID message.CallID, out message.Result, err error, ctxErr error, sideStarted bool) message.Result {
	out.For = callID
	if err != nil {
		switch {
		case sideStarted:
			out.Status = message.ResultUnknown
			out.Text = "tool outcome unknown after side effect started"
		case ctxErr != nil:
			out.Status = message.ResultCanceled
			out.Text = "run_canceled"
		default:
			out.Status = message.ResultError
			out.Text = "tool failed before side effect"
		}
		return out
	}
	if out.Status == "" {
		out.Status = message.ResultError
		out.Text = "tool returned no status"
	}
	return out
}

func gateResult(base message.Result, _ bool, status message.ResultStatus, reason string) (message.Result, <-chan message.Result) {
	if status == "" {
		status = message.ResultError
	}
	return message.Result{For: base.For, Status: status, Text: reason}, nil
}

// gatedResult is gateResult for a slot that may hold a completion-buffer
// reservation: the hold travels back to the caller, which releases it after
// the gated result is committed.
func gatedResult(hold *toolHold, base message.Result, status message.ResultStatus, reason string) (message.Result, <-chan message.Result, *toolHold) {
	res, late := gateResult(base, false, status, reason)
	return res, late, hold
}

func (c *coordinator) askToolGate(r *run, call message.Call, resources []tool.Resource, effect tool.Effect, reg *tool.Registration) (toolGate, bool) {
	done := make(chan toolGate, 1)
	select {
	case c.s.priority <- func(c *coordinator) { done <- c.prepareToolGate(r, call, resources, effect, reg) }:
	case <-r.ctx.Done():
		return toolGate{}, false
	}
	select {
	case g := <-done:
		return g, true
	case <-r.ctx.Done():
		return toolGate{}, false
	}
}

func (c *coordinator) recheckToolSync(r *run, call message.Call, resources []tool.Resource, effect tool.Effect, reg *tool.Registration, approved bool) (toolGate, bool) {
	done := make(chan toolGate, 1)
	select {
	case c.s.priority <- func(c *coordinator) { done <- c.recheckTool(r, call, resources, effect, reg, approved) }:
	case <-r.ctx.Done():
		return toolGate{}, false
	}
	select {
	case g := <-done:
		return g, true
	case <-r.ctx.Done():
		return toolGate{}, false
	}
}

func isBashServiceCall(call message.Call) bool {
	if call.Name != "bash" {
		return false
	}
	m, err := tools.DecodeArguments(call.Arguments)
	if err != nil {
		return false
	}
	v, _ := m["mode"].(string)
	return v == "service"
}
