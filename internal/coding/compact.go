package coding

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/amu/gax/internal/compact"
	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type compactState struct {
	id                string
	manual            bool
	pending           bool
	runID             message.RunID
	canceled          bool
	ctx               context.Context
	cancel            context.CancelFunc
	done              chan struct{}
	outcome           compactOutcome
	resume            func(*coordinator)
	expectedLeaf      message.EntryID
	expectedPathEpoch uint64
	expectedRevision  uint64
	prevCover         message.EntryID
	coversUpTo        message.EntryID
	summaryTargetID   string
	summaryModel      string
	summaryMaxOut     int
	summaryInput      []message.Message
	prov              model.Provider
	startOnce         sync.Once
	summaryResult     string
	summaryGenErr     error
	summaryStop       model.StopReason
}

type compactOutcome struct {
	r   session.CompactReceipt
	err error
}

var errNoCompactBenefit = errors.New("no_compact_benefit")

func historyEntriesFor(items []session.HistoryItem) []history.Entry {
	out := make([]history.Entry, len(items))
	for i, it := range items {
		out[i] = history.FromHistoryItem(it)
	}
	return out
}

func (c *coordinator) compactMaxOutput(modelID string) int {
	out := 4096
	if c.s.cfg.ModelLimits != nil {
		_, maxOut := c.s.cfg.ModelLimits(c.summaryTarget.Provider, modelID)
		if maxOut > 0 && maxOut < out {
			out = maxOut
		}
	}
	if out > 8192 {
		out = 8192
	}
	if out < 128 {
		out = 128
	}
	return out
}

func (c *coordinator) summaryRouteReady() error {
	if c.summarySameAsMain || (c.summaryTarget.Provider == c.model.Provider && c.summaryTarget.Model == c.model.Model) {
		if !c.targetConfirmed {
			return fmt.Errorf("%w: target_unconfirmed", session.ErrConflict)
		}
		return nil
	}
	if !c.summaryConfirmed {
		return fmt.Errorf("%w: summary_target_unconfirmed", session.ErrConflict)
	}
	return nil
}

func (c *coordinator) makeCompactState(id string, manual bool, runID message.RunID) *compactState {
	wctx, cancel := context.WithCancel(context.Background())
	return &compactState{
		id: id, manual: manual, runID: runID,
		ctx: wctx, cancel: cancel, done: make(chan struct{}),
	}
}

func (c *coordinator) applyCompactPlan(cs *compactState, plan compact.Plan, prov model.Provider) {
	cs.expectedLeaf = c.stamp.View.Leaf
	cs.expectedPathEpoch = c.stamp.View.PathEpoch
	cs.expectedRevision = c.stamp.View.Revision
	cs.prevCover = plan.PrevCover
	cs.coversUpTo = plan.CoversUpTo
	cs.summaryTargetID = c.summaryTarget.TargetID
	cs.summaryModel = c.summaryTarget.Model
	cs.summaryMaxOut = c.compactMaxOutput(c.summaryTarget.Model)
	cs.summaryInput = plan.SummaryInput
	cs.prov = prov
}

// buildCompactPlan validates the summary route and selects the cut for the
// current projection. It returns a machine-readable failure reason alongside
// errors so callers can deliver honest receipts.
func (c *coordinator) buildCompactPlan(keepRecentTurns int) (compact.Plan, model.Provider, string, error) {
	c.refreshModelTargets()
	if err := c.summaryRouteReady(); err != nil {
		return compact.Plan{}, nil, "target_unconfirmed", err
	}
	if c.summarySameAsMain {
		c.summaryConfirmed = c.targetConfirmed
	}
	entries := historyEntriesFor(c.history)
	protected := make(map[message.EntryID]bool)
	for _, id := range c.unconsumedJobNotesOnPath() {
		protected[id] = true
	}
	plan, err := compact.ChoosePlan(entries, c.stamp.View.Leaf, keepRecentTurns, protected)
	if err != nil {
		if errors.Is(err, compact.ErrNoCut) {
			return compact.Plan{}, nil, "insufficient_history", nil
		}
		return compact.Plan{}, nil, "state_changed", err
	}
	prov := c.resolveProvider(c.summaryTarget.Provider, c.summaryTarget.Model)
	if prov == nil {
		return compact.Plan{}, nil, "target_unavailable", session.ErrConflict
	}
	return plan, prov, "", nil
}

type compactCall struct {
	cs       *compactState
	deferred bool
}

