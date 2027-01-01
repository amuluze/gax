package coding

import (
	"bytes"
	"context"
	"io"
	"slices"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func (s *Session) Tree() session.Tree              { return s }
func (s *Session) History() session.HistoryControl { return s }

type navReply struct {
	draft session.Draft
	err   error
}

func (s *Session) Navigate(ctx context.Context, cut session.Cut, decision session.DraftDecision) (session.Draft, error) {
	if s.opts.ReadOnly {
		return session.Draft{}, session.ErrReadOnly
	}
	// The cut target's Message is the draft and the new leaf's path is read on
	// C afterwards; evicted bodies along it are cold-read here first (G96).
	if err := s.residentPath(ctx, cut.Entry); err != nil {
		return session.Draft{}, err
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan navReply, error) {
		if c.navInFlight || c.active != nil || c.compact != nil || c.admission != nil || len(c.pending) > 0 || c.writing {
			return nil, session.ErrBusy
		}
		if c.saveErr != nil {
			return nil, session.ErrBusy
		}
		if cut.View != c.stamp.View {
			return nil, session.ErrStale
		}
		entries := c.historyEntries(c.stamp.View.Revision)
		g, err := history.Build(entries)
		if err != nil {
			return nil, err
		}
		resolved, candidateInfo, err := history.ResolveCut(g, c.stamp.View.Leaf, cut.Entry, history.NavigateTarget)
		if err != nil {
			return nil, session.ErrConflict
		}
		if err := validateDraftDecision(c.meta.Draft, decision); err != nil {
			return nil, err
		}
		candidate := session.Draft{Text: candidateInfo.Text, Files: slices.Clone(candidateInfo.Files)}
		capturedView := c.stamp.View
		c.navInFlight = true
		out := make(chan navReply, 1)
		c.enqueueValidatedWrite(nil, func(m *journal.Meta) error {
			if c.stamp.View != capturedView {
				return session.ErrStale
			}
			return validateDraftDecision(m.Draft, decision)
		}, func(m *journal.Meta) {
			next, addStaged := applyDraftDecision(m.Draft, candidate, decision, func() message.InputID {
				return message.InputID(c.s.cfg.NewID("input"))
			})
			if addStaged != nil {
				m.Staged = append(m.Staged, *addStaged)
			}
			m.Draft = next
			m.Leaf = resolved
		}, false, true, func(c *coordinator, err error) {
			c.navInFlight = false
			if err != nil {
				out <- navReply{err: err}
				return
			}
			c.stamp.View.Leaf = resolved
			c.stamp.View.PathEpoch++
			c.failed = nil
			c.inboxEvent()
			c.publish(session.EventView, session.ViewEvent{Reason: "navigate"})
			out <- navReply{draft: session.Draft{Text: candidate.Text, Files: slices.Clone(candidate.Files)}}
		})
		return out, nil
	})
	if err != nil {
		return session.Draft{}, err
	}
	select {
	case r := <-ch:
		return r.draft, r.err
	case <-ctx.Done():
		return session.Draft{}, ctx.Err()
	}
}

func validateDraftDecision(d message.DraftState, dec session.DraftDecision) error {
	if d.Revision != dec.ExpectedRevision {
		return session.ErrConflict
	}
	switch dec.Action {
	case "preserve", "stage", "replace":
		return nil
	case "":
		if d.Text == "" && len(d.Files) == 0 {
			return nil
		}
	}
	return session.ErrConflict
}

func applyDraftDecision(d message.DraftState, candidate session.Draft, dec session.DraftDecision, newID func() message.InputID) (message.DraftState, *message.StagedInput) {
	action := dec.Action
	if action == "" {
		action = "preserve"
	}
	if action == "preserve" {
		return d, nil
	}
	var staged *message.StagedInput
	if action == "stage" && (d.Text != "" || len(d.Files) > 0) {
		s := message.StagedInput{InputID: newID(), Text: d.Text, Files: slices.Clone(d.Files), Revision: 1}
		staged = &s
	}
	next := message.DraftState{Text: candidate.Text, Files: slices.Clone(candidate.Files), Revision: d.Revision}
	if next.Text != d.Text || !sameBlobs(next.Files, d.Files) {
		next.Revision = d.Revision + 1
	}
	return next, staged
}

