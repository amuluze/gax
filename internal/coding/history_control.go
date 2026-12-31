package coding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func (s *Session) RecordVerification(ctx context.Context, v session.Verification) (message.EntryID, error) {
	if s.opts.ReadOnly {
		return "", session.ErrReadOnly
	}
	if strings.TrimSpace(v.ID) == "" || v.Target == "" || strings.TrimSpace(v.Text) == "" {
		return "", session.ErrConflict
	}
	switch v.Conclusion {
	case "applied", "not_applied", "partial":
	default:
		return "", session.ErrConflict
	}
	vCopy := v
	// The target's Result status is read on C; an evicted body is cold-read
	// here first (G96).
	if err := s.residentEntry(ctx, vCopy.Target); err != nil {
		return "", err
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan reply[message.EntryID], error) {
		if c.active != nil || c.admission != nil || len(c.pending) > 0 || c.navInFlight || c.writing || len(c.writeQueue) != 0 || c.saveErr != nil {
			return nil, session.ErrBusy
		}
		for _, item := range c.history {
			if item.Verification != nil && item.Verification.ID == v.ID {
				existing := *item.Verification
				if existing.Target != vCopy.Target || existing.Conclusion != vCopy.Conclusion || existing.Text != vCopy.Text {
					return nil, session.ErrConflict
				}
				out := make(chan reply[message.EntryID], 1)
				out <- reply[message.EntryID]{value: item.ID}
				return out, nil
			}
		}
		idx, ok := c.index[vCopy.Target]
		if !ok || !isUnknownToolResult(c.history[idx]) {
			return nil, session.ErrConflict
		}
		id := message.EntryID(c.s.cfg.NewID("entry"))
		item := session.HistoryItem{
			ID: id, ParentID: vCopy.Target, Advance: false, Type: "note", Summary: "verification",
			Verification: &vCopy, At: c.s.cfg.Now().UTC(),
		}
		c.history = append(c.history, item)
		c.index[id] = len(c.history) - 1
		c.stamp.View.Revision++
		out := make(chan reply[message.EntryID], 1)
		c.enqueueWrite(&item, func(m *journal.Meta) {
			m.EntryCount = len(c.history)
		}, true, func(c *coordinator, err error) {
			if err != nil {
				out <- reply[message.EntryID]{err: err}
				return
			}
			c.publish(session.EventView, session.ViewEvent{Reason: "verification"})
			out <- reply[message.EntryID]{value: id}
		})
		return out, nil
	})
	if err != nil {
		return "", err
	}
	select {
	case r := <-ch:
		return r.value, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func isUnknownToolResult(item session.HistoryItem) bool {
	if item.Type != "message" || item.Message == nil {
		return false
	}
	for _, p := range item.Message.Parts {
		if r, ok := p.(message.Result); ok {
			return r.Status == message.ResultUnknown
		}
	}
	return false
}

type exportCapture struct {
	meta    journal.Meta
	view    session.ViewID
	synced  uint64
	items   []session.HistoryItem
	saveErr bool
}

func (s *Session) Export(ctx context.Context, req session.ExportRequest) (session.ExportResult, error) {
	if s.cfg.Offline {
		return session.ExportResult{}, session.ErrUnsupported
	}
	mode := req.Mode
	if mode == "" {
		mode = "share"
	}
	if mode != "share" && mode != "backup" && mode != "rescue" {
		return session.ExportResult{}, session.ErrUnsupported
	}
	if req.TargetDir == "" {
		return session.ExportResult{}, session.ErrConflict
	}
	if mode == "backup" && !req.IncludeBlobs {
		return session.ExportResult{}, session.ErrConflict
	}
	capture, err := call(ctx, s, func(c *coordinator) (exportCapture, error) {
		items := slices.Clone(c.history)
		for i := range items {
			if items[i].Message != nil {
				m := items[i].Message.Clone()
				items[i].Message = &m
			}
		}
		synced := uint64(c.meta.EntryCount)
		if c.s.opts.ReadOnly {
			synced = 0
		}
		return exportCapture{meta: cloneMeta(c.meta), view: c.stamp.View, synced: synced, items: items, saveErr: c.saveErr != nil}, nil
	})
	if err != nil {
		return session.ExportResult{}, err
	}
	// Bodies evicted from the hot cache are cold-read into the copy only; a
	// whole-history export must not pin the cache budget (G96).
	if capture.items, err = s.fillItems(ctx, capture.items); err != nil {
		return session.ExportResult{}, err
	}

	target, err := filepath.Abs(req.TargetDir)
	if err != nil {
		return session.ExportResult{}, err
	}
	target = filepath.Clean(target)
	if capture.meta.CWD != "" {
		if rel, err := filepath.Rel(capture.meta.CWD, target); err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
			return session.ExportResult{}, session.ErrConflict
		}
	}
	if _, err := os.Lstat(target); err == nil {
		return session.ExportResult{}, session.ErrConflict
	} else if !os.IsNotExist(err) {
		return session.ExportResult{}, err
	}
	parent := filepath.Dir(target)
	if st, err := os.Stat(parent); err != nil || !st.IsDir() {
		return session.ExportResult{}, session.ErrConflict
	}

	res := session.ExportResult{Point: session.SavePoint{View: capture.view, Synced: capture.synced, MetaCASRevision: capture.meta.MetaCASRevision}}
	tmp, err := os.MkdirTemp(parent, ".gax-export-*")
	if err != nil {
		return session.ExportResult{}, err
	}
	defer os.RemoveAll(tmp)
	renamed := false
	defer func() {
		if !renamed {
			_ = os.RemoveAll(tmp)
		}
	}()

	switch mode {
	case "share":
		res.Entries = len(capture.items)
		res.Lossy = []string{"text-only whitelist; tool arguments, opaque payloads, attachments, draft, staged, restores and authorization omitted"}
		var lines bytes.Buffer
		for _, item := range capture.items {
			if item.Type != "message" || item.Message == nil {
				continue
			}
			// Show only human-readable message text; never Call.Args or Opaque.
			var text string
			for _, p := range item.Message.Parts {
				if t, ok := p.(message.Text); ok {
					text += string(t)
				}
			}
			if text == "" {
				continue
			}
			row := struct {
				Entry message.EntryID `json:"entry"`
				Role  string          `json:"role"`
				Text  string          `json:"text"`
			}{item.ID, item.Message.Role, text}
			b, _ := json.Marshal(row)
			lines.Write(b)
			lines.WriteByte('\n')
		}
		if err := writeExportFile(tmp, "transcript.jsonl", lines.Bytes(), 0o600); err != nil {
			return session.ExportResult{}, err
		}
		manifest := map[string]any{
			"format": "gax-export/1", "mode": "share", "entries": res.Entries,
			"point": res.Point, "lossy": res.Lossy, "containsOpaque": false,
		}
		if err := writeExportJSON(tmp, "manifest.json", manifest); err != nil {
			return session.ExportResult{}, err
		}
	case "backup":
		point, err := s.Flush(ctx)
		if err != nil {
			return session.ExportResult{}, err
		}
		res.Point = point
		reader, err := s.cfg.Store.Open(ctx, s.id)
		if err != nil {
			return session.ExportResult{}, err
		}
		stream, pos, err := reader.Snapshot(ctx)
		if err != nil {
			_ = reader.Close()
			return session.ExportResult{}, err
		}
		data, readErr := io.ReadAll(stream)
		_ = stream.Close()
		_ = reader.Close()
		if readErr != nil {
			return session.ExportResult{}, readErr
		}
		hdr, entries, _, err := history.DecodeLines(bytes.NewReader(data))
		if err != nil {
			return session.ExportResult{}, err
		}
		if pos.Generation != hdr.Generation || capture.meta.Position.Generation != hdr.Generation || capture.meta.Position.Offset > pos.Offset {
			return session.ExportResult{}, session.ErrConflict
		}
		if err := writeExportFile(tmp, "history.jsonl", data, 0o600); err != nil {
			return session.ExportResult{}, err
		}
		metaCopy := capture.meta
		metaCopy.WorkspaceEnabled = false
		metaCopy.ConfirmedTargetID = ""
		metaCopy.ConfirmedSummaryTargetID = ""
		if err := writeExportJSON(tmp, "state.json", exportMetaStateOf(metaCopy)); err != nil {
			return session.ExportResult{}, err
		}
		res.Entries = len(entries)
		res.ContainsOpaque = entriesContainOpaque(entries)
		blobs := blobsForCopy(entries, metaBlobLists(capture.meta)...)
		if len(blobs) > 0 {
			if err := os.MkdirAll(filepath.Join(tmp, "blobs"), 0o700); err != nil {
				return session.ExportResult{}, err
			}
		}
		for _, b := range blobs {
			if err := s.exportBlob(ctx, tmp, b); err != nil {
				return session.ExportResult{}, err
			}
		}
		res.Lossy = []string{"WorkspaceEnabled, target confirmations, and authorization claims reset; native JSONL retained"}
		if err := writeExportJSON(tmp, "manifest.json", map[string]any{
			"format": "gax-export/1", "mode": "backup", "entries": res.Entries,
			"point": res.Point, "lossy": res.Lossy, "containsOpaque": res.ContainsOpaque, "blobs": len(blobs),
		}); err != nil {
			return session.ExportResult{}, err
		}
	case "rescue":
		hdr := history.Header{
			Session: s.id, Generation: capture.meta.Position.Generation,
			CWD: capture.meta.CWD, CreatedAt: time.Now().UTC(),
		}
		entries := make([]history.Entry, 0, len(capture.items))
		for _, item := range capture.items {
			entries = append(entries, history.FromHistoryItem(item))
		}
		data, err := history.EncodeFull(hdr, entries)
		if err != nil {
			return session.ExportResult{}, err
		}
		if err := writeExportFile(tmp, "history.jsonl", data, 0o600); err != nil {
			return session.ExportResult{}, err
		}
		res.Entries = len(entries)
		res.ContainsOpaque = entriesContainOpaque(entries)
		res.Lossy = []string{"rescue includes memory entries beyond the synced boundary; unsynced tail must be reviewed before reuse"}
		manifest := map[string]any{
			"format": "gax-export/1", "mode": "rescue", "entries": res.Entries,
			"point": res.Point, "syncedBeforeCapture": capture.synced, "memoryEntries": len(entries),
			"saveErrorPresent": capture.saveErr, "lossy": res.Lossy, "containsOpaque": res.ContainsOpaque,
		}
		if err := writeExportJSON(tmp, "manifest.json", manifest); err != nil {
			return session.ExportResult{}, err
		}
	}
	if err := syncDirPath(tmp); err != nil {
		return session.ExportResult{}, err
	}
	if err := os.Rename(tmp, target); err != nil {
		if errors.Is(err, os.ErrExist) {
			return session.ExportResult{}, session.ErrConflict
		}
		return session.ExportResult{}, err
	}
	renamed = true
	if err := syncDirPath(parent); err != nil {
		return session.ExportResult{}, err
	}
	return res, nil
}

