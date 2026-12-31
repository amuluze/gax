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
	canceled          bool
	ctx               context.Context
	cancel            context.CancelFunc
	done              chan struct{}
	res               chan compactOutcome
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

func (c *coordinator) newCompactState(id string, manual bool, plan compact.Plan, prov model.Provider) (*compactState, error) {
	wctx, cancel := context.WithCancel(context.Background())
	return &compactState{
		id: id, manual: manual, ctx: wctx, cancel: cancel,
		done: make(chan struct{}), res: make(chan compactOutcome, 1),
		expectedLeaf: c.stamp.View.Leaf, expectedPathEpoch: c.stamp.View.PathEpoch, expectedRevision: c.stamp.View.Revision,
		prevCover: plan.PrevCover, coversUpTo: plan.CoversUpTo,
		summaryTargetID: c.summaryTarget.TargetID, summaryModel: c.summaryTarget.Model,
		summaryMaxOut: c.compactMaxOutput(c.summaryTarget.Model), summaryInput: plan.SummaryInput, prov: prov,
	}, nil
}

// Compact runs an idle manual cumulative compaction. The caller's ctx only bounds
// waiting; History().CancelCompact(OperationID) or Close cancels the operation.
func (s *Session) Compact(ctx context.Context, req session.CompactRequest) (session.CompactReceipt, error) {
	if s.opts.ReadOnly {
		return session.CompactReceipt{}, session.ErrReadOnly
	}
	opID := strings.TrimSpace(req.OperationID)
	if opID == "" || opID != req.OperationID {
		return session.CompactReceipt{}, session.ErrConflict
	}
	cs, err := call(ctx, s, func(c *coordinator) (*compactState, error) {
		if c.closing || s.Disposed() {
			return nil, session.ErrClosed
		}
		if c.saveErr != nil {
			return nil, c.saveErr
		}
		// Same OperationID still in flight attaches to the existing operation.
		if c.compact != nil {
			if c.compact.manual && c.compact.id == opID {
				return c.compact, nil
			}
			return nil, session.ErrBusy
		}
		if c.compactDoneIDs[opID] {
			return nil, session.ErrConflict
		}
		if c.navInFlight || c.admission != nil || len(c.pending) > 0 {
			return nil, session.ErrBusy
		}
		if c.active != nil {
			if c.state == session.StateWaiting {
				return nil, fmt.Errorf("%w: waiting_rejects_compact", session.ErrBusy)
			}
			return nil, fmt.Errorf("%w: run_active_compact", session.ErrBusy)
		}
		c.refreshModelTargets()
		if err := c.summaryRouteReady(); err != nil {
			return nil, err
		}
		entries := historyEntriesFor(c.history)
		protected := make(map[message.EntryID]bool)
		for _, id := range c.unconsumedJobNotesOnPath() {
			protected[id] = true
		}
		plan, err := compact.ChoosePlan(entries, c.stamp.View.Leaf, 2, protected)
		if err != nil {
			if errors.Is(err, compact.ErrNoCut) {
				return nil, errNoCompactBenefit
			}
			return nil, err
		}
		prov := c.resolveProvider(c.summaryTarget.Provider, c.summaryTarget.Model)
		if prov == nil {
			return nil, session.ErrConflict
		}
		cs, err := c.newCompactState(opID, true, plan, prov)
		if err != nil {
			return nil, err
		}
		if c.compactDoneIDs == nil {
			c.compactDoneIDs = make(map[string]bool)
		}
		c.compact = cs
		c.publish(session.EventView, session.ViewEvent{Reason: "compact_start"})
		return cs, nil
	})
	if errors.Is(err, errNoCompactBenefit) {
		return session.CompactReceipt{Written: false, Reason: "insufficient_history"}, nil
	}
	if err != nil {
		return session.CompactReceipt{}, err
	}
	cs.startOnce.Do(func() {
		go s.runCompactWorker(cs)
	})
	select {
	case out := <-cs.res:
		return out.r, out.err
	case <-ctx.Done():
		return session.CompactReceipt{}, ctx.Err()
	}
}

