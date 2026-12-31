package history

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func TestJobRecordCodecRoundTrip(t *testing.T) {
	parents := []Entry{
		{ID: "u1", Advance: true, Type: "message", At: t0, InputID: "in-1", Message: textMsg("user", "start")},
		{ID: "u2", ParentID: "u1", Advance: true, Type: "message", At: t0, InputID: "in-2", Message: textMsg("user", "next")},
	}
	jobs := []Entry{
		{ID: "j-start", Advance: true, Type: "job", At: t0, Job: &JobRecord{
			Session: "s1", JobID: "job-start", LaunchID: "launch-1", Phase: "starting",
			OriginRun: "run-1", OriginLeaf: "u1", WorkspaceID: "ws-1",
			CommandID: "cmd-1", Command: "go test ./...",
		}},
		{ID: "j-run", ParentID: "u2", Type: "job", At: t0, Job: &JobRecord{
			Session: "s1", JobID: "job-run", LaunchID: "launch-2", Phase: "running",
			OriginRun: "run-1", OriginLeaf: "u2", WorkspaceID: "ws-1", Shell: true,
			CommandID: "cmd-2", Command: "npm run dev",
			Process: &ProcessInfo{
				PID: 1234, PGID: 1230, BirthTime: "2026-12-30T08:00:00Z",
				BootID: "boot-abc", LaunchID: "launch-2", SupervisorPID: 99,
			},
		}},
		{ID: "j-handoff", ParentID: "u2", Type: "job", At: t0, Job: &JobRecord{
			Session: "s1", JobID: "job-svc", LaunchID: "launch-3", Phase: "handoff",
			OriginRun: "run-2", OriginLeaf: "u2", WorkspaceID: "ws-2", Service: true,
			CompletionSeq: 42, Command: "serve",
		}},
		{ID: "j-term", ParentID: "u2", Type: "job", At: t0, Job: &JobRecord{
			Session: "s1", JobID: "job-term", LaunchID: "launch-4", Phase: "terminal",
			OriginRun: "run-2", OriginLeaf: "u2", WorkspaceID: "ws-2",
			CompletionSeq: 43, Status: "ok", ExitCode: new(0),
			Artifacts: []message.Blob{{ID: "blob-1", MediaType: "text/plain", Size: 128}},
			Command:   "go build ./...", Note: "build succeeded",
		}},
		{ID: "j-term-err", ParentID: "u2", Type: "job", At: t0, Job: &JobRecord{
			Session: "s1", JobID: "job-fail", Phase: "terminal", OriginLeaf: "u2",
			CompletionSeq: 44, Status: "error", ExitCode: new(7), Note: "exit status 7",
		}},
		{ID: "j-resolved", ParentID: "u2", Type: "job", At: t0, Job: &JobRecord{
			Session: "s1", JobID: "job-fail", Phase: "resolved", OriginLeaf: "u2",
			CompletionSeq: 45, Status: "ok", ExitCode: new(0), Note: "人工核实已修复",
		}},
		// ParentID/OriginLeaf normalization cases.
		{ID: "j-pref-parent", ParentID: "u1", Type: "job", At: t0, Job: &JobRecord{
			JobID: "job-p1", Phase: "starting", OriginLeaf: "u2", Command: "pwd",
		}},
		{ID: "j-fill-parent", Type: "job", At: t0, Job: &JobRecord{
			JobID: "job-p2", Phase: "starting", OriginLeaf: "u2", Command: "ls",
		}},
	}

	all := append(append([]Entry{}, parents...), jobs...)
	full, err := EncodeFull(Header{Session: "s1", Generation: "g1", CWD: "/p", CreatedAt: t0}, all)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(full, []byte(`"kind":"job"`)) || !bytes.Contains(full, []byte(`"originLeaf"`)) {
		t.Fatalf("job wire shape missing expected fields: %s", full)
	}
	_, decoded, off, err := DecodeLines(bytes.NewReader(full))
	if err != nil || off != int64(len(full)) || len(decoded) != len(all) {
		t.Fatalf("DecodeLines full: n=%d want %d off=%d/%d err=%v", len(decoded), len(all), off, len(full), err)
	}
	for i, orig := range jobs {
		got := decoded[len(parents)+i]
		if got.Type != "job" || got.Advance {
			t.Fatalf("job %s decoded Type=%q Advance=%v", orig.ID, got.Type, got.Advance)
		}
		wantJob := *orig.Job
		wantParent := orig.ParentID
		if wantParent == "" {
			wantParent = wantJob.OriginLeaf
		}
		wantJob.OriginLeaf = wantParent
		if got.ParentID != wantParent || got.Job == nil {
			t.Fatalf("job %s parent mismatch: got ParentID=%q Job=%+v want parent %q", orig.ID, got.ParentID, got.Job, wantParent)
		}
		if !reflect.DeepEqual(wantJob, *got.Job) {
			t.Fatalf("job %s payload mismatch:\n got %+v\nwant %+v", orig.ID, *got.Job, wantJob)
		}
		hi := got.ToHistoryItem()
		if hi.Type != "job" || hi.Advance || hi.ParentID != wantParent || hi.Summary == "" {
			t.Fatalf("job ToHistoryItem bad preview: %+v", hi)
		}

		// Individual EncodeEntry line (also verify wire advance=false and parentId).
		line, err := EncodeEntry(orig)
		if err != nil {
			t.Fatal(err)
		}
		singleLine, err := EncodeFull(Header{Session: "s1", Generation: "g1", CreatedAt: t0}, append(append([]Entry{}, parents...), orig))
		if err != nil {
			t.Fatal(err)
		}
		_, sgot, _, err := DecodeLines(bytes.NewReader(singleLine))
		if err != nil || len(sgot) != len(parents)+1 {
			t.Fatalf("individual DecodeLines failed: %v", err)
		}
		sj := sgot[len(parents)]
		if !reflect.DeepEqual(wantJob, *sj.Job) || sj.ParentID != wantParent || sj.Advance {
			t.Fatalf("individual roundtrip mismatch for %s: %+v", orig.ID, sj.Job)
		}
		dj, err := decodeEntryLine(line)
		if err != nil || dj.Job == nil || !reflect.DeepEqual(wantJob, *dj.Job) || dj.ParentID != wantParent || dj.Advance {
			t.Fatalf("decodeEntryLine mismatch for %s: %+v err=%v", orig.ID, dj, err)
		}
	}

	// Root job entry with nil ParentID and no OriginLeaf is allowed.
	rootJobLine, err := EncodeEntry(Entry{ID: "rootjob", Type: "job", At: t0, Job: &JobRecord{JobID: "job-root", Phase: "starting"}})
	if err != nil {
		t.Fatal(err)
	}
	rj, err := decodeEntryLine(rootJobLine)
	if err != nil || rj.ParentID != "" || rj.Job.OriginLeaf != "" {
		t.Fatalf("root job parent handling: %+v err=%v", rj, err)
	}

	// Malformed job records rejected with ErrInvalidEntry.
	for _, bad := range []string{
		`{"type":"entry","id":"bad1","parentId":null,"advance":false,"kind":"job","ts":"2026-12-29T08:00:00Z","payload":{"phase":"starting"}}`,
		`{"type":"entry","id":"bad2","parentId":null,"advance":false,"kind":"job","ts":"2026-12-29T08:00:00Z","payload":{"jobId":"j1"}}`,
		`{"type":"entry","id":"bad3","parentId":null,"advance":false,"kind":"job","ts":"2026-12-29T08:00:00Z","payload":{"jobId":"","phase":""}}`,
	} {
		if _, err := decodeEntryLine([]byte(bad)); !errors.Is(err, ErrInvalidEntry) {
			t.Fatalf("expected ErrInvalidEntry for %s, got %v", bad, err)
		}
	}
	// In DecodeLines, a malformed job line in the middle is still a corruption error.
	hline, _ := NewHeader("s1", "g1", "/p", t0)
	e1, _ := EncodeEntry(parents[0])
	badMid := append(append(append(append([]byte{}, hline...), '\n'), e1...), '\n')
	badMid = append(badMid, []byte(`{"type":"entry","id":"bad1","parentId":"u1","advance":false,"kind":"job","ts":"2026-12-29T08:00:00Z","payload":{"phase":"starting"}}`)...)
	badMid = append(badMid, '\n')
	badMid = append(badMid, e1...) // triggers middle error (before duplicate check)
	if _, _, _, err := DecodeLines(bytes.NewReader(badMid)); err == nil {
		t.Fatal("expected DecodeLines middle corruption error for malformed job line")
	}
	// Bad tail (final line, with LF) is still treated as bad tail, not middle corruption.
	badTail := append(append(append([]byte{}, hline...), '\n'), e1...)
	badTail = append(badTail, '\n')
	badTail = append(badTail, []byte(`{"type":"entry","id":"bad1","parentId":"u1","advance":false,"kind":"job","ts":"2026-12-29T08:00:00Z","payload":{}}`+"\n")...)
	_, es, tailOff, err := DecodeLines(bytes.NewReader(badTail))
	if err != nil || len(es) != 1 || tailOff != int64(len(badTail)-len(`{"type":"entry","id":"bad1","parentId":"u1","advance":false,"kind":"job","ts":"2026-12-29T08:00:00Z","payload":{}}`)-1) {
		t.Fatalf("bad tail semantics changed: n=%d off=%d err=%v", len(es), tailOff, err)
	}
}

