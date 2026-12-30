package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/amu/gax/sdk/journal"
	"github.com/amu/gax/sdk/message"
)

// BackupCorrupt durably preserves an exact copy of an unmodified history byte
// sequence in a new immutable sibling file and returns its path. The live
// history.jsonl and lease are never touched.
func (b *Backend) BackupCorrupt(ctx context.Context, sid message.SessionID, data []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", journal.ErrConflict
	}
	if !validID(sid) {
		return "", journal.ErrConflict
	}
	dir := b.sessionDir(sid)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".corrupt-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() {
		tmp.Close()
		os.Remove(tmpName)
	}()
	if err := writeAll(tmp, data); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}

	for range 100 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		var rnd [8]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return "", err
		}
		stamp := time.Now().UTC().Format("20060102T150405.000000000Z")
		name := "history.corrupt-" + stamp + "-" + hex.EncodeToString(rnd[:]) + ".jsonl"
		target := filepath.Join(dir, name)
		err := os.Link(tmpName, target)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := os.Remove(tmpName); err != nil {
			return "", err
		}
		syncDir(dir)
		return target, nil
	}
	return "", journal.ErrConflict
}