type treeCapture struct {
	meta     journal.Meta
	view     session.ViewID
	approval session.ApprovalMode
	// approvalOverride is the source session's per-open OpenOptions selection.
	approvalOverride session.ApprovalMode
	entries          []history.Entry
	copyItems        []history.Entry
	leaf             message.EntryID
	draft            session.Draft
	candidate        session.Draft
	interactive      bool
}

func (s *Session) captureForTree(ctx context.Context, cut *session.Cut, kind history.CutKind) (treeCapture, error) {
	return call(ctx, s, func(c *coordinator) (treeCapture, error) {
		if c.s.opts.ReadOnly {
			return treeCapture{}, session.ErrReadOnly
		}
		if c.active != nil || c.compact != nil || c.admission != nil || len(c.pending) > 0 || c.navInFlight || c.writing || len(c.writeQueue) != 0 || len(c.drainQueue) != 0 || c.saveErr != nil {
			return treeCapture{}, session.ErrBusy
		}
		all := c.historyEntries(c.stamp.View.Revision)
		g, err := history.Build(all)
		if err != nil {
			return treeCapture{}, err
		}
		captured := treeCapture{
			// The copy inherits the stored selection and the per-open override
			// separately; only the former is persisted in the new Meta.
			meta: cloneMeta(c.meta), view: c.stamp.View,
			approval: session.ApprovalMode(c.meta.ApprovalMode), approvalOverride: c.approvalOverride,
			entries: all, interactive: c.opts.Interactive,
		}
		if kind == 0 {
			// Full-tree Fork preserves every physical entry and the current leaf.
			captured.leaf = c.stamp.View.Leaf
			if captured.leaf != "" {
				if _, _, err := history.ResolveCut(g, captured.leaf, captured.leaf, history.ForkTarget); err != nil {
					return treeCapture{}, session.ErrConflict
				}
			}
			captured.copyItems = slices.Clone(all)
			return captured, nil
		}
		if cut == nil {
			return treeCapture{}, session.ErrConflict
		}
		if cut.View != c.stamp.View {
			return treeCapture{}, session.ErrStale
		}
		resolved, candidateInfo, err := history.ResolveCut(g, c.stamp.View.Leaf, cut.Entry, kind)
		if err != nil {
			return treeCapture{}, session.ErrConflict
		}
		captured.leaf = resolved
		base := g.Path(resolved)
		captured.copyItems = slices.Clone(base)
		included := make(map[message.EntryID]bool, len(base))
		for _, e := range base {
			included[e.ID] = true
		}
		// Private verification, late-evidence and write-intent notes travel with
		// their copied target or batch, keeping their full persisted payload.
		batchIncluded := map[uint64]bool{}
		for _, b := range base {
			batchIncluded[b.Batch] = true
		}
		for _, e := range all {
			orig := e
			if rich, ok := c.richEntries[e.ID]; ok {
				orig = rich
			}
			var target message.EntryID
			switch {
			case orig.Verification != nil && included[orig.Verification.Target]:
				target = orig.Verification.Target
			case orig.Source == "late_evidence" && (included[orig.EvidenceTarget] || (orig.Evidence != nil && included[orig.Evidence.Target])):
				if orig.EvidenceTarget != "" {
					target = orig.EvidenceTarget
				} else {
					target = orig.Evidence.Target
				}
			case orig.Source == "write_intent" && orig.WriteIntent != nil && batchIncluded[orig.WriteIntent.Batch]:
				target = orig.ParentID
			default:
				continue
			}
			if included[orig.ID] {
				continue
			}
			copied := orig
			if target != "" {
				copied.ParentID = target
			}
			copied.Advance = false
			captured.copyItems = append(captured.copyItems, copied)
			included[copied.ID] = true
		}
		captured.candidate = session.Draft{Text: candidateInfo.Text, Files: slices.Clone(candidateInfo.Files)}
		if kind == history.BranchTarget {
			captured.draft = captured.candidate
		}
		return captured, nil
	})
}