func (s *Session) exportBlob(ctx context.Context, tmp string, b message.Blob) error {
	stream, err := s.cfg.Blobs.OpenBlob(ctx, s.id, b)
	if err != nil {
		return err
	}
	defer stream.Close()
	data, err := io.ReadAll(stream)
	if err != nil {
		return err
	}
	return writeExportFile(filepath.Join(tmp, "blobs"), b.ID, data, 0o600)
}

type exportPositionDisk struct {
	Generation string `json:"generation"`
	Offset     int64  `json:"offset"`
}

type exportMetaDisk struct {
	Session                  message.SessionID       `json:"session"`
	MetaCASRevision          uint64                  `json:"metaRevision"`
	Position                 exportPositionDisk      `json:"position"`
	Leaf                     message.EntryID         `json:"leafID"`
	WorkspaceID              string                  `json:"workspaceID"`
	WorkspaceEnabled         bool                    `json:"workspaceEnabled"`
	ConfirmedTargetID        string                  `json:"confirmedTargetID"`
	ConfirmedSummaryTargetID string                  `json:"confirmedSummaryTargetID"`
	Pending                  []message.PendingRecord `json:"pending"`
	Restores                 []message.RestoreBatch  `json:"restores"`
	Archived                 bool                    `json:"archived"`
	Draft                    message.DraftState      `json:"draft"`
	Staged                   []message.StagedInput   `json:"staged"`
	ModelProvider            string                  `json:"modelProvider"`
	ModelID                  string                  `json:"modelId"`
	ThinkingLevel            string                  `json:"thinkingLevel"`
	ThinkingBudgetTokens     int                     `json:"thinkingBudgetTokens"`
	ApprovalMode             string                  `json:"approvalMode"`
	CWD                      string                  `json:"cwd"`
	Title                    string                  `json:"title"`
	EntryCount               int                     `json:"entryCount"`
	CreatedAt                time.Time               `json:"createdAt"`
	UpdatedAt                time.Time               `json:"updatedAt"`
}

