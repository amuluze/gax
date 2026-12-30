package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

// casLock serializes read-check-write sequences for a session's manifest and
// state.json across goroutines, Backend instances and processes. It lives under
// root/locks (never inside the deletable session directory) and is never the
// lifecycle guard lock.
func (b *Backend) casLock(ctx context.Context, sid message.SessionID) (*os.File, error) {
	f, err := os.OpenFile(b.casLockPath(sid), os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			f.Close()
			return nil, err
		}
		err := lockFile(f, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !isFlockBusy(err) {
			f.Close()
			return nil, err
		}
		// Short critical section: back off briefly without busy spinning.
		timer := time.NewTimer(time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (b *Backend) readManifest(sid message.SessionID) (journal.Manifest, bool, error) {
	data, err := os.ReadFile(b.manifestPath(sid))
	if err != nil {
		if os.IsNotExist(err) {
			return journal.Manifest{}, false, nil
		}
		return journal.Manifest{}, false, err
	}
	var m journal.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return journal.Manifest{}, false, err
	}
	if m.Session == "" {
		m.Session = sid
	}
	return m, true, nil
}

func (b *Backend) LoadManifest(ctx context.Context, sid message.SessionID) (journal.Manifest, error) {
	if err := ctx.Err(); err != nil {
		return journal.Manifest{}, err
	}
	if !validID(sid) {
		return journal.Manifest{}, journal.ErrNotFound
	}
	m, ok, err := b.readManifest(sid)
	if err != nil {
		return journal.Manifest{}, err
	}
	if !ok {
		return journal.Manifest{}, journal.ErrNotFound
	}
	return m, nil
}

func (b *Backend) SaveManifest(ctx context.Context, expected uint64, value journal.Manifest) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !validID(value.Session) {
		return 0, journal.ErrConflict
	}
	sid := value.Session
	lock, err := b.casLock(ctx, sid)
	if err != nil {
		return 0, err
	}
	defer unlockClose(lock)

	cur, exists, err := b.readManifest(sid)
	if err != nil {
		return 0, err
	}
	if expected == 0 {
		if exists {
			return 0, journal.ErrConflict
		}
	} else {
		if !exists || cur.Revision != expected {
			return 0, journal.ErrConflict
		}
		if cur.State == journal.Deleted {
			return 0, journal.ErrConflict
		}
	}
	m := value
	m.Session = sid
	m.Revision = expected + 1
	if m.State == journal.Deleted {
		m.Claims = nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return 0, err
	}
	if err := atomicWrite(filepath.Join(b.root, "manifests"), b.manifestPath(sid), data); err != nil {
		return 0, err
	}
	return m.Revision, nil
}

func (b *Backend) ListManifests(ctx context.Context, state journal.Lifecycle) ([]journal.Manifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(b.root, "manifests"))
	if err != nil {
		if os.IsNotExist(err) {
			return []journal.Manifest{}, nil
		}
		return nil, err
	}
	out := make([]journal.Manifest, 0, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		sid := message.SessionID(strings.TrimSuffix(name, ".json"))
		m, ok, err := b.readManifest(sid)
		if err != nil || !ok {
			continue
		}
		if state == "" || m.State == state {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Session < out[j].Session })
	return out, nil
}

type positionDisk struct {
	Generation string `json:"generation"`
	Offset     int64  `json:"offset"`
}

