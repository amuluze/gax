package coding

import (
	"context"
	"os"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func CanonicalWorkspaceID(cwd string) string { return canonicalWorkspace(cwd) }

func ValidateProjectConfig(globalPath, cwd string) error {
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		if err != nil {
			return err
		}
		return session.ErrWorkspaceChanged
	}
	_, err := loadConfig(globalPath, cwd)
	return err
}

func (s *Session) ArchiveMeta(ctx context.Context, archived bool) error {
	if s.opts.ReadOnly {
		return session.ErrReadOnly
	}
	ch, err := call(ctx, s, func(c *coordinator) (chan error, error) {
		if c.active != nil || c.admission != nil || len(c.pending) > 0 || c.navInFlight || (archived && len(c.manifest.Claims) != 0) {
			return nil, session.ErrBusy
		}
		out := make(chan error, 1)
		c.enqueueWrite(nil, func(m *journal.Meta) {
			m.Archived = archived
		}, false, func(c *coordinator, err error) {
			out <- err
		})
		return out, nil
	})
	if err != nil {
		return err
	}
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func privateEntryBlobs(e history.Entry) []message.Blob {
	var out []message.Blob
	if e.Job != nil {
		out = append(out, e.Job.Artifacts...)
	}
	if e.Evidence != nil {
		out = append(out, e.Evidence.Artifacts...)
	}
	if e.WriteIntent != nil {
		if e.WriteIntent.Intended != nil {
			out = append(out, *e.WriteIntent.Intended)
		}
		if e.WriteIntent.Base != nil {
			out = append(out, *e.WriteIntent.Base)
		}
	}
	return out
}

func ReferencedBlobIDs(m journal.Meta, entries []history.Entry) map[string]struct{} {
	items := make([]session.HistoryItem, 0, len(entries))
	for _, e := range entries {
		items = append(items, e.ToHistoryItem())
	}
	blobs := metaAndHistoryBlobs(m, items)
	out := make(map[string]struct{}, len(blobs))
	for _, b := range blobs {
		out[b.ID] = struct{}{}
	}
	for _, e := range entries {
		for _, b := range privateEntryBlobs(e) {
			if b.ID != "" {
				out[b.ID] = struct{}{}
			}
		}
	}
	return out
}
