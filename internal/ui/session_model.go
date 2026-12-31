package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
	kui "github.com/amuluze/kite/ui"
)

// SessionController owns one observed session's UI projection. It binds a
// session.Subscription to the target window engine via UIDelivery.
//
// Thread contract: all *OnUI methods run on the window's UI thread (direct UI
// callbacks or UIDelivery.Post closures). Background work runs in named
// *Worker methods and communicates back exclusively through d.Post / d.PostLatest
// with checked return values. Plain projection fields are never touched by workers.
type SessionController struct {
	sess  session.Session
	obs   session.Observer
	d     *UIDelivery
	onNew func(s session.Session, background bool)

	// Kite signals (read by view bindings on UI thread; written only on UI thread).
	SnapSig      *kui.Signal[session.Snapshot]
	HistSig      *kui.Signal[[]session.HistoryItem]
	StreamsSig   *kui.Signal[[]session.StreamPreview]
	FailedSig    *kui.Signal[[]session.StreamPreview]
	CardsSig     *kui.Signal[[]session.Card]
	JobsSig      *kui.Signal[[]session.JobSummary]
	QuestionsSig *kui.Signal[[]session.Interaction]
	ToolOutSig   *kui.Signal[map[string]message.Result]
	ToolNamesSig *kui.Signal[map[string]string]
	TreeItemsSig *kui.Signal[[]session.HistoryItem]
	TreeViewSig  *kui.Signal[session.ViewID]

	DraftSig      *kui.Signal[string]
	NoticeSig     *kui.Signal[string]
	ActionErrSig  *kui.Signal[string]
	ShowTreeSig   *kui.Signal[bool]
	JobOutSig     *kui.Signal[map[message.JobID]string]
	JobGapSig     *kui.Signal[map[message.JobID]bool]
	TreePickSig   *kui.Signal[string]
	CompactErrSig *kui.Signal[string]

	PendingFilesSig        *kui.Signal[[]message.Blob]
	ExpandedCardsSig       *kui.Signal[map[string]bool]
	ShowContextPopSig      *kui.Signal[bool]
	ShowPendingPanelSig    *kui.Signal[bool]
	ShowCloseMenuSig       *kui.Signal[bool]
	VerificationNoteSig    *kui.Signal[string]
	TreeDraftActionSig     *kui.Signal[string]
	TreeModeSig            *kui.Signal[string]
	ShowSessionMenuSig     *kui.Signal[bool]
	EnableDialogSig        *kui.Signal[bool]
	VerifChoiceSig         *kui.Signal[string]
	VerifChoiceKeySig      *kui.Signal[string]
	VerifBusySig           *kui.Signal[bool]
	CancellingAdmissionSig *kui.Signal[bool]
	stagedDrafts           map[message.InputID]*kui.Signal[string]

	// Plain projection state — UI thread only.
	snap      session.Snapshot
	cursor    session.Cursor
	blocks    map[string]session.StreamPreview
	blockVer  map[string]uint64
	cards     map[string]session.Card
	cardOrder []string
	toolOut   map[string]message.Result
	toolNames map[string]string
	jobs      map[message.JobID]session.JobSummary
	jobOrder  []message.JobID
	jobOut    map[message.JobID]string
	jobCur    map[message.JobID]uint64
	jobGaps   map[message.JobID]bool
	questions map[string]session.Interaction

	curSub          session.Subscription
	subCancel       context.CancelFunc
	resyncInFlight  bool
	refreshInFlight bool
	refreshDirty    bool
	refBarrierOpen  bool
	heldEvents      []session.Event
	closedOnUI      bool
	draftEditing    bool
	draftRev        uint64
	draftTimer      *time.Timer
	gen             uint64
	onRunChanged    func() // invoked on UI thread on Run lifecycle / submit changes
}

func newSignal[T any](v T) *kui.Signal[T] {
	return kui.NewSignalFunc(v, func(a, b T) bool { return false })
}

// NewSessionController builds a controller for sess on the UI thread. onNew is
// called on the UI thread when Branch/Fork yields a new session handle.
func NewSessionController(sess session.Session, d *UIDelivery, onNew func(s session.Session, background bool)) *SessionController {
	return &SessionController{
		sess:                   sess,
		obs:                    sess.Observer(),
		d:                      d,
		onNew:                  onNew,
		SnapSig:                newSignal(session.Snapshot{}),
		HistSig:                newSignal([]session.HistoryItem{}),
		StreamsSig:             newSignal([]session.StreamPreview{}),
		FailedSig:              newSignal([]session.StreamPreview{}),
		CardsSig:               newSignal([]session.Card{}),
		JobsSig:                newSignal([]session.JobSummary{}),
		QuestionsSig:           newSignal([]session.Interaction{}),
		ToolOutSig:             newSignal(map[string]message.Result{}),
		ToolNamesSig:           newSignal(map[string]string{}),
		TreeItemsSig:           newSignal([]session.HistoryItem{}),
		TreeViewSig:            newSignal(session.ViewID{}),
		DraftSig:               newSignal(""),
		NoticeSig:              newSignal(""),
		ActionErrSig:           newSignal(""),
		ShowTreeSig:            newSignal(false),
		JobOutSig:              newSignal(map[message.JobID]string{}),
		JobGapSig:              newSignal(map[message.JobID]bool{}),
		TreePickSig:            newSignal(""),
		CompactErrSig:          newSignal(""),
		PendingFilesSig:        newSignal([]message.Blob{}),
		ExpandedCardsSig:       newSignal(map[string]bool{}),
		ShowContextPopSig:      newSignal(false),
		ShowPendingPanelSig:    newSignal(false),
		ShowCloseMenuSig:       newSignal(false),
		VerificationNoteSig:    newSignal(""),
		TreeDraftActionSig:     newSignal("preserve"),
		TreeModeSig:            newSignal("navigate"),
		ShowSessionMenuSig:     newSignal(false),
		EnableDialogSig:        newSignal(false),
		VerifChoiceSig:         newSignal(""),
		VerifChoiceKeySig:      newSignal(""),
		VerifBusySig:           newSignal(false),
		CancellingAdmissionSig: newSignal(false),
		stagedDrafts:           map[message.InputID]*kui.Signal[string]{},
		blocks:                 map[string]session.StreamPreview{},
		blockVer:               map[string]uint64{},
		cards:                  map[string]session.Card{},
		toolOut:                map[string]message.Result{},
		toolNames:              map[string]string{},
		jobs:                   map[message.JobID]session.JobSummary{},
		jobOut:                 map[message.JobID]string{},
		jobCur:                 map[message.JobID]uint64{},
		jobGaps:                map[message.JobID]bool{},
		questions:              map[string]session.Interaction{},
		gen:                    1,
	}
}

// Session returns the underlying session handle.
func (c *SessionController) Session() session.Session { return c.sess }

