package sdk

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/amu/gax/internal/coding"
	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/jobs"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func (r *runtime) sessionForJob(sid message.SessionID) *coding.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	var fallback *coding.Session
	for s, id := range r.sessions {
		if id != sid || s.IsFullyClosed() {
			continue
		}
		if !s.IsReadOnlyHandle() {
			return s
		}
		fallback = s
	}
	return fallback
}

func (r *runtime) jobSyncHook(ctx context.Context, rec jobs.Record) error {
	s := r.sessionForJob(rec.Session)
	if s == nil {
		return session.ErrClosed
	}
	return s.RecordJobSync(ctx, rec)
}

func (r *runtime) jobPublishOutputHook(ctx context.Context, sid message.SessionID, reader io.Reader) (message.Blob, error) {
	s := r.sessionForJob(sid)
	if s == nil {
		return message.Blob{}, session.ErrClosed
	}
	return s.PublishJobOutput(ctx, reader)
}

func (r *runtime) jobChangeHook(sid message.SessionID, sum jobs.Summary) {
	if s := r.sessionForJob(sid); s != nil {
		s.NotifyJobChange(sum)
	}
}

func (r *runtime) jobTerminalHook(sid message.SessionID, sum jobs.Summary) {
	if s := r.sessionForJob(sid); s != nil {
		s.NotifyJobTerminal(sum)
	}
}

func (r *runtime) jobSaveErrorHook(sid message.SessionID, err error) {
	if s := r.sessionForJob(sid); s != nil {
		s.NotifyJobSaveError(err)
	}
}

func newSharedJobsManager(r *runtime) jobs.Service {
	return jobs.NewManager(jobs.Config{
		MaxPerSession: 4, MaxPerRuntime: 32,
		Hooks: jobs.Hooks{
			SyncRecord:    r.jobSyncHook,
			PublishOutput: r.jobPublishOutputHook,
			OnChange:      r.jobChangeHook,
			OnTerminal:    r.jobTerminalHook,
			OnSaveError:   r.jobSaveErrorHook,
		},
	})
}

// ResolveUnknown records offline human resolution evidence for an unclosed
// process record without entering or checking CWD, signaling PIDs or running tools.
func (r *runtime) ResolveUnknown(ctx context.Context, sid message.SessionID, id message.JobID, note string) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return session.ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		return session.ErrClosed
	}
	r.mu.Unlock()
	if len(r.openHandles(sid)) != 0 {
		return session.ErrBusy // requires all open handles (including ReadOnly) closed
	}
	guard, err := r.cfg.Store.Guard(ctx, sid, true)
	if err != nil {
		return busyErr(err)
	}
	defer guard.Close()

	manifest, err := r.cfg.Meta.LoadManifest(ctx, sid)
	if err != nil {
		return err
	}
	if manifest.State != journal.Ready {
		return session.ErrBusy
	}
	m, err := r.cfg.Meta.LoadMeta(ctx, sid)
	if err != nil {
		return err
	}
	w, err := r.cfg.Store.Acquire(ctx, sid)
	if err != nil {
		return busyErr(err)
	}
	defer w.Close()

	stream, pos, err := w.Snapshot(ctx)
	if err != nil {
		return err
	}
	data, readErr := io.ReadAll(stream)
	_ = stream.Close()
	if readErr != nil {
		return readErr
	}
	hdr, entries, badOffset, err := history.DecodeLines(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if badOffset != int64(len(data)) || hdr.Generation != pos.Generation || m.Position.Generation != hdr.Generation {
		return session.ErrConflict
	}

	type foundInfo struct {
		exists      bool
		hasTerminal bool
		resolved    bool
		resNote     string
		launchID    string
		originRun   message.RunID
		originLeaf  message.EntryID
		workspaceID string
		service     bool
		command     string
	}
	info := foundInfo{}
	for _, e := range entries {
		if e.Job != nil && e.Job.JobID == id {
			info.exists = true
			j := e.Job
			if j.LaunchID != "" {
				info.launchID = j.LaunchID
			}
			if j.OriginRun != "" {
				info.originRun = j.OriginRun
			}
			if j.OriginLeaf != "" {
				info.originLeaf = j.OriginLeaf
			}
			if j.WorkspaceID != "" {
				info.workspaceID = j.WorkspaceID
			}
			info.service = info.service || j.Service
			if j.Command != "" {
				info.command = j.Command
			}
			switch j.Phase {
			case "terminal":
				info.hasTerminal = true
			case "resolved":
				info.resolved = true
				info.resNote = j.Note
			}
		}
	}
	hasClaim := false
	claimsAfter := make([]journal.ProcessClaim, 0, len(manifest.Claims))
	for _, cl := range manifest.Claims {
		if cl.JobID == id {
			hasClaim = true
			if info.launchID == "" {
				info.launchID = cl.LaunchID
			}
			continue
		}
		claimsAfter = append(claimsAfter, cl)
	}
	if !info.exists && !hasClaim {
		return session.ErrJobUnknown
	}
	if info.hasTerminal && !info.resolved {
		// Real terminal evidence already exists; offline resolve never overwrites it.
		if hasClaim {
			return errors.New("job already has terminal evidence; reopen to reconcile")
		}
		return session.ErrConflict
	}
	if info.resolved && info.resNote != note {
		return session.ErrConflict
	}

	if !info.resolved {
		// Choose a valid parent for the side record: OriginLeaf if present in prefix,
		// else the current Leaf if present, else root.
		parent := info.originLeaf
		if !entryInPrefix(entries, parent) {
			parent = m.Leaf
		}
		if !entryInPrefix(entries, parent) {
			parent = ""
		}
		jrec := &history.JobRecord{
			Session: sid, JobID: id, LaunchID: info.launchID, Phase: "resolved",
			OriginRun: info.originRun, OriginLeaf: parent, WorkspaceID: firstNonEmptyStr(info.workspaceID, m.WorkspaceID),
			Service: info.service, Command: info.command, Note: note, Status: "resolved",
		}
		entry := history.Entry{
			ID: message.EntryID("resolved-" + string(id)), ParentID: parent, Advance: false,
			Type: "job", At: r.cfg.Now().UTC(), Summary: info.command, Job: jrec,
		}
		if _, ok := findEntryIndex(entries, entry.ID); ok {
			entry.ID = message.EntryID(r.cfg.NewID("entry"))
		}
		line, err := history.EncodeEntry(entry)
		if err != nil {
			return err
		}
		line = append(line, '\n')
		newPos, err := w.Append(ctx, pos, line)
		if err != nil {
			return err
		}
		if err := w.Sync(ctx, newPos); err != nil {
			return err
		}
		m.Position = newPos
		m.EntryCount = len(entries) + 1
		m.MetaCASRevision, err = r.cfg.Meta.SaveMeta(ctx, m.MetaCASRevision, m)
		if err != nil {
			return err
		}
	}
	// Remove Manifest claim only AFTER resolved record is durable (or already present).
	if hasClaim {
		manifest.Claims = claimsAfter
		manifest.Revision, err = r.cfg.Meta.SaveManifest(ctx, manifest.Revision, manifest)
		if err != nil {
			return err
		}
	}
	return nil
}

func entryInPrefix(entries []history.Entry, id message.EntryID) bool {
	if id == "" {
		return true
	}
	for _, e := range entries {
		if e.ID == id {
			return true
		}
	}
	return false
}

func findEntryIndex(entries []history.Entry, id message.EntryID) (int, bool) {
	for i, e := range entries {
		if e.ID == id {
			return i, true
		}
	}
	return -1, false
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