// Compact runs an idle manual cumulative compaction or registers one deferred
// run-bound compaction. The caller's ctx only bounds waiting; CancelCompact or
// Close cancels the operation.
func (s *Session) Compact(ctx context.Context, req session.CompactRequest) (session.CompactReceipt, error) {
	if s.opts.ReadOnly {
		return session.CompactReceipt{}, session.ErrReadOnly
	}
	opID := strings.TrimSpace(req.OperationID)
	if opID == "" || opID != req.OperationID {
		return session.CompactReceipt{}, session.ErrConflict
	}
	res, err := call(ctx, s, func(c *coordinator) (compactCall, error) {
		if c.closing || s.Disposed() {
			return compactCall{}, session.ErrClosed
		}
		if c.saveErr != nil {
			return compactCall{}, c.saveErr
		}
		// Same OperationID still active (pending or running) shares the operation.
		if c.compact != nil {
			if c.compact.manual && c.compact.id == opID {
				return compactCall{cs: c.compact, deferred: c.compact.pending}, nil
			}
			return compactCall{}, session.ErrBusy
		}
		if c.compactDoneIDs[opID] {
			return compactCall{}, session.ErrConflict
		}
		if c.active != nil {
			if c.state == session.StateWaiting {
				return compactCall{}, fmt.Errorf("%w: waiting_rejects_compact", session.ErrBusy)
			}
			if c.state == session.StateStopping || c.active.ending || c.active.policy != 0 {
				return compactCall{}, fmt.Errorf("%w: stopping_rejects_compact", session.ErrBusy)
			}
			c.refreshModelTargets()
			if err := c.summaryRouteReady(); err != nil {
				return compactCall{}, err
			}
			cs := c.makeCompactState(opID, true, c.active.id)
			cs.pending = true
			c.compact = cs
			c.publish(session.EventView, session.ViewEvent{Reason: "compact_start"})
			return compactCall{cs: cs, deferred: true}, nil
		}
		if c.navInFlight || c.admission != nil || len(c.pending) > 0 {
			return compactCall{}, session.ErrBusy
		}
		plan, prov, reason, err := c.buildCompactPlan(2)
		if reason == "insufficient_history" {
			return compactCall{}, errNoCompactBenefit
		}
		if err != nil {
			return compactCall{}, err
		}
		cs := c.makeCompactState(opID, true, "")
		c.applyCompactPlan(cs, plan, prov)
		c.compact = cs
		c.publish(session.EventView, session.ViewEvent{Reason: "compact_start"})
		return compactCall{cs: cs}, nil
	})
	if errors.Is(err, errNoCompactBenefit) {
		return session.CompactReceipt{Written: false, Reason: "insufficient_history"}, nil
	}
	if err != nil {
		return session.CompactReceipt{}, err
	}
	cs := res.cs
	if !res.deferred {
		cs.startOnce.Do(func() {
			go s.runCompactWorker(cs)
		})
	}
	select {
	case <-cs.done:
		return cs.outcome.r, cs.outcome.err
	case <-ctx.Done():
		return session.CompactReceipt{}, ctx.Err()
	}
}

// CancelCompact cancels only the pending/in-flight compaction with exact id.
// A missing or non-matching id never touches a successor or the main Run and
// reports session.ErrStale (go-kernel §5.1).
func (s *Session) CancelCompact(ctx context.Context, id string) error {
	_, err := call(ctx, s, func(c *coordinator) (struct{}, error) {
		if c.compact == nil || c.compact.id != id {
			return struct{}{}, session.ErrStale
		}
		c.cancelCompactState(c.compact)
		return struct{}{}, nil
	})
	return err
}

func (c *coordinator) cancelCompactState(cs *compactState) {
	if cs == nil || c.compact != cs {
		return
	}
	cs.canceled = true
	if cs.cancel != nil {
		cs.cancel()
	}
	if cs.pending {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "canceled"}, nil)
	}
}

func (c *coordinator) completeCompact(cs *compactState, receipt session.CompactReceipt, err error) {
	if c.compact != cs {
		return
	}
	c.compact = nil
	if cs.cancel != nil {
		cs.cancel()
	}
	if cs.manual {
		if c.compactDoneIDs == nil {
			c.compactDoneIDs = make(map[string]bool)
		}
		c.compactDoneIDs[cs.id] = true
	}
	c.publish(session.EventView, session.ViewEvent{Reason: "compact_end"})
	cs.outcome = compactOutcome{r: receipt, err: err}
	close(cs.done)
	if resume := cs.resume; resume != nil {
		cs.resume = nil
		resume(c)
	}
}