// StartOnUI performs initial SnapshotPage load on a worker and starts subscription.
func (c *SessionController) StartOnUI() { go c.initialLoadWorker(c.gen) }

func (c *SessionController) initialLoadWorker(gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, page, err := c.obs.SnapshotPage(ctx, 200)
	if err != nil {
		c.postUI(func() { c.ActionErrSig.Set("载入会话失败：" + safeErrText(err)) })
		return
	}
	sub, err := c.obs.Subscribe(ctx, snap.Stamp.At)
	if err != nil {
		c.postUI(func() { c.ActionErrSig.Set("订阅会话事件失败：" + safeErrText(err)) })
		return
	}
	ok := c.d.Post(func() {
		if gen != c.gen || c.closedOnUI {
			_ = sub.Close()
			return
		}
		c.curSub = sub
		subCtx, subCancel := context.WithCancel(context.Background())
		c.subCancel = subCancel
		c.installBaselineOnUI(snap, page)
		c.applyPageOnUI(page)
		go c.runSubscriptionWorker(subCtx, sub, snap.Stamp.At, gen)
	})
	if !ok {
		_ = sub.Close()
	}
}

func (c *SessionController) runSubscriptionWorker(ctx context.Context, sub session.Subscription, start session.Cursor, gen uint64) {
	recvSeq := start.Seq
	inst := start.Instance
	for {
		ev, err := sub.Next(ctx)
		if err != nil {
			c.postUI(func() { c.requestResyncOnUI("subscription-ended") })
			return
		}
		if ev.Stamp.At.Instance != inst || ev.Stamp.At.Seq != recvSeq+1 {
			_ = sub.Close()
			c.postUI(func() { c.requestResyncOnUI("cursor-gap") })
			return
		}
		recvSeq = ev.Stamp.At.Seq
		if !c.d.Post(func() { c.applyEventOnUI(ev, gen) }) {
			_ = sub.Close()
			return
		}
	}
}

func (c *SessionController) postUI(fn func()) { _ = c.d.Post(fn) }

func (c *SessionController) requestResyncOnUI(reason string) {
	if c.closedOnUI || c.resyncInFlight {
		return
	}
	c.resyncInFlight = true
	c.gen++
	gen := c.gen
	if c.subCancel != nil {
		c.subCancel()
		c.subCancel = nil
	}
	if c.curSub != nil {
		_ = c.curSub.Close()
		c.curSub = nil
	}
	c.d.BeginBarrier()
	go c.resyncWorker(gen)
	_ = reason
}

func (c *SessionController) resyncWorker(gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		snap, page, err := c.obs.SnapshotPage(ctx, 200)
		if err == nil && !viewMatchesSnapshot(page.View, snap.View) {
			err = errors.New("snapshot page view mismatch")
		}
		if err == nil {
			sub, sErr := c.obs.Subscribe(ctx, snap.Stamp.At)
			if sErr == nil {
				ok := c.d.Post(func() {
					if c.closedOnUI || gen != c.gen {
						_ = sub.Close()
						return
					}
					c.curSub = sub
					c.resyncInFlight = false
					subCtx, subCancel := context.WithCancel(context.Background())
					c.subCancel = subCancel
					c.installBaselineOnUI(snap, page)
					c.applyPageOnUI(page)
					c.d.BeginBarrier()
					go c.runSubscriptionWorker(subCtx, sub, snap.Stamp.At, gen)
				})
				if !ok {
					_ = sub.Close()
					return
				}
				return
			}
			lastErr = sErr
		} else {
			lastErr = err
		}
		select {
		case <-time.After(time.Duration(50*(attempt+1)) * time.Millisecond):
		case <-ctx.Done():
			lastErr = ctx.Err()
			attempt = 3
		}
	}
	c.postUI(func() {
		c.resyncInFlight = false
		c.ActionErrSig.Set("状态同步失败，请手动重试：" + safeErrText(lastErr))
	})
}

func viewMatchesSnapshot(v, sv session.ViewID) bool {
	return v.Instance == sv.Instance && v.Generation == sv.Generation &&
		v.PathEpoch == sv.PathEpoch && v.Leaf == sv.Leaf && v.Revision == sv.Revision
}

func (c *SessionController) installBaselineOnUI(snap session.Snapshot, page session.Page) {
	c.snap = snap
	c.cursor = snap.Stamp.At
	c.draftRev = snap.Draft.Revision
	if !c.draftEditing {
		c.DraftSig.Set(snap.Draft.Text)
	}
	c.blocks = map[string]session.StreamPreview{}
	c.blockVer = map[string]uint64{}
	for _, sp := range snap.Streams {
		k := streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block)
		c.blocks[k] = sp
		c.blockVer[k] = sp.Version
	}
	c.FailedSig.Set(slicesCopyStream(snap.FailedStreams))
	c.SnapSig.Set(snap)
	c.StreamsSig.Set(orderedStreams(c.blocks))
	c.syncSideChannelsOnUI(snap)
	c.applyPageOnUI(page)
}

func (c *SessionController) applyPageOnUI(page session.Page) {
	c.applyHistoryItemsOnUI(page.Entries, page.View)
	if c.ShowTreeSig.Peek() {
		c.TreeItemsSig.Set(append([]session.HistoryItem(nil), page.Entries...))
		c.TreeViewSig.Set(page.View)
	}
}

func (c *SessionController) applyHistoryItemsOnUI(entries []session.HistoryItem, pv session.ViewID) {
	if pv.PathEpoch != 0 && (pv.PathEpoch != c.snap.View.PathEpoch || pv.Generation != c.snap.View.Generation) {
		return // never mix history pages from a different path epoch into current view
	}
	c.HistSig.Set(selectBranchItems(entries, c.snap.View.Leaf))
	// Preserve live ToolEvent toolOut entries that haven't landed in HistoryPage yet.
	liveOut := cloneResultMap(c.toolOut)
	liveNames := cloneStrMap(c.toolNames)
	liveCards := c.cards
	liveOrder := append([]string(nil), c.cardOrder...)
	c.rebuildCardsFromHistoryOnUI()
	for k, v := range liveOut {
		if _, exists := c.toolOut[k]; !exists || liveCards[k].Status == "ok" || liveCards[k].Status == "error" || liveCards[k].Status == "unknown" {
			if _, inRebuild := c.toolOut[k]; !inRebuild {
				c.toolOut[k] = v
			}
		}
	}
	// Re-apply non-terminal live card statuses where history still pending.
	for k, lc := range liveCards {
		if cur, ok := c.cards[k]; ok {
			if cur.Status == "running" && lc.Status != "running" {
				cur.Status = lc.Status
				c.cards[k] = cur
			}
		}
	}
	for k, v := range liveNames {
		if c.toolNames[k] == "" {
			c.toolNames[k] = v
		}
	}
	for _, k := range liveOrder {
		if _, ok := c.cards[k]; ok {
			// upsertCard keeps order below
		}
	}
	c.CardsSig.Set(c.orderedCardsOnUI())
	c.ToolOutSig.Set(cloneResultMap(c.toolOut))
	c.ToolNamesSig.Set(cloneStrMap(c.toolNames))
}