type metaDisk struct {
	Session                  message.SessionID       `json:"session"`
	MetaCASRevision          uint64                  `json:"metaRevision"`
	Position                 positionDisk            `json:"position"`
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

func toDiskMeta(m journal.Meta) metaDisk {
	return metaDisk{
		Session: m.Session, MetaCASRevision: m.MetaCASRevision,
		Position: positionDisk{Generation: m.Position.Generation, Offset: m.Position.Offset},
		Leaf:     m.Leaf, WorkspaceID: m.WorkspaceID, WorkspaceEnabled: m.WorkspaceEnabled,
		ConfirmedTargetID: m.ConfirmedTargetID, ConfirmedSummaryTargetID: m.ConfirmedSummaryTargetID,
		Pending: m.Pending, Restores: m.Restores, Archived: m.Archived, Draft: m.Draft, Staged: m.Staged,
		ModelProvider: m.ModelProvider, ModelID: m.ModelID, ThinkingLevel: m.ThinkingLevel,
		ThinkingBudgetTokens: m.ThinkingBudgetTokens, ApprovalMode: m.ApprovalMode,
		CWD: m.CWD, Title: m.Title, EntryCount: m.EntryCount, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
}

func fromDiskMeta(d metaDisk) journal.Meta {
	return journal.Meta{
		Session: d.Session, MetaCASRevision: d.MetaCASRevision,
		Position: journal.Position{Generation: d.Position.Generation, Offset: d.Position.Offset},
		Leaf:     d.Leaf, WorkspaceID: d.WorkspaceID, WorkspaceEnabled: d.WorkspaceEnabled,
		ConfirmedTargetID: d.ConfirmedTargetID, ConfirmedSummaryTargetID: d.ConfirmedSummaryTargetID,
		Pending: d.Pending, Restores: d.Restores, Archived: d.Archived, Draft: d.Draft, Staged: d.Staged,
		ModelProvider: d.ModelProvider, ModelID: d.ModelID, ThinkingLevel: d.ThinkingLevel,
		ThinkingBudgetTokens: d.ThinkingBudgetTokens, ApprovalMode: d.ApprovalMode,
		CWD: d.CWD, Title: d.Title, EntryCount: d.EntryCount, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
}

func (b *Backend) readMeta(sid message.SessionID) (metaDisk, bool, error) {
	data, err := os.ReadFile(b.statePath(sid))
	if err != nil {
		if os.IsNotExist(err) {
			return metaDisk{}, false, nil
		}
		return metaDisk{}, false, err
	}
	var d metaDisk
	if err := json.Unmarshal(data, &d); err != nil {
		return metaDisk{}, false, err
	}
	if d.Session == "" {
		d.Session = sid
	}
	return d, true, nil
}

func (b *Backend) LoadMeta(ctx context.Context, sid message.SessionID) (journal.Meta, error) {
	if err := ctx.Err(); err != nil {
		return journal.Meta{}, err
	}
	if !validID(sid) {
		return journal.Meta{}, journal.ErrNotFound
	}
	d, ok, err := b.readMeta(sid)
	if err != nil {
		return journal.Meta{}, err
	}
	if !ok {
		return journal.Meta{}, journal.ErrNotFound
	}
	return fromDiskMeta(d), nil
}

func (b *Backend) SaveMeta(ctx context.Context, expected uint64, m journal.Meta) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !validID(m.Session) {
		return 0, journal.ErrConflict
	}
	sid := m.Session
	lock, err := b.casLock(ctx, sid)
	if err != nil {
		return 0, err
	}
	defer unlockClose(lock)

	cur, exists, err := b.readMeta(sid)
	if err != nil {
		return 0, err
	}
	curRev := uint64(0)
	if exists {
		curRev = cur.MetaCASRevision
	}
	if curRev != expected {
		return 0, journal.ErrConflict
	}
	gen, err := readDiskGeneration(b.historyPath(sid), sid)
	if err != nil {
		if !os.IsNotExist(err) {
			return 0, journal.ErrConflict
		}
	} else if gen != m.Position.Generation {
		return 0, journal.ErrConflict
	}
	if m.Position.Offset < 0 {
		return 0, journal.ErrConflict
	}
	out := m
	out.Session = sid
	out.MetaCASRevision = expected + 1
	data, err := json.Marshal(toDiskMeta(out))
	if err != nil {
		return 0, err
	}
	if err := atomicWrite(b.sessionDir(sid), b.statePath(sid), data); err != nil {
		return 0, err
	}
	return out.MetaCASRevision, nil
}

func (b *Backend) ListMeta(ctx context.Context, f journal.MetaFilter) ([]journal.Summary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	manifests, err := b.ListManifests(ctx, journal.Ready)
	if err != nil {
		return nil, err
	}
	out := make([]journal.Summary, 0, len(manifests))
	for _, mf := range manifests {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		d, ok, err := b.readMeta(mf.Session)
		if err != nil || !ok {
			continue
		}
		if d.Archived && !f.IncludeArchived {
			continue
		}
		if f.CWD != "" && f.CWD != d.CWD {
			continue
		}
		out = append(out, journal.Summary{
			Session:       mf.Session,
			CWD:           d.CWD,
			Title:         d.Title,
			Archived:      d.Archived,
			CreatedAt:     d.CreatedAt,
			UpdatedAt:     d.UpdatedAt,
			EntryCount:    d.EntryCount,
			ModelProvider: d.ModelProvider,
			ModelID:       d.ModelID,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].Session < out[j].Session
	})
	return out, nil
}

func (b *Backend) DeleteMeta(ctx context.Context, sid message.SessionID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validID(sid) {
		return journal.ErrConflict
	}
	err := os.Remove(b.statePath(sid))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(b.sessionDir(sid)); err == nil {
		syncDir(b.sessionDir(sid))
	}
	return nil
}
