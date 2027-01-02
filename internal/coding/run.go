package coding

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/amu/gax/internal/agent"
	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

const offlineMaxOutput = 262144

// maxAutoBudgetRenewals bounds how many fresh Run-budget windows a productive
// Run may open automatically without user interaction. Every renewal resets
// window turn/generate/token counters; the no-progress guard is never reset.
const maxAutoBudgetRenewals = 16

type run struct {
	id          message.RunID
	done        chan struct{}
	ctx         context.Context
	cancel      context.CancelFunc
	policy      session.StopPolicy
	stopReason  string
	result      session.RunResult
	stopResult  session.StopResult
	stopErr     error
	ended       time.Time
	ending      bool
	version     uint64
	text        strings.Builder
	previews    map[streamBlockKey]session.StreamPreview
	turn        uint64
	generations int
	tokensUsed  int64
	// inflightTokens is usage already reported by attempts of the logical
	// request in flight; BudgetOK counts it so a retry burst cannot spend past
	// MaxTokens before generated() commits the summed usage and clears it.
	inflightTokens int64
	// Budget windows are tracked relative to these monotonic offsets so an
	// automatic renewal never rewinds r.turn (stream/event turn identity stays
	// unique within the Run).
	budgetTurnStart    uint64
	budgetGenStart     int
	budgetTokenStart   int64
	budgetRenewals     int
	budgetProgress     bool
	autoCompactCrossed bool
	turnTicket         *ticket
	lastPrompt         message.PromptID
	batch              uint64
	cards              []session.Card
	questionIDs        []string
	batchCalls         []message.Call
	batchResults       []message.Result
	lastBatchFP        string
	repeatBatches      int
	resultsRecorded    map[int]message.EntryID
	yieldWaiting       bool
	genJobNotes        []message.EntryID

	loopGen         uint64
	loopRunning     bool
	toolRunning     bool
	claim           *inputClaim
	modelReply      chan loopDirective
	followUpModel   bool
	finishScheduled bool
	reqMu           sync.Mutex
	canceledReqs    map[string]struct{}
}

type loopTurnKind uint8

const (
	loopTurnExit loopTurnKind = iota
	loopTurnClaim
	loopTurnGenerate
)

type loopTurn struct {
	kind        loopTurnKind
	claim       *inputClaim
	request     model.Request
	turn        uint64
	inputEst    int64
	maxOut      int
	provider    model.Provider
	attachments *scopedAttachments
	targetID    string
	revision    uint64
}

type loopDirective uint8

const (
	loopContinue loopDirective = iota + 1
	loopExit
)

type inputClaim struct {
	id        string
	q         *queuedInput
	gen       uint64
	requestID string
	committed bool
}

func (r *run) cancelRequest(id string) {
	r.reqMu.Lock()
	defer r.reqMu.Unlock()
	if r.canceledReqs == nil {
		r.canceledReqs = make(map[string]struct{})
	}
	r.canceledReqs[id] = struct{}{}
}

func (r *run) takeCanceled(id string) bool {
	r.reqMu.Lock()
	defer r.reqMu.Unlock()
	_, ok := r.canceledReqs[id]
	if ok {
		delete(r.canceledReqs, id)
	}
	return ok
}

func (r *run) clearRequests() {
	r.reqMu.Lock()
	r.canceledReqs = nil
	r.reqMu.Unlock()
}

func (c *coordinator) startNewRun(plan *admissionPlan, q *queuedInput, rec *session.Receipt) {
	t := plan.ticket
	ctx, cancel := context.WithCancel(context.Background())
	c.runSeq++
	r := &run{id: message.RunID(c.s.cfg.NewID("run")), done: make(chan struct{}), ctx: ctx, cancel: cancel, lastPrompt: t.input.ID}
	r.loopGen = 1
	r.loopRunning = true
	r.followUpModel = plan.continueRun
	c.active = r
	c.state = session.StateRunning
	c.stamp.Run = r.id
	c.stamp.Prompt = t.input.ID
	c.stamp.Turn = 0
	c.stamp.Attempt = 0
	c.failed = nil
	r.turn = 0
	receipt := session.Receipt{InputID: plan.record.InputID, ID: t.input.ID, Disposition: session.Accepted, Run: r.id, Outcome: session.OutcomePending}
	if plan.continueRun {
		receipt.InputID = ""
		r.turnTicket = t
	}
	if rec != nil {
		receipt = *rec
		receipt.Run = r.id
	}
	c.complete(t, receipt, nil)
	c.lastInput = t.input.ID
	c.inboxEvent()
	c.publish(session.EventRun, session.RunEvent{State: c.state})
	go c.runLoop(r, r.loopGen)
}