func (c *SessionController) refreshHistoryOnUI() {
	go c.historyWorker(c.gen)
}

func (c *SessionController) historyWorker(gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	pg, err := c.obs.HistoryPage(ctx, "", 300)
	if err != nil {
		return
	}
	c.postUI(func() {
		if gen != c.gen || c.closedOnUI {
			return
		}
		c.applyHistoryItemsOnUI(pg.Entries, pg.View)
	})
}

func (c *SessionController) syncSideChannelsOnUI(snap session.Snapshot) {
	c.questions = map[string]session.Interaction{}
	for _, q := range snap.Questions {
		c.questions[q.ID] = q
	}
	c.publishQuestionsOnUI()
	c.jobs = map[message.JobID]session.JobSummary{}
	c.jobOrder = nil
	for _, j := range snap.Jobs {
		if _, ok := c.jobs[j.ID]; !ok {
			c.jobOrder = append(c.jobOrder, j.ID)
		}
		c.jobs[j.ID] = j
	}
	c.publishJobsOnUI()
	for _, card := range snap.Active {
		// Preserve terminal status already learned from ToolEvent unless snapshot reports terminal.
		if cur, ok := c.cards[card.Key]; ok && (cur.Status == "ok" || cur.Status == "error" || cur.Status == "denied" || cur.Status == "unknown" || cur.Status == "canceled" || cur.Status == "skipped") {
			if card.Status == "" || card.Status == "pending" || card.Status == "running" {
				continue
			}
		}
		c.upsertCardOnUI(card)
	}
	c.CardsSig.Set(c.orderedCardsOnUI())
}

func (c *SessionController) rebuildCardsFromHistoryOnUI() {
	c.cards = map[string]session.Card{}
	c.cardOrder = nil
	for _, h := range c.HistSig.Peek() {
		if h.Message == nil {
			continue
		}
		for _, part := range h.Message.Parts {
			switch p := part.(type) {
			case message.Call:
				key := string(p.ID)
				if _, ok := c.cards[key]; !ok {
					c.cardOrder = append(c.cardOrder, key)
				}
				c.cards[key] = session.Card{Key: key, Kind: "tool", Status: "running", Preview: p.Name}
				c.toolNames[key] = p.Name
			case message.Result:
				key := string(p.For)
				c.toolOut[key] = p
				if card, ok := c.cards[key]; ok {
					card.Status = string(p.Status)
					c.cards[key] = card
				}
			}
		}
	}
	c.CardsSig.Set(c.orderedCardsOnUI())
	c.ToolOutSig.Set(cloneResultMap(c.toolOut))
	c.ToolNamesSig.Set(cloneStrMap(c.toolNames))
}

func (c *SessionController) orderedCardsOnUI() []session.Card {
	out := make([]session.Card, 0, len(c.cardOrder))
	for _, k := range c.cardOrder {
		if card, ok := c.cards[k]; ok {
			out = append(out, card)
		}
	}
	return out
}

func (c *SessionController) upsertCardOnUI(card session.Card) {
	key := card.Key
	if key == "" {
		key = fmt.Sprintf("ord-%d-%d", card.Batch, card.Ordinal)
	}
	if _, ok := c.cards[key]; !ok {
		c.cardOrder = append(c.cardOrder, key)
	}
	c.cards[key] = card
}

func (c *SessionController) publishQuestionsOnUI() {
	out := make([]session.Interaction, 0, len(c.questions))
	seen := map[string]bool{}
	for _, q := range c.snap.Questions {
		if cur, ok := c.questions[q.ID]; ok && !seen[q.ID] {
			out = append(out, cur)
			seen[q.ID] = true
		}
	}
	for _, q := range c.questions {
		if !seen[q.ID] {
			out = append(out, q)
		}
	}
	c.QuestionsSig.Set(out)
}

func (c *SessionController) publishJobsOnUI() {
	out := make([]session.JobSummary, 0, len(c.jobs))
	for _, id := range c.jobOrder {
		if j, ok := c.jobs[id]; ok {
			out = append(out, j)
		}
	}
	c.JobsSig.Set(out)
}

func streamKey(r message.RunID, turn, attempt uint64, block int) string {
	return fmt.Sprintf("%s/%d/%d/%d", r, turn, attempt, block)
}

func orderedStreams(m map[string]session.StreamPreview) []session.StreamPreview {
	out := make([]session.StreamPreview, 0, len(m))
	for _, sp := range m {
		out = append(out, sp)
	}
	return out
}

func slicesCopyStream(in []session.StreamPreview) []session.StreamPreview {
	out := make([]session.StreamPreview, len(in))
	copy(out, in)
	return out
}

