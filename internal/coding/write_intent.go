package coding

import (
	"context"
	"encoding/hex"
	"strings"

	"github.com/amu/gax/internal/history"
	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/message"
)

// recordWriteIntentForResult appends private source="write_intent" audit notes
// referencing durable baseline and intended blobs published by write/edit. The
// original Result remains the single immutable protocol result.
func (s *Session) recordWriteIntentForResult(_ context.Context, call message.Call, batch uint64, ordinal int, resultEntryID message.EntryID, res message.Result) {
	if call.Name != "write" && call.Name != "edit" {
		return
	}
	if s.opts.ReadOnly || s.Disposed() {
		return
	}
	pairs := parseWriteEvidencePairs(res.Text)
	if len(pairs) == 0 {
		return
	}
	resource := ""
	if m, err := tools.DecodeArguments(call.Arguments); err == nil {
		if p, ok := m["path"].(string); ok {
			resource = p
		}
	}
	for _, pair := range pairs {
		s.blobMu.Lock()
		base, baseOK := s.blobs[pair[0]]
		intended, intendedOK := s.blobs[pair[1]]
		s.blobMu.Unlock()
		if !intendedOK {
			continue
		}
		raw := history.Entry{
			ID: message.EntryID(s.cfg.NewID("entry")), ParentID: resultEntryID, Advance: false,
			Type: "note", Source: "write_intent", ModelVisible: false, Summary: "write_intent", Note: "write_intent",
			WriteIntent: &history.WriteIntentRecord{
				Batch: batch, Ordinal: ordinal, Resource: resource, Intended: &intended,
			},
			At: s.cfg.Now().UTC(),
		}
		if baseOK {
			raw.WriteIntent.Base = &base
		}
		_ = s.appendSpecialEntrySyncMode(raw, nil, false)
	}
}

func parseWriteEvidencePairs(text string) [][2]string {
	var out [][2]string
	fields := strings.Fields(text)
	for i := 0; i+1 < len(fields); i++ {
		bID, okB := strings.CutPrefix(fields[i], "base=")
		iID, okI := strings.CutPrefix(fields[i+1], "intended=")
		if okB && okI && validSHAHex(bID) && validSHAHex(iID) {
			out = append(out, [2]string{bID, iID})
			i++
		}
	}
	return out
}

func validSHAHex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