func TestNoteVariantsRoundTrip(t *testing.T) {
	parent := Entry{ID: "rB", Advance: true, Type: "message", Batch: 1, At: t0, Message: toolRes("cB", message.ResultOK, "ok")}
	notes := []Entry{
		{ID: "n-jr", ParentID: "rB", Advance: true, Type: "note", At: t0, Source: "job_result", ModelVisible: true,
			JobID: "job-9", ExitCode: new(7), CompletionSeq: 12, Note: "all tests pass"},
		{ID: "n-ev", ParentID: "rB", Advance: false, Type: "note", At: t0, Source: "late_evidence", ModelVisible: false,
			EvidenceTarget: "rB", Note: "late log",
			Evidence: &EvidenceRecord{ID: "ev-1", Target: "rB", Status: message.ResultOK, Text: "late log",
				Artifacts: []message.Blob{{ID: "b-art", MediaType: "text/plain", Size: 5}}}},
		{ID: "n-ev-implicit", ParentID: "rB", Advance: false, Type: "note", At: t0, Source: "late_evidence",
			Evidence: &EvidenceRecord{ID: "ev-2", Target: "rB", Status: message.ResultUnknown, Text: "implicit target"}},
		{ID: "n-wi", ParentID: "rB", Advance: false, Type: "note", At: t0, Source: "write_intent",
			WriteIntent: &WriteIntentRecord{Batch: 1, Ordinal: 0, Resource: "a.go",
				Base: &message.Blob{ID: "base-blob", Size: 10}, Intended: &message.Blob{ID: "intended-blob", Size: 20}}},
		{ID: "n-wi-new", ParentID: "rB", Advance: false, Type: "note", At: t0, Source: "write_intent",
			WriteIntent: &WriteIntentRecord{Batch: 1, Ordinal: 1, Resource: "new.go",
				Intended: &message.Blob{ID: "new-intended", Size: 4}}},
		{ID: "n-et-only", ParentID: "rB", Advance: false, Type: "note", At: t0, Source: "late_evidence",
			EvidenceTarget: "rB"},
	}
	entries := append([]Entry{parent}, notes...)
	data, err := EncodeFull(Header{Session: "s", Generation: "g", CWD: "/p", CreatedAt: t0}, entries)
	if err != nil {
		t.Fatal(err)
	}
	_, got, _, err := DecodeLines(bytes.NewReader(data))
	if err != nil || len(got) != len(entries) {
		t.Fatalf("decode notes: n=%d err=%v", len(got), err)
	}

	jr := got[1]
	if jr.Source != "job_result" || !jr.ModelVisible || jr.JobID != "job-9" || jr.ExitCode == nil || *jr.ExitCode != 7 || jr.Note != "all tests pass" || jr.CompletionSeq != 12 {
		t.Fatalf("job_result note fields lost: %+v", jr)
	}
	hi := jr.ToHistoryItem()
	if hi.Source != "job_result" || !hi.ModelVisible || hi.JobID != "job-9" || hi.ExitCode == nil || *hi.ExitCode != 7 || hi.Summary != "all tests pass" {
		t.Fatalf("job_result ToHistoryItem mismatch: %+v", hi)
	}
	back := FromHistoryItem(hi)
	if back.Source != "job_result" || !back.ModelVisible || back.JobID != "job-9" || back.ExitCode == nil || *back.ExitCode != 7 || back.Summary != "all tests pass" || back.Note != "all tests pass" {
		t.Fatalf("job_result FromHistoryItem mismatch: %+v", back)
	}
	*hi.ExitCode = 99 // deep-copy check
	if *back.ExitCode != 7 || *jr.ExitCode != 7 {
		t.Fatal("ExitCode pointer not deep-copied")
	}

	ev := got[2]
	if !reflect.DeepEqual(notes[1].Evidence, ev.Evidence) || ev.EvidenceTarget != "rB" || ev.ModelVisible || ev.Source != "late_evidence" {
		t.Fatalf("late_evidence note mismatch: %+v", ev)
	}
	if got[3].EvidenceTarget != "rB" {
		t.Fatalf("implicit EvidenceTarget fallback lost: %+v", got[3])
	}
	if !reflect.DeepEqual(notes[3].WriteIntent, got[4].WriteIntent) {
		t.Fatalf("write_intent roundtrip mismatch: %+v", got[4].WriteIntent)
	}
	if got[5].WriteIntent == nil || got[5].WriteIntent.Base != nil || got[5].WriteIntent.Intended.ID != "new-intended" {
		t.Fatalf("write_intent create intent roundtrip mismatch: %+v", got[5].WriteIntent)
	}
	if got[6].EvidenceTarget != "rB" {
		t.Fatalf("standalone EvidenceTarget lost: %+v", got[6])
	}

	// Verification note behavior unchanged.
	v := Entry{ID: "v1", ParentID: "rB", Advance: false, Type: "note", Source: "verification", Summary: "已核实",
		Verification: &session.Verification{ID: "ver-1", Target: "rB", Conclusion: "applied", Text: "已核实"}}
	vb, err := EncodeEntry(v)
	if err != nil {
		t.Fatal(err)
	}
	vd, err := decodeEntryLine(vb)
	if err != nil || vd.Summary != "已核实" || vd.Verification == nil || vd.Verification.Target != "rB" || vd.ToHistoryItem().Summary != "已核实" {
		t.Fatalf("verification note behavior changed: %+v err=%v", vd, err)
	}
}