func cloneResultMap(in map[string]message.Result) map[string]message.Result {
	out := make(map[string]message.Result, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneStrMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// applyEventOnUI runs on UI thread with an event delivered in exact cursor order.
func (c *SessionController) applyEventOnUI(ev session.Event, gen uint64) {
	if c.closedOnUI || gen != c.gen {
		return
	}
	if c.refBarrierOpen {
		// K44: reference catch-up in progress — hold at the barrier in arrival order.
		c.heldEvents = append(c.heldEvents, ev)
		return
	}
	if ev.Stamp.At.Instance != c.cursor.Instance || ev.Stamp.At.Seq != c.cursor.Seq+1 {
		c.requestResyncOnUI("ui-cursor-gap")
		return
	}
	if ev.Stamp.View.Instance != c.snap.View.Instance || ev.Stamp.View.Generation != c.snap.View.Generation ||
		ev.Stamp.View.PathEpoch != c.snap.View.PathEpoch {
		c.requestResyncOnUI("view-changed")
		return
	}
	c.applyOneEventOnUI(ev)
}

func (c *SessionController) applyOneEventOnUI(ev session.Event) {
	c.cursor = ev.Stamp.At
	switch ev.Kind {
	case session.EventMessage:
		me, ok := ev.Payload.(session.MessageEvent)
		if !ok {
			return
		}
		k := streamKey(ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Block)
		if prev, exists := c.blockVer[k]; exists && me.Version < prev {
			return // K38: stale late block version ignored
		}
		c.blockVer[k] = me.Version
		if me.Final != nil {
			delete(c.blocks, k)
			c.mergeFinalMessageOnUI(me.Entry, me.Final)
			c.StreamsSig.Set(orderedStreams(c.blocks))
		} else {
			sp := c.blocks[k]
			sp.Version = me.Version
			sp.Run, sp.Turn, sp.Attempt, sp.Block = ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Block
			if me.Kind != "" {
				sp.Kind = me.Kind
			}
			sp.Text += me.Fragment
			c.blocks[k] = sp
			c.StreamsSig.Set(orderedStreams(c.blocks))
		}
	case session.EventTool:
		te, ok := ev.Payload.(session.ToolEvent)
		if !ok {
			return
		}
		card := te.Card
		if card.Status == "" || card.Status == "pending" {
			if cur, exists := c.cards[card.Key]; exists && cur.Status != "pending" {
				card.Status = cur.Status
			} else {
				card.Status = "running"
			}
		}
		c.upsertCardOnUI(card)
		if card.Preview != "" {
			c.toolNames[card.Key] = card.Preview
		}
		if te.Result != nil {
			key := card.Key
			if key == "" {
				key = cardStableKey(card)
			}
			c.toolOut[key] = *te.Result
			cur := c.cards[key]
			cur.Status = string(te.Result.Status)
			c.cards[key] = cur
			c.ToolOutSig.Set(cloneResultMap(c.toolOut))
			c.ToolNamesSig.Set(cloneStrMap(c.toolNames))
		}
		c.CardsSig.Set(c.orderedCardsOnUI())
	case session.EventRun:
		re, ok := ev.Payload.(session.RunEvent)
		if !ok {
			return
		}
		if c.onRunChanged != nil {
			c.onRunChanged()
		}
		prevRun := c.snap.Stamp.Run
		c.snap.State = re.State
		if re.State != session.StateIdle {
			// EventRun proves no admission is pending anymore; drop the stale
			// snapshot field until the async snapshot refresh confirms it.
			c.snap.Admitting = nil
		}
		if re.State == session.StateRunning && c.NoticeSig.Peek() == "正在提交…" {
			// The admission was accepted; clear the submission notice before
			// the layout settles so it cannot shift controls under a click.
			c.NoticeSig.Set("")
		}
		if re.Result != nil {
			r := *re.Result
			c.snap.LastRun = &r
		}
		if re.State == session.StateRunning && ev.Stamp.Run != "" && ev.Stamp.Run != prevRun {
			// New Run started: old failed previews are not shown on new Run.
			c.FailedSig.Set([]session.StreamPreview{})
		}
		c.snap.Stamp = ev.Stamp
		c.SnapSig.Set(c.snap)
		c.refreshSnapshotOnUI()
	case session.EventInteraction:
		ie, ok := ev.Payload.(session.InteractionEvent)
		if !ok {
			return
		}
		if ie.Resolved {
			delete(c.questions, ie.Interaction.ID)
		} else {
			c.questions[ie.Interaction.ID] = ie.Interaction
		}
		c.publishQuestionsOnUI()
		c.refreshSnapshotOnUI()
	case session.EventReference:
		ref, ok := ev.Payload.(session.ReferenceEvent)
		if !ok {
			return
		}
		c.refBarrierOpen = true
		c.d.BeginBarrier()
		go c.referenceWorker(ref, ev.Stamp.At, c.gen)
	case session.EventJobs:
		je, ok := ev.Payload.(session.JobEvent)
		if !ok {
			return
		}
		id := je.Job.ID
		if _, exists := c.jobs[id]; !exists {
			c.jobOrder = append(c.jobOrder, id)
		}
		c.jobs[id] = je.Job
		c.publishJobsOnUI()
	case session.EventHistory:
		c.refreshSnapshotOnUI()
		c.refreshHistoryOnUI()
	case session.EventInbox, session.EventConfig, session.EventInput, session.EventSettled:
		c.refreshSnapshotOnUI()
	case session.EventView:
		ve, _ := ev.Payload.(session.ViewEvent)
		if ve.Reason == "verification" {
			c.refreshHistoryOnUI()
			c.refreshSnapshotOnUI()
			return
		}
		if ve.Reason == "navigate" || ve.Reason == "compact" || ve.Reason == "workspace_changed" || ve.Reason == "target_changed" {
			c.FailedSig.Set([]session.StreamPreview{})
			c.blocks = map[string]session.StreamPreview{}
			c.StreamsSig.Set([]session.StreamPreview{})
			c.HistSig.Set([]session.HistoryItem{})
			c.requestResyncOnUI("view-event-" + ve.Reason)
			return
		}
		c.refreshSnapshotOnUI()
	}
}

func (c *SessionController) mergeFinalMessageOnUI(id message.EntryID, m *message.Message) {
	if m == nil || id == "" {
		return
	}
	cur := append([]session.HistoryItem(nil), c.HistSig.Peek()...)
	for i := range cur {
		if cur[i].ID == id {
			mm := m.Clone()
			cur[i].Message = &mm
			c.HistSig.Set(cur)
			return
		}
	}
	mm := m.Clone()
	cur = append(cur, session.HistoryItem{ID: id, Type: "message", Message: &mm, OnPath: true, Advance: true})
	c.HistSig.Set(cur)
}

func (c *SessionController) refreshSnapshotOnUI() {
	if c.closedOnUI {
		return
	}
	if c.refreshInFlight {
		// Coalesce concurrent requests into a dirty flag so one fresh Snapshot is
		// guaranteed to be fetched AFTER them (never leave stale snapshot last).
		c.refreshDirty = true
		return
	}
	c.refreshInFlight = true
	go c.refreshSnapshotWorker(c.gen)
}

func (c *SessionController) refreshSnapshotWorker(gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	snap, err := c.obs.Snapshot(ctx)
	ok := c.d.Post(func() {
		c.refreshInFlight = false
		if gen == c.gen && !c.closedOnUI && err == nil {
			c.applySnapshotOverlayOnUI(snap)
		}
		if !c.closedOnUI && c.refreshDirty {
			c.refreshDirty = false
			c.refreshSnapshotOnUI()
		}
	})
	if !ok {
		return // engine closed; view torn down
	}
}

func (c *SessionController) applySnapshotOverlayOnUI(snap session.Snapshot) {
	if c.closedOnUI {
		return
	}
	if snap.Stamp.At.Instance == c.cursor.Instance && snap.Stamp.At.Seq < c.cursor.Seq {
		return // stale snapshot older than applied cursor
	}
	c.snap = snap
	if snap.Stamp.At.Seq > c.cursor.Seq {
		c.cursor = snap.Stamp.At
	}
	if !c.draftEditing {
		c.DraftSig.Set(snap.Draft.Text)
	}
	c.draftRev = snap.Draft.Revision
	for _, sp := range snap.Streams {
		k := streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block)
		cur, exists := c.blocks[k]
		if !exists || sp.Version >= cur.Version {
			c.blocks[k] = sp
		}
	}
	if snap.State != session.StateRunning && len(snap.Streams) == 0 {
		c.blocks = map[string]session.StreamPreview{}
	}
	c.SnapSig.Set(snap)
	c.StreamsSig.Set(orderedStreams(c.blocks))
	if len(snap.FailedStreams) > 0 {
		c.FailedSig.Set(slicesCopyStream(snap.FailedStreams))
	} else if snap.State == session.StateIdle || snap.State == session.StateRunning {
		c.FailedSig.Set([]session.StreamPreview{})
	}
	c.syncSideChannelsOnUI(snap)
}

func (c *SessionController) referenceWorker(ref session.ReferenceEvent, at session.Cursor, gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var item *session.HistoryItem
	snap, err := c.obs.Snapshot(ctx)
	if err == nil && ref.Entry != "" {
		if it, eErr := c.obs.HistoryEntry(ctx, snap.View, ref.Entry); eErr == nil {
			item = &it
		}
	}
	c.postUI(func() {
		if gen != c.gen || c.closedOnUI {
			return
		}
		c.finishReferenceOnUI(item, snap, err)
	})
}

func (c *SessionController) finishReferenceOnUI(item *session.HistoryItem, snap session.Snapshot, err error) {
	held := c.heldEvents
	c.heldEvents = nil
	c.refBarrierOpen = false
	c.d.BeginBarrier()
	if err != nil {
		c.requestResyncOnUI("reference-failed")
		return
	}
	c.applySnapshotOverlayOnUI(snap)
	if item != nil {
		c.upsertHistoryItemOnUI(*item)
	}
	for _, ev := range held {
		if ev.Stamp.At.Seq <= c.cursor.Seq {
			continue
		}
		if ev.Stamp.At.Seq != c.cursor.Seq+1 {
			c.requestResyncOnUI("post-reference-gap")
			return
		}
		c.applyOneEventOnUI(ev)
	}
}

func (c *SessionController) upsertHistoryItemOnUI(it session.HistoryItem) {
	cur := append([]session.HistoryItem(nil), c.HistSig.Peek()...)
	for i := range cur {
		if cur[i].ID == it.ID {
			cur[i] = it
			c.HistSig.Set(cur)
			return
		}
	}
	if it.OnPath {
		c.HistSig.Set(append(cur, it))
	}
}

// CloseOnUI stops observation, releases slots and cancels timers on UI thread.
func (c *SessionController) CloseOnUI() {
	if c.closedOnUI {
		return
	}
	c.closedOnUI = true
	if c.draftTimer != nil {
		c.draftTimer.Stop()
	}
	if c.subCancel != nil {
		c.subCancel()
		c.subCancel = nil
	}
	if c.curSub != nil {
		_ = c.curSub.Close()
	}
	c.d.Release()
}

// RetryLoadOnUI is the user-triggered retry entry ("重试载入" / 状态同步失败重试).
func (c *SessionController) RetryLoadOnUI() { c.requestResyncOnUI("manual-retry") }

// --- Composer actions (UI callbacks -> named worker methods with bounded timeouts) ---

func newPromptID() message.PromptID {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return message.PromptID("p-" + hex.EncodeToString(b))
}

// OnDraftEdited records local edit on UI thread and schedules debounced SaveDraft.
func (c *SessionController) OnDraftEdited(text string) {
	c.draftEditing = true
	if c.DraftSig.Peek() != text {
		c.DraftSig.Set(text)
	}
	if c.draftTimer != nil {
		c.draftTimer.Stop()
	}
	c.draftTimer = time.AfterFunc(400*time.Millisecond, func() {
		// Timer goroutine only posts to target engine UI thread (no Signal writes here).
		_ = c.d.Post(func() { c.flushDraftOnUI(text) })
	})
}

func (c *SessionController) flushDraftOnUI(text string) {
	if c.closedOnUI {
		return
	}
	go c.saveDraftWorker(message.DraftState{Text: text, Revision: c.draftRev}, text)
}

func (c *SessionController) saveDraftWorker(d message.DraftState, orig string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rev, err := c.sess.Inbox().SaveDraft(ctx, d)
	if err != nil && (errors.Is(err, session.ErrBusy) || errors.Is(err, session.ErrConflict)) {
		// Concurrent submit cleared draft or another writer advanced revision.
		// Refresh authoritative draft revision and re-save only if local edit is still unsaved & non-empty.
		snap, sErr := c.obs.Snapshot(ctx)
		if sErr == nil {
			c.postUI(func() {
				if c.closedOnUI {
					return
				}
				c.draftRev = snap.Draft.Revision
				cur := c.DraftSig.Peek()
				if c.draftEditing && strings.TrimSpace(cur) != "" && cur != snap.Draft.Text {
					go c.saveDraftWorker(message.DraftState{Text: cur, Revision: c.draftRev}, cur)
				}
			})
			return
		}
		c.postUI(func() { c.refreshSnapshotOnUI() })
		return
	}
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set("保存草稿失败：" + safeErrText(err))
			return
		}
		if c.draftEditing && c.DraftSig.Peek() == orig {
			c.draftEditing = false
			c.draftRev = rev
		}
	})
}

