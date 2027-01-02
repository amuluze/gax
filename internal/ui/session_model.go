package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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
	// SaveDefaultApproval persists the user-layer default for new sessions;
	// the app binds Runtime.SetDefaultApprovalMode, unit tests without a
	// runtime leave it nil.
	SaveDefaultApproval func(context.Context, session.ApprovalMode) error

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

	PendingFilesSig         *kui.Signal[[]message.Blob]
	AttachmentsSig          *kui.Signal[[]PendingAttachment]
	attachSeq               uint64 // UI thread only
	ExpandedCardsSig        *kui.Signal[map[string]bool]
	ReasoningSig            *kui.Signal[map[message.EntryID]string]
	ShowContextPopSig       *kui.Signal[bool]
	ShowPendingPanelSig     *kui.Signal[bool]
	ShowCloseMenuSig        *kui.Signal[bool]
	VerificationNoteSig     *kui.Signal[string]
	TreeDraftActionSig      *kui.Signal[string]
	TreeModeSig             *kui.Signal[string]
	ShowSessionMenuSig      *kui.Signal[bool]
	VerifChoiceSig          *kui.Signal[string]
	VerifChoiceKeySig       *kui.Signal[string]
	VerifBusySig            *kui.Signal[bool]
	CancellingAdmissionSig  *kui.Signal[bool]
	SubmitInFlightSig       *kui.Signal[bool]
	RunClockSig             *kui.Signal[uint64] // ticks every second while a run is active
	PreviewOpenSig          *kui.Signal[bool]
	PreviewTitleSig         *kui.Signal[string]
	PreviewLoadingSig       *kui.Signal[bool]
	PreviewErrSig           *kui.Signal[string]
	PreviewImgSig           *kui.Signal[*kui.Image]
	previewSeq              uint64 // UI thread only
	previewStream           io.ReadCloser
	CompletionIndexSig      *kui.Signal[int]
	CompletionSuppressedSig *kui.Signal[string]
	stagedDrafts            map[message.InputID]*kui.Signal[string]

	// Plain projection state — UI thread only.
	snap     session.Snapshot
	cursor   session.Cursor
	blocks   map[string]session.StreamPreview
	blockVer map[string]uint64
	// reasoningOrder bounds retained reasoning (oldest first); ReasoningSig holds
	// the text per finalized assistant entry.
	reasoningOrder []message.EntryID
	// Run activity clock: UI-observed timings (the kernel publishes no request
	// phase or retry timings). UI-thread only except clockGen, which the tick
	// worker reads to notice retirement.
	runStartedAt   time.Time
	lastActivityAt time.Time
	clockRun       message.RunID
	clockRunning   bool
	clockGen       atomic.Uint64
	cards          map[string]session.Card
	// toolResultEntry bridges the event-before-history window: a terminal
	// EventTool names the result entry (ToolEvent.ResultEntry) before the
	// EventMessage carrying that entry reaches HistSig. History-driven
	// rebuilds clear it; from then on HistSig is the only source.
	toolResultEntry map[string]message.EntryID
	cardOrder       []string
	toolOut         map[string]message.Result
	toolNames       map[string]string
	jobs            map[message.JobID]session.JobSummary
	jobOrder        []message.JobID
	jobOut          map[message.JobID]string
	jobCur          map[message.JobID]uint64
	jobGaps         map[message.JobID]bool
	questions       map[string]session.Interaction

	curSub                 session.Subscription
	subCancel              context.CancelFunc
	resyncInFlight         bool
	refreshInFlight        bool
	refreshDirty           bool
	refBarrierOpen         bool
	heldEvents             []session.Event
	closedOnUI             bool
	draftEditing           bool
	syncedDraft            string
	syncedFiles            []message.Blob
	submitAfterAttachments bool
	autoSubmitOnLoad       bool
	autoSubmitFiles        []string
	draftRev               uint64
	draftTimer             *time.Timer
	// histFetch* is shared with historyEntryWorker; guarded by histFetchMu and
	// never read as a projection field.
	histFetchMu    sync.Mutex
	histFetchQueue []message.EntryID
	histFetchBusy  bool
	histFetchGen   uint64
	gen            uint64
	onRunChanged   func() // invoked on UI thread on Run lifecycle / submit changes
}

func newSignal[T any](v T) *kui.Signal[T] {
	return kui.NewSignalFunc(v, func(a, b T) bool { return false })
}