func (s *Session) Branch(ctx context.Context, cut session.Cut) (session.Session, session.Draft, error) {
	if s.opts.ReadOnly {
		return nil, session.Draft{}, session.ErrReadOnly
	}
	if err := s.residentPath(ctx, cut.Entry); err != nil {
		return nil, session.Draft{}, err
	}
	capture, err := s.captureForTree(ctx, &cut, history.BranchTarget)
	if err != nil {
		return nil, session.Draft{}, err
	}
	if capture.copyItems, err = s.fillEntries(ctx, capture.copyItems); err != nil {
		return nil, session.Draft{}, err
	}
	target, err := createTreeCopy(ctx, s.cfg, capture, capture.meta.CWD)
	if err != nil {
		return nil, session.Draft{}, err
	}
	return target, session.Draft{Text: capture.draft.Text, Files: slices.Clone(capture.draft.Files)}, nil
}

func (s *Session) Fork(ctx context.Context, cut *session.Cut) (session.Session, error) {
	if s.opts.ReadOnly {
		return nil, session.ErrReadOnly
	}
	if cut != nil {
		if err := s.residentPath(ctx, cut.Entry); err != nil {
			return nil, err
		}
	}
	capture, err := s.captureForTree(ctx, cut, forkKind(cut != nil))
	if err != nil {
		return nil, err
	}
	// A full copy includes off-path history: its evicted bodies are cold-read
	// into the copy only, never into the cache.
	if capture.copyItems, err = s.fillEntries(ctx, capture.copyItems); err != nil {
		return nil, err
	}
	return createTreeCopy(ctx, s.cfg, capture, capture.meta.CWD)
}

func forkKind(point bool) history.CutKind {
	if point {
		return history.ForkTarget
	}
	return 0
}

func createTreeCopy(ctx context.Context, cfg Config, src treeCapture, cwd string) (*Session, error) {
	now := cfg.Now().UTC()
	id := message.SessionID(cfg.NewID("session"))
	gen := cfg.NewID("generation")
	store := cfg.Store
	guard, err := store.Guard(ctx, id, true)
	if err != nil {
		return nil, err
	}
	manifestRev := uint64(0)
	published := false
	var writer journal.Writer
	cleanup := func() {
		if published || guard == nil {
			return
		}
		if writer != nil {
			_ = writer.Close()
			writer = nil
		}
		cleanupUnpublished(cfg, id, guard)
		guard = nil
	}
	defer cleanup()

	manifest := journal.Manifest{Session: id, State: journal.Creating}
	manifestRev, err = cfg.Meta.SaveManifest(context.Background(), 0, manifest)
	if err != nil {
		return nil, err
	}
	hdr, err := history.NewHeader(string(id), gen, cwd, now)
	if err != nil {
		return nil, err
	}
	hdr = append(hdr, '\n')
	writer, err = store.Create(context.Background(), id, hdr)
	if err != nil {
		return nil, err
	}
	pos := journal.Position{Generation: gen, Offset: int64(len(hdr))}

	// Publish every referenced Blob before any log or Meta reference to it.
	blobs := blobsForCopy(src.copyItems, src.draft.Files, src.candidate.Files)
	for _, b := range blobs {
		stream, err := cfg.Blobs.OpenBlob(ctx, src.meta.Session, b)
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(stream)
		closeErr := stream.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if _, err := cfg.Blobs.Put(context.Background(), id, b.MediaType, bytes.NewReader(data)); err != nil {
			return nil, err
		}
	}
	for _, e := range src.copyItems {
		line, err := history.EncodeEntry(e)
		if err != nil {
			return nil, err
		}
		line = append(line, '\n')
		next, err := writer.Append(context.Background(), pos, line)
		if err != nil {
			return nil, err
		}
		pos = next
	}
	if err := writer.Sync(context.Background(), pos); err != nil {
		return nil, err
	}
	policy := configPolicy{}
	if !cfg.Offline {
		policy, err = loadConfig(cfg.GlobalConfig, cwd)
		if err != nil {
			return nil, err
		}
	}
	// An empty stored selection stays empty so the copy keeps following the
	// layered default; an invalid or too-wide one is backfilled to the floor.
	mode := src.approval
	floor := combineFloor(cfg.ApprovalFloor, policy.floor)
	if mode != "" && (!validMode(mode) || approvalStrict(mode) < approvalStrict(floor)) {
		mode = floor
	}
	draftState := message.DraftState{Text: src.draft.Text, Files: slices.Clone(src.draft.Files)}
	if draftState.Text != "" || len(draftState.Files) > 0 {
		draftState.Revision = 1
	}
	meta := journal.Meta{
		Session: id, CWD: cwd, WorkspaceID: canonicalWorkspace(cwd),
		Position: pos, Leaf: src.leaf, Title: src.meta.Title, EntryCount: len(src.copyItems),
		ModelProvider: src.meta.ModelProvider, ModelID: src.meta.ModelID,
		ThinkingLevel: src.meta.ThinkingLevel, ThinkingBudgetTokens: src.meta.ThinkingBudgetTokens,
		ApprovalMode: string(mode), Draft: draftState,
		CreatedAt: now, UpdatedAt: now,
	}
	meta.MetaCASRevision, err = cfg.Meta.SaveMeta(context.Background(), 0, meta)
	if err != nil {
		return nil, err
	}
	manifest.State = journal.Ready
	manifestRev, err = cfg.Meta.SaveManifest(context.Background(), manifestRev, manifest)
	if err != nil {
		return nil, err
	}
	published = true
	_ = guard.Close()
	guard = nil
	shared, err := store.Guard(ctx, id, false)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	return assembleSession(cfg, OpenOptions{CWD: cwd, Interactive: src.interactive, ApprovalMode: src.approvalOverride}, openAssembly{
		meta: meta, manifest: manifest, entries: src.copyItems, leaf: src.leaf, pos: pos, lease: writer,
		guard: shared, policy: policy,
	})
}