// SubmitDraft submits Prompt (idle) or Steer (running) with DraftRevision.
func (c *SessionController) SubmitDraft(continueRun bool) {
	text := strings.TrimSpace(c.DraftSig.Peek())
	if text == "" && !continueRun {
		return
	}
	if c.snap.Compacting {
		c.ActionErrSig.Set("正在压缩，请等待完成后再发送")
		return
	}
	if continueRun {
		// Kernel requires Continue inputs to carry no Text/Files/DraftRevision/Origin/Target.
		in := session.Input{ID: newPromptID(), Route: session.Prompt, Continue: true}
		c.NoticeSig.Set("正在提交…")
		go c.submitWorker(in, false)
		return
	}
	in := session.Input{ID: newPromptID(), Route: session.Prompt, Text: text, Files: append([]message.Blob(nil), c.PendingFilesSig.Peek()...)}
	dr := c.draftRev
	in.DraftRevision = &dr
	if c.snap.State == session.StateRunning || c.snap.State == session.StateStopping {
		in.Route = session.Steer
		in.Target = c.snap.Stamp.Run
	} else {
		in.Route = session.Prompt
	}
	c.NoticeSig.Set("正在提交…")
	go c.submitWorker(in, true)
}

func (c *SessionController) submitWorker(in session.Input, clearDraftOnAccept bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	rc, err := c.sess.Control().Submit(ctx, in)
	if err != nil {
		// Timeout / uncertain admission: LookupInput before reporting failure or retrying.
		lctx, lcancel := context.WithTimeout(context.Background(), 3*time.Second)
		lrc, lerr := c.sess.Control().LookupInput(lctx, in.ID)
		lcancel()
		if lerr == nil && lrc.ID != "" {
			rc, err = lrc, nil
		} else {
			c.postUI(func() {
				c.NoticeSig.Set("")
				c.ActionErrSig.Set("提交结果未确认，草稿已保留")
				c.refreshSnapshotOnUI()
			})
			return
		}
	}
	if rc.Disposition == session.Rejected {
		c.postUI(func() {
			c.NoticeSig.Set("")
			c.ActionErrSig.Set("提交被拒绝：" + reasonOrErr(rc, nil))
			c.refreshSnapshotOnUI()
		})
		return
	}
	c.postUI(func() {
		c.NoticeSig.Set("")
		c.ActionErrSig.Set("")
		if clearDraftOnAccept && strings.TrimSpace(c.DraftSig.Peek()) == strings.TrimSpace(in.Text) {
			c.draftEditing = false
			c.DraftSig.Set("")
			c.PendingFilesSig.Set([]message.Blob{})
		}
		if in.OriginInputID != "" {
			go c.removeStagedWorker(in.OriginInputID)
		}
		c.refreshSnapshotOnUI()
	})
}

