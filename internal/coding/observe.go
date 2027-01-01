package coding

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"slices"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

func (c *coordinator) snapshot() session.Snapshot {
	c.refreshModelTargets()
	compactID := ""
	if c.compact != nil {
		compactID = c.compact.id
	}
	v := c.stamp.View
	synced := uint64(c.meta.EntryCount)
	verified := uint64(c.meta.EntryCount)
	written := uint64(c.meta.EntryCount)
	if c.s.opts.ReadOnly {
		verified = uint64(len(c.history))
		written = verified
		synced = 0
	}
	snap := session.Snapshot{
		State: c.state, Stamp: c.stamp, View: v, Leaf: v.Leaf, Revision: v.Revision,
		Verified: verified, Written: written, Synced: synced,
		CWD: c.meta.CWD, ReadOnly: c.s.opts.ReadOnly, WorkspaceID: c.workspaceID,
		WorkspaceEnabled:      c.workspaceEnabled && !c.s.opts.ReadOnly,
		WorkspaceSavedEnabled: c.meta.WorkspaceEnabled, RevocationPending: c.revocationPending,
		ApprovalFloor: c.approvalFloor, ApprovalMode: c.approvalMode,
		Model: c.model, TargetID: c.model.TargetID, TargetConfirmed: c.targetConfirmed,
		TargetChanged:   c.confirmedTargetID != "" && c.confirmedTargetID != c.model.TargetID,
		SummaryTargetID: c.summaryTarget.TargetID, SummaryTargetConfirmed: c.summaryConfirmed,
		CompactID: compactID, Compacting: c.compact != nil,
		Thinking: c.thinking, ConfigRevision: c.configRevision,
		SkillDiagnostics: c.s.skillDiagnostics(),
		Draft:            cloneDraft(c.meta.Draft), Staged: slices.Clone(c.meta.Staged),
		Restores: cloneRestores(c.meta.Restores), Context: c.usage,
		Jobs: c.s.jobSummaries(), PendingJobs: slices.Clone(c.unconsumedJobNotesOnPath()),
	}
	for i := range snap.Staged {
		snap.Staged[i].Files = slices.Clone(snap.Staged[i].Files)
	}
	if c.usage.Known {
		in, out := c.inputTokens, c.outputTokens
		snap.Usage = model.Usage{Input: &in, Output: &out}
	}
	if c.saveErr != nil {
		snap.SaveErr = "save_failed"
	}
	if c.admission != nil {
		snap.Admitting = []message.PromptID{c.admission.ticket.input.ID}
	}
	if n := len(c.finished); n != 0 {
		result := c.finished[n-1].result
		snap.LastRun = &result
	}
	if r := c.active; r != nil {
		snap.Active = slices.Clone(r.cards)
		if ps := r.streamPreviews(); len(ps) > 0 {
			snap.Streams = ps
		}
	}
	if len(c.failed) != 0 {
		snap.FailedStreams = slices.Clone(c.failed)
	}
	for _, q := range c.pending {
		files := append([]message.Blob(nil), q.ticket.input.Files...)
		snap.Pending = append(snap.Pending, session.PendingInput{
			Route: q.ticket.input.Route, Receipt: q.ticket.current, Text: q.record.Text, Files: files, Claimed: q.claiming,
		})
	}
	if c.s.opts.ReadOnly {
		for _, p := range c.meta.Pending {
			snap.Pending = append(snap.Pending, session.PendingInput{
				Route: session.Steer, Text: p.Text, Files: append([]message.Blob(nil), p.Files...),
				Receipt: session.Receipt{InputID: p.InputID, ID: p.Prompt, Disposition: session.Queued, Outcome: session.OutcomePending},
			})
		}
	}
	for _, q := range c.questions {
		snap.Questions = append(snap.Questions, q.interaction)
	}
	slices.SortFunc(snap.Questions, func(a, b session.Interaction) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return snap
}

func cloneDraft(d message.DraftState) message.DraftState {
	d.Files = slices.Clone(d.Files)
	return d
}

func cloneRestores(in []message.RestoreBatch) []message.RestoreBatch {
	if in == nil {
		return nil
	}
	out := make([]message.RestoreBatch, len(in))
	for i, b := range in {
		out[i] = b
		out[i].Items = slices.Clone(b.Items)
		for j := range out[i].Items {
			out[i].Items[j].Files = slices.Clone(out[i].Items[j].Files)
		}
	}
	return out
}

func (s *Session) Snapshot(ctx context.Context) (session.Snapshot, error) {
	return call(ctx, s, func(c *coordinator) (session.Snapshot, error) { return c.snapshot(), nil })
}
func (s *Session) Subscribe(ctx context.Context, after session.Cursor) (session.Subscription, error) {
	return call(ctx, s, func(c *coordinator) (session.Subscription, error) {
		if after.Instance != c.stamp.At.Instance {
			return nil, session.ErrStale
		}
		if after.Seq > c.stamp.At.Seq {
			return nil, session.ErrGap
		}
		return c.log.subscribe(after.Seq)
	})
}

func (c *coordinator) historyEntries(rev uint64) []history.Entry {
	out := make([]history.Entry, rev)
	for i := uint64(0); i < rev; i++ {
		out[i] = history.FromHistoryItem(c.history[i])
	}
	return out
}

func (c *coordinator) token(rev, start, epoch uint64, leaf message.EntryID) string {
	buf := make([]byte, 24, 24+len(leaf)+sha256.Size)
	binary.BigEndian.PutUint64(buf[0:], rev)
	binary.BigEndian.PutUint64(buf[8:], start)
	binary.BigEndian.PutUint64(buf[16:], epoch)
	buf = append(buf, string(leaf)...)
	mac := hmac.New(sha256.New, c.pageKey)
	mac.Write(buf)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(buf))
}

