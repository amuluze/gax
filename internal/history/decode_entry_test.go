package history

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

// TestDecodeEntryRoundTrip pins the targeted cold-read decode: one encoded
// line decodes to exactly what DecodeLines yields for it, re-encodes to the
// same bytes, and truncated or invalid lines are rejected.
func TestDecodeEntryRoundTrip(t *testing.T) {
	cases := []Entry{
		{ID: "u1", Advance: true, Type: "message", At: t0, InputID: "in-1", Message: textMsg("user", "list the files")},
		{ID: "a1", ParentID: "u1", Advance: true, Type: "message", Batch: 7, At: t0, Message: textMsg("assistant", "running", message.Call{ID: "c1", Name: "bash", Arguments: `{"cmd":"ls -l <<>>"}`})},
		{ID: "r1", ParentID: "a1", Advance: true, Type: "message", Batch: 7, Ordinal: 0, At: t0, Message: toolRes("c1", message.ResultOK, "total 0")},
		{ID: "n1", ParentID: "r1", Type: "note", Source: "verification", At: t0, Summary: "verified", Verification: &session.Verification{ID: "vc-1", Target: "r1", Conclusion: "applied", Text: "seen"}},
		{ID: "k1", ParentID: "a1", Type: "compaction", At: t0, CoversUpTo: "a1", Summary: "earlier"},
	}
	hdr, err := NewHeader("s1", "g1", "/proj", t0)
	if err != nil {
		t.Fatal(err)
	}
	var full []byte
	full = append(full, hdr...)
	full = append(full, '\n')
	lines := make([][]byte, len(cases))
	for i := range cases {
		if lines[i], err = EncodeEntry(cases[i]); err != nil {
			t.Fatal(err)
		}
		full = append(full, lines[i]...)
		full = append(full, '\n')
	}
	_, want, _, err := DecodeLines(bytes.NewReader(full))
	if err != nil || len(want) != len(cases) {
		t.Fatalf("DecodeLines: %d entries, %v", len(want), err)
	}
	for i := range cases {
		got, err := DecodeEntry(lines[i])
		if err != nil {
			t.Fatalf("DecodeEntry(%s): %v", cases[i].ID, err)
		}
		if !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("DecodeEntry(%s) = %+v, DecodeLines gave %+v", cases[i].ID, got, want[i])
		}
		again, err := EncodeEntry(got)
		if err != nil || !bytes.Equal(again, lines[i]) {
			t.Fatalf("re-encode(%s) = %q, %v; want %q", cases[i].ID, again, err, lines[i])
		}
	}
	for _, bad := range [][]byte{lines[1][:len(lines[1])/2], lines[1][1:], []byte(`{"type":"entry"}`), []byte("not json"), nil} {
		if _, err := DecodeEntry(bad); !errors.Is(err, ErrInvalidEntry) {
			t.Fatalf("DecodeEntry(%q) = %v, want ErrInvalidEntry", bad, err)
		}
	}
}