func TestProjectMessagesAndCutWithJobNotes(t *testing.T) {
	exit7 := 7
	entries := []Entry{
		{ID: "u1", Advance: true, Type: "message", At: t0, Message: textMsg("user", "U1")},
		{ID: "a1", ParentID: "u1", Advance: true, Type: "message", Batch: 1, At: t0, Message: &message.Message{Role: "assistant", Parts: []message.Part{
			message.Call{ID: "cA", Name: "edit", Arguments: `{}`},
			message.Call{ID: "cB", Name: "read", Arguments: `{}`},
		}}},
		{ID: "rB", ParentID: "a1", Advance: true, Type: "message", Batch: 1, Ordinal: 1, At: t0, Message: toolRes("cB", message.ResultOK, "B")},
		{ID: "side", ParentID: "rB", Advance: false, Type: "note", At: t0, Source: "job_result", ModelVisible: true, JobID: "job-side", ExitCode: &exit7, Note: "side note"},
		{ID: "rA", ParentID: "side", Advance: true, Type: "message", Batch: 1, Ordinal: 0, At: t0, Message: toolRes("cA", message.ResultOK, "A")},
		{ID: "jr", ParentID: "rA", Advance: true, Type: "note", At: t0, Source: "job_result", ModelVisible: true, JobID: "job-7", ExitCode: &exit7, Note: "后台构建完成"},
		{ID: "u2", ParentID: "jr", Advance: true, Type: "message", At: t0, InputID: "in-u2", Message: textMsg("user", "U2")},
		// Off-path private records attached to u2 (siblings of final leaf, never on u2 path).
		{ID: "priv-ver", ParentID: "rB", Advance: false, Type: "note", Source: "verification", Summary: "核实", Verification: &session.Verification{ID: "v1", Target: "rB", Conclusion: "ok", Text: "核实"}},
		{ID: "priv-ev", ParentID: "rB", Advance: false, Type: "note", Source: "late_evidence", EvidenceTarget: "rB", Note: "迟到证据"},
		{ID: "priv-wi", ParentID: "rB", Advance: false, Type: "note", Source: "write_intent", Note: "写入意图"},
		{ID: "priv-job", ParentID: "jr", Advance: false, Type: "job", Job: &JobRecord{JobID: "job-7", Phase: "terminal", OriginLeaf: "jr"}},
	}
	msgs, err := ProjectMessages(entries, "u2")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 6 {
		t.Fatalf("expected 6 projected messages, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Parts[0].(message.Text) != "U1" {
		t.Fatalf("msgs[0] wrong: %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" {
		t.Fatalf("msgs[1] wrong: %+v", msgs[1])
	}
	if msgs[2].Role != "tool" || msgs[2].Parts[0].(message.Result).For != "cA" ||
		msgs[3].Role != "tool" || msgs[3].Parts[0].(message.Result).For != "cB" {
		t.Fatalf("tool results not grouped A then B after assistant: %+v %+v", msgs[2], msgs[3])
	}
	wantText := "[后台作业 job-7 完成 · 退出码 7] 后台构建完成"
	if msgs[4].Role != "user" || string(msgs[4].Parts[0].(message.Text)) != wantText {
		t.Fatalf("job_result user text mismatch: %+v", msgs[4])
	}
	if msgs[5].Role != "user" || msgs[5].Parts[0].(message.Text) != "U2" {
		t.Fatalf("msgs[5] wrong: %+v", msgs[5])
	}

	// Non-modelVisible job_result note on path is not projected.
	hidden := append(append([]Entry{}, entries...),
		Entry{ID: "jr-hidden", ParentID: "u2", Advance: true, Type: "note", Source: "job_result", ModelVisible: false, JobID: "job-h", ExitCode: &exit7, Note: "hidden"},
		Entry{ID: "jr-nosource", ParentID: "jr-hidden", Advance: true, Type: "note", ModelVisible: true, JobID: "job-h2", Note: "not job_result"},
		Entry{ID: "leaf-end", ParentID: "jr-nosource", Advance: true, Type: "message", Message: textMsg("user", "end")},
	)
	hmsgs, err := ProjectMessages(hidden, "leaf-end")
	if err != nil || len(hmsgs) != 7 || hmsgs[6].Parts[0].(message.Text) != "end" {
		t.Fatalf("non-modelVisible notes projected: n=%d err=%v", len(hmsgs), err)
	}

	// Cut checks.
	gFull, err := Build(entries)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveCut(gFull, "u2", "priv-job", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("side job record must be rejected as cut target: %v", err)
	}
	// Non-advancing ancestor on parent chain still rejected.
	if _, _, err := ResolveCut(gFull, "u2", "u2", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("path with non-advancing side ancestor must fail cut: %v", err)
	}
	// Clean advancing chain containing job_result note after closed batch is allowed.
	cleanPath := []Entry{entries[0], entries[1], entries[2],
		{ID: "rA-clean", ParentID: "rB", Advance: true, Type: "message", Batch: 1, Ordinal: 0, Message: toolRes("cA", message.ResultOK, "A")},
		{ID: "jr-clean", ParentID: "rA-clean", Advance: true, Type: "note", Source: "job_result", ModelVisible: true, JobID: "job-7", ExitCode: &exit7, Note: "done"},
		{ID: "u2-clean", ParentID: "jr-clean", Advance: true, Type: "message", Message: textMsg("user", "after")},
	}
	gc, err := Build(cleanPath)
	if err != nil {
		t.Fatal(err)
	}
	if res, _, err := ResolveCut(gc, "u2-clean", "u2-clean", ForkTarget); err != nil || res != "u2-clean" {
		t.Fatalf("job_result note after closed batch should allow cut: res=%q err=%v", res, err)
	}
	if res, _, err := ResolveCut(gc, "u2-clean", "jr-clean", ForkTarget); err != nil || res != "jr-clean" {
		t.Fatalf("job_result note itself after closed batch should be cuttable via Fork: res=%q err=%v", res, err)
	}
	// Non-modelVisible note on path still rejected by cut closure.
	gcHidden, _ := Build(hidden)
	if _, _, err := ResolveCut(gcHidden, "leaf-end", "leaf-end", ForkTarget); !errors.Is(err, ErrInvalidCut) {
		t.Fatalf("non-modelVisible note on cut path must fail: %v", err)
	}
	// Unpaired call still rejected even with job_result notes around.
	unpaired := []Entry{entries[0], entries[1], entries[2],
		{ID: "jr-unpaired", ParentID: "rB", Advance: true, Type: "note", Source: "job_result", ModelVisible: true, JobID: "job-7", ExitCode: new(7), Note: "done"},
	}
	if _, err := ProjectMessages(unpaired, "jr-unpaired"); !errors.Is(err, ErrUnpaired) {
		t.Fatalf("expected ErrUnpaired for unpaired call, got %v", err)
	}
	// Fallback exitCode when nil is 0, and Summary fallback text works.
	noExit := []Entry{
		{ID: "u", Advance: true, Type: "message", Message: textMsg("user", "u")},
		{ID: "jn", ParentID: "u", Advance: true, Type: "note", Source: "job_result", ModelVisible: true, JobID: "job-x", Summary: "summary body"},
	}
	jm, err := ProjectMessages(noExit, "jn")
	if err != nil || len(jm) != 2 || !strings.HasPrefix(string(jm[1].Parts[0].(message.Text)), "[后台作业 job-x 完成 · 退出码 0] summary body") {
		t.Fatalf("exit code / summary fallback wrong: %+v err=%v", jm, err)
	}
}
