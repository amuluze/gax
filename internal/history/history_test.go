package history

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

var t0 = time.Date(2026, 12, 29, 8, 0, 0, 123456789, time.UTC)

func textMsg(role, text string, parts ...message.Part) *message.Message {
	all := append([]message.Part{message.Text(text)}, parts...)
	return &message.Message{Role: role, Parts: all}
}

func toolRes(forID message.CallID, status message.ResultStatus, text string) *message.Message {
	return &message.Message{Role: "tool", Parts: []message.Part{message.Result{For: forID, Status: status, Text: text}}}
}

func TestHeaderCodec(t *testing.T) {
	b, err := NewHeader("s1", "g1", "/proj", t0)
	if err != nil {
		t.Fatal(err)
	}
	h, err := ParseHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	if h.Session != "s1" || h.Generation != "g1" || h.CWD != "/proj" || !h.CreatedAt.Equal(t0) || h.HasRecovery {
		t.Fatalf("unexpected header: %+v", h)
	}
	h.HasRecovery = true
	h.RecoveryLeaf = ""
	h.RecoveryCount = 0
	rb, err := EncodeHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	rh, err := ParseHeader(rb)
	if err != nil || !rh.HasRecovery || rh.RecoveryLeaf != "" || rh.RecoveryCount != 0 {
		t.Fatalf("recovery anchor roundtrip failed: %+v %v (%s)", rh, err, rb)
	}
	h.RecoveryLeaf = "e4"
	h.RecoveryCount = 4
	rb, _ = EncodeHeader(h)
	rh, err = ParseHeader(rb)
	if err != nil || rh.RecoveryLeaf != "e4" || rh.RecoveryCount != 4 {
		t.Fatalf("recovery anchor values lost: %+v %v", rh, err)
	}
	for _, bad := range []string{
		`{"type":"session","format":"gax","version":2,"id":"s","generation":"g","cwd":"/","createdAt":"2026-12-29T08:00:00Z"}`,
		`{"type":"session","format":"other","version":1,"id":"s","generation":"g","cwd":"/","createdAt":"2026-12-29T08:00:00Z"}`,
	} {
		if _, err := ParseHeader([]byte(bad)); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
}

func TestEntryRoundTrip(t *testing.T) {
	blob := message.Blob{ID: "abc", MediaType: "image/png", Size: 42}
	rawBlob := message.Blob{ID: "raw", MediaType: "text/plain", Size: 99}
	scope := message.Scope{TargetID: "t1", Provider: "p", Model: "m"}
	entries := []Entry{
		{ID: "u1", ParentID: "", Advance: true, Type: "message", At: t0, InputID: "in1",
			Message: &message.Message{Role: "user", Parts: []message.Part{message.Text("修复测试"), message.Attachment{Ref: blob}}}},
		{ID: "a1", ParentID: "u1", Advance: true, Type: "message", Batch: 1, At: t0.Add(time.Second),
			Message: &message.Message{Role: "assistant", Parts: []message.Part{
				message.Call{ID: "cA", Name: "edit", Arguments: `{"path":"a.go"}`},
				message.Call{ID: "cB", Name: "read", Arguments: `{"path":"b.go"}`},
				message.Opaque{Scope: scope, Kind: "sig", Data: []byte{1, 2, 3}},
			}}},
		{ID: "rB", ParentID: "a1", Advance: true, Type: "message", Batch: 1, Ordinal: 1, At: t0.Add(2 * time.Second),
			Synthetic: true, Message: &message.Message{Role: "tool", Parts: []message.Part{message.Result{
				For: "cB", Status: message.ResultUnknown, Text: "interrupted",
				Images: []message.Attachment{{Ref: blob}}, Artifacts: []message.Blob{rawBlob}, RawBlob: &rawBlob,
			}}}},
		{ID: "n1", ParentID: "rB", Advance: false, Type: "note", At: t0.Add(3 * time.Second), Summary: "已核实", Source: "verification",
			Verification: &session.Verification{ID: "v1", Target: "rB", Conclusion: "applied", Text: "已核实"}},
		{ID: "c1", ParentID: "n1", Advance: false, Type: "note", At: t0.Add(4 * time.Second), Source: "command",
			Command: "/status extra args", Summary: "模型：fake/m1"},
	}
	data, err := EncodeFull(Header{Session: "s", Generation: "g2", CWD: "/p", CreatedAt: t0}, entries)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"arguments":{"path":"a.go"}`)) {
		t.Fatalf("arguments not raw JSON object: %s", data)
	}
	hdr, got, badOff, err := DecodeLines(bytes.NewReader(data))
	if err != nil || badOff != int64(len(data)) || hdr.Generation != "g2" || len(got) != 5 {
		t.Fatalf("decode failed: hdr=%+v n=%d off=%d/%d err=%v", hdr, len(got), badOff, len(data), err)
	}
	if got[0].InputID != "in1" || got[0].Message.Parts[1].(message.Attachment).Ref != blob {
		t.Fatalf("user entry mismatch: %+v", got[0])
	}
	c := got[1].Message.Parts[0].(message.Call)
	if c.Arguments != `{"path":"a.go"}` || got[1].Batch != 1 {
		t.Fatalf("call mismatch: %+v", got[1])
	}
	op := got[1].Message.Parts[2].(message.Opaque)
	if op.Kind != "sig" || !bytes.Equal(op.Data, []byte{1, 2, 3}) || op.Scope != scope {
		t.Fatalf("opaque mismatch: %+v", op)
	}
	if !got[2].Synthetic || got[2].Ordinal != 1 {
		t.Fatalf("synthetic/ordinal lost: %+v", got[2])
	}
	hi := got[2].ToHistoryItem()
	if hi.Message == nil || hi.Message.Role != "tool" || hi.Message.Parts[0].(message.Result).For != "cB" {
		t.Fatalf("ToHistoryItem tool result mismatch: %+v", hi)
	}
	r := hi.Message.Parts[0].(message.Result)
	if r.RawBlob == nil || *r.RawBlob != rawBlob || len(r.Images) != 1 || r.Images[0].Ref != blob || len(r.Artifacts) != 1 {
		t.Fatalf("result blobs lost: %+v", r)
	}
	note := got[3]
	if note.Verification == nil || note.Verification.Target != "rB" || note.Summary != "已核实" || note.ToHistoryItem().Verification == nil {
		t.Fatalf("verification note roundtrip failed: %+v", note)
	}
	cmdNote := got[4]
	if cmdNote.Source != "command" || cmdNote.Command != "/status extra args" || cmdNote.Summary != "模型：fake/m1" ||
		cmdNote.ToHistoryItem().Command != "/status extra args" {
		t.Fatalf("command note echo roundtrip failed: %+v", cmdNote)
	}
	if !reflectEqualEntries(entries[0], got[0]) {
		t.Fatalf("user entry not equal after roundtrip")
	}
}

func reflectEqualEntries(a, b Entry) bool {
	if a.Message == nil || b.Message == nil {
		return a.Message == b.Message
	}
	return a.Message.Role == b.Message.Role && len(a.Message.Parts) == len(b.Message.Parts)
}

func TestDecodeLinesTailVsMiddle(t *testing.T) {
	hline, _ := NewHeader("s", "g", "/c", t0)
	e1, _ := EncodeEntry(Entry{ID: "e1", Advance: true, Type: "message", At: t0, Message: textMsg("user", "hi")})
	e2, _ := EncodeEntry(Entry{ID: "e2", ParentID: "e1", Advance: true, Type: "message", At: t0, Message: textMsg("user", "next")})

	clean := append(append(append([]byte{}, hline...), '\n'), append(e1, '\n')...)
	_, es, off, err := DecodeLines(bytes.NewReader(clean))
	if err != nil || len(es) != 1 || off != int64(len(clean)) {
		t.Fatalf("clean: n=%d off=%d err=%v", len(es), off, err)
	}

	// Partial tail without LF
	partial := append(append([]byte{}, clean...), []byte(`{"type":"entry","id":"e2"`)...)
	_, es, off, err = DecodeLines(bytes.NewReader(partial))
	if err != nil || len(es) != 1 || off != int64(len(clean)) {
		t.Fatalf("partial tail: n=%d off=%d want %d err=%v", len(es), off, len(clean), err)
	}

	// Valid JSON but missing trailing LF is still bad tail per contract.
	noLF := append(append([]byte{}, clean...), e2...)
	_, es, off, err = DecodeLines(bytes.NewReader(noLF))
	if err != nil || len(es) != 1 || off != int64(len(clean)) {
		t.Fatalf("noLF tail: n=%d off=%d err=%v", len(es), off, err)
	}

	// Bad middle line followed by a valid line -> hard error.
	mid := append(append([]byte{}, hline...), '\n')
	mid = append(mid, []byte("{bad json}\n")...)
	mid = append(mid, e1...)
	mid = append(mid, '\n')
	if _, _, _, err := DecodeLines(bytes.NewReader(mid)); err == nil {
		t.Fatal("expected middle corruption error")
	}

	// Blank tail line -> bad tail.
	blankTail := append(append([]byte{}, clean...), '\n')
	_, es, off, err = DecodeLines(bytes.NewReader(blankTail))
	if err != nil || len(es) != 1 || off != int64(len(clean)) {
		t.Fatalf("blank tail: n=%d off=%d err=%v", len(es), off, err)
	}

	// Duplicate ID and forward parent rejected.
	dup := append(append([]byte{}, clean...), e1...)
	dup = append(dup, '\n')
	if _, _, _, err := DecodeLines(bytes.NewReader(dup)); err == nil {
		t.Fatal("expected duplicate id error from DecodeLines")
	}
	fwd, _ := EncodeEntry(Entry{ID: "x", ParentID: "y", Advance: true, Type: "message", At: t0, Message: textMsg("user", "x")})
	if _, err := Build([]Entry{
		{ID: "x", ParentID: "y"},
	}); err == nil || fwd == nil {
		t.Fatal("forward parent should fail Build")
	}
}

func sampleChain() []Entry {
	return []Entry{
		{ID: "u1", Advance: true, Type: "message", Batch: 0, Message: textMsg("user", "第一个任务", message.Attachment{Ref: message.Blob{ID: "b1"}})},
		{ID: "a1", ParentID: "u1", Advance: true, Type: "message", Batch: 7, Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Call{ID: "cA", Name: "edit", Arguments: `{}`},
			message.Call{ID: "cB", Name: "read", Arguments: `{}`},
		}}},
		{ID: "rB", ParentID: "a1", Advance: true, Type: "message", Batch: 7, Ordinal: 1, Message: toolRes("cB", message.ResultOK, "B")},
		{ID: "rA", ParentID: "rB", Advance: true, Type: "message", Batch: 7, Ordinal: 0, Message: toolRes("cA", message.ResultOK, "A")},
		{ID: "u2", ParentID: "rA", Advance: true, Type: "message", Message: textMsg("user", "第二个任务")},
	}
}

func TestResolveCut(t *testing.T) {
	g, err := Build(sampleChain())
	if err != nil {
		t.Fatal(err)
	}
	// Navigate root user -> empty root + draft
	res, draft, err := ResolveCut(g, "u2", "u1", NavigateTarget)
	if err != nil || res != "" || draft.Text != "第一个任务" || len(draft.Files) != 1 {
		t.Fatalf("navigate u1: res=%q draft=%+v err=%v", res, draft, err)
	}
	// Branch u2 -> parent rA + candidate text
	res, draft, err = ResolveCut(g, "u2", "u2", BranchTarget)
	if err != nil || res != "rA" || draft.Text != "第二个任务" {
		t.Fatalf("branch u2: res=%q draft=%+v err=%v", res, draft, err)
	}
	if _, _, err := ResolveCut(g, "u2", "a1", BranchTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("branch non-user must fail: %v", err)
	}
	// Fork a1 has open batch on its own path -> reject.
	if _, _, err := ResolveCut(g, "u2", "a1", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("fork open call should fail: %v", err)
	}
	// Navigate rB (intermediate result) -> unclosed -> reject.
	if _, _, err := ResolveCut(g, "u2", "rB", NavigateTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("navigate partial batch should fail: %v", err)
	}
	// Navigate rA (all results closed) -> resolved rA.
	res, draft, err = ResolveCut(g, "u2", "rA", NavigateTarget)
	if err != nil || res != "rA" || draft.Text != "" {
		t.Fatalf("navigate rA: res=%q draft=%+v err=%v", res, draft, err)
	}
	// Side note cannot be target.
	side := append(sampleChain(), Entry{ID: "s1", ParentID: "rA", Advance: false, Type: "note", Summary: "continue"})
	gs, _ := Build(side)
	if _, _, err := ResolveCut(gs, "u2", "s1", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("side entry target should fail: %v", err)
	}

	// An advancing visible note on the parent chain between Call and last result
	// interrupts the tool path and invalidates even the post-batch cut.
	inter := []Entry{
		sampleChain()[0],
		sampleChain()[1],
		{ID: "jn", ParentID: "a1", Advance: true, Type: "note", Summary: "后台作业进展"},
		{ID: "rB2", ParentID: "jn", Advance: true, Type: "message", Batch: 7, Ordinal: 1, Message: sampleChain()[2].Message},
		{ID: "rA2", ParentID: "rB2", Advance: true, Type: "message", Batch: 7, Ordinal: 0, Message: sampleChain()[3].Message},
	}
	gi, err := Build(inter)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveCut(gi, "rA2", "rA2", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("on-chain advancing note should invalidate cut: %v", err)
	}
	// K12: non-advancing side note physically between results stays off the
	// parent chain and does not block the closed final result; results project
	// in declaration order A then B.
	sideInter := []Entry{
		sampleChain()[0],
		sampleChain()[1],
		sampleChain()[2],
		{ID: "side-job-note", ParentID: "rB", Advance: false, Type: "note", Summary: "后台作业进展"},
		sampleChain()[3],
	}
	gSide, err := Build(sideInter)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveCut(gSide, "rA", "rA", ForkTarget); err != nil {
		t.Fatalf("off-chain side note must not block closed final result: %v", err)
	}
	projected, err := ProjectMessages(sideInter, "rA")
	if err != nil {
		t.Fatal(err)
	}
	r0 := projected[2].Parts[0].(message.Result)
	r1 := projected[3].Parts[0].(message.Result)
	if r0.For != "cA" || r1.For != "cB" {
		t.Fatalf("side note changed declaration projection order: %v %v", r0.For, r1.For)
	}
	// Non-advance ancestor on resolved path also rejected.
	badAdv := []Entry{
		{ID: "n0", Advance: false, Type: "note", Summary: "x"},
		{ID: "u", ParentID: "n0", Advance: true, Type: "message", Message: textMsg("user", "u")},
	}
	gb, _ := Build(badAdv)
	if _, _, err := ResolveCut(gb, "u", "u", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("non-advance ancestor should fail: %v", err)
	}
}

func TestProjectMessagesOrderingAndPairing(t *testing.T) {
	msgs, err := ProjectMessages(sampleChain(), "rA")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 4 || msgs[0].Role != "user" || msgs[1].Role != "assistant" || msgs[2].Role != "tool" || msgs[3].Role != "tool" {
		t.Fatalf("unexpected projection shape: %+v", msgs)
	}
	if msgs[2].Parts[0].(message.Result).For != "cA" || msgs[3].Parts[0].(message.Result).For != "cB" {
		t.Fatalf("ordinal ordering wrong: %+v %+v", msgs[2], msgs[3])
	}
	// Unpaired missing result
	missing := []Entry{sampleChain()[0], sampleChain()[1], sampleChain()[2]}
	if _, err := ProjectMessages(missing, missing[len(missing)-1].ID); !errors.Is(err, ErrUnpaired) {
		t.Fatalf("expected ErrUnpaired, got %v", err)
	}
	// Extra result
	extra := append(sampleChain()[:4], Entry{ID: "extra", ParentID: "rA", Advance: true, Type: "message", Batch: 7, Ordinal: 2, Message: toolRes("cX", message.ResultOK, "x")})
	if _, err := ProjectMessages(extra, "extra"); !errors.Is(err, ErrUnpaired) {
		t.Fatalf("expected ErrUnpaired for extra, got %v", err)
	}
	// Empty root
	if m, err := ProjectMessages(sampleChain(), ""); err != nil || len(m) != 0 {
		t.Fatalf("empty root projection: %v %v", m, err)
	}
}

func TestReconcilePendingAndMissingToolResults(t *testing.T) {
	entries := []Entry{
		{ID: "u1", Advance: true, Type: "message", InputID: "in1", Message: textMsg("user", "hello")},
	}
	pend := []message.PendingRecord{
		{InputID: "in2", Text: "second"},
		{InputID: "in1", Text: "hello"},
		{InputID: "in3", Text: "third"},
	}
	matched, unmatched, err := ReconcilePending(entries, pend)
	if err != nil || len(matched) != 1 || matched[0] != "in1" || len(unmatched) != 2 || unmatched[0].InputID != "in2" || unmatched[1].InputID != "in3" {
		t.Fatalf("reconcile: %v %v %v", matched, unmatched, err)
	}
	badPend := []message.PendingRecord{{InputID: "in1", Text: "different"}}
	if _, _, err := ReconcilePending(entries, badPend); err == nil {
		t.Fatal("expected mismatch error")
	}
	dupEntries := append(entries, Entry{ID: "u2", InputID: "in1"})
	if _, _, err := ReconcilePending(dupEntries, pend); err == nil {
		t.Fatal("expected duplicate persisted inputId error")
	}

	chain := sampleChain()[:2] // u1, a1 (cA, cB) without results
	// Add one real result for cB
	chain = append(chain, sampleChain()[2])
	seq := 0
	nextID := func() message.EntryID { seq++; return message.EntryID(fmt.Sprintf("syn%d", seq)) }
	now := func() time.Time { return t0 }
	syn, err := MissingToolResults(chain, "rB", "", nextID, now)
	if err != nil || len(syn) != 1 {
		t.Fatalf("expected 1 synthetic result, got %d err=%v", len(syn), err)
	}
	if syn[0].ParentID != "rB" || !syn[0].Synthetic || syn[0].Batch != 7 {
		t.Fatalf("unexpected synthetic parent: %+v", syn[0])
	}
	r := syn[0].Message.Parts[0].(message.Result)
	if r.For != "cA" || r.Status != message.ResultUnknown || !strings.Contains(r.Text, "会话中断") {
		t.Fatalf("unexpected synthetic result payload: %+v", r)
	}
	// Re-run after appending: idempotent.
	chain2 := append(chain, syn...)
	syn2, err := MissingToolResults(chain2, syn[0].ID, "", nextID, now)
	if err != nil || len(syn2) != 0 {
		t.Fatalf("second pass not idempotent: %+v err=%v", syn2, err)
	}

	// Two missing results chain linearly from tailParent.
	synAll, err := MissingToolResults(sampleChain()[:2], "a1", "a1", nextID, now)
	if err != nil || len(synAll) != 2 || synAll[0].ParentID != "a1" || synAll[1].ParentID != synAll[0].ID || synAll[1].Ordinal != 1 {
		t.Fatalf("linear chain synthesis wrong: %+v err=%v", synAll, err)
	}
}

func TestGraphBuildRejectsBadParents(t *testing.T) {
	if _, err := Build([]Entry{{ID: "a", ParentID: "b"}, {ID: "b"}}); err == nil {
		t.Fatal("forward reference accepted")
	}
	if _, err := Build([]Entry{{ID: "a"}, {ID: "a"}}); err == nil {
		t.Fatal("duplicate id accepted")
	}
	if _, err := Build([]Entry{{ID: ""}}); err == nil {
		t.Fatal("empty id accepted")
	}
}