func (c *coordinator) parseToken(token string) (rev, start, epoch uint64, leaf message.EntryID, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) < 24+sha256.Size {
		return 0, 0, 0, "", false
	}
	data := raw[:len(raw)-sha256.Size]
	sig := raw[len(raw)-sha256.Size:]
	mac := hmac.New(sha256.New, c.pageKey)
	mac.Write(data)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return 0, 0, 0, "", false
	}
	rev = binary.BigEndian.Uint64(data[0:])
	start = binary.BigEndian.Uint64(data[8:])
	epoch = binary.BigEndian.Uint64(data[16:])
	leaf = message.EntryID(string(data[24:]))
	return rev, start, epoch, leaf, true
}

func (c *coordinator) viewForPrefix(rev uint64, leaf message.EntryID) (session.ViewID, bool) {
	if rev > c.stamp.View.Revision {
		return session.ViewID{}, false
	}
	view := session.ViewID{Instance: c.stamp.At.Instance, Generation: c.stamp.View.Generation, PathEpoch: c.stamp.View.PathEpoch, Revision: rev, Leaf: leaf}
	if leaf == "" {
		return view, true
	}
	i, ok := c.index[leaf]
	return view, ok && uint64(i) < rev
}

// item projects c.history[i] as of prefix rev. Every field comes from the
// compact index, so an evicted body is the only thing a caller must cold-read.
func (c *coordinator) item(i int, rev uint64, onPath bool) session.HistoryItem {
	e := c.history[i]
	if e.Message != nil {
		m := e.Message.Clone()
		e.Message = &m
	}
	e.Children = c.childCount(e.ID, rev)
	e.OnPath = onPath
	flags := c.cutFlags(i)
	e.CanNavigate, e.CanBranch, e.CanFork = flags&canNavigateFlag != 0, flags&canBranchFlag != 0, flags&canForkFlag != 0
	c.s.bodies.lruTouch(e.ID)
	return e
}