func (c *SessionController) removeStagedWorker(id message.InputID) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.sess.Inbox().RemoveStaged(ctx, id); err != nil {
		c.postUI(func() { c.ActionErrSig.Set("移除暂存失败：" + safeErrText(err)) })
	}
	c.postUI(func() { c.refreshSnapshotOnUI() })
}

func reasonOrErr(rc session.Receipt, err error) string {
	if err != nil {
		return safeErrText(err)
	}
	if rc.Reason != "" {
		return rc.Reason
	}
	return string(rc.Outcome)
}

// PrimaryButtonAction runs the single circular button contract.
func (c *SessionController) PrimaryButtonAction() {
	if c.CancellingAdmissionSig.Peek() {
		return
	}
	switch c.snap.State {
	case session.StateRunning, session.StateWaiting:
		// 活动任务与等待后台命令都保留停止入口（§5.3）。先于 Admitting
		// 判断：EventRun 可能先把状态推进到运行中，而快照中的旧 Admitting
		// 尚未被异步刷新清空，此时圆钮必须是停止而不是取消提交。
		rid := c.snap.Stamp.Run
		c.NoticeSig.Set("正在停止…")
		go c.simpleOpWorker("停止失败：", func(ctx context.Context) error {
			_, err := c.sess.Control().Abort(ctx, rid, session.Interrupt)
			return err
		}, func() { c.refreshSnapshotOnUI() })
		return
	case session.StateStopping:
		return // disabled while stopping
	}
	if len(c.snap.Admitting) > 0 {
		pid := c.snap.Admitting[0]
		c.CancellingAdmissionSig.Set(true)
		c.NoticeSig.Set("正在取消提交…")
		go c.cancelAdmissionWorker(pid)
		return
	}
	c.SubmitDraft(false)
}

func (c *SessionController) cancelAdmissionWorker(pid message.PromptID) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.sess.Control().CancelAdmission(ctx, pid)
	c.postUI(func() {
		c.CancellingAdmissionSig.Set(false)
		if err != nil {
			c.ActionErrSig.Set("取消提交失败：" + safeErrText(err))
		}
		c.refreshSnapshotOnUI()
	})
}

func (c *SessionController) simpleOpWorker(errPrefix string, fn func(context.Context) error, after func()) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := fn(ctx)
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set(errPrefix + safeErrText(err))
			return
		}
		c.ActionErrSig.Set("")
		if after != nil {
			after()
		}
	})
}

// WithdrawStops aborts active run with Withdraw policy ("停止并取回").
func (c *SessionController) WithdrawStops() {
	go c.withdrawWorker(c.snap.Stamp.Run)
}

func (c *SessionController) withdrawWorker(rid message.RunID) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := c.sess.Control().Abort(ctx, rid, session.Withdraw)
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set("停止并取回失败：" + safeErrText(err))
			return
		}
		if res.RestoreID != "" {
			c.NoticeSig.Set("待领取 " + res.RestoreID)
		}
		c.refreshSnapshotOnUI()
	})
}

func (c *SessionController) ResolveRestore(restoreID string, toStaged bool, mergedText string) {
	dr := session.RestoreResolution{ToStaged: toStaged}
	if !toStaged {
		dr.Draft = message.DraftState{Text: mergedText, Revision: c.draftRev}
	}
	go c.resolveRestoreWorker(restoreID, toStaged, mergedText, dr)
}

func (c *SessionController) resolveRestoreWorker(restoreID string, toStaged bool, mergedText string, dr session.RestoreResolution) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.sess.Inbox().ResolveRestore(ctx, restoreID, dr)
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set("处理取回失败：" + safeErrText(err))
			return
		}
		if !toStaged {
			c.draftEditing = false
			c.DraftSig.Set(mergedText)
		}
		c.refreshSnapshotOnUI()
	})
}