// NewSessionController builds a controller for sess on the UI thread. onNew is
// called on the UI thread when Branch/Fork yields a new session handle.
func NewSessionController(sess session.Session, d *UIDelivery, onNew func(s session.Session, background bool)) *SessionController {
	return &SessionController{
		sess:                    sess,
		obs:                     sess.Observer(),
		d:                       d,
		onNew:                   onNew,
		SnapSig:                 newSignal(session.Snapshot{}),
		HistSig:                 newSignal([]session.HistoryItem{}),
		StreamsSig:              newSignal([]session.StreamPreview{}),
		FailedSig:               newSignal([]session.StreamPreview{}),
		CardsSig:                newSignal([]session.Card{}),
		JobsSig:                 newSignal([]session.JobSummary{}),
		QuestionsSig:            newSignal([]session.Interaction{}),
		ToolOutSig:              newSignal(map[string]message.Result{}),
		ToolNamesSig:            newSignal(map[string]string{}),
		TreeItemsSig:            newSignal([]session.HistoryItem{}),
		TreeViewSig:             newSignal(session.ViewID{}),
		DraftSig:                newSignal(""),
		NoticeSig:               newSignal(""),
		ActionErrSig:            newSignal(""),
		ShowTreeSig:             newSignal(false),
		JobOutSig:               newSignal(map[message.JobID]string{}),
		JobGapSig:               newSignal(map[message.JobID]bool{}),
		TreePickSig:             newSignal(""),
		CompactErrSig:           newSignal(""),
		PendingFilesSig:         newSignal([]message.Blob{}),
		AttachmentsSig:          newSignal([]PendingAttachment{}),
		ExpandedCardsSig:        newSignal(map[string]bool{}),
		ReasoningSig:            newSignal(map[message.EntryID]string{}),
		ShowContextPopSig:       newSignal(false),
		ShowPendingPanelSig:     newSignal(false),
		ShowCloseMenuSig:        newSignal(false),
		VerificationNoteSig:     newSignal(""),
		TreeDraftActionSig:      newSignal("preserve"),
		TreeModeSig:             newSignal("navigate"),
		ShowSessionMenuSig:      newSignal(false),
		VerifChoiceSig:          newSignal(""),
		VerifChoiceKeySig:       newSignal(""),
		VerifBusySig:            newSignal(false),
		CancellingAdmissionSig:  newSignal(false),
		SubmitInFlightSig:       newSignal(false),
		RunClockSig:             newSignal(uint64(0)),
		PreviewOpenSig:          newSignal(false),
		PreviewTitleSig:         newSignal(""),
		PreviewLoadingSig:       newSignal(false),
		PreviewErrSig:           newSignal(""),
		PreviewImgSig:           newSignal[*kui.Image](nil),
		CompletionIndexSig:      newSignal(0),
		CompletionSuppressedSig: newSignal(""),
		stagedDrafts:            map[message.InputID]*kui.Signal[string]{},
		blocks:                  map[string]session.StreamPreview{},
		blockVer:                map[string]uint64{},
		cards:                   map[string]session.Card{},
		toolResultEntry:         map[string]message.EntryID{},
		toolOut:                 map[string]message.Result{},
		toolNames:               map[string]string{},
		jobs:                    map[message.JobID]session.JobSummary{},
		jobOut:                  map[message.JobID]string{},
		jobCur:                  map[message.JobID]uint64{},
		jobGaps:                 map[message.JobID]bool{},
		questions:               map[string]session.Interaction{},
		gen:                     1,
	}
}

// Session returns the underlying session handle.
func (c *SessionController) Session() session.Session { return c.sess }

const (
	historyPageLimit = 200
	// maxHistoryPages bounds one transcript load; older entries beyond the cap
	// are dropped from the front so the newest activity always stays visible.
	maxHistoryPages = 50
)

// StartOnUI performs initial SnapshotPage load on a worker and starts subscription.
func (c *SessionController) StartOnUI() { go c.initialLoadWorker(c.gen) }

// loadHistoryPages completes the prefix captured by first (atomic with the
// snapshot) with every following page. HistoryPage token "" is the oldest page,
// so a transcript built from one page alone would drop everything newer.
func (c *SessionController) loadHistoryPages(ctx context.Context, first session.Page) (session.Page, error) {
	entries := append([]session.HistoryItem(nil), first.Entries...)
	page := first
	for i := 0; page.Next != "" && i < maxHistoryPages; i++ {
		next, err := c.obs.HistoryPage(ctx, page.Next, historyPageLimit)
		if err != nil {
			return session.Page{}, err
		}
		if next.View != page.View {
			return session.Page{}, errors.New("history page view mismatch")
		}
		entries = append(entries, next.Entries...)
		page.Next = next.Next
	}
	if max := maxHistoryPages * historyPageLimit; len(entries) > max {
		entries = entries[len(entries)-max:]
	}
	page.Entries = entries
	return page, nil
}

func (c *SessionController) initialLoadWorker(gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	snap, page, err := c.obs.SnapshotPage(ctx, historyPageLimit)
	if err == nil {
		page, err = c.loadHistoryPages(ctx, page)
	}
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
	c.resetHistoryFetchQueue()
	c.d.BeginBarrier()
	go c.resyncWorker(gen)
	_ = reason
}

func (c *SessionController) resyncWorker(gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		snap, page, err := c.obs.SnapshotPage(ctx, historyPageLimit)
		if err == nil && !viewMatchesSnapshot(page.View, snap.View) {
			err = errors.New("snapshot page view mismatch")
		}
		if err == nil {
			page, err = c.loadHistoryPages(ctx, page)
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
	c.syncRunClockOnUI(snap.State)
	if snap.State == session.StateRunning {
		c.markRunStartOnUI(snap.Stamp.Run)
	}
	c.syncDraftFromSnapshotOnUI(snap.Draft)
	c.blocks = map[string]session.StreamPreview{}
	c.blockVer = map[string]uint64{}
	if snap.State == session.StateRunning {
		for _, sp := range snap.Streams {
			sp.Kind = streamKind(sp.Kind)
			k := streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block, sp.Kind)
			c.blocks[k] = sp
			c.blockVer[k] = sp.Version
		}
	}
	c.FailedSig.Set(slicesCopyStream(snap.FailedStreams))
	c.SnapSig.Set(snap)
	c.StreamsSig.Set(orderedStreams(c.blocks))
	c.syncSideChannelsOnUI(snap)
	c.applyPageOnUI(page)
	c.maybeAutoSubmitAfterLoadOnUI()
}

// AutoSubmitWhenReadyOnUI queues the pending new-chat handoff until the first
// snapshot is applied, so an unconfirmed target never auto-admits a Prompt and
// turns the first message into a target_unconfirmed run failure.
func (c *SessionController) AutoSubmitWhenReadyOnUI(paths []string) {
	c.autoSubmitOnLoad = true
	c.autoSubmitFiles = append([]string(nil), paths...)
	c.maybeAutoSubmitAfterLoadOnUI()
}