func cleanupUnpublished(cfg Config, id message.SessionID, heldGuard io.Closer) {
	m, err := cfg.Meta.LoadManifest(context.Background(), id)
	if err == nil && m.State != journal.Deleted {
		m.State = journal.Deleting
		_, _ = cfg.Meta.SaveManifest(context.Background(), m.Revision, m)
	}
	if heldGuard != nil {
		_ = heldGuard.Close()
	}
	excl, err := cfg.Store.Guard(context.Background(), id, true)
	if err != nil {
		return
	}
	defer excl.Close()
	if err := cfg.Blobs.DeleteBlobs(context.Background(), id); err != nil {
		return
	}
	if err := cfg.Meta.DeleteMeta(context.Background(), id); err != nil {
		return
	}
	if err := cfg.Store.Delete(context.Background(), id); err != nil {
		return
	}
	if cur, err := cfg.Meta.LoadManifest(context.Background(), id); err == nil && cur.State != journal.Deleted {
		cur.State = journal.Deleted
		_, _ = cfg.Meta.SaveManifest(context.Background(), cur.Revision, cur)
	}
}

func blobsForCopy(entries []history.Entry, extra ...[]message.Blob) []message.Blob {
	seen := make(map[string]message.Blob)
	add := func(b message.Blob) { seen[b.ID] = b }
	for _, list := range extra {
		for _, b := range list {
			add(b)
		}
	}
	for _, e := range entries {
		for _, b := range privateEntryBlobs(e) {
			add(b)
		}
		if e.Message == nil {
			continue
		}
		for _, part := range e.Message.Parts {
			switch v := part.(type) {
			case message.Attachment:
				add(v.Ref)
			case message.Result:
				for _, im := range v.Images {
					add(im.Ref)
				}
				for _, a := range v.Artifacts {
					add(a)
				}
				if v.RawBlob != nil {
					add(*v.RawBlob)
				}
			}
		}
	}
	out := make([]message.Blob, 0, len(seen))
	for _, b := range seen {
		out = append(out, b)
	}
	return out
}