func (c *SessionController) CancelPendingInput(prompt message.PromptID, toStaged bool) {
	go c.simpleOpWorker("撤回失败：", func(ctx context.Context) error {
		return c.sess.Inbox().CancelInput(ctx, prompt, toStaged)
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) RemoveStaged(input message.InputID) {
	go c.removeStagedWorker(input)
}

// ResubmitStaged resubmits a staged item with a new PromptID and OriginInputID;
// staged item is removed only after acceptance.
func (c *SessionController) ResubmitStaged(st message.StagedInput, text string) {
	route := session.Prompt
	target := message.RunID("")
	if c.snap.State == session.StateRunning {
		route = session.Steer
		target = c.snap.Stamp.Run
	}
	in := session.Input{
		ID:            newPromptID(),
		Route:         route,
		Target:        target,
		Text:          text,
		OriginInputID: st.InputID,
	}
	go c.submitWorker(in, false)
}

func (c *SessionController) Respond(requestID, decision string) {
	go c.simpleOpWorker("审批应答失败：", func(ctx context.Context) error {
		return c.sess.Control().Respond(ctx, session.Response{RequestID: requestID, Decision: decision})
	}, func() {
		delete(c.questions, requestID)
		c.publishQuestionsOnUI()
		c.refreshSnapshotOnUI()
	})
}

func (c *SessionController) ConfirmTarget(summary bool) {
	id := c.snap.TargetID
	if summary {
		id = c.snap.SummaryTargetID
	}
	go c.simpleOpWorker("确认目标失败：", func(ctx context.Context) error {
		if summary {
			_, err := c.sess.Config().ConfirmSummaryTarget(ctx, id)
			return err
		}
		_, err := c.sess.Config().ConfirmTarget(ctx, id)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) EnableWorkspace(enabled bool) {
	wid := c.snap.WorkspaceID
	go c.simpleOpWorker("工作区启用失败：", func(ctx context.Context) error {
		_, err := c.sess.Config().SetWorkspaceEnabled(ctx, wid, enabled)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) SetApprovalMode(mode session.ApprovalMode) {
	go c.simpleOpWorker("保存审批模式失败：", func(ctx context.Context) error {
		_, err := c.sess.Config().SetApprovalMode(ctx, mode)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) SetThinking(tc model.ThinkingConfig) {
	go c.simpleOpWorker("保存 Thinking 失败：", func(ctx context.Context) error {
		_, err := c.sess.Config().SetThinking(ctx, tc)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

// SetModel applies model selection asynchronously on a worker. onDone runs on the
// UI thread with nil only after the config write succeeded and a snapshot refresh
// was requested; callers keep their modal open on failure.
func (c *SessionController) SetModel(sel session.ModelSelection, onDone ...func(error)) {
	var cb func(error)
	if len(onDone) > 0 {
		cb = onDone[0]
	}
	go c.setModelWorker(sel, cb)
}

func (c *SessionController) setModelWorker(sel session.ModelSelection, cb func(error)) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := c.sess.Config().SetModel(ctx, sel)
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set("切换模型失败：" + safeErrText(err))
		} else {
			c.ActionErrSig.Set("")
		}
		c.refreshSnapshotOnUI()
		if cb != nil {
			cb(err)
		}
	})
}

func (c *SessionController) FlushNow() {
	go c.simpleOpWorker("保存失败：", func(ctx context.Context) error {
		_, err := c.sess.Flush(ctx)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) StartCompact() {
	if c.snap.Compacting {
		return
	}
	if c.snap.State == session.StateWaiting {
		c.CompactErrSig.Set("等待后台命令期间不能启动压缩")
		return
	}
	opID := "mc-" + string(newPromptID())
	go c.compactWorker(opID, c.snap.Stamp.Run)
}

func (c *SessionController) compactWorker(opID string, run message.RunID) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	rec, err := c.sess.History().Compact(ctx, session.CompactRequest{OperationID: opID, Run: run})
	c.postUI(func() {
		if err != nil {
			c.CompactErrSig.Set("压缩未完成：" + safeErrText(err))
		} else if !rec.Written {
			c.CompactErrSig.Set("压缩无收益：" + rec.Reason)
		} else {
			c.CompactErrSig.Set("")
		}
		c.refreshSnapshotOnUI()
	})
}

// CancelCompact cancels the exact current CompactID (stale IDs never cancel new ones).
func (c *SessionController) CancelCompact() {
	id := c.snap.CompactID
	if id == "" {
		return
	}
	go c.simpleOpWorker("取消压缩失败：", func(ctx context.Context) error {
		return c.sess.History().CancelCompact(ctx, id)
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) RecordVerification(target message.EntryID, conclusion, text string) {
	if c.VerifBusySig.Peek() {
		return
	}
	if target == "" {
		c.ActionErrSig.Set("未找到待核实的工具结果")
		return
	}
	if conclusion != "applied" && conclusion != "not_applied" && conclusion != "partial" {
		c.ActionErrSig.Set("请选择已生效、未生效或部分生效")
		return
	}
	if strings.TrimSpace(text) == "" {
		text = map[string]string{"applied": "已生效（界面核实）", "not_applied": "未生效（界面核实）", "partial": "部分生效（界面核实）"}[conclusion]
	}
	c.VerifBusySig.Set(true)
	v := session.Verification{ID: "vf-" + string(newPromptID()), Target: target, Conclusion: conclusion, Text: text}
	go c.recordVerificationWorker(v)
}

func (c *SessionController) recordVerificationWorker(v session.Verification) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	for attempt := 0; attempt < 6; attempt++ {
		_, err = c.sess.History().RecordVerification(ctx, v)
		if !errors.Is(err, session.ErrBusy) {
			break
		}
		select {
		case <-time.After(150 * time.Millisecond):
		case <-ctx.Done():
			err = ctx.Err()
			attempt = 6
		}
	}
	c.postUI(func() {
		c.VerifBusySig.Set(false)
		if err != nil {
			c.ActionErrSig.Set("记录核实失败：" + safeErrText(err))
			return
		}
		c.VerifChoiceSig.Set("")
		c.VerifChoiceKeySig.Set("")
		c.NoticeSig.Set("已记录核实说明")
		c.refreshHistoryOnUI()
		c.refreshSnapshotOnUI()
	})
}

func (c *SessionController) ExportNow(mode string, includeBlobs bool, targetDir string) {
	go c.exportWorker(session.ExportRequest{Mode: mode, IncludeBlobs: includeBlobs, TargetDir: targetDir})
}

func (c *SessionController) exportWorker(req session.ExportRequest) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := c.sess.History().Export(ctx, req)
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set("导出失败：" + safeErrText(err))
			return
		}
		msg := fmt.Sprintf("已导出 %d 条到 %s", res.Entries, req.TargetDir)
		if len(res.Lossy) > 0 {
			msg += "（副本已导出，原会话仍有未保存内容；缺项：" + strings.Join(res.Lossy, ", ") + "）"
		} else if req.Mode == "rescue" {
			msg += "（救援副本，不修改源会话保存状态）"
		}
		c.NoticeSig.Set(msg)
	})
}

func (c *SessionController) CancelJob(id message.JobID) {
	go c.simpleOpWorker("终止作业失败：", func(ctx context.Context) error {
		_, err := c.sess.Jobs().Cancel(ctx, id)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

func (c *SessionController) ResolveJob(id message.JobID, note string) {
	if strings.TrimSpace(note) == "" {
		note = "用户在界面核实进程已退出"
	}
	go c.simpleOpWorker("核实作业失败：", func(ctx context.Context) error {
		return c.sess.Jobs().ResolveUnknown(ctx, id, note)
	}, func() { c.refreshSnapshotOnUI() })
}

// ReadJobOutput reads output continuing from last cursor and flags Truncated gaps (K61).
func (c *SessionController) ReadJobOutput(id message.JobID) {
	expected := c.jobCur[id]
	go c.readJobOutputWorker(id, expected)
}

func (c *SessionController) readJobOutputWorker(id message.JobID, from uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := c.sess.Jobs().ReadOutput(ctx, id, from, 64*1024)
	c.postUI(func() {
		if err != nil {
			c.ActionErrSig.Set("读取作业输出失败：" + safeErrText(err))
			return
		}
		text := c.jobOut[id]
		if out.Truncated || out.From != from {
			c.jobGaps[id] = true
		}
		text += out.Text
		c.jobOut[id] = text
		c.jobCur[id] = out.Cursor
		c.JobOutSig.Set(cloneJobStrMap(c.jobOut))
		c.JobGapSig.Set(cloneJobBoolMap(c.jobGaps))
	})
}

func cloneJobStrMap(in map[message.JobID]string) map[message.JobID]string {
	out := make(map[message.JobID]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneJobBoolMap(in map[message.JobID]bool) map[message.JobID]bool {
	out := make(map[message.JobID]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// --- Session tree picker (K53 / CanNavigate/CanBranch/CanFork) ---

func (c *SessionController) OpenTreePicker() {
	c.OpenTreePickerMode("navigate")
}

// OpenTreePickerMode opens tree dialog with an initial mode ("navigate", "branch", "fork").
func (c *SessionController) OpenTreePickerMode(mode string) {
	if c.snap.Compacting {
		c.ActionErrSig.Set("正在压缩，暂不能进行会话树操作")
		return
	}
	if mode == "tree-fork-all" {
		c.TreeModeSig.Set("fork-tree")
	} else if mode == "tree-navigate" || mode == "navigate" {
		c.TreeModeSig.Set("navigate")
	} else if mode == "tree-branch" || mode == "branch" {
		c.TreeModeSig.Set("branch")
	} else {
		c.TreeModeSig.Set("fork")
	}
	c.TreeDraftActionSig.Set("preserve")
	c.TreePickSig.Set("")
	c.ShowSessionMenuSig.Set(false)
	c.ShowTreeSig.Set(true)
	c.TreeItemsSig.Set([]session.HistoryItem{})
	go c.loadTreePagesWorker("")
}

func (c *SessionController) loadTreePagesWorker(startToken string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	token := startToken
	var items []session.HistoryItem
	var firstView session.ViewID
	for pageIdx := 0; pageIdx < 50; pageIdx++ {
		pg, err := c.obs.HistoryPage(ctx, token, 200)
		if err != nil {
			c.postUI(func() {
				c.ShowTreeSig.Set(false)
				c.ActionErrSig.Set("历史页已变化，请重新打开会话树：" + safeErrText(err))
			})
			return
		}
		if pageIdx == 0 {
			firstView = pg.View
		} else if !viewMatchesSnapshot(firstView, pg.View) {
			// Never stitch pages from different prefixes — reload from page 0.
			c.postUI(func() { c.ActionErrSig.Set("历史前缀已变化，正在重新取页") })
			go c.loadTreePagesWorker("")
			return
		}
		items = append(items, pg.Entries...)
		if pg.Next == "" {
			break
		}
		token = pg.Next
	}
	c.postUI(func() {
		c.TreeItemsSig.Set(items)
		c.TreeViewSig.Set(firstView)
	})
}

func (c *SessionController) CloseTreePicker() { c.ShowTreeSig.Set(false) }

// ApplyTreePick performs Navigate / Branch / Fork ("navigate", "branch", "fork", "fork-tree").
func (c *SessionController) ApplyTreePick(mode string, draftAction string) {
	if mode == "" {
		mode = c.TreeModeSig.Peek()
	}
	if draftAction == "" {
		draftAction = c.TreeDraftActionSig.Peek()
	}
	id := c.TreePickSig.Peek()
	var target session.HistoryItem
	found := false
	for _, it := range c.TreeItemsSig.Peek() {
		if string(it.ID) == id {
			target = it
			found = true
			break
		}
	}
	cut := session.Cut{View: c.TreeViewSig.Peek(), Entry: target.ID}
	if mode == "navigate" && (!found || !target.CanNavigate) {
		c.ActionErrSig.Set("所选节点不可继续")
		return
	}
	if mode == "branch" && (!found || !target.CanBranch) {
		c.ActionErrSig.Set("所选节点不可分支")
		return
	}
	if mode == "fork" && (!found || !target.CanFork) {
		c.ActionErrSig.Set("所选节点不可复制分叉")
		return
	}
	expectedDraftRev := c.draftRev
	go c.treeWorker(mode, cut, found, expectedDraftRev, draftAction)
}

func (c *SessionController) treeWorker(mode string, cut session.Cut, hasCut bool, draftRev uint64, draftAction string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	snap, err := c.obs.Snapshot(ctx)
	if err != nil {
		c.postUI(func() { c.ActionErrSig.Set("读取状态失败：" + safeErrText(err)) })
		return
	}
	if snap.State == session.StateRunning || snap.State == session.StateStopping || snap.State == session.StateWaiting {
		_, aErr := c.sess.Control().Abort(ctx, snap.Stamp.Run, session.Interrupt)
		if aErr != nil && !errors.Is(aErr, session.ErrConflict) {
			c.postUI(func() { c.ActionErrSig.Set("停止当前任务失败：" + safeErrText(aErr)) })
			return
		}
		if _, wErr := c.sess.Control().WaitForSettled(ctx); wErr != nil {
			c.postUI(func() { c.ActionErrSig.Set("等待运行静稳超时：" + safeErrText(wErr)) })
			return
		}
	}
	switch mode {
	case "navigate":
		if draftAction == "" {
			draftAction = "preserve"
		}
		d, err := c.sess.Tree().Navigate(ctx, cut, session.DraftDecision{ExpectedRevision: draftRev, Action: draftAction})
		c.postUI(func() {
			if err != nil {
				c.handleTreeErrOnUI(err, "从历史节点继续失败")
				return
			}
			c.ShowTreeSig.Set(false)
			c.draftEditing = false
			c.DraftSig.Set(d.Text)
			c.requestResyncOnUI("navigate-done")
		})
	case "branch":
		s2, _, err := c.sess.Tree().Branch(ctx, cut)
		c.postUI(func() {
			if err != nil {
				c.handleTreeErrOnUI(err, "在新会话分支失败")
				return
			}
			c.ShowTreeSig.Set(false)
			if c.onNew != nil {
				c.onNew(s2, false)
			}
		})
	case "fork", "fork-tree":
		var cutPtr *session.Cut
		if mode == "fork" && hasCut {
			cp := cut
			cutPtr = &cp
		}
		s2, err := c.sess.Tree().Fork(ctx, cutPtr)
		c.postUI(func() {
			if err != nil {
				c.handleTreeErrOnUI(err, "复制分叉失败")
				return
			}
			c.ShowTreeSig.Set(false)
			if c.onNew != nil {
				c.onNew(s2, false)
			}
		})
	}
}

func (c *SessionController) handleTreeErrOnUI(err error, prefix string) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "nav_in_progress"):
		c.ActionErrSig.Set("正在保存切点位置，请稍后再试")
	case errors.Is(err, session.ErrStale), errors.Is(err, session.ErrConflict):
		c.ActionErrSig.Set("草稿已变化，请重新选择")
		c.refreshSnapshotOnUI()
		if c.ShowTreeSig.Peek() {
			go c.loadTreePagesWorker("")
		}
	case errors.Is(err, context.DeadlineExceeded):
		c.ActionErrSig.Set("操作超时，正在用新快照核对")
		c.requestResyncOnUI("tree-timeout")
	default:
		c.ActionErrSig.Set(prefix + "：" + safeErrText(err))
	}
}

func safeErrText(err error) string {
	if err == nil {
		return "未知错误"
	}
	s := err.Error()
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