// maybeRunPendingCompact starts a deferred manual compaction registered during
// this run at the current turn-close boundary. It returns true when the caller
// must pause and wait for the completion callback to resume.
func (c *coordinator) maybeRunPendingCompact(r *run, resume func(*coordinator)) bool {
	cs := c.compact
	if cs == nil || !cs.pending || cs.runID != r.id {
		return false
	}
	plan, prov, reason, err := c.buildCompactPlan(2)
	if err != nil || reason != "" {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: reason}, err)
		return false
	}
	c.applyCompactPlan(cs, plan, prov)
	cs.pending = false
	cs.resume = resume
	cs.startOnce.Do(func() {
		go c.s.runCompactWorker(cs)
	})
	return true
}

const compactSoftThresholdPercent int64 = 85

// contextWindow returns the selected model's context window, or 0 when unknown.
func (c *coordinator) contextWindow() int64 {
	if c.s.cfg.ModelLimits == nil {
		return 0
	}
	window, _ := c.s.cfg.ModelLimits(c.model.Provider, c.model.Model)
	if window <= 0 {
		return 0
	}
	return int64(window)
}

// maybeAutoCompact triggers one soft-threshold compaction per occupancy
// crossing in a Run. The guard resets only after occupancy falls below 85%.
func (c *coordinator) maybeAutoCompact(r *run, inputEst int64, resume func(*coordinator)) bool {
	window := c.contextWindow()
	if window <= 0 {
		r.autoCompactCrossed = false
		return false
	}
	over := inputEst*100 >= window*compactSoftThresholdPercent
	if !over {
		r.autoCompactCrossed = false
		return false
	}
	if r.autoCompactCrossed {
		return false
	}
	r.autoCompactCrossed = true
	return c.startAutoCompact(r, resume)
}

func (c *coordinator) startAutoCompact(r *run, resume func(*coordinator)) bool {
	if c.compact != nil {
		return false
	}
	plan, prov, reason, err := c.buildCompactPlan(2)
	if err != nil || reason != "" {
		return false
	}
	id := "auto-" + c.s.cfg.NewID("compact")
	cs := c.makeCompactState(id, false, r.id)
	c.applyCompactPlan(cs, plan, prov)
	c.compact = cs
	c.publish(session.EventView, session.ViewEvent{Reason: "compact_start"})
	cs.resume = resume
	cs.startOnce.Do(func() {
		go c.s.runCompactWorker(cs)
	})
	return true
}

func (s *Session) runCompactWorker(cs *compactState) {
	summary, stopReason, err := s.generateSummary(cs.ctx, cs.prov, cs.summaryModel, cs.summaryMaxOut, cs.summaryInput)
	s.postCompactDone(cs, summary, stopReason, err)
}

// prepareInlineCompact prepares a Run-bound compaction (used once on context
// overflow before retrying the same target with the shared attempt ledger).
func (s *Session) prepareInlineCompact(ctx context.Context, r *run) (*compactState, error) {
	return call(ctx, s, func(c *coordinator) (*compactState, error) {
		if c.active != r || r.ending || r.policy != 0 || c.compact != nil || c.closing || s.Disposed() {
			return nil, session.ErrBusy
		}
		c.refreshModelTargets()
		if !c.targetConfirmed {
			return nil, fmt.Errorf("%w: target_unconfirmed", session.ErrConflict)
		}
		plan, prov, reason, err := c.buildCompactPlan(1)
		if reason == "insufficient_history" {
			return nil, compact.ErrNoCut
		}
		if err != nil {
			return nil, err
		}
		opID := "auto-" + c.s.cfg.NewID("compact")
		cs := c.makeCompactState(opID, false, r.id)
		c.applyCompactPlan(cs, plan, prov)
		c.compact = cs
		c.publish(session.EventView, session.ViewEvent{Reason: "compact_start"})
		return cs, nil
	})
}

func (s *Session) runInlineCompact(ctx context.Context, cs *compactState) (session.CompactReceipt, error) {
	summary, stopReason, err := s.generateSummary(ctx, cs.prov, cs.summaryModel, cs.summaryMaxOut, cs.summaryInput)
	s.postCompactDone(cs, summary, stopReason, err)
	select {
	case <-cs.done:
		return cs.outcome.r, cs.outcome.err
	case <-ctx.Done():
		return session.CompactReceipt{}, ctx.Err()
	}
}

