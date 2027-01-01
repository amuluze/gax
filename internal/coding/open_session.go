package coding

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/model"
	"github.com/amu/gax/sdk/session"
)

type corruptBackupper interface {
	BackupCorrupt(context.Context, message.SessionID, []byte) (string, error)
}

func normalizeOpenConfig(cfg Config) (Config, error) {
	if cfg.Store == nil || cfg.Runs == nil || cfg.Loop.Provider == nil || cfg.Now == nil || cfg.NewID == nil {
		return cfg, session.ErrUnsupported
	}
	if cfg.Meta == nil {
		if m, ok := cfg.Store.(journal.MetaStore); ok {
			cfg.Meta = m
		} else {
			return cfg, session.ErrUnsupported
		}
	}
	if cfg.Blobs == nil {
		if b, ok := cfg.Store.(journal.BlobStore); ok {
			cfg.Blobs = b
		} else {
			return cfg, session.ErrUnsupported
		}
	}
	if cfg.DefaultModel.Provider == "" || cfg.DefaultModel.Model == "" {
		cfg.DefaultModel = session.ModelSelection{Provider: "demo", Model: "offline", TargetID: "demo/offline"}
	}
	if cfg.DefaultModel.TargetID == "" {
		cfg.DefaultModel.TargetID = cfg.DefaultModel.Provider + "/" + cfg.DefaultModel.Model
	}
	if len(cfg.Models) == 0 {
		cfg.Models = []session.ModelSelection{cfg.DefaultModel}
	}
	if cfg.ApprovalFloor == "" {
		cfg.ApprovalFloor = session.ApprovalYolo
	}
	if cfg.ApprovalTimeout <= 0 {
		cfg.ApprovalTimeout = 5 * time.Minute
	}
	if cfg.MaxNoProgress < 0 {
		return cfg, session.ErrUnsupported
	}
	if cfg.MaxNoProgress == 0 {
		cfg.MaxNoProgress = 3
	}
	if err := validateMode(cfg.ApprovalFloor); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func openResumed(ctx context.Context, cfg Config, params OpenOptions, onClose func(message.SessionID)) (*Session, error) {
	if params.Resume == "" {
		return nil, session.ErrConflict
	}
	cfg, err := normalizeOpenConfig(cfg)
	if err != nil {
		return nil, err
	}
	id := params.Resume
	manifest, err := cfg.Meta.LoadManifest(ctx, id)
	if err != nil {
		return nil, err
	}
	switch manifest.State {
	case journal.Ready:
	case journal.Deleting, journal.Creating:
		return nil, session.ErrBusy
	default:
		return nil, journal.ErrNotFound
	}

	guard, err := cfg.Store.Guard(ctx, id, false)
	if err != nil {
		return nil, mapResumeError(err)
	}
	var lease journal.Writer
	if !params.ReadOnly {
		lease, err = cfg.Store.Acquire(ctx, id)
		if err != nil {
			guard.Close()
			return nil, mapResumeError(err)
		}
	}

	var m journal.Meta
	var data []byte
	var snapPos journal.Position
	if params.ReadOnly {
		ok := false
		for attempt := 0; attempt < 3 && !ok; attempt++ {
			mA, e := cfg.Meta.LoadMeta(ctx, id)
			manA, e2 := cfg.Meta.LoadManifest(ctx, id)
			if e != nil || e2 != nil {
				err = errors.Join(e, e2)
				break
			}
			reader, e := cfg.Store.Open(ctx, id)
			if e != nil {
				err = e
				break
			}
			stream, pos, e := reader.Snapshot(ctx)
			if e == nil {
				data, e = io.ReadAll(stream)
			}
			if stream != nil {
				_ = stream.Close()
			}
			_ = reader.Close()
			mB, e3 := cfg.Meta.LoadMeta(ctx, id)
			manB, e4 := cfg.Meta.LoadManifest(ctx, id)
			if e != nil || e3 != nil || e4 != nil {
				err = errors.Join(e, e3, e4)
				break
			}
			snapPos = pos
			if manA.Revision == manB.Revision && manA.State == journal.Ready && manB.State == journal.Ready &&
				mA.MetaCASRevision == mB.MetaCASRevision && mA.Position.Generation == mB.Position.Generation &&
				pos.Generation == mB.Position.Generation && mB.Position.Offset <= pos.Offset {
				m = mB
				ok = true
			}
		}
		if !ok {
			guard.Close()
			if err != nil {
				return nil, err
			}
			return nil, session.ErrReadConflict
		}
	} else {
		m, err = cfg.Meta.LoadMeta(ctx, id)
		if err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
		// 可写 Resume 允许省略 CWD：按 ID 读取绑定目录并验证其目录身份。
		cwdMatch := params.CWD == "" || sameCleanPath(params.CWD, m.CWD)
		if cfg.Offline && params.CWD != "" {
			cwdMatch = filepath.Clean(params.CWD) == filepath.Clean(m.CWD)
		}
		if m.CWD == "" || !cwdMatch {
			lease.Close()
			guard.Close()
			return nil, session.ErrWorkspaceChanged
		}
		if !cfg.Offline {
			info, statErr := os.Stat(m.CWD)
			if statErr != nil || !info.IsDir() || canonicalWorkspace(m.CWD) != m.WorkspaceID {
				lease.Close()
				guard.Close()
				return nil, session.ErrWorkspaceChanged
			}
		}
		var reader journal.Reader = lease
		stream, pos, e := reader.Snapshot(ctx)
		if e != nil {
			err = e
		} else {
			snapPos = pos
			data, err = io.ReadAll(stream)
			_ = stream.Close()
		}
		if err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
	}

	hdr, entries, badOffset, err := history.DecodeLines(bytes.NewReader(data))
	if err != nil || hdr.Session != id {
		if err == nil {
			err = session.ErrConflict
		}
		if lease != nil {
			lease.Close()
		}
		guard.Close()
		return nil, err
	}
	validEnd := badOffset
	if validEnd > int64(len(data)) {
		validEnd = int64(len(data))
	}
	bounds := prefixBoundaries(data, validEnd)
	if len(bounds)-1 != len(entries) {
		if lease != nil {
			lease.Close()
		}
		guard.Close()
		return nil, session.ErrConflict
	}

	var leaf message.EntryID
	metaDirty := false
	count, anchored := prefixCountAt(bounds, m.Position.Offset)
	if m.Position.Generation == hdr.Generation && anchored && leafInPrefix(entries[:count], m.Leaf) {
		leaf = replayFrom(entries, count, m.Leaf)
	} else if hdr.HasRecovery && hdr.RecoveryCount >= 0 && hdr.RecoveryCount <= len(entries) && leafInPrefix(entries[:hdr.RecoveryCount], hdr.RecoveryLeaf) {
		leaf = replayFrom(entries, hdr.RecoveryCount, hdr.RecoveryLeaf)
		metaDirty = true
	} else if params.ReadOnly {
		leaf = replayFrom(entries, 0, "")
	} else {
		// Writable Open never guesses a leaf when neither Meta nor Header anchor
		// is usable.
		lease.Close()
		guard.Close()
		return nil, session.ErrConflict
	}

	pos := journal.Position{Generation: hdr.Generation, Offset: validEnd}
	if params.ReadOnly {
		// Read-only never Syncs, repairs or writes state. It retains the full
		// valid prefix and only displays its durable items.
		return assembleSession(cfg, params, openAssembly{
			meta: m, manifest: manifest, entries: entries, leaf: leaf, pos: pos, bounds: bounds, guard: guard, onClose: onClose,
		})
	}

	if err := lease.Sync(ctx, pos); err != nil {
		lease.Close()
		guard.Close()
		return nil, err
	}

	missing, err := history.MissingToolResults(entries, leaf, leaf, func() message.EntryID {
		return message.EntryID(cfg.NewID("entry"))
	}, cfg.Now)
	if err != nil {
		lease.Close()
		guard.Close()
		return nil, err
	}
	needsReplace := validEnd < snapPos.Offset || len(missing) > 0
	if needsReplace {
		if validEnd < snapPos.Offset {
			backup, ok := cfg.Store.(corruptBackupper)
			if !ok {
				lease.Close()
				guard.Close()
				return nil, session.ErrUnsupported
			}
			if _, err := backup.BackupCorrupt(context.Background(), id, data); err != nil {
				lease.Close()
				guard.Close()
				return nil, err
			}
		}
		replacementHeader := hdr
		replacementHeader.Generation = cfg.NewID("generation")
		replacementHeader.RecoveryLeaf = leaf
		replacementHeader.RecoveryCount = len(entries)
		replacementHeader.HasRecovery = true
		all := append(append([]history.Entry(nil), entries...), missing...)
		full, err := history.EncodeFull(replacementHeader, all)
		if err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
		// Conditional position names the physical tail present when the
		// snapshot was captured, not the trimmed valid end.
		replaceExpected := journal.Position{Generation: hdr.Generation, Offset: snapPos.Offset}
		newPos, err := lease.Replace(ctx, replaceExpected, bytes.NewReader(full))
		if err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
		if err := lease.Sync(ctx, newPos); err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
		if len(missing) > 0 {
			leaf = missing[len(missing)-1].ID
		}
		entries = all
		pos = newPos
		// The replacement file is re-encoded: line positions restart from its
		// own header in the new generation.
		bounds = prefixBoundaries(full, int64(len(full)))
		metaDirty = true
	}

	_, unmatched, err := history.ReconcilePending(entries, m.Pending)
	if err != nil {
		lease.Close()
		guard.Close()
		return nil, err
	}
	sort.SliceStable(unmatched, func(i, j int) bool { return unmatched[i].Order < unmatched[j].Order })
	nextMeta := cloneMeta(m)
	nextMeta.Position = pos
	nextMeta.Leaf = leaf
	nextMeta.EntryCount = len(entries)
	if len(unmatched) > 0 || len(m.Pending) != len(unmatched) {
		for _, p := range unmatched {
			nextMeta.Staged = append(nextMeta.Staged, message.StagedInput{
				InputID: p.InputID, OriginPromptID: p.Prompt, Text: p.Text,
				Files: append([]message.Blob(nil), p.Files...), Revision: 1,
			})
		}
		nextMeta.Pending = nil
		metaDirty = true
	}
	if nextMeta.EntryCount != m.EntryCount || nextMeta.Leaf != m.Leaf || nextMeta.Position != m.Position {
		metaDirty = true
	}
	if metaDirty {
		rev, err := cfg.Meta.SaveMeta(context.Background(), m.MetaCASRevision, nextMeta)
		if err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
		nextMeta.MetaCASRevision = rev
	}
	var policy configPolicy
	if !cfg.Offline {
		policy, err = loadConfig(nextMeta.CWD)
		if err != nil {
			lease.Close()
			guard.Close()
			return nil, err
		}
	}
	_, cleanClaims := reconstructJobSummaries(entries, manifest, cfg.Now().UTC(), id)
	if err := cleanManifestOrphanClaims(ctx, cfg.Meta, id, cleanClaims); err != nil {
		lease.Close()
		guard.Close()
		return nil, err
	}
	if updated, mErr := cfg.Meta.LoadManifest(ctx, id); mErr == nil {
		manifest = updated
	}
	if params.CWD == "" {
		params.CWD = nextMeta.CWD
	}
	return assembleSession(cfg, params, openAssembly{
		meta: nextMeta, manifest: manifest, entries: entries, leaf: leaf, pos: pos, bounds: bounds, lease: lease, guard: guard,
		policy: policy, onClose: onClose,
	})
}

func mapResumeError(err error) error {
	if errors.Is(err, journal.ErrLeaseBusy) {
		return session.ErrBusy
	}
	return err
}

func prefixBoundaries(data []byte, validEnd int64) []int64 {
	if validEnd <= 0 {
		return nil
	}
	nl := bytes.IndexByte(data[:validEnd], '\n')
	if nl < 0 {
		return nil
	}
	out := []int64{int64(nl + 1)}
	pos := nl + 1
	for int64(pos) < validEnd {
		nl := bytes.IndexByte(data[pos:validEnd], '\n')
		if nl < 0 {
			break
		}
		pos += nl + 1
		out = append(out, int64(pos))
	}
	return out
}

func prefixCountAt(bounds []int64, offset int64) (int, bool) {
	for i, v := range bounds {
		if v == offset {
			return i, true
		}
	}
	return 0, false
}

func leafInPrefix(entries []history.Entry, leaf message.EntryID) bool {
	if leaf == "" {
		return true
	}
	g, err := history.Build(entries)
	if err != nil {
		return false
	}
	path := g.Path(leaf)
	if len(path) == 0 || path[len(path)-1].ID != leaf {
		return false
	}
	for _, e := range path {
		if !e.Advance {
			return false
		}
	}
	return true
}

func replayFrom(entries []history.Entry, start int, initial message.EntryID) message.EntryID {
	if start < 0 {
		start = 0
	}
	leaf := initial
	for _, e := range entries[start:] {
		if e.Advance && e.ParentID == leaf {
			leaf = e.ID
		}
	}
	return leaf
}

type openAssembly struct {
	meta     journal.Meta
	manifest journal.Manifest
	entries  []history.Entry
	leaf     message.EntryID
	pos      journal.Position
	// bounds are the persisted line ends of entries in pos.Generation: the
	// header end, then each entry's end, so entry k spans [bounds[k],
	// bounds[k+1]). nil leaves the prefix unlocated (never evicted).
	bounds  []int64
	lease   journal.Writer
	reader  journal.Reader
	guard   io.Closer
	policy  configPolicy
	onClose func(message.SessionID)
}

func assembleSession(cfg Config, params OpenOptions, a openAssembly) (*Session, error) {
	s := &Session{
		id: a.meta.Session, cfg: cfg, opts: params,
		tickets: make(map[message.PromptID]*ticket), slots: make(chan struct{}, 64), ordinary: make(chan *ticket, 64),
		priority: make(chan command), dispose: make(chan struct{}), done: make(chan struct{}),
		writes: make(chan writeIntent, 1), writerDone: make(chan struct{}), blobs: make(map[string]message.Blob),
	}
	instance := cfg.NewID("instance")
	c := &coordinator{
		s: s, opts: params, meta: a.meta, manifest: a.manifest, index: make(map[message.EntryID]int),
		state: session.StateIdle,
		stamp: session.Stamp{Session: s.id, At: session.Cursor{Instance: instance}, View: session.ViewID{
			Instance: instance, Generation: a.pos.Generation, Revision: uint64(len(a.entries)), Leaf: a.leaf,
		}},
		settled: &settlement{done: make(chan struct{})}, workspaceID: a.meta.WorkspaceID,
		approvalFloor: combineFloor(cfg.ApprovalFloor, a.policy.floor), configDeny: append([]string(nil), a.policy.denyPaths...),
		questions: make(map[string]*question), nextOrder: make(map[message.EntryID]uint64), configRevision: 1,
	}
	c.approvalMode = stricterApproval(session.ApprovalWrite, c.approvalFloor)
	if a.meta.ApprovalMode != "" && validMode(session.ApprovalMode(a.meta.ApprovalMode)) {
		c.approvalMode = stricterApproval(session.ApprovalMode(a.meta.ApprovalMode), c.approvalFloor)
	}
	c.confirmedTargetID = a.meta.ConfirmedTargetID
	c.confirmedSummaryTargetID = a.meta.ConfirmedSummaryTargetID
	c.model = session.ModelSelection{Provider: a.meta.ModelProvider, Model: a.meta.ModelID}
	if c.model.Provider == "" || c.model.Model == "" {
		c.model = cfg.DefaultModel
	}
	if params.Model != "" {
		if sel, ok := parseModelRef(params.Model); ok {
			c.model = session.ModelSelection{Provider: sel.Provider, Model: sel.Model}
		}
	}
	c.thinking = modelThinking(a.meta)
	c.summaryTarget = c.model
	c.summarySameAsMain = true
	if params.SummaryModel != "" {
		if sel, ok := parseModelRef(params.SummaryModel); ok {
			c.summaryTarget = session.ModelSelection{Provider: sel.Provider, Model: sel.Model}
			c.summarySameAsMain = c.summaryTarget.Provider == c.model.Provider && c.summaryTarget.Model == c.model.Model
		}
	}
	c.refreshModelTargets()
	if c.model.Provider != "demo" && !c.fromCatalogSelection(c.model.Provider, c.model.Model) && a.meta.ConfirmedTargetID == "" {
		c.targetConfirmed = false
	}
	if a.manifest.DenyExecution {
		c.revocationPending = true
	}
	for k, e := range a.entries {
		if e.Batch > c.toolBatch {
			c.toolBatch = e.Batch
		}
		item := e.ToHistoryItem()
		c.index[item.ID] = len(c.history)
		c.history = append(c.history, item)
		if a.bounds != nil {
			// The persisted prefix is confirmed: located entries are evictable
			// once off the active path (G96).
			c.s.bodies.locate(item.ID, bodyLocation{
				pos:     journal.Position{Generation: a.pos.Generation, Offset: a.bounds[k]},
				length:  a.bounds[k+1] - a.bounds[k],
				hasBody: item.Message != nil,
			})
		}
	}
	for _, b := range metaAndHistoryBlobs(a.meta, c.history) {
		s.blobs[b.ID] = b
	}
	s.setupRuntimeServices(&cfg)
	s.cfg = cfg
	c.initJobTracking(cfg, a.entries, a.manifest)
	registry, err := s.buildToolRegistry(ctxForAssembly(), cfg, a.policy.denyPaths)
	if err != nil {
		if a.lease != nil {
			a.lease.Close()
		}
		if a.reader != nil {
			a.reader.Close()
		}
		a.guard.Close()
		return nil, err
	}
	c.tools = registry
	c.pageKey = make([]byte, 32)
	if _, err := rand.Read(c.pageKey); err != nil {
		registry.Close(context.Background())
		if a.lease != nil {
			a.lease.Close()
		}
		if a.reader != nil {
			a.reader.Close()
		}
		a.guard.Close()
		return nil, err
	}
	if err := s.initExtensions(cfg, a.meta.CWD); err != nil {
		registry.Close(context.Background())
		if a.lease != nil {
			a.lease.Close()
		}
		if a.reader != nil {
			a.reader.Close()
		}
		a.guard.Close()
		return nil, err
	}
	s.reloadProjectNotes(a.meta.CWD, a.policy.denyPaths)
	s.openColdIndex()
	w := &storage{db: cfg.Meta, lease: a.lease, reader: a.reader, pos: a.pos, guard: a.guard}
	go w.run(s)
	go c.serve(a.onClose)
	if cfg.OnOpen != nil {
		cfg.OnOpen(s)
	}
	return s, nil
}

func ctxForAssembly() context.Context { return context.Background() }

func parseModelRef(raw string) (session.ModelSelection, bool) {
	i := strings.IndexByte(raw, '/')
	if i <= 0 || i == len(raw)-1 {
		return session.ModelSelection{}, false
	}
	p, m := raw[:i], raw[i+1:]
	return session.ModelSelection{Provider: p, Model: m, TargetID: p + "/" + m}, true
}

func modelThinking(m journal.Meta) model.ThinkingConfig {
	return model.ThinkingConfig{Level: m.ThinkingLevel, BudgetTokens: m.ThinkingBudgetTokens}
}

func sameCleanPath(a, b string) bool {
	ca, ea := filepath.Abs(filepath.Clean(a))
	cb, eb := filepath.Abs(filepath.Clean(b))
	if ea != nil || eb != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

func metaAndHistoryBlobs(m journal.Meta, items []session.HistoryItem) []message.Blob {
	seen := map[string]message.Blob{}
	add := func(b message.Blob) { seen[b.ID] = b }
	for _, f := range m.Draft.Files {
		add(f)
	}
	for _, x := range m.Staged {
		for _, f := range x.Files {
			add(f)
		}
	}
	for _, p := range m.Pending {
		for _, f := range p.Files {
			add(f)
		}
	}
	for _, r := range m.Restores {
		for _, x := range r.Items {
			for _, f := range x.Files {
				add(f)
			}
		}
	}
	for _, it := range items {
		if it.Message == nil {
			continue
		}
		for _, p := range it.Message.Parts {
			switch v := p.(type) {
			case message.Attachment:
				add(v.Ref)
			case message.Result:
				for _, im := range v.Images {
					add(im.Ref)
				}
				for _, f := range v.Artifacts {
					add(f)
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