func (c *SessionController) maybeAutoSubmitAfterLoadOnUI() {
	if c.closedOnUI || !c.autoSubmitOnLoad {
		return
	}
	paths := append([]string(nil), c.autoSubmitFiles...)
	c.autoSubmitOnLoad = false
	c.autoSubmitFiles = nil
	if c.snap.Stamp.At.Instance == "" {
		return // first load will retry this once the snapshot is known
	}
	if len(paths) > 0 {
		c.AttachImagesThenSubmit(paths)
		return
	}
	c.SubmitDraft(false)
}

// syncDraftFromSnapshotOnUI adopts the authoritative persisted draft without
// treating that programmatic sync as a local edit (which would echo a
// SaveDraft back with a stale revision).
func (c *SessionController) syncDraftFromSnapshotOnUI(d message.DraftState) {
	c.draftRev = d.Revision
	c.syncedDraft = d.Text
	c.syncedFiles = append([]message.Blob(nil), d.Files...)
	if !c.draftEditing && !c.hasTransientAttachmentsOnUI() {
		c.DraftSig.Set(d.Text)
		c.setPendingFilesOnUI(d.Files)
	}
}

func (c *SessionController) hasTransientAttachmentsOnUI() bool {
	for _, it := range c.AttachmentsSig.Peek() {
		if it.Status != AttachmentSaved {
			return true
		}
	}
	return false
}

func (c *SessionController) setPendingFilesOnUI(files []message.Blob) {
	cur := c.AttachmentsSig.Peek()
	curBlobs := make([]message.Blob, 0, len(cur))
	allSaved := true
	for _, it := range cur {
		if it.Status != AttachmentSaved {
			allSaved = false
			break
		}
		curBlobs = append(curBlobs, it.Blob)
	}
	if allSaved && blobListEqual(curBlobs, files) {
		// Same blob references: keep the local chip keys and filenames.
		if !blobListEqual(c.PendingFilesSig.Peek(), files) {
			c.PendingFilesSig.Set(append([]message.Blob{}, files...))
		}
		return
	}
	items := make([]PendingAttachment, 0, len(files))
	used := map[string]bool{}
	for i, b := range files {
		it := PendingAttachment{
			Key:    fmt.Sprintf("blob-%s-%d", b.ID, i),
			Name:   attachmentInfo{MediaType: b.MediaType, Size: b.Size}.label(),
			Blob:   b,
			Status: AttachmentSaved,
		}
		for _, old := range cur {
			if !used[old.Key] && old.Status == AttachmentSaved && old.Blob == b {
				if old.Name != "" {
					it.Name = old.Name
				}
				it.Key = old.Key
				break
			}
		}
		used[it.Key] = true
		items = append(items, it)
	}
	c.AttachmentsSig.Set(items)
	if blobListEqual(c.PendingFilesSig.Peek(), files) {
		return
	}
	c.PendingFilesSig.Set(append([]message.Blob{}, files...))
}

// publishAttachmentsOnUI replaces the composer attachment list and derives the
// saved blob references (ordered) that SubmitDraft sends and SaveDraft persists.
func (c *SessionController) publishAttachmentsOnUI(items []PendingAttachment) {
	blobs := make([]message.Blob, 0, len(items))
	for _, it := range items {
		if it.Status == AttachmentSaved && it.Blob.ID != "" {
			blobs = append(blobs, it.Blob)
		}
	}
	c.AttachmentsSig.Set(items)
	if !blobListEqual(c.PendingFilesSig.Peek(), blobs) {
		c.PendingFilesSig.Set(blobs)
	}
}

// clearAttemptBlocksOnUI removes every live stream block for one Run attempt
// (reasoning and text) and advances their version fences so late fragments
// from the same attempt cannot resurrect cleared text.
func (c *SessionController) clearAttemptBlocksOnUI(run message.RunID, turn, attempt, version uint64) bool {
	changed := false
	for k, sp := range c.blocks {
		if sp.Run == run && sp.Turn == turn && sp.Attempt == attempt {
			delete(c.blocks, k)
			if version > c.blockVer[k] {
				c.blockVer[k] = version
			}
			changed = true
		}
	}
	return changed
}

// runActivity is one status-line phase of an active Run.
type runActivity struct {
	Text string
	Warn bool
}

// markRunStartOnUI resets activity tracking when a new Run begins; a snapshot or
// resync for the Run already being tracked keeps its timings.
func (c *SessionController) markRunStartOnUI(run message.RunID) {
	if run != "" && run == c.clockRun {
		return
	}
	c.clockRun = run
	c.runStartedAt = time.Now()
	c.lastActivityAt = time.Time{}
}

// markActivityOnUI records that model output or a tool event just arrived.
func (c *SessionController) markActivityOnUI() {
	if c.runStartedAt.IsZero() {
		return
	}
	c.lastActivityAt = time.Now()
}

// syncRunClockOnUI runs the 1s tick while a Run is active and tears the clock
// down (clearing activity state) once the session is idle.
func (c *SessionController) syncRunClockOnUI(state session.RunState) {
	switch state {
	case session.StateRunning, session.StateWaiting, session.StateStopping:
		c.startRunClockOnUI()
	default:
		c.stopRunClockOnUI()
		c.clockRun = ""
		c.runStartedAt = time.Time{}
		c.lastActivityAt = time.Time{}
	}
}

func (c *SessionController) startRunClockOnUI() {
	if c.clockRunning {
		return
	}
	c.clockRunning = true
	go c.runClockWorker(c.clockGen.Add(1))
}