// runLoop is the resident execution owner for one Run generation. It never
// writes session state; each request carries a preallocated requestID and a
// capacity-one reply channel. If the context ends while a request is queued,
// a private tombstone prevents a late claim ticket.
func (c *coordinator) runLoop(r *run, gen uint64) {
	defer func() {
		select {
		case c.s.priority <- func(c *coordinator) { c.loopExited(r, gen) }:
		case <-c.s.done:
		}
	}()
	ctx := r.ctx
	s := c.s
	for {
		if ctx.Err() != nil {
			return
		}
		reqID := s.cfg.NewID("request")
		nextResp := make(chan loopTurn, 1)
		select {
		case <-ctx.Done():
			r.cancelRequest(reqID)
			return
		case s.priority <- func(c *coordinator) { c.handleNextTurn(r, gen, reqID, nextResp) }:
		}
		if s.cfg.loopHook != nil {
			s.cfg.loopHook(ctx, "after-next-request")
		}
		if ctx.Err() != nil {
			r.cancelRequest(reqID)
			return
		}
		var turn loopTurn
		select {
		case turn = <-nextResp:
		case <-ctx.Done():
			r.cancelRequest(reqID)
			return
		}
		if ctx.Err() != nil {
			return
		}
		switch turn.kind {
		case loopTurnExit:
			return
		case loopTurnClaim:
			if s.cfg.loopHook != nil {
				s.cfg.loopHook(ctx, "after-claim")
			}
			if ctx.Err() != nil {
				return
			}
			commitID := s.cfg.NewID("request")
			commitResp := make(chan loopTurn, 1)
			select {
			case <-ctx.Done():
				r.cancelRequest(commitID)
				return
			case s.priority <- func(c *coordinator) {
				c.handleCommitClaim(r, gen, commitID, turn.claim, commitResp)
			}:
			}
			if s.cfg.loopHook != nil {
				s.cfg.loopHook(ctx, "after-commit-request")
			}
			if ctx.Err() != nil {
				r.cancelRequest(commitID)
				return
			}
			select {
			case turn = <-commitResp:
			case <-ctx.Done():
				r.cancelRequest(commitID)
				return
			}
			if ctx.Err() != nil {
				return
			}
			if turn.kind == loopTurnExit {
				return
			}
		case loopTurnGenerate:
		default:
			return
		}
		if turn.kind != loopTurnGenerate {
			return
		}
		if s.cfg.loopHook != nil {
			s.cfg.loopHook(ctx, "before-provider")
		}
		if ctx.Err() != nil {
			return
		}
		final, err := s.generateWithRecovery(ctx, r, gen, turn)
		if turn.attachments != nil {
			turn.attachments.closeAll()
		}
		if ctx.Err() != nil {
			return
		}
		modelReply := make(chan loopDirective, 1)
		select {
		case <-ctx.Done():
			return
		case s.priority <- func(c *coordinator) {
			c.handleModelDone(r, gen, turn, final, err, modelReply)
		}:
		}
		select {
		case directive := <-modelReply:
			if directive == loopExit {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (c *coordinator) handleNextTurn(r *run, gen uint64, reqID string, resp chan<- loopTurn) {
	if r.takeCanceled(reqID) {
		return
	}
	if c.active != r || r.loopGen != gen || !r.loopRunning || r.ending || r.policy != 0 {
		resp <- loopTurn{kind: loopTurnExit}
		return
	}
	if len(c.pending) > 0 {
		q := c.pending[0]
		q.claiming = true
		claim := &inputClaim{id: c.s.cfg.NewID("claim"), q: q, gen: gen, requestID: reqID}
		r.claim = claim
		resp <- loopTurn{kind: loopTurnClaim, claim: claim}
		return
	}
	if r.followUpModel {
		r.followUpModel = false
		c.startLoopTurn(r, resp)
		return
	}
	resp <- loopTurn{kind: loopTurnExit}
	c.endRun(r, true, "completed")
}

func (c *coordinator) handleCommitClaim(r *run, gen uint64, reqID string, claim *inputClaim, resp chan<- loopTurn) {
	if r.takeCanceled(reqID) {
		return
	}
	if c.active != r || r.loopGen != gen || !r.loopRunning || r.ending || r.policy != 0 || c.saveErr != nil {
		resp <- loopTurn{kind: loopTurnExit}
		return
	}
	if claim == nil || r.claim != claim || claim.gen != gen || claim.committed {
		resp <- loopTurn{kind: loopTurnExit}
		return
	}
	claim.committed = true
	c.commitClaim(r, claim, resp)
}

func (c *coordinator) commitClaim(r *run, claim *inputClaim, resp chan<- loopTurn) {
	q := claim.q
	removePending := -1
	for i, p := range c.pending {
		if p == q {
			removePending = i
			break
		}
	}
	if removePending < 0 {
		resp <- loopTurn{kind: loopTurnExit}
		return
	}
	c.pending = append(c.pending[:removePending:removePending], c.pending[removePending+1:]...)
	parts := make([]message.Part, 0, len(q.record.Files)+1)
	if q.record.Text != "" {
		parts = append(parts, message.Text(q.record.Text))
	}
	for _, b := range q.record.Files {
		parts = append(parts, message.Attachment{Ref: b})
	}
	msg := &message.Message{Role: "user", Parts: parts}
	e := session.HistoryItem{
		ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf, InputID: q.record.InputID,
		At: c.s.cfg.Now().UTC(), OnPath: true, Advance: true, Type: "message", Message: msg,
	}
	c.stamp.View.Leaf = e.ID
	c.stamp.View.Revision++
	c.stamp.Prompt = q.ticket.input.ID
	c.stamp.Run = r.id
	r.turnTicket = q.ticket
	r.lastPrompt = q.ticket.input.ID
	c.lastInput = q.ticket.input.ID
	c.index[e.ID] = len(c.history)
	c.history = append(c.history, e)
	q.ticket.current.Outcome = session.OutcomeCommitted
	q.ticket.current.Reason = ""
	c.publish(session.EventInput, session.InputEvent{Receipt: q.ticket.current})
	c.historyEvent(&e)
	title := string([]rune(q.record.Text)[:min(48, utf8.RuneCountInString(q.record.Text))])
	mutate := func(m *journal.Meta) {
		m.Leaf = e.ID
		m.EntryCount = len(c.history)
		if m.Title == "" {
			m.Title = title
		}
		for i, p := range m.Pending {
			if p.InputID == q.record.InputID {
				m.Pending = append(m.Pending[:i:i], m.Pending[i+1:]...)
				break
			}
		}
	}
	c.enqueueWrite(&e, mutate, true, func(c *coordinator, err error) {
		if c.active != r {
			return
		}
		if err != nil {
			q.ticket.current.Outcome = session.OutcomeFailed
			q.ticket.current.Reason = "save_failed"
			c.publish(session.EventInput, session.InputEvent{Receipt: q.ticket.current})
			q.ticket.evictable.Store(true)
			c.replyTurn(resp, loopTurn{kind: loopTurnExit})
			c.endRun(r, false, "save_failed")
			return
		}
		q.ticket.current.Outcome = session.OutcomeDurable
		c.publish(session.EventInput, session.InputEvent{Receipt: q.ticket.current})
		c.historyEvent(&e)
		if r.policy != 0 || c.s.Disposed() || c.saveErr != nil {
			why := ""
			if c.saveErr != nil {
				why = "save_failed"
			}
			c.replyTurn(resp, loopTurn{kind: loopTurnExit})
			c.endRun(r, false, why)
			return
		}
		c.startLoopTurn(r, resp)
	})
}

func (c *coordinator) replyTurn(resp chan<- loopTurn, turn loopTurn) {
	select {
	case resp <- turn:
	default:
	}
}

func (c *coordinator) loopExited(r *run, gen uint64) {
	if c.active != r || r.loopGen != gen {
		return
	}
	r.loopRunning = false
	r.claim = nil
	r.clearRequests()
	if r.yieldWaiting && r.policy == 0 && !r.ending && !c.s.Disposed() {
		if c.maybeRunPendingCompact(r, func(c *coordinator) { c.enterWaiting(r) }) {
			return
		}
		c.enterWaiting(r)
		return
	}
	if !r.ending {
		if r.policy != 0 {
			c.endRun(r, false, "")
		} else {
			c.endRun(r, false, "loop_exit")
		}
	}
	c.tryEndRun(r)
}

func (c *coordinator) directLoop(r *run, directive loopDirective) {
	if r.modelReply == nil {
		return
	}
	select {
	case r.modelReply <- directive:
	default:
	}
	r.modelReply = nil
}

func (c *coordinator) handleModelDone(r *run, gen uint64, turn loopTurn, final model.Final, err error, reply chan loopDirective) {
	if c.active != r || r.loopGen != gen || !r.loopRunning || r.ending {
		select {
		case reply <- loopExit:
		default:
		}
		return
	}
	r.modelReply = reply
	c.generated(r, final, err, turn.inputEst, turn.maxOut)
}

func projectHistory(items []session.HistoryItem, leaf message.EntryID) ([]message.Message, error) {
	entries := make([]history.Entry, len(items))
	for i, item := range items {
		entries[i] = history.FromHistoryItem(item)
	}
	return history.ProjectMessages(entries, leaf)
}

func estimateTokens(msgs []message.Message) int64 {
	var n int64
	for _, m := range msgs {
		for _, p := range m.Parts {
			switch v := p.(type) {
			case message.Text:
				n += int64(utf8.RuneCountInString(string(v)))
			case message.Call:
				n += int64(utf8.RuneCountInString(v.Name + v.Arguments))
			case message.Result:
				n += int64(utf8.RuneCountInString(v.Text))
			case message.Attachment:
				n += 1
			}
		}
	}
	return n
}

// renewRunBudget opens a fresh budget window after a productive step instead
// of ending the Run and requiring a manual Continue. Progress is consumed so a
// stalled/failing run still stops; no-progress detection keys are untouched.
func (c *coordinator) renewRunBudget(r *run, inputEst int64) bool {
	if !r.budgetProgress || r.budgetRenewals >= maxAutoBudgetRenewals {
		return false
	}
	if inputEst >= c.s.cfg.Loop.MaxTokens {
		return false
	}
	r.budgetTurnStart = r.turn
	r.budgetGenStart = r.generations
	r.budgetTokenStart = r.tokensUsed
	r.budgetRenewals++
	r.budgetProgress = false
	return true
}

func (c *coordinator) startLoopTurn(r *run, resp chan<- loopTurn) {
	exitWith := func(reason string) {
		c.replyTurn(resp, loopTurn{kind: loopTurnExit})
		c.endRun(r, false, reason)
	}
	if c.active != r || r.ending {
		c.replyTurn(resp, loopTurn{kind: loopTurnExit})
		return
	}
	if r.policy != 0 || c.s.Disposed() {
		exitWith("")
		return
	}
	if c.saveErr != nil {
		exitWith("save_failed")
		return
	}
	if c.maybeRunPendingCompact(r, func(c *coordinator) { c.startLoopTurn(r, resp) }) {
		return
	}
	c.refreshModelTargets()
	if r.turn-r.budgetTurnStart >= uint64(c.s.cfg.Loop.MaxTurns) || r.generations-r.budgetGenStart >= c.s.cfg.Loop.MaxGenerates {
		if !c.renewRunBudget(r, 0) {
			exitWith("run_budget")
			return
		}
	}
	msgs, err := projectHistory(c.history, c.stamp.View.Leaf)
	if err != nil {
		exitWith("provider_error")
		return
	}
	inputEst := estimateTokens(msgs)
	remaining := c.s.cfg.Loop.MaxTokens - (r.tokensUsed - r.budgetTokenStart)
	if remaining <= inputEst {
		if !c.renewRunBudget(r, inputEst) {
			exitWith("run_budget")
			return
		}
		remaining = c.s.cfg.Loop.MaxTokens - (r.tokensUsed - r.budgetTokenStart)
	}
	if c.maybeAutoCompact(r, inputEst, func(c *coordinator) { c.startLoopTurn(r, resp) }) {
		return
	}
	maxOut := int(min(int64(offlineMaxOutput), remaining-inputEst))
	if c.s.cfg.ModelLimits != nil {
		if _, modelMax := c.s.cfg.ModelLimits(c.model.Provider, c.model.Model); modelMax > 0 && modelMax < maxOut {
			maxOut = modelMax
		}
	}
	if maxOut <= 0 {
		exitWith("run_budget")
		return
	}
	specs := c.tools.Specs()
	choice := model.ToolChoice{Mode: "none"}
	if len(specs) > 0 {
		choice.Mode = "auto"
	}
	deadline := time.Time{}
	if d, ok := r.ctx.Deadline(); ok {
		deadline = d
	}
	prov := c.resolveProvider(c.model.Provider, c.model.Model)
	if prov == nil {
		exitWith("model_unavailable")
		return
	}
	att := c.requestAttachmentReader(msgs)
	req := model.Request{
		Model: c.model.Model, MaxOutput: maxOut, Thinking: c.thinking, MaxAttempts: 1, Attempt: 1,
		Deadline: deadline, History: msgs, Tools: specs, ToolChoice: choice, Attachments: att,
	}
	req.System = c.systemBlocks()
	r.turn++
	r.generations++
	c.stamp.Turn = r.turn
	c.stamp.Attempt = 1
	r.resetPreview()
	r.claim = nil
	r.genJobNotes = append(r.genJobNotes[:0], c.unconsumedJobNotesOnPath()...)
	c.replyTurn(resp, loopTurn{kind: loopTurnGenerate, request: req, turn: r.turn, inputEst: inputEst, maxOut: maxOut, provider: prov, attachments: att, targetID: c.model.TargetID, revision: c.stamp.View.Revision})
}

func (c *coordinator) generated(r *run, final model.Final, err error, inputEst int64, maxOut int) {
	if c.active != r {
		return
	}
	// Settle usage after every returned attempt, including errors with usage.
	var usedIn, usedOut int64
	if final.Usage.Input != nil {
		usedIn = *final.Usage.Input
	} else {
		usedIn = inputEst
	}
	if final.Usage.Output != nil {
		usedOut = *final.Usage.Output
	} else {
		usedOut = estimateTokens([]message.Message{final.Assistant})
	}
	if usedIn < 0 {
		usedIn = 0
	}
	if usedOut < 0 {
		usedOut = 0
	}
	if usedOut > int64(maxOut) {
		usedOut = int64(maxOut)
	}
	r.tokensUsed += usedIn + usedOut
	r.inflightTokens = 0
	if final.Usage.Input != nil && final.Usage.Output != nil {
		window := c.contextWindow()
		if window <= 0 {
			window = 1_000_000
		}
		c.usage = session.ContextUsage{Known: true, InputTokens: *final.Usage.Input, OutputTokens: *final.Usage.Output, WindowTokens: window}
		c.inputTokens += *final.Usage.Input
		c.outputTokens += *final.Usage.Output
	}
	// A valid model reply is progress; enforcement happens before the next
	// request so a reply that crossed the window budget is still delivered.
	if err == nil {
		r.budgetProgress = true
	}
	if r.policy != 0 || c.s.Disposed() {
		c.rememberPreview(r, nil)
		c.endRun(r, false, "")
		return
	}
	if err != nil {
		var pe *model.Error
		if errors.As(err, &pe) {
			c.rememberPreview(r, pe.Partial)
		} else {
			c.rememberPreview(r, nil)
		}
		c.endRun(r, false, agent.Reason(err))
		return
	}
	if final.Stop == model.StopEnd || final.Stop == model.StopToolCalls {
		if len(r.genJobNotes) > 0 {
			c.pendingJobNotes = removeEntryIDs(c.pendingJobNotes, r.genJobNotes)
			r.genJobNotes = nil
		}
	}
	switch final.Stop {
	case model.StopLength:
		c.rememberPreview(r, &final.Assistant)
		c.endRun(r, false, "output_truncated")
		return
	case model.StopCanceled:
		c.rememberPreview(r, &final.Assistant)
		c.endRun(r, false, "canceled")
		return
	case model.StopError:
		c.rememberPreview(r, &final.Assistant)
		c.endRun(r, false, "provider_error")
		return
	case model.StopToolCalls:
		calls := callsOf(final.Assistant)
		if len(calls) == 0 {
			c.endRun(r, false, "provider_error")
			return
		}
		c.deliverTurnInput(r)
		c.commitAssistant(r, final.Assistant, true, calls)
		return
	case model.StopEnd:
		c.deliverTurnInput(r)
		c.commitAssistant(r, final.Assistant, false, nil)
		return
	default:
		c.endRun(r, false, "provider_error")
		return
	}
}

func callsOf(m message.Message) []message.Call {
	var calls []message.Call
	for _, p := range m.Parts {
		if call, ok := p.(message.Call); ok {
			calls = append(calls, call)
		}
	}
	return calls
}

func (c *coordinator) rememberPreview(r *run, m *message.Message) {
	if r.text.Len() == 0 && m != nil {
		for _, part := range m.Parts {
			if text, ok := part.(message.Text); ok {
				r.text.WriteString(string(text))
			}
		}
		if r.text.Len() > 0 {
			r.version++
		}
	}
	if ps := r.failedPreviews(); len(ps) > 0 {
		c.failed = ps
	}
}

func (c *coordinator) deliverTurnInput(r *run) {
	t := r.turnTicket
	if t == nil || t.current.Outcome == session.OutcomeDelivered {
		return
	}
	t.current.Outcome = session.OutcomeDelivered
	t.current.Reason = ""
	c.publish(session.EventInput, session.InputEvent{Receipt: t.current})
	t.evictable.Store(true)
	r.turnTicket = nil
}

func (c *coordinator) commitAssistant(r *run, assistant message.Message, calls bool, callList []message.Call) {
	batch := uint64(0)
	if calls {
		c.toolBatch++
		batch = c.toolBatch
	}
	e := session.HistoryItem{
		ID: message.EntryID(c.s.cfg.NewID("entry")), ParentID: c.stamp.View.Leaf,
		At: c.s.cfg.Now().UTC(), Advance: true, OnPath: true, Type: "message", Batch: batch, Message: &assistant,
	}
	c.stamp.View.Leaf = e.ID
	c.stamp.View.Revision++
	c.index[e.ID] = len(c.history)
	c.history = append(c.history, e)
	c.historyEvent(&e)
	r.version++
	r.resetPreview()
	c.publish(session.EventMessage, session.MessageEvent{Version: r.version, Entry: e.ID, Kind: "text", Final: &assistant})
	mutate := func(m *journal.Meta) {
		m.Leaf = e.ID
		m.EntryCount = len(c.history)
	}
	c.enqueueWrite(&e, mutate, true, func(c *coordinator, err error) {
		if c.active != r {
			return
		}
		if err != nil {
			c.endRun(r, false, "save_failed")
			return
		}
		c.historyEvent(&e)
		if calls {
			c.beginToolBatch(r, e.ID, batch, callList)
			return
		}
		c.afterAssistant(r, false)
	})
}

func (c *coordinator) afterAssistant(r *run, followUp bool) {
	c.drainWrites(func() {
		if c.active != r {
			return
		}
		c.decideAfterAssistantEnd(r, followUp)
	})
}

func (c *coordinator) beginToolBatch(r *run, assistantEntry message.EntryID, batch uint64, calls []message.Call) {
	r.toolRunning = true
	r.batchCalls = append([]message.Call(nil), calls...)
	r.batchResults = make([]message.Result, len(calls))
	r.resultsRecorded = make(map[int]message.EntryID)
	r.cards = make([]session.Card, 0, len(calls))
	for i, call := range calls {
		card := session.Card{Key: string(call.ID), Kind: "tool", Status: "pending", Preview: call.Name, Entry: assistantEntry, Batch: batch, Ordinal: i}
		r.cards = append(r.cards, card)
		c.publish(session.EventTool, session.ToolEvent{Card: card})
	}
	go c.executeToolBatch(r, batch, calls)
}

func (c *coordinator) submitBackground(f func(*coordinator)) {
	select {
	case c.s.priority <- f:
	case <-c.s.done:
	}
}

func (c *coordinator) updateCardStatus(r *run, ordinal int, result message.Result) {
	card := r.cards[ordinal]
	status := string(result.Status)
	if status == "" {
		status = "error"
	}
	card.Status = status
	if result.Text != "" {
		card.Preview = result.Text
	}
	r.cards[ordinal] = card
	// The result entry was created (and recorded) before this call, so the
	// event can name it; verification targets that entry.
	c.publish(session.EventTool, session.ToolEvent{Card: card, Result: &result, ResultEntry: r.resultsRecorded[ordinal]})
}

func (c *coordinator) afterToolBatch(r *run) {
	c.drainWrites(func() {
		r.toolRunning = false
		if c.active != r {
			return
		}
		if c.flushDeferredJobNotes() {
			c.drainWrites(func() { c.continueAfterToolBatch(r) })
			return
		}
		c.continueAfterToolBatch(r)
	})
}

func (c *coordinator) continueAfterToolBatch(r *run) {
	if r.ending || r.policy != 0 || c.s.Disposed() || c.saveErr != nil {
		why := ""
		if c.saveErr != nil {
			why = "save_failed"
		}
		c.directLoop(r, loopExit)
		c.endRun(r, false, why)
		c.tryEndRun(r)
		return
	}
	if c.maybeRunPendingCompact(r, func(c *coordinator) { c.continueAfterToolBatch(r) }) {
		return
	}
	if c.s.cfg.MaxNoProgress > 0 && c.repeatedBatch(r) {
		c.directLoop(r, loopExit)
		c.endRun(r, false, "no_progress")
		return
	}
	if len(c.pending) == 0 {
		r.turnTicket = nil
	}
	r.followUpModel = true
	c.directLoop(r, loopContinue)
}

func canonicalArguments(raw string) string {
	if obj, err := tools.DecodeArguments(raw); err == nil {
		if data, err := json.Marshal(obj); err == nil {
			return string(data)
		}
	}
	return raw
}

// repeatedBatch fingerprints normalized calls and their effective results.
// It counts consecutive identical batches without mutating persisted history,
// so an explicit user Continue gets a fresh budget.
func (c *coordinator) repeatedBatch(r *run) bool {
	var b strings.Builder
	for i, call := range r.batchCalls {
		b.WriteString(call.Name)
		b.WriteByte(0)
		b.WriteString(canonicalArguments(call.Arguments))
		b.WriteByte(1)
		if i < len(r.batchResults) {
			result := r.batchResults[i]
			b.WriteString(string(result.Status))
			b.WriteByte(0)
			b.WriteString(result.Text)
			for _, img := range result.Images {
				b.WriteByte(0)
				b.WriteString(img.Ref.ID)
			}
			for _, art := range result.Artifacts {
				b.WriteByte(0)
				b.WriteString(art.ID)
			}
		}
		b.WriteByte(2)
	}
	fp := b.String()
	if fp == r.lastBatchFP {
		r.repeatBatches++
	} else {
		r.lastBatchFP = fp
		r.repeatBatches = 1
	}
	return r.repeatBatches >= c.s.cfg.MaxNoProgress
}

type streamBlockKey struct {
	block int
	kind  string
}

func streamBlockKind(kind string) string {
	if kind == "" {
		return "text"
	}
	return kind
}

func streamBlockOrder(a, b session.StreamPreview) bool {
	if a.Block != b.Block {
		return a.Block < b.Block
	}
	if a.Kind != b.Kind {
		return a.Kind == "reasoning"
	}
	return false
}

// streamPreviews returns the currently visible block previews (reasoning,
// answer, or both) in stable transcript order.
func (r *run) streamPreviews() []session.StreamPreview {
	if len(r.previews) == 0 {
		if r.text.Len() == 0 {
			return nil
		}
		return []session.StreamPreview{{Run: r.id, Turn: r.turn, Attempt: 1, Kind: "text", Text: r.text.String(), Version: r.version}}
	}
	out := make([]session.StreamPreview, 0, len(r.previews))
	for _, sp := range r.previews {
		out = append(out, sp)
	}
	sort.SliceStable(out, func(i, j int) bool { return streamBlockOrder(out[i], out[j]) })
	return out
}

func (r *run) resetPreview() {
	r.text.Reset()
	r.previews = nil
}

func (r *run) addPreview(d model.Delta) {
	if d.Fragment == "" {
		return
	}
	kind := streamBlockKind(d.Kind)
	key := streamBlockKey{block: d.Block, kind: kind}
	sp := r.previews[key]
	if sp.Run == "" {
		sp = session.StreamPreview{Run: r.id, Turn: r.turn, Attempt: 1, Block: d.Block, Kind: kind}
	}
	sp.Text += d.Fragment
	sp.Version = r.version
	if r.previews == nil {
		r.previews = map[streamBlockKey]session.StreamPreview{}
	}
	r.previews[key] = sp
}

func (r *run) failedPreviews() []session.StreamPreview {
	return r.streamPreviews()
}

func (c *coordinator) stop(r *run, policy session.StopPolicy, why string) {
	if r == nil || c.active != r || r.policy != 0 {
		return
	}
	// §6: the Run state change is a non-mergeable boundary; publish the
	// request's buffered text before the failed previews are captured.
	c.flushActiveDelta()
	r.policy = policy
	r.stopReason = why
	if ps := r.failedPreviews(); len(ps) > 0 {
		c.failed = ps
	}
	c.state = session.StateStopping
	c.invalidateQuestions("run_canceled")
	if r.cancel != nil {
		r.cancel()
	}
	if c.compact != nil && c.compact.runID == r.id {
		c.cancelCompactState(c.compact)
	}
	c.publish(session.EventRun, session.RunEvent{State: c.state})
	if !r.loopRunning && !r.toolRunning {
		// Run yielded (e.g. StateWaiting) with no resident L loop to report exit.
		c.endRun(r, false, why)
	}
}

func (c *coordinator) endRun(r *run, success bool, why string) {
	if r == nil || c.active != r || r.ending {
		return
	}
	r.ending = true
	if c.compact != nil && c.compact.runID == r.id {
		c.cancelCompactState(c.compact)
	}
	result := session.RunResult{ID: r.id, Outcome: session.RunCompleted, Reason: "completed"}
	if r.policy != 0 {
		result.Outcome = session.RunStopped
		result.Reason = r.stopReason
		if result.Reason == "" {
			result.Reason = "user_abort"
		}
	} else if !success {
		result.Outcome = session.RunFailed
		result.Reason = why
		if result.Reason == "" {
			result.Reason = "failed"
		}
	}
	r.result = result
	c.invalidateQuestions("run_canceled")
	c.directLoop(r, loopExit)
	if r.cancel != nil {
		r.cancel()
	}
	c.tryEndRun(r)
}

func (c *coordinator) tryEndRun(r *run) {
	if r == nil || c.active != r || !r.ending || r.loopRunning || r.toolRunning || r.finishScheduled {
		return
	}
	r.finishScheduled = true
	c.drainWrites(func() { c.finalizeRun(r, r.result) })
}

func (c *coordinator) finalizeRun(r *run, result session.RunResult) {
	if c.active != r {
		return
	}
	if r.policy != 0 {
		result.Outcome = session.RunStopped
		result.Reason = r.stopReason
		if result.Reason == "" {
			result.Reason = "user_abort"
		}
	}
	if len(c.pending) > 0 {
		qlist := c.pending
		c.pending = nil
		withdraw := r.policy == session.Withdraw
		var restoreID string
		items := make([]message.StagedInput, 0, len(qlist))
		for _, q := range qlist {
			items = append(items, message.StagedInput{InputID: q.record.InputID, OriginPromptID: q.record.Prompt, Text: q.record.Text, Files: append([]message.Blob(nil), q.record.Files...), Revision: 1})
		}
		if withdraw {
			restoreID = c.s.cfg.NewID("restore")
		}
		mutate := func(m *journal.Meta) {
			remove := make(map[message.InputID]bool, len(qlist))
			for _, q := range qlist {
				remove[q.record.InputID] = true
			}
			kept := m.Pending[:0]
			for _, p := range m.Pending {
				if !remove[p.InputID] {
					kept = append(kept, p)
				}
			}
			m.Pending = kept
			if withdraw {
				m.Restores = append(m.Restores, message.RestoreBatch{ID: restoreID, Items: items})
			} else {
				m.Staged = append(m.Staged, items...)
			}
		}
		c.enqueueWrite(nil, mutate, true, func(c *coordinator, err error) {
			if err != nil {
				r.stopErr = err
				for _, q := range qlist {
					q.ticket.current.Outcome = session.OutcomeFailed
					q.ticket.current.Reason = "save_failed"
					c.publish(session.EventInput, session.InputEvent{Receipt: q.ticket.current})
				}
				// Meta still carries the durable Pending records; the run has
				// ended, so do not resurrect an unclaimed queue in memory.
				c.saveErr = err
			} else {
				for _, q := range qlist {
					if withdraw {
						q.ticket.current.Outcome = session.OutcomeWithdrawn
						q.ticket.current.Reason = r.stopReason
					} else {
						q.ticket.current.Outcome = session.OutcomeFailed
						q.ticket.current.Reason = r.stopReason
						if q.ticket.current.Reason == "" {
							q.ticket.current.Reason = result.Reason
						}
					}
					c.publish(session.EventInput, session.InputEvent{Receipt: q.ticket.current})
					q.ticket.evictable.Store(true)
				}
				if withdraw {
					restored := make([]session.Input, 0, len(qlist))
					for _, q := range qlist {
						restored = append(restored, q.ticket.input)
					}
					r.stopResult = session.StopResult{RestoreID: restoreID, Restored: restored}
				}
				c.inboxEvent()
			}
			c.finalizeRunNow(r, result)
		})
		return
	}
	c.finalizeRunNow(r, result)
}

func (c *coordinator) finalizeRunNow(r *run, result session.RunResult) {
	if c.active != r {
		return
	}
	if r.turnTicket != nil && r.turnTicket.current.Outcome != session.OutcomeDelivered {
		if r.turnTicket.current.Outcome != session.OutcomeWithdrawn {
			r.turnTicket.current.Outcome = session.OutcomeFailed
			r.turnTicket.current.Reason = result.Reason
			c.publish(session.EventInput, session.InputEvent{Receipt: r.turnTicket.current})
		}
	}
	r.result = result
	r.ended = c.s.cfg.Now()
	r.turnTicket = nil
	r.loopRunning = false
	r.toolRunning = false
	r.claim = nil
	r.modelReply = nil
	c.active = nil
	c.deferredJobTerms = nil
	c.state = session.StateIdle
	if len(c.finished) == 256 {
		c.finished[0] = nil
		c.finished = c.finished[1:]
	}
	c.finished = append(c.finished, r)
	select {
	case <-c.s.cfg.Runs:
	default:
	}
	c.publish(session.EventRun, session.RunEvent{State: c.state, Result: &r.result})
	if r.cancel != nil {
		r.cancel()
	}
	close(r.done)
	c.stamp.Run = ""
	c.stamp.Prompt = ""
	c.stamp.Turn = 0
	c.stamp.Attempt = 0
	last := r.lastPrompt
	if last == "" {
		last = c.lastInput
	}
	c.markSettled(last)
}

func (c *coordinator) find(id message.RunID) *run {
	if r := c.active; r != nil && r.id == id {
		return r
	}
	for i := len(c.finished) - 1; i >= 0; i-- {
		r := c.finished[i]
		if r.id == id && c.s.cfg.Now().Sub(r.ended) < 15*time.Minute {
			return r
		}
	}
	return nil
}

func (s *Session) WaitRun(ctx context.Context, id message.RunID) (session.RunResult, error) {
	r, err := call(ctx, s, func(c *coordinator) (*run, error) { return c.find(id), nil })
	if err != nil {
		return session.RunResult{}, err
	}
	if r == nil {
		return session.RunResult{}, session.ErrOutcomeUnknown
	}
	select {
	case <-r.done:
		return r.result, nil
	case <-ctx.Done():
		return session.RunResult{}, ctx.Err()
	}
}

type abortTarget struct {
	run    *run
	active bool
}

func (s *Session) Abort(ctx context.Context, id message.RunID, policy session.StopPolicy) (session.StopResult, error) {
	if s.opts.ReadOnly {
		return session.StopResult{}, session.ErrReadOnly
	}
	target, err := call(ctx, s, func(c *coordinator) (abortTarget, error) {
		if policy != session.Interrupt && policy != session.Withdraw {
			return abortTarget{}, session.ErrConflict
		}
		r := c.find(id)
		if r == nil {
			return abortTarget{}, session.ErrClosed
		}
		if r != c.active {
			return abortTarget{run: r}, nil
		}
		if r.policy != 0 && r.policy != policy {
			return abortTarget{}, session.ErrConflict
		}
		if r.policy == 0 {
			c.stop(r, policy, "user_abort")
		}
		return abortTarget{run: r, active: true}, nil
	})
	if err != nil {
		return session.StopResult{}, err
	}
	if !target.active {
		return session.StopResult{}, nil
	}
	select {
	case <-target.run.done:
		return target.run.stopResult, target.run.stopErr
	case <-ctx.Done():
		return session.StopResult{}, ctx.Err()
	}
}