// CancelCompact cancels only the pending/in-flight compaction with exact id.
func (s *Session) CancelCompact(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	_, err := call(ctx, s, func(c *coordinator) (struct{}, error) {
		if c.compact != nil && c.compact.id == id {
			c.compact.canceled = true
			c.compact.cancel()
		}
		return struct{}{}, nil
	})
	return err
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
		if c.summarySameAsMain {
			c.summaryConfirmed = c.targetConfirmed
		}
		entries := historyEntriesFor(c.history)
		protected := make(map[message.EntryID]bool)
		for _, id := range c.unconsumedJobNotesOnPath() {
			protected[id] = true
		}
		plan, err := compact.ChoosePlan(entries, c.stamp.View.Leaf, 1, protected)
		if err != nil {
			return nil, err
		}
		prov := c.resolveProvider(c.summaryTarget.Provider, c.summaryTarget.Model)
		if prov == nil {
			return nil, session.ErrConflict
		}
		opID := "auto-" + c.s.cfg.NewID("compact")
		cs, err := c.newCompactState(opID, false, plan, prov)
		if err != nil {
			return nil, err
		}
		c.compact = cs
		c.publish(session.EventView, session.ViewEvent{Reason: "compact_start"})
		return cs, nil
	})
}

func (s *Session) runInlineCompact(ctx context.Context, cs *compactState) (session.CompactReceipt, error) {
	summary, stopReason, err := s.generateSummary(ctx, cs.prov, cs.summaryModel, cs.summaryMaxOut, cs.summaryInput)
	s.postCompactDone(cs, summary, stopReason, err)
	select {
	case out := <-cs.res:
		return out.r, out.err
	case <-cs.done:
		return session.CompactReceipt{Written: false, Reason: "closed"}, nil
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
	clearAndDeliver := func(r session.CompactReceipt, err error) {
		if c.compact == cs {
			c.compact = nil
		}
		if cs.manual {
			if c.compactDoneIDs == nil {
				c.compactDoneIDs = make(map[string]bool)
			}
			c.compactDoneIDs[cs.id] = true
		}
		c.publish(session.EventView, session.ViewEvent{Reason: "compact_end"})
		select {
		case cs.res <- compactOutcome{r: r, err: err}:
		default:
		}
		close(cs.done)
	}

	if cs.canceled || cs.ctx.Err() != nil {
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "canceled"}, nil)
		return
	}
	if c.closing || c.s.Disposed() {
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "session_closed"}, nil)
		return
	}
	if cs.summaryGenErr != nil {
		cs.cancel()
		reason := "summary_failed"
		var pe *model.Error
		if errors.As(cs.summaryGenErr, &pe) && pe.Category == model.ErrorContextOverflow {
			reason = "summary_context_overflow"
		}
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: reason}, cs.summaryGenErr)
		return
	}
	if c.stamp.View.Leaf != cs.expectedLeaf || c.stamp.View.PathEpoch != cs.expectedPathEpoch || c.stamp.View.Revision != cs.expectedRevision {
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "state_changed"}, nil)
		return
	}
	c.refreshModelTargets()
	if c.summaryTarget.TargetID != cs.summaryTargetID {
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "target_changed"}, nil)
		return
	}
	if err := c.summaryRouteReady(); err != nil {
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "target_unconfirmed"}, nil)
		return
	}
	entries := historyEntriesFor(c.history)
	curCover, _ := compact.LatestCover(entries, c.stamp.View.Leaf)
	if curCover != cs.prevCover {
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "cover_stale"}, nil)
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
		cs.cancel()
		clearAndDeliver(session.CompactReceipt{Written: false, Reason: "no_benefit"}, nil)
		return
	}

	raw := history.FromHistoryItem(item)
	c.history = append(c.history, item)
	c.index[item.ID] = len(c.history) - 1
	c.stamp.View.Revision++
	c.historyEvent(&item)
	cs.cancel()
	c.enqueueRawWrite(&item, &raw, func(m *journal.Meta) {
		m.EntryCount = len(c.history)
	}, nil, true, func(c *coordinator, writeErr error) {
		if writeErr != nil {
			clearAndDeliver(session.CompactReceipt{Written: false, Reason: "save_failed"}, writeErr)
			return
		}
		clearAndDeliver(session.CompactReceipt{Entry: item.ID, Revision: c.stamp.View.Revision, Written: true, Reason: "compacted"}, nil)
	})
}