func (c *SessionController) stopRunClockOnUI() {
	c.clockGen.Add(1)
	c.clockRunning = false
}

// runClockWorker posts one tick per second to the UI thread. A bumped clockGen
// retires the worker on its next tick without touching state a newer worker owns.
func (c *SessionController) runClockWorker(gen uint64) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if c.clockGen.Load() != gen {
			return
		}
		if !c.d.Post(func() {
			if c.closedOnUI || c.clockGen.Load() != gen {
				return
			}
			c.RunClockSig.Set(c.RunClockSig.Peek() + 1)
		}) {
			return
		}
	}
}

// runActivityOnUI describes what the active Run is doing from UI-observed
// timings: waiting for the first event, executing a tool, receiving, or silent.
func (c *SessionController) runActivityOnUI() runActivity {
	if c.runStartedAt.IsZero() {
		return runActivity{Text: "正在生成…"}
	}
	now := time.Now()
	elapsed := formatElapsed(now.Sub(c.runStartedAt))
	if c.lastActivityAt.IsZero() {
		return runActivity{Text: "正在等待模型响应 · " + elapsed}
	}
	for _, card := range c.cards {
		if card.Status == "running" || card.Status == "pending" {
			return runActivity{Text: "正在执行工具 · " + elapsed}
		}
	}
	silence := now.Sub(c.lastActivityAt)
	switch {
	case silence >= 30*time.Second:
		return runActivity{Text: "已 " + formatElapsed(silence) + " 无新数据 · 共 " + elapsed, Warn: true}
	case silence >= 20*time.Second:
		return runActivity{Text: "已 " + formatElapsed(silence) + " 无新数据 · 共 " + elapsed}
	default:
		return runActivity{Text: "正在生成… · " + elapsed}
	}
}

// retainedReasoningCap bounds in-memory reasoning kept for finished turns.
const retainedReasoningCap = 256