func exportMetaStateOf(m journal.Meta) exportMetaDisk {
	return exportMetaDisk{
		Session: m.Session, MetaCASRevision: m.MetaCASRevision,
		Position: exportPositionDisk{Generation: m.Position.Generation, Offset: m.Position.Offset},
		Leaf:     m.Leaf, WorkspaceID: m.WorkspaceID, WorkspaceEnabled: m.WorkspaceEnabled,
		ConfirmedTargetID: m.ConfirmedTargetID, ConfirmedSummaryTargetID: m.ConfirmedSummaryTargetID,
		Pending: m.Pending, Restores: m.Restores, Archived: m.Archived, Draft: m.Draft, Staged: m.Staged,
		ModelProvider: m.ModelProvider, ModelID: m.ModelID, ThinkingLevel: m.ThinkingLevel,
		ThinkingBudgetTokens: m.ThinkingBudgetTokens, ApprovalMode: m.ApprovalMode,
		CWD: m.CWD, Title: m.Title, EntryCount: m.EntryCount, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
}

func metaBlobLists(m journal.Meta) [][]message.Blob {
	lists := [][]message.Blob{m.Draft.Files}
	for _, p := range m.Pending {
		lists = append(lists, p.Files)
	}
	for _, st := range m.Staged {
		lists = append(lists, st.Files)
	}
	for _, batch := range m.Restores {
		for _, item := range batch.Items {
			lists = append(lists, item.Files)
		}
	}
	return lists
}

func entriesContainOpaque(entries []history.Entry) bool {
	for _, e := range entries {
		if e.Message == nil {
			continue
		}
		for _, p := range e.Message.Parts {
			if _, ok := p.(message.Opaque); ok {
				return true
			}
		}
	}
	return false
}

func writeExportJSON(dir, name string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeExportFile(dir, name, append(b, '\n'), 0o600)
}

func writeExportFile(dir, name string, data []byte, perm os.FileMode) (err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".export-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		return err
	}
	return nil
}

func syncDirPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