func (s *Session) generateSummary(ctx context.Context, prov model.Provider, modelID string, maxOut int, input []message.Message) (string, model.StopReason, error) {
	if prov == nil {
		return "", model.StopError, session.ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return "", model.StopCanceled, err
	}
	hist := make([]message.Message, 0, len(input)+1)
	hist = append(hist, input...)
	hist = append(hist, message.Message{Role: "user", Parts: []message.Part{message.Text("请基于以上对话输出一份简洁完整的累积摘要，只输出摘要正文。")}})
	loop := s.cfg.Loop
	loop.Provider = prov
	final, err := loop.Send(ctx, model.Request{
		Model: modelID, MaxOutput: maxOut, MaxAttempts: 1, Attempt: 1,
		System:   []string{"你是会话上下文压缩器。保留关键文件路径、修改结论、错误与未决事项，忽略客套话。"},
		Thinking: model.ThinkingConfig{Level: "off"},
		History:  hist, Tools: nil, ToolChoice: model.ToolChoice{Mode: "none"}, Attachments: nil,
	}, nil)
	if err != nil {
		return "", final.Stop, err
	}
	if final.Stop != model.StopEnd {
		return "", final.Stop, &model.Error{Category: model.ErrorProtocol, Replayable: false}
	}
	var b strings.Builder
	for _, p := range final.Assistant.Parts {
		if t, ok := p.(message.Text); ok {
			b.WriteString(string(t))
		}
	}
	text := strings.TrimSpace(b.String())
	if text == "" {
		return "", final.Stop, &model.Error{Category: model.ErrorProtocol, Replayable: false}
	}
	return text, final.Stop, nil
}

func (s *Session) postCompactDone(cs *compactState, summary string, stopReason model.StopReason, genErr error) {
	cs.summaryResult = summary
	cs.summaryGenErr = genErr
	cs.summaryStop = stopReason
	select {
	case s.priority <- func(c *coordinator) { c.finishCompact(cs) }:
	case <-s.done:
	}
}

func (c *coordinator) finishCompact(cs *compactState) {
	if c.compact != cs {
		return
	}
	if cs.canceled || cs.ctx.Err() != nil {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "canceled"}, nil)
		return
	}
	if c.closing || c.s.Disposed() {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "session_closed"}, nil)
		return
	}
	if cs.summaryGenErr != nil {
		reason := "summary_failed"
		var pe *model.Error
		if errors.As(cs.summaryGenErr, &pe) && pe.Category == model.ErrorContextOverflow {
			reason = "summary_context_overflow"
		}
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: reason}, cs.summaryGenErr)
		return
	}
	if c.stamp.View.Leaf != cs.expectedLeaf || c.stamp.View.PathEpoch != cs.expectedPathEpoch || c.stamp.View.Revision != cs.expectedRevision {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "state_changed"}, nil)
		return
	}
	c.refreshModelTargets()
	if c.summaryTarget.TargetID != cs.summaryTargetID {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "target_changed"}, nil)
		return
	}
	if err := c.summaryRouteReady(); err != nil {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "target_unconfirmed"}, nil)
		return
	}
	entries := historyEntriesFor(c.history)
	curCover, _ := compact.LatestCover(entries, c.stamp.View.Leaf)
	if curCover != cs.prevCover {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "cover_stale"}, nil)
		return
	}
	id := message.EntryID(c.s.cfg.NewID("entry"))
	item := session.HistoryItem{
		ID: id, ParentID: c.stamp.View.Leaf, At: c.s.cfg.Now().UTC(), Type: "compaction",
		Advance: false, CoversUpTo: cs.coversUpTo, Summary: cs.summaryResult,
	}
	prospective := append(append([]history.Entry(nil), entries...), history.FromHistoryItem(item))
	origProj, err1 := history.ProjectMessages(entries, c.stamp.View.Leaf)
	newProj, err2 := history.ProjectMessages(prospective, c.stamp.View.Leaf)
	if err1 != nil || err2 != nil || estimateTokens(newProj) >= estimateTokens(origProj) || estimateTokens(newProj) == 0 {
		c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "no_benefit"}, nil)
		return
	}

	raw := history.FromHistoryItem(item)
	c.history = append(c.history, item)
	c.index[item.ID] = len(c.history) - 1
	c.stamp.View.Revision++
	c.historyEvent(&item)
	if cs.cancel != nil {
		cs.cancel()
	}
	c.enqueueRawWrite(&item, &raw, func(m *journal.Meta) {
		m.EntryCount = len(c.history)
	}, nil, true, func(c *coordinator, writeErr error) {
		if writeErr != nil {
			c.completeCompact(cs, session.CompactReceipt{Written: false, Reason: "save_failed"}, writeErr)
			return
		}
		c.completeCompact(cs, session.CompactReceipt{Entry: item.ID, Revision: c.stamp.View.Revision, Written: true, Reason: "compacted"}, nil)
	})
}