// attemptReasoningOnUI concatenates one attempt's live reasoning blocks in
// transcript order; empty when the attempt produced none.
func (c *SessionController) attemptReasoningOnUI(run message.RunID, turn, attempt uint64) string {
	var parts []string
	for _, sp := range orderedStreams(c.blocks) {
		if sp.Run != run || sp.Turn != turn || sp.Attempt != attempt || streamKind(sp.Kind) != "reasoning" {
			continue
		}
		if s := strings.TrimSpace(sp.Text); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

// retainReasoningOnUI keeps finished reasoning attached to its assistant entry.
// The kernel never hands reasoning text back to the UI after finalization
// (Final and HistoryPage strip Opaque; reasoning deltas are display-only), so
// without this the thinking the user just watched vanishes from the transcript.
func (c *SessionController) retainReasoningOnUI(entry message.EntryID, text string) {
	if entry == "" || strings.TrimSpace(text) == "" {
		return
	}
	cur := c.ReasoningSig.Peek()
	if cur[entry] == text {
		return
	}
	next := make(map[message.EntryID]string, len(cur)+1)
	for k, v := range cur {
		next[k] = v
	}
	next[entry] = text
	order := make([]message.EntryID, 0, len(c.reasoningOrder)+1)
	for _, id := range c.reasoningOrder {
		if id != entry {
			order = append(order, id)
		}
	}
	order = append(order, entry)
	for len(order) > retainedReasoningCap {
		delete(next, order[0])
		order = order[1:]
	}
	c.reasoningOrder = order
	c.ReasoningSig.Set(next)
}

func (c *SessionController) clearAllBlocksOnUI(version uint64) bool {
	if len(c.blocks) == 0 {
		return false
	}
	for k := range c.blocks {
		delete(c.blocks, k)
		if version > c.blockVer[k] {
			c.blockVer[k] = version
		}
	}
	return true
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
	// Select against the page's own leaf: the snapshot may already be newer than
	// this page. A page that does not contain its leaf (stale or truncated) falls
	// back to the page's OnPath flags instead of emptying the transcript.
	leaf := pv.Leaf
	if leaf == "" {
		leaf = c.snap.View.Leaf
	}
	if leaf != "" && !historyHasEntry(entries, leaf) {
		leaf = ""
	}
	c.HistSig.Set(selectBranchItems(entries, leaf))
	// Preserve live ToolEvent toolOut entries that haven't landed in HistoryPage yet.
	liveOut := cloneResultMap(c.toolOut)
	liveNames := cloneStrMap(c.toolNames)
	liveCards := c.cards
	liveOrder := append([]string(nil), c.cardOrder...)
	c.rebuildCardsFromHistoryOnUI()
	for k, v := range liveOut {
		if _, inRebuild := c.toolOut[k]; !inRebuild {
			c.toolOut[k] = v
		}
	}
	// Merge live cards back over the rebuilt history projection: advance a
	// still-running history card to the live status, and restore live cards
	// whose call has not reached the history page yet instead of dropping them.
	for _, k := range liveOrder {
		lc, ok := liveCards[k]
		if !ok {
			continue
		}
		if cur, exists := c.cards[k]; exists {
			if cur.Status == "running" || cur.Status == "pending" || cur.Status == "" {
				if lc.Status != "" && lc.Status != "running" && lc.Status != "pending" {
					cur.Status = lc.Status
					c.cards[k] = cur
				}
			}
			continue
		}
		lc.Key = k
		c.cards[k] = lc
		c.cardOrder = append(c.cardOrder, k)
	}
	for k, v := range liveNames {
		if c.toolNames[k] == "" {
			c.toolNames[k] = v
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
	pg, err := c.obs.HistoryPage(ctx, "", historyPageLimit)
	if err == nil {
		pg, err = c.loadHistoryPages(ctx, pg)
	}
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

// enqueueHistoryEntryOnUI fetches one appended entry by ID and projects it in
// event order; a full page walk per history event would re-truncate long
// sessions and cost O(history) on every tool result.
func (c *SessionController) enqueueHistoryEntryOnUI(id message.EntryID) {
	if c.closedOnUI || id == "" {
		return
	}
	c.histFetchMu.Lock()
	if n := len(c.histFetchQueue); n > 0 && c.histFetchQueue[n-1] == id {
		c.histFetchMu.Unlock()
		return // commit + durable notifications repeat the same entry
	}
	c.histFetchQueue = append(c.histFetchQueue, id)
	start := !c.histFetchBusy
	gen, fetchGen := c.gen, c.histFetchGen
	if start {
		c.histFetchBusy = true
	}
	c.histFetchMu.Unlock()
	if start {
		go c.historyEntryWorker(gen, fetchGen)
	}
}

// resetHistoryFetchQueue drops pending entry fetches and retires the running
// worker; the baseline reload projects the whole prefix anyway.
func (c *SessionController) resetHistoryFetchQueue() {
	c.histFetchMu.Lock()
	c.histFetchGen++
	c.histFetchQueue = nil
	c.histFetchBusy = false
	c.histFetchMu.Unlock()
}

// historyEntryWorker drains the queue in event order. gen guards the UI-thread
// projection (resync bumps it); fetchGen retires this worker when the queue is
// reset so a stale worker can never consume entries queued for the new baseline.
func (c *SessionController) historyEntryWorker(gen, fetchGen uint64) {
	for {
		c.histFetchMu.Lock()
		if c.histFetchGen != fetchGen {
			c.histFetchMu.Unlock()
			return
		}
		if len(c.histFetchQueue) == 0 {
			c.histFetchBusy = false
			c.histFetchMu.Unlock()
			return
		}
		id := c.histFetchQueue[0]
		c.histFetchQueue = c.histFetchQueue[1:]
		c.histFetchMu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		snap, err := c.obs.Snapshot(ctx)
		var item *session.HistoryItem
		if err == nil {
			it, eErr := c.obs.HistoryEntry(ctx, snap.View, id)
			if eErr == nil {
				item = &it
			} else {
				err = eErr
			}
		}
		cancel()
		if !c.d.Post(func() {
			if c.closedOnUI || gen != c.gen {
				return
			}
			if err != nil || item == nil {
				// Never drop an entry silently: reconcile the whole prefix.
				c.refreshHistoryOnUI()
				return
			}
			c.upsertHistoryItemOnUI(*item)
		}) {
			return
		}
	}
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
	c.toolResultEntry = map[string]message.EntryID{}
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

func streamKind(kind string) string {
	if kind == "" {
		return "text"
	}
	return kind
}

func streamKindRank(kind string) int {
	if streamKind(kind) == "reasoning" {
		return 0
	}
	return 1
}

// streamKey separates blocks by kind because OpenAI-style providers reuse block
// 0 for both reasoning and answer text.
func streamKey(r message.RunID, turn, attempt uint64, block int, kind string) string {
	return fmt.Sprintf("%s/%d/%d/%d/%s", r, turn, attempt, block, streamKind(kind))
}

func orderedStreams(m map[string]session.StreamPreview) []session.StreamPreview {
	out := make([]session.StreamPreview, 0, len(m))
	for _, sp := range m {
		out = append(out, sp)
	}
	// Map iteration order is randomized; transcript order must be stable.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Run != b.Run {
			return a.Run < b.Run
		}
		if a.Turn != b.Turn {
			return a.Turn < b.Turn
		}
		if a.Attempt != b.Attempt {
			return a.Attempt < b.Attempt
		}
		if a.Block != b.Block {
			return a.Block < b.Block
		}
		return streamKindRank(a.Kind) < streamKindRank(b.Kind)
	})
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
		if me.Kind == "reset" {
			// Retry attempt starts with r.text reset in the kernel; drop the
			// accumulated live blocks instead of concatenating attempts.
			k := streamKey(ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Block, "reset")
			if prev, exists := c.blockVer[k]; exists && me.Version < prev {
				return
			}
			c.blockVer[k] = me.Version
			if c.clearAttemptBlocksOnUI(ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Version) {
				c.StreamsSig.Set(orderedStreams(c.blocks))
			}
			return
		}
		kind := streamKind(me.Kind)
		k := streamKey(ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Block, kind)
		if prev, exists := c.blockVer[k]; exists && me.Version < prev {
			return // K38: stale late block version ignored
		}
		c.blockVer[k] = me.Version
		if me.Final != nil {
			c.retainReasoningOnUI(me.Entry, c.attemptReasoningOnUI(ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt))
			// The finalized assistant message owns the whole attempt: remove
			// every live block (including reasoning) before projecting history.
			c.clearAttemptBlocksOnUI(ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Version)
			c.mergeFinalMessageOnUI(me.Entry, me.Final)
			c.StreamsSig.Set(orderedStreams(c.blocks))
		} else {
			sp := c.blocks[k]
			sp.Version = me.Version
			sp.Run, sp.Turn, sp.Attempt, sp.Block = ev.Stamp.Run, ev.Stamp.Turn, ev.Stamp.Attempt, me.Block
			sp.Kind = kind
			sp.Text += me.Fragment
			c.markActivityOnUI()
			c.blocks[k] = sp
			c.StreamsSig.Set(orderedStreams(c.blocks))
		}
	case session.EventTool:
		te, ok := ev.Payload.(session.ToolEvent)
		if !ok {
			return
		}
		c.markActivityOnUI()
		card := te.Card
		if card.Status == "" || card.Status == "pending" {
			if cur, exists := c.cards[card.Key]; exists && cur.Status != "pending" {
				card.Status = cur.Status
			} else {
				card.Status = "running"
			}
		}
		c.upsertCardOnUI(card)
		if te.Result == nil && card.Preview != "" && c.toolNames[card.Key] != card.Preview {
			// A running card's Preview is the tool name; once a result lands the
			// kernel replaces Preview with the output text, which must never be
			// shown as the tool name.
			c.toolNames[card.Key] = card.Preview
			c.ToolNamesSig.Set(cloneStrMap(c.toolNames))
		}
		if te.Result != nil {
			key := card.Key
			if key == "" {
				key = cardStableKey(card)
			}
			c.toolOut[key] = *te.Result
			if te.ResultEntry != "" {
				c.toolResultEntry[key] = te.ResultEntry
			}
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
		c.syncRunClockOnUI(re.State)
		if re.State == session.StateRunning {
			c.markRunStartOnUI(ev.Stamp.Run)
		}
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
		if re.State != session.StateRunning {
			if c.NoticeSig.Peek() == "正在停止…" {
				c.NoticeSig.Set("")
			}
			if c.clearAllBlocksOnUI(ev.Stamp.At.Seq) {
				c.StreamsSig.Set(orderedStreams(c.blocks))
			}
		} else if ev.Stamp.Run != prevRun {
			if c.clearAllBlocksOnUI(ev.Stamp.At.Seq) {
				c.StreamsSig.Set(orderedStreams(c.blocks))
			}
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
		if he, ok := ev.Payload.(session.HistoryEvent); ok && he.EntryID != "" {
			c.enqueueHistoryEntryOnUI(he.EntryID)
		} else {
			c.refreshHistoryOnUI()
		}
	case session.EventInbox, session.EventConfig, session.EventInput, session.EventSettled:
		c.refreshSnapshotOnUI()
	case session.EventView:
		ve, _ := ev.Payload.(session.ViewEvent)
		if ve.Reason == "verification" {
			c.refreshHistoryOnUI()
			c.refreshSnapshotOnUI()
			return
		}
		if ve.Reason == "navigate" || ve.Reason == "compact" {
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
	c.syncRunClockOnUI(snap.State)
	if snap.State == session.StateRunning {
		c.markRunStartOnUI(snap.Stamp.Run)
	}
	if snap.Stamp.At.Seq > c.cursor.Seq {
		c.cursor = snap.Stamp.At
	}
	c.syncDraftFromSnapshotOnUI(snap.Draft)
	if snap.State == session.StateRunning {
		// Drop live blocks from a stale Run; current-run blocks are merged by
		// key/version because the snapshot may not yet include every block.
		for k, sp := range c.blocks {
			if snap.Stamp.Run != "" && sp.Run != snap.Stamp.Run {
				delete(c.blocks, k)
			}
		}
		for _, sp := range snap.Streams {
			sp.Kind = streamKind(sp.Kind)
			k := streamKey(sp.Run, sp.Turn, sp.Attempt, sp.Block, sp.Kind)
			cur, exists := c.blocks[k]
			if !exists || sp.Version >= cur.Version {
				c.blocks[k] = sp
			}
		}
	} else {
		c.clearAllBlocksOnUI(snap.Stamp.At.Seq)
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
	c.projectHistoryItemCardsOnUI(it)
	cur := append([]session.HistoryItem(nil), c.HistSig.Peek()...)
	for i := range cur {
		if cur[i].ID == it.ID {
			cur[i] = it
			c.HistSig.Set(cur)
			return
		}
	}
	if !c.projectsHistoryItemOnUI(it, cur) {
		return
	}
	c.HistSig.Set(insertHistoryItem(cur, it))
}

// projectHistoryItemCardsOnUI folds one entry's tool parts into the card
// projection. Incremental entries must keep tool names, outputs and statuses
// authoritative without waiting for a full page rebuild.
func (c *SessionController) projectHistoryItemCardsOnUI(it session.HistoryItem) {
	if it.Message == nil {
		return
	}
	changed := false
	for _, part := range it.Message.Parts {
		switch p := part.(type) {
		case message.Call:
			key := string(p.ID)
			if _, ok := c.cards[key]; !ok {
				c.cardOrder = append(c.cardOrder, key)
				c.cards[key] = session.Card{Key: key, Kind: "tool", Status: "running", Preview: p.Name}
				changed = true
			}
			if c.toolNames[key] != p.Name {
				c.toolNames[key] = p.Name
				changed = true
			}
		case message.Result:
			key := string(p.For)
			c.toolOut[key] = p
			// The result is in history now; the event bridge for this slot
			// has served its purpose.
			delete(c.toolResultEntry, key)
			card, ok := c.cards[key]
			if !ok {
				c.cardOrder = append(c.cardOrder, key)
				card = session.Card{Key: key, Kind: "tool"}
			}
			if card.Status != string(p.Status) {
				card.Status = string(p.Status)
				c.cards[key] = card
			}
			changed = true
		}
	}
	if !changed {
		return
	}
	c.CardsSig.Set(c.orderedCardsOnUI())
	c.ToolOutSig.Set(cloneResultMap(c.toolOut))
	c.ToolNamesSig.Set(cloneStrMap(c.toolNames))
}

// insertHistoryItem places an entry after its parent's subtree so entries that
// arrive out of order (async per-entry fetches racing synchronous final-message
// appends) still project in kernel order. Entries whose parent has not arrived
// append at the tail; roots go first.
func insertHistoryItem(cur []session.HistoryItem, it session.HistoryItem) []session.HistoryItem {
	idx := historyInsertIndex(cur, it)
	cur = append(cur, session.HistoryItem{})
	copy(cur[idx+1:], cur[idx:])
	cur[idx] = it
	return cur
}

func historyInsertIndex(cur []session.HistoryItem, it session.HistoryItem) int {
	if it.ParentID == "" {
		return 0
	}
	parentIdx := -1
	parents := make(map[message.EntryID]message.EntryID, len(cur))
	for i := range cur {
		parents[cur[i].ID] = cur[i].ParentID
		if cur[i].ID == it.ParentID {
			parentIdx = i
		}
	}
	if parentIdx < 0 {
		return len(cur)
	}
	idx := parentIdx + 1
	for i := parentIdx + 1; i < len(cur); i++ {
		for p := cur[i].ParentID; p != ""; {
			if p == it.ParentID {
				idx = i + 1
				break
			}
			next, ok := parents[p]
			if !ok {
				break
			}
			p = next
		}
	}
	return idx
}

func historyHasEntry(entries []session.HistoryItem, id message.EntryID) bool {
	for _, it := range entries {
		if it.ID == id {
			return true
		}
	}
	return false
}

// projectsHistoryItemOnUI mirrors selectBranchItems for a single appended item:
// on-path entries always project, non-advancing notes only when attached to an
// entry already in the transcript (the current branch), never off-branch tips.
func (c *SessionController) projectsHistoryItemOnUI(it session.HistoryItem, cur []session.HistoryItem) bool {
	if it.OnPath {
		return true
	}
	if it.Advance || it.ID == "" {
		return false
	}
	for _, have := range cur {
		if have.ID == it.ParentID {
			return true
		}
	}
	return false
}

// CloseOnUI stops observation, releases slots and cancels timers on UI thread.
func (c *SessionController) CloseOnUI() {
	if c.closedOnUI {
		return
	}
	c.closedOnUI = true
	c.submitAfterAttachments = false
	for _, it := range c.AttachmentsSig.Peek() {
		cleanupClipboardTempAttachment(it.Path)
	}
	c.stopRunClockOnUI()
	c.resetHistoryFetchQueue()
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
	c.previewSeq++
	c.closePreviewStreamOnUI()
	if c.PreviewOpenSig.Peek() {
		c.PreviewOpenSig.Set(false)
	}
	c.PreviewLoadingSig.Set(false)
	c.PreviewImgSig.Set(nil)
	c.PreviewErrSig.Set("")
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
	if text == c.syncedDraft && blobListEqual(c.PendingFilesSig.Peek(), c.syncedFiles) {
		// Snapshot baseline/overlay, submit clear and tree decisions write the
		// authoritative draft through DraftSig; those programmatic syncs must
		// not be echoed back as a new SaveDraft or mark the draft dirty.
		if c.draftTimer != nil {
			c.draftTimer.Stop()
			c.draftTimer = nil
		}
		c.draftEditing = false
		if c.DraftSig.Peek() != text {
			c.DraftSig.Set(text)
		}
		return
	}
	c.draftEditing = true
	if c.DraftSig.Peek() != text {
		c.DraftSig.Set(text)
	}
	c.scheduleDraftSaveOnUI()
}

func (c *SessionController) scheduleDraftSaveOnUI() {
	if c.draftTimer != nil {
		c.draftTimer.Stop()
	}
	c.draftTimer = time.AfterFunc(400*time.Millisecond, func() {
		// Timer goroutine only posts to target engine UI thread (no Signal writes here).
		_ = c.d.Post(func() { c.flushDraftOnUI() })
	})
}

func (c *SessionController) flushDraftOnUI() {
	if c.closedOnUI {
		return
	}
	text := c.DraftSig.Peek()
	files := append([]message.Blob(nil), c.PendingFilesSig.Peek()...)
	go c.saveDraftWorker(message.DraftState{Text: text, Files: files, Revision: c.draftRev}, text, files)
}

func (c *SessionController) saveDraftWorker(d message.DraftState, origText string, origFiles []message.Blob) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rev, err := c.sess.Inbox().SaveDraft(ctx, d)
	if err != nil && (errors.Is(err, session.ErrBusy) || errors.Is(err, session.ErrConflict)) {
		// Concurrent submit cleared draft or another writer advanced revision.
		// Refresh authoritative draft revision and re-save only if local content still differs.
		snap, sErr := c.obs.Snapshot(ctx)
		if sErr == nil {
			c.postUI(func() {
				if c.closedOnUI {
					return
				}
				c.draftRev = snap.Draft.Revision
				c.syncedDraft = snap.Draft.Text
				c.syncedFiles = append([]message.Blob(nil), snap.Draft.Files...)
				curText := c.DraftSig.Peek()
				curFiles := c.PendingFilesSig.Peek()
				if curText == snap.Draft.Text && blobListEqual(curFiles, snap.Draft.Files) {
					c.draftEditing = false
					return
				}
				if c.draftEditing {
					go c.saveDraftWorker(message.DraftState{Text: curText, Files: append([]message.Blob(nil), curFiles...), Revision: c.draftRev}, curText, curFiles)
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
		if c.draftEditing && c.DraftSig.Peek() == origText && blobListEqual(c.PendingFilesSig.Peek(), origFiles) {
			c.draftEditing = false
			c.syncedDraft = origText
			c.syncedFiles = append([]message.Blob(nil), origFiles...)
			c.draftRev = rev
		}
	})
}

// SubmitDraft submits Prompt (idle) or Steer (running) with DraftRevision.
func (c *SessionController) SubmitDraft(continueRun bool) {
	if c.SubmitInFlightSig.Peek() || c.CancellingAdmissionSig.Peek() {
		return
	}
	rawDraft := c.DraftSig.Peek()
	text := strings.TrimSpace(rawDraft)
	if text == "" && !continueRun && len(c.PendingFilesSig.Peek()) == 0 {
		return
	}
	if c.snap.Compacting {
		c.ActionErrSig.Set("正在压缩，请等待完成后再发送")
		return
	}
	if c.snap.State == session.StateStopping {
		c.ActionErrSig.Set("正在停止，暂不可提交")
		return
	}
	if c.attachmentsBlockSubmitOnUI() {
		c.ActionErrSig.Set("附件仍在保存或保存失败，请重试或移除后再发送")
		return
	}
	c.SubmitInFlightSig.Set(true)
	if continueRun {
		// Kernel requires Continue inputs to carry no Text/Files/DraftRevision/Origin/Target.
		in := session.Input{ID: newPromptID(), Route: session.Prompt, Continue: true}
		c.NoticeSig.Set("正在提交…")
		go c.submitWorker(in, false, "")
		return
	}
	in := session.Input{ID: newPromptID(), Route: session.Prompt, Text: text, Files: append([]message.Blob(nil), c.PendingFilesSig.Peek()...)}
	dr := c.draftRev
	in.DraftRevision = &dr
	if c.snap.State == session.StateRunning || c.snap.State == session.StateWaiting {
		in.Route = session.Steer
		in.Target = c.snap.Stamp.Run
	} else {
		in.Route = session.Prompt
	}
	c.NoticeSig.Set("正在提交…")
	go c.submitWorker(in, true, rawDraft)
}

func (c *SessionController) submitWorker(in session.Input, clearDraftOnAccept bool, submittedDraft string) {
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
				c.SubmitInFlightSig.Set(false)
				c.NoticeSig.Set("")
				c.ActionErrSig.Set("提交结果未确认，草稿已保留")
				c.refreshSnapshotOnUI()
			})
			return
		}
	}
	if rc.Disposition == session.Rejected {
		c.postUI(func() {
			c.SubmitInFlightSig.Set(false)
			c.NoticeSig.Set("")
			c.ActionErrSig.Set("提交被拒绝：" + reasonOrErr(rc, nil))
			c.refreshSnapshotOnUI()
		})
		return
	}
	c.postUI(func() {
		c.SubmitInFlightSig.Set(false)
		c.NoticeSig.Set("")
		c.ActionErrSig.Set("")
		if clearDraftOnAccept && c.DraftSig.Peek() == submittedDraft {
			c.draftEditing = false
			if c.draftTimer != nil {
				c.draftTimer.Stop()
				c.draftTimer = nil
			}
			c.syncedDraft = ""
			// While DraftSig clears, the submitted files are still in
			// PendingFilesSig; mirror them so the draft watcher recognizes the
			// programmatic clear instead of scheduling a rebroadcast save.
			c.syncedFiles = append([]message.Blob(nil), in.Files...)
			c.DraftSig.Set("")
			c.syncedFiles = nil
			if c.removeSubmittedAttachmentsOnUI(in.Files) {
				// Images attached or still saving after this submission remain local edits.
				c.markLocalDraftChangedOnUI()
			}
		}
		if in.OriginInputID != "" {
			go c.removeStagedWorker(in.OriginInputID)
		}
		c.refreshSnapshotOnUI()
	})
}

func blobListEqual(a, b []message.Blob) bool {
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
		after := func() {
			if c.NoticeSig.Peek() == "正在停止…" {
				c.NoticeSig.Set("")
			}
			c.refreshSnapshotOnUI()
		}
		go c.simpleOpWorker("停止失败：", func(ctx context.Context) error {
			_, err := c.sess.Control().Abort(ctx, rid, session.Interrupt)
			return err
		}, after)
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
	if c.SubmitInFlightSig.Peek() {
		return // first submission still awaiting admission; never duplicate it
	}
	c.SubmitDraft(false)
}

func (c *SessionController) cancelAdmissionWorker(pid message.PromptID) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := c.sess.Control().CancelAdmission(ctx, pid)
	c.postUI(func() {
		c.CancellingAdmissionSig.Set(false)
		if c.NoticeSig.Peek() == "正在取消提交…" {
			c.NoticeSig.Set("")
		}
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
			c.syncedDraft = mergedText
			c.syncedFiles = nil
			c.DraftSig.Set(mergedText)
			c.setPendingFilesOnUI(nil)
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
	if c.snap.State == session.StateRunning || c.snap.State == session.StateWaiting {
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
	go c.submitWorker(in, false, "")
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

func (c *SessionController) SetApprovalMode(mode session.ApprovalMode) {
	go c.simpleOpWorker("保存审批模式失败：", func(ctx context.Context) error {
		_, err := c.sess.Config().SetApprovalMode(ctx, mode)
		return err
	}, func() { c.refreshSnapshotOnUI() })
}

// SetApprovalModeDefault applies mode to this session and, once that is
// durable, persists it as the default for new sessions (Settings → 常规 →
// 审批模式). A failure of the second step keeps the session change and
// reports the error.
func (c *SessionController) SetApprovalModeDefault(mode session.ApprovalMode) {
	go c.simpleOpWorker("保存审批模式失败：", func(ctx context.Context) error {
		if _, err := c.sess.Config().SetApprovalMode(ctx, mode); err != nil {
			return err
		}
		if c.SaveDefaultApproval == nil {
			return nil
		}
		return c.SaveDefaultApproval(ctx, mode)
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
			c.syncedDraft = d.Text
			c.syncedFiles = append([]message.Blob(nil), d.Files...)
			c.DraftSig.Set(d.Text)
			c.setPendingFilesOnUI(d.Files)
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
