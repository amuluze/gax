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
	if rev > c.stamp.View.Revision || leaf == "" {
		return session.ViewID{Instance: c.stamp.At.Instance, Generation: c.stamp.View.Generation, PathEpoch: c.stamp.View.PathEpoch, Revision: rev, Leaf: leaf}, leaf == ""
	}
	for i := uint64(0); i < rev; i++ {
		if c.history[i].ID == leaf {
			return session.ViewID{Instance: c.stamp.At.Instance, Generation: c.stamp.View.Generation, PathEpoch: c.stamp.View.PathEpoch, Revision: rev, Leaf: leaf}, true
		}
	}
	return session.ViewID{}, false
}

func (c *coordinator) item(i int, view session.ViewID, g *history.Graph, path map[message.EntryID]bool) session.HistoryItem {
	e := c.history[i]
	if e.Message != nil {
		m := e.Message.Clone()
		e.Message = &m
	}
	e.Children = 0
	for j := 0; j < int(view.Revision); j++ {
		if c.history[j].Advance && c.history[j].ParentID == e.ID {
			e.Children++
		}
	}
	e.OnPath = path[e.ID]
	if g != nil {
		_, _, eErr := history.ResolveCut(g, view.Leaf, e.ID, history.NavigateTarget)
		e.CanNavigate = eErr == nil
		_, _, bErr := history.ResolveCut(g, view.Leaf, e.ID, history.BranchTarget)
		e.CanBranch = bErr == nil
		_, _, fErr := history.ResolveCut(g, view.Leaf, e.ID, history.ForkTarget)
		e.CanFork = fErr == nil
	}
	return e
}

func pathIDs(g *history.Graph, leaf message.EntryID) map[message.EntryID]bool {
	out := make(map[message.EntryID]bool)
	for _, e := range g.Path(leaf) {
		out[e.ID] = true
	}
	return out
}

func (c *coordinator) page(token string, limit int) (session.Page, error) {
	if limit < 1 {
		return session.Page{}, session.ErrConflict
	}
	rev, start := c.stamp.View.Revision, uint64(0)
	leaf := c.stamp.View.Leaf
	if token != "" {
		var ok bool
		epoch := uint64(0)
		rev, start, epoch, leaf, ok = c.parseToken(token)
		if !ok || epoch != c.stamp.View.PathEpoch || rev > c.stamp.View.Revision || start >= rev {
			return session.Page{}, session.ErrStale
		}
	}
	view, ok := c.viewForPrefix(rev, leaf)
	if !ok {
		return session.Page{}, session.ErrStale
	}
	entries := c.historyEntries(rev)
	g, err := history.Build(entries)
	if err != nil {
		return session.Page{}, err
	}
	path := pathIDs(g, leaf)
	end := min(rev, start+uint64(limit))
	p := session.Page{View: view, Revision: rev, Entries: make([]session.HistoryItem, 0, end-start)}
	for i := start; i < end; i++ {
		p.Entries = append(p.Entries, c.item(int(i), view, g, path))
	}
	if end < rev {
		p.Next = c.token(rev, end, c.stamp.View.PathEpoch, leaf)
	}
	return p, nil
}

func (s *Session) HistoryEntry(ctx context.Context, v session.ViewID, id message.EntryID) (session.HistoryItem, error) {
	return call(ctx, s, func(c *coordinator) (session.HistoryItem, error) {
		if v.Instance != c.stamp.At.Instance || v.Generation != c.stamp.View.Generation || v.PathEpoch != c.stamp.View.PathEpoch || v.Revision > c.stamp.View.Revision {
			return session.HistoryItem{}, session.ErrStale
		}
		i, ok := c.index[id]
		if !ok || uint64(i) >= v.Revision {
			return session.HistoryItem{}, session.ErrStale
		}
		if _, ok := c.viewForPrefix(v.Revision, v.Leaf); !ok {
			return session.HistoryItem{}, session.ErrStale
		}
		entries := c.historyEntries(v.Revision)
		g, err := history.Build(entries)
		if err != nil {
			return session.HistoryItem{}, err
		}
		return c.item(i, v, g, pathIDs(g, v.Leaf)), nil
	})
}
func (s *Session) HistoryPage(ctx context.Context, token string, limit int) (session.Page, error) {
	return call(ctx, s, func(c *coordinator) (session.Page, error) { return c.page(token, limit) })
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
	}
	p, err := call(ctx, s, func(c *coordinator) (pair, error) { page, e := c.page("", limit); return pair{c.snapshot(), page}, e })
	return p.snap, p.page, err
}