// page captures one prefix page on C. Entries whose bodies were evicted come
// back without a Message; plan tells the caller goroutine what to cold-read.
func (c *coordinator) page(token string, limit int) (session.Page, fillPlan, error) {
	if limit < 1 {
		return session.Page{}, fillPlan{}, session.ErrConflict
	}
	rev, start := c.stamp.View.Revision, uint64(0)
	leaf := c.stamp.View.Leaf
	if token != "" {
		var ok bool
		epoch := uint64(0)
		rev, start, epoch, leaf, ok = c.parseToken(token)
		if !ok || epoch != c.stamp.View.PathEpoch || rev > c.stamp.View.Revision || start >= rev {
			return session.Page{}, fillPlan{}, session.ErrStale
		}
	}
	view, ok := c.viewForPrefix(rev, leaf)
	if !ok {
		return session.Page{}, fillPlan{}, session.ErrStale
	}
	c.syncPath()
	end := min(rev, start+uint64(limit))
	p := session.Page{View: view, Revision: rev, Entries: make([]session.HistoryItem, 0, end-start)}
	var bodyless []message.EntryID
	for i := start; i < end; i++ {
		it := c.item(int(i), rev, c.onPathOf(c.history[i].ID, leaf))
		if it.Message == nil {
			bodyless = append(bodyless, it.ID)
		}
		p.Entries = append(p.Entries, it)
	}
	if end < rev {
		p.Next = c.token(rev, end, c.stamp.View.PathEpoch, leaf)
	}
	return p, c.planFill(bodyless), nil
}

func (s *Session) HistoryEntry(ctx context.Context, v session.ViewID, id message.EntryID) (session.HistoryItem, error) {
	// HistoryEntry shares paging's prefix validation: pure appends are allowed,
	// a cut (PathEpoch) or a generation change is ErrStale and the caller
	// refetches SnapshotPage. The evicted body, if any, is read on the caller
	// goroutine through Reader.ReadRange, never on C.
	type out struct {
		item session.HistoryItem
		plan fillPlan
	}
	r, err := call(ctx, s, func(c *coordinator) (out, error) {
		if v.Instance != c.stamp.At.Instance || v.Generation != c.stamp.View.Generation || v.PathEpoch != c.stamp.View.PathEpoch || v.Revision > c.stamp.View.Revision {
			return out{}, session.ErrStale
		}
		i, ok := c.index[id]
		if !ok || uint64(i) >= v.Revision {
			return out{}, session.ErrStale
		}
		if _, ok := c.viewForPrefix(v.Revision, v.Leaf); !ok {
			return out{}, session.ErrStale
		}
		c.syncPath()
		item := c.item(i, v.Revision, c.onPathOf(id, v.Leaf))
		var plan fillPlan
		if item.Message == nil {
			plan = c.planFill([]message.EntryID{id})
		}
		return out{item: item, plan: plan}, nil
	})
	if err != nil {
		return session.HistoryItem{}, err
	}
	items := []session.HistoryItem{r.item}
	if err := s.completeItems(ctx, r.plan, items); err != nil {
		return session.HistoryItem{}, err
	}
	return items[0], nil
}
func (s *Session) HistoryPage(ctx context.Context, token string, limit int) (session.Page, error) {
	type out struct {
		page session.Page
		plan fillPlan
	}
	r, err := call(ctx, s, func(c *coordinator) (out, error) {
		p, plan, err := c.page(token, limit)
		return out{page: p, plan: plan}, err
	})
	if err != nil {
		return session.Page{}, err
	}
	if err := s.completeItems(ctx, r.plan, r.page.Entries); err != nil {
		return session.Page{}, err
	}
	return r.page, nil
}
func (c *coordinator) historyEvent(e *session.HistoryItem) {
	synced := uint64(c.meta.EntryCount)
	if c.s.opts.ReadOnly {
		synced = 0
	}
	ev := session.HistoryEvent{
		Revision: c.stamp.View.Revision, Written: uint64(c.meta.EntryCount), Verified: uint64(c.meta.EntryCount), Synced: synced,
	}
	if c.saveErr != nil {
		ev.SaveErr = "save_failed"
	}
	if e != nil {
		ev.EntryID, ev.ParentID, ev.Type = e.ID, e.ParentID, e.Type
		ev.Preview = e.Summary
	}
	c.publish(session.EventHistory, ev)
}

func (s *Session) SnapshotPage(ctx context.Context, limit int) (session.Snapshot, session.Page, error) {
	type pair struct {
		snap session.Snapshot
		page session.Page
		plan fillPlan
	}
	p, err := call(ctx, s, func(c *coordinator) (pair, error) {
		page, plan, e := c.page("", limit)
		return pair{snap: c.snapshot(), page: page, plan: plan}, e
	})
	if err != nil {
		return p.snap, p.page, err
	}
	if err := s.completeItems(ctx, p.plan, p.page.Entries); err != nil {
		return session.Snapshot{}, session.Page{}, err
	}
	return p.snap, p.page, nil
}
