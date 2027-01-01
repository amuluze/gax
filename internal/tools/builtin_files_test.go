package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

type fakeBlobStore struct {
	mu    sync.Mutex
	blobs map[string][]byte
	media map[string]string
	order []string
	err   error
	onPut func()
	calls int
}

func newFakeBlobStore() *fakeBlobStore {
	return &fakeBlobStore{blobs: map[string][]byte{}, media: map[string]string{}}
}

func (f *fakeBlobStore) publish(ctx context.Context, sid message.SessionID, mediaType string, r io.Reader) (message.Blob, error) {
	f.mu.Lock()
	cb := f.onPut
	f.calls++
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
	if f.err != nil {
		return message.Blob{}, f.err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return message.Blob{}, err
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	f.mu.Lock()
	f.blobs[id] = data
	f.media[id] = mediaType
	f.order = append(f.order, id)
	f.mu.Unlock()
	return message.Blob{ID: id, MediaType: mediaType, Size: int64(len(data))}, nil
}

type bench struct {
	root  string
	regs  map[string]tool.Registration
	tools map[string]tool.Tool
	store *fakeBlobStore
}

func newBench(t *testing.T, cfg BuiltinConfig) *bench {
	t.Helper()
	if cfg.PublishBlob == nil {
		store := newFakeBlobStore()
		cfg.PublishBlob = store.publish
		b := runBench(t, cfg)
		b.store = store
		return b
	}
	return runBench(t, cfg)
}

func runBench(t *testing.T, cfg BuiltinConfig) *bench {
	t.Helper()
	regs := BuiltinRegistrations(cfg)
	if len(regs) != 5 {
		t.Fatalf("expected 5 registrations, got %d", len(regs))
	}
	names := []string{"read", "write", "edit", "glob", "grep"}
	b := &bench{root: t.TempDir(), regs: map[string]tool.Registration{}, tools: map[string]tool.Tool{}}
	for i, name := range names {
		r := regs[i]
		if r.Name != name || r.Source != "builtin" || r.Description == "" || r.Schema == "" {
			t.Fatalf("bad registration %+v", r)
		}
		var schema map[string]any
		if err := json.Unmarshal([]byte(r.Schema), &schema); err != nil || schema["type"] != "object" {
			t.Fatalf("bad schema for %s: %v", name, err)
		}
		wantEffect := tool.Read
		if name == "write" || name == "edit" {
			wantEffect = tool.Write
		}
		if r.Effect != wantEffect {
			t.Fatalf("%s effect = %v, want %v", name, r.Effect, wantEffect)
		}
		inst, err := r.New("s-test")
		if err != nil || inst == nil {
			t.Fatalf("New(%s): %v", name, err)
		}
		b.regs[name] = r
		b.tools[name] = inst
	}
	return b
}

func (b *bench) run(t *testing.T, name, args string) (message.Result, message.Call) {
	t.Helper()
	return b.runCtx(t.Context(), t, name, args)
}

func (b *bench) runCtx(ctx context.Context, t *testing.T, name, args string) (message.Result, message.Call) {
	t.Helper()
	call := message.Call{ID: message.CallID("c-" + name), Name: name, Arguments: args}
	res, err := b.tools[name].Execute(ctx, tool.Invocation{
		Call: call, CWD: b.root, SessionID: "s-test",
	}, nil)
	if err != nil {
		t.Fatalf("%s returned Go error: %v", name, err)
	}
	if res.For != call.ID {
		t.Fatalf("%s result For = %q, want %q", name, res.For, call.ID)
	}
	return res, call
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func testSHAHex(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func writeDisk(t *testing.T, root, rel string, content []byte) string {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// applyUnifiedForTest is a tiny independent unified-diff parser asserting hunk math.
func applyUnifiedForTest(t *testing.T, base, diff string) string {
	t.Helper()
	oldLines := splitTestLines(base)
	out := []string{}
	srcIdx := 0
	lines := strings.Split(diff, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if !strings.HasPrefix(line, "@@") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			t.Fatalf("bad hunk header %q", line)
		}
		oStart, oCount := parseRangeTest(t, fields[1])
		_, nCount := parseRangeTest(t, fields[2])
		hStart := oStart - 1
		if oCount == 0 {
			hStart = oStart
		}
		if hStart < srcIdx || hStart > len(oldLines) {
			t.Fatalf("hunk start %d out of bounds (srcIdx=%d len=%d) in %q", hStart, srcIdx, len(oldLines), line)
		}
		for srcIdx < hStart {
			out = append(out, oldLines[srcIdx])
			srcIdx++
		}
		seenOld, seenNew := 0, 0
		for i++; i < len(lines) && (seenOld < oCount || seenNew < nCount); i++ {
			l := lines[i]
			if l == "" {
				t.Fatalf("unexpected empty hunk line")
			}
			switch l[0] {
			case ' ':
				out = append(out, l[1:])
				seenOld++
				seenNew++
				srcIdx++
			case '-':
				seenOld++
				srcIdx++
			case '+':
				out = append(out, l[1:])
				seenNew++
			default:
				t.Fatalf("unexpected hunk line %q", l)
			}
		}
		i--
		if seenOld != oCount || seenNew != nCount {
			t.Fatalf("hunk count mismatch got (%d,%d) want (%d,%d)", seenOld, seenNew, oCount, nCount)
		}
	}
	for srcIdx < len(oldLines) {
		out = append(out, oldLines[srcIdx])
		srcIdx++
	}
	res := strings.Join(out, "\n")
	if strings.HasSuffix(base, "\n") && res != "" {
		res += "\n"
	}
	return res
}

func parseRangeTest(t *testing.T, s string) (int, int) {
	t.Helper()
	s = strings.TrimPrefix(s, "-")
	s = strings.TrimPrefix(s, "+")
	parts := strings.Split(s, ",")
	a, err := strconv.Atoi(parts[0])
	if err != nil {
		t.Fatalf("bad range %q", s)
	}
	b := 1
	if len(parts) == 2 {
		b, err = strconv.Atoi(parts[1])
		if err != nil {
			t.Fatalf("bad count %q", s)
		}
	}
	return a, b
}

func splitTestLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func TestBuiltinResourcesAndStrictArgsK09(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	readReg := b.regs["read"]
	p := writeDisk(t, b.root, "a.txt", []byte("hello\n"))
	res, err := readReg.Resources(message.Call{Name: "read", Arguments: `{"path":"` + p + `"}`})
	if err != nil || len(res) != 1 || res[0].Kind != "path" || res[0].Key != policyPath(p, b.root) {
		t.Fatalf("read resources: %v %v", res, err)
	}
	if _, err := readReg.Resources(message.Call{Name: "read", Arguments: `{"offset":1}`}); err == nil {
		t.Fatal("missing path must fail Resources")
	}
	for _, n := range []string{"glob", "grep"} {
		if _, err := b.regs[n].Resources(message.Call{Name: n, Arguments: `{"pattern":"x"}`}); err == nil {
			t.Fatalf("%s Resources should return unknown scope error", n)
		}
	}
	mres, err := b.regs["write"].Resources(message.Call{Name: "write", Arguments: mustJSON(map[string]any{
		"files": []map[string]any{{"path": filepath.Join(b.root, "z.txt"), "content": "1"}, {"path": filepath.Join(b.root, "a.txt"), "content": "2"}},
	})})
	if err != nil || len(mres) != 2 || mres[0].Key != policyPath(filepath.Join(b.root, "a.txt"), b.root) || mres[1].Key != policyPath(filepath.Join(b.root, "z.txt"), b.root) {
		t.Fatalf("multi write resources: %v %v", mres, err)
	}

	// Strict validation cases.
	cases := []struct{ name, args string }{
		{"read", `{"path":"a.txt","bogus":1}`},
		{"read", `{"path":"a.txt"} {"path":"b.txt"}`},
		{"read", `{"path":123}`},
		{"read", `{"path":"a.txt","offset":0}`},
		{"read", `null`},
		{"read", `[1]`},
		{"write", `{"path":"a.txt","content":"x","patch":"y"}`},
		{"write", `{"path":"a.txt","files":[{"path":"b.txt","content":"y"}]}`},
		{"write", `{"files":[]}`},
		{"edit", `{"path":"a.txt","oldText":"","newText":"y"}`},
		{"glob", `{"pattern":""}`},
		{"grep", `{"pattern":"["}`},
	}
	for _, tc := range cases {
		got, _ := b.run(t, tc.name, tc.args)
		if got.Status != message.ResultError {
			t.Fatalf("%s %s: expected ResultError, got %+v", tc.name, tc.args, got)
		}
	}

	// Arguments string never mutated.
	raw := `{"path":"a.txt","limit":10}`
	call := message.Call{ID: "keep", Name: "read", Arguments: raw}
	before := call.Arguments
	_, _ = b.tools["read"].Execute(t.Context(), tool.Invocation{Call: call, CWD: b.root}, nil)
	if call.Arguments != before {
		t.Fatal("Arguments mutated")
	}
}

func TestReadWindowVersionAndOverflowArtifact(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	content := "l1\nl2\nl3\nl4\nl5\n"
	p := writeDisk(t, b.root, "notes.txt", []byte(content))
	sum := testSHAHex([]byte(content))

	full, _ := b.run(t, "read", `{"path":"notes.txt"}`)
	if full.Status != message.ResultOK {
		t.Fatalf("full read failed: %+v", full)
	}
	if !strings.Contains(full.Text, "gax-version: "+sum) || !strings.Contains(full.Text, "3\tl3") {
		t.Fatalf("missing version or numbered lines: %q", full.Text)
	}
	if strings.Contains(full.Text, "未完整读取") || len(full.Artifacts) != 0 {
		t.Fatalf("full read reported partial: %+v", full)
	}

	part, _ := b.run(t, "read", `{"path":"notes.txt","offset":2,"limit":2}`)
	if part.Status != message.ResultOK {
		t.Fatalf("window read failed: %+v", part)
	}
	if !strings.Contains(part.Text, "gax-version: "+sum) || !strings.Contains(part.Text, "2\tl2") || !strings.Contains(part.Text, "3\tl3") {
		t.Fatalf("window wrong: %q", part.Text)
	}
	if strings.Contains(part.Text, "4\tl4") {
		t.Fatalf("window leaked line 4: %q", part.Text)
	}
	if !strings.Contains(part.Text, "未完整读取") || len(part.Artifacts) != 1 {
		t.Fatalf("expected partial marker and artifact: %+v", part)
	}
	art := b.store.blobs[part.Artifacts[0].ID]
	if string(art) != content {
		t.Fatalf("artifact is not full original bytes: %q", art)
	}

	longLine := strings.Repeat("x", 5000)
	writeDisk(t, b.root, "long.txt", []byte(longLine+"\nshort\n"))
	lp, _ := b.run(t, "read", `{"path":"long.txt"}`)
	if !strings.Contains(lp.Text, "未完整读取") || len(lp.Artifacts) != 1 {
		t.Fatalf("line truncation must mark partial with artifact: %+v", lp)
	}

	// Overflow publish failure => ResultError (not an unverified ref).
	failStore := newFakeBlobStore()
	failStore.err = errors.New("disk full")
	bFail := newBench(t, BuiltinConfig{PublishBlob: failStore.publish})
	rf, _ := bFail.run(t, "read", `{"path":"`+p+`","limit":1}`)
	if rf.Status != message.ResultError || len(rf.Artifacts) != 0 {
		t.Fatalf("overflow publish failure must be ResultError without artifacts: %+v", rf)
	}
}

func TestReadImagePNGAndSensitivePaths(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	writeDisk(t, b.root, "pic.png", buf.Bytes())
	r, _ := b.run(t, "read", `{"path":"pic.png"}`)
	if r.Status != message.ResultOK || len(r.Images) != 1 {
		t.Fatalf("expected image result: %+v", r)
	}
	blob := r.Images[0].Ref
	if !bytes.Equal(b.store.blobs[blob.ID], buf.Bytes()) || blob.MediaType != "image/png" {
		t.Fatalf("image blob mismatch: %+v", blob)
	}
	if !strings.Contains(r.Text, "gax-version: "+testSHAHex(buf.Bytes())) {
		t.Fatalf("image text missing version: %q", r.Text)
	}
	// Artifacts must never be promoted to Images.
	writeDisk(t, b.root, "bin.dat", []byte{0, 1, 2, 0xff, 0xfe})
	br, _ := b.run(t, "read", `{"path":"bin.dat"}`)
	if len(br.Images) != 0 {
		t.Fatalf("binary non-image produced Images: %+v", br)
	}

	// Sensitive paths and symlink aliases denied.
	writeDisk(t, b.root, ".env", []byte("SECRET=1\n"))
	writeDisk(t, b.root, ".env.local", []byte("SECRET=2\n"))
	writeDisk(t, b.root, ".env.example", []byte("SECRET=example\n"))
	if err := os.Symlink(filepath.Join(b.root, ".env"), filepath.Join(b.root, "innocent.txt")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{".env", ".env.local", "innocent.txt", ".ssh/id_rsa"} {
		if p == ".ssh/id_rsa" {
			writeDisk(t, b.root, ".ssh/id_rsa", []byte("key"))
		}
		got, _ := b.run(t, "read", mustJSON(map[string]any{"path": p}))
		if got.Status != message.ResultError {
			t.Fatalf("read %s should be denied: %+v", p, got)
		}
	}
}

func TestWriteCreateDiffVersionAndEvidenceK09(t *testing.T) {
	store := newFakeBlobStore()
	b := newBench(t, BuiltinConfig{PublishBlob: store.publish})
	w, _ := b.run(t, "write", `{"path":"sub/new.txt","content":"alpha\nbeta\ngamma\n"}`)
	if w.Status != message.ResultOK {
		t.Fatalf("create failed: %+v", w)
	}
	disk, err := os.ReadFile(filepath.Join(b.root, "sub/new.txt"))
	if err != nil || string(disk) != "alpha\nbeta\ngamma\n" {
		t.Fatalf("disk content wrong: %q %v", disk, err)
	}
	if !strings.Contains(w.Text, "--- a/") || !strings.Contains(w.Text, "+++ b/") || !strings.Contains(w.Text, "@@") || !strings.Contains(w.Text, "+alpha") {
		t.Fatalf("missing real unified diff: %q", w.Text)
	}
	if !strings.Contains(w.Text, "intended=") {
		t.Fatalf("missing evidence ids: %q", w.Text)
	}

	// Edit file via write with expectedVersion -> diff applies cleanly.
	v1 := testSHAHex(disk)
	w2, _ := b.run(t, "write", mustJSON(map[string]any{
		"path": "sub/new.txt", "content": "alpha\nBETA\ndelta\n", "expectedVersion": v1,
	}))
	if w2.Status != message.ResultOK {
		t.Fatalf("second write failed: %+v", w2)
	}
	// Extract diff portion.
	idx := strings.Index(w2.Text, "--- a/")
	if idx < 0 {
		t.Fatal("no diff header")
	}
	applied := applyUnifiedForTest(t, string(disk), w2.Text[idx:])
	if applied != "alpha\nBETA\ndelta\n" {
		t.Fatalf("unified diff did not apply cleanly: got %q, diff:\n%s", applied, w2.Text[idx:])
	}

	// Without version info -> version_required and zero write.
	writeDisk(t, b.root, "protected.txt", []byte("one\ntwo\nthree\n"))
	orig, _ := os.ReadFile(filepath.Join(b.root, "protected.txt"))
	vr, _ := b.run(t, "write", `{"path":"protected.txt","content":"clobber\n"}`)
	if vr.Status != message.ResultError || !strings.Contains(vr.Text, "version_required") {
		t.Fatalf("expected version_required: %+v", vr)
	}
	after, _ := os.ReadFile(filepath.Join(b.root, "protected.txt"))
	if !bytes.Equal(orig, after) {
		t.Fatal("version_required modified file")
	}

	// Read populates versionBook; external edit then write causes version_conflict even with overwrite=true.
	rd, _ := b.run(t, "read", `{"path":"protected.txt"}`)
	if rd.Status != message.ResultOK {
		t.Fatalf("read failed: %+v", rd)
	}
	writeDisk(t, b.root, "protected.txt", []byte("EXTERNAL\nCHANGE\n"))
	wc, _ := b.run(t, "write", `{"path":"protected.txt","content":"mine\n","overwrite":true}`)
	if wc.Status != message.ResultError || !strings.Contains(wc.Text, "version_conflict") || !strings.Contains(wc.Text, testSHAHex([]byte("EXTERNAL\nCHANGE\n"))) || !strings.Contains(wc.Text, "EXTERNAL") {
		t.Fatalf("expected version_conflict with fresh hash/snippet: %+v", wc)
	}
	after2, _ := os.ReadFile(filepath.Join(b.root, "protected.txt"))
	if string(after2) != "EXTERNAL\nCHANGE\n" {
		t.Fatal("conflict overwrote external edit")
	}

	// Matching expectedVersion succeeds.
	okW, _ := b.run(t, "write", mustJSON(map[string]any{
		"path": "protected.txt", "content": "mine\n", "expectedVersion": testSHAHex(after2),
	}))
	if okW.Status != message.ResultOK {
		t.Fatalf("expectedVersion write failed: %+v", okW)
	}
}

func TestK52BeforeRenameAndPublishFailure(t *testing.T) {
	// beforeRename external modification must be preserved and cause refusal.
	store := newFakeBlobStore()
	hookRan := false
	cfg := BuiltinConfig{PublishBlob: store.publish}
	cfg.beforeRename = func(path string) {
		hookRan = true
		if err := os.WriteFile(path, []byte("RACED BY EDITOR\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := newBench(t, cfg)
	writeDisk(t, b.root, "race.txt", []byte("initial\n"))
	r, _ := b.run(t, "read", `{"path":"race.txt"}`)
	if r.Status != message.ResultOK {
		t.Fatal(r)
	}
	w, _ := b.run(t, "write", `{"path":"race.txt","content":"replacement\n"}`)
	if !hookRan {
		t.Fatal("beforeRename hook not called")
	}
	if w.Status != message.ResultError || !strings.Contains(w.Text, "version_conflict") {
		t.Fatalf("expected version_conflict from race: %+v", w)
	}
	got, _ := os.ReadFile(filepath.Join(b.root, "race.txt"))
	if string(got) != "RACED BY EDITOR\n" {
		t.Fatalf("external bytes not preserved: %q", got)
	}

	// Publish failure causes zero write on create, overwrite, and edit.
	failing := newFakeBlobStore()
	failing.err = errors.New("blob store offline")
	bFail := newBench(t, BuiltinConfig{PublishBlob: failing.publish})
	c, _ := bFail.run(t, "write", `{"path":"never.txt","content":"nope"}`)
	if c.Status != message.ResultError {
		t.Fatalf("create should fail on evidence failure: %+v", c)
	}
	if _, err := os.Stat(filepath.Join(bFail.root, "never.txt")); !os.IsNotExist(err) {
		t.Fatalf("create left file behind after evidence failure: %v", err)
	}
	existing := writeDisk(t, bFail.root, "exist.txt", []byte("before\n"))
	o, _ := bFail.run(t, "write", mustJSON(map[string]any{
		"path": "exist.txt", "content": "after\n", "expectedVersion": testSHAHex([]byte("before\n")),
	}))
	if o.Status != message.ResultError {
		t.Fatal("overwrite should fail on evidence failure")
	}
	data, _ := os.ReadFile(existing)
	if string(data) != "before\n" {
		t.Fatalf("evidence failure modified target: %q", data)
	}

	// PublishBlob nil refuses overwrite.
	nilStore := newBench(t, BuiltinConfig{PublishBlob: nil})
	// newBench substitutes fake store when nil; construct directly:
	cfgNil := BuiltinConfig{PublishBlob: nil}
	regs := BuiltinRegistrations(cfgNil)
	for _, reg := range regs {
		if reg.Name == "write" {
			inst, _ := reg.New("s-nil")
			res, err := inst.Execute(t.Context(), tool.Invocation{Call: message.Call{ID: "x", Name: "write", Arguments: mustJSON(map[string]any{
				"path": existing, "content": "nil evidence\n", "expectedVersion": testSHAHex([]byte("before\n")),
			})}, CWD: bFail.root}, nil)
			if err != nil || res.Status != message.ResultError {
				t.Fatalf("nil PublishBlob overwrite must refuse: %+v %v", res, err)
			}
			data2, _ := os.ReadFile(existing)
			if string(data2) != "before\n" {
				t.Fatal("nil evidence overwrite modified file")
			}
		}
	}
	_ = nilStore
}

func TestEditReplaceAndMultiPartialFailureK09(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	writeDisk(t, b.root, "e.txt", []byte("foo bar foo baz\n"))
	b.run(t, "read", `{"path":"e.txt"}`)

	amb, _ := b.run(t, "edit", `{"path":"e.txt","oldText":"foo","newText":"X"}`)
	if amb.Status != message.ResultError || !strings.Contains(amb.Text, "2") {
		t.Fatalf("ambiguous edit must report count 2: %+v", amb)
	}
	if data, _ := os.ReadFile(filepath.Join(b.root, "e.txt")); string(data) != "foo bar foo baz\n" {
		t.Fatal("failed edit modified file")
	}

	miss, _ := b.run(t, "edit", `{"path":"e.txt","oldText":"nope","newText":"X"}`)
	if miss.Status != message.ResultError || !strings.Contains(miss.Text, "0") {
		t.Fatalf("missing oldText must report 0 occurrences: %+v", miss)
	}

	one, _ := b.run(t, "edit", `{"path":"e.txt","oldText":"bar","newText":"BAR"}`)
	if one.Status != message.ResultOK {
		t.Fatalf("unique edit failed: %+v", one)
	}
	if data, _ := os.ReadFile(filepath.Join(b.root, "e.txt")); string(data) != "foo BAR foo baz\n" {
		t.Fatalf("unique edit wrong disk: %q", data)
	}
	if !strings.Contains(one.Text, "@@") || !strings.Contains(one.Text, "-foo bar foo baz") || !strings.Contains(one.Text, "+foo BAR foo baz") {
		t.Fatalf("edit missing unified diff: %q", one.Text)
	}

	all, _ := b.run(t, "edit", `{"path":"e.txt","oldText":"foo","newText":"FOO","replaceAll":true}`)
	if all.Status != message.ResultOK {
		t.Fatalf("replaceAll failed: %+v", all)
	}
	if data, _ := os.ReadFile(filepath.Join(b.root, "e.txt")); string(data) != "FOO BAR FOO baz\n" {
		t.Fatalf("replaceAll wrong disk: %q", data)
	}

	// Multi-file partial failure: one OK, one version conflict; success kept, no rollback claim.
	writeDisk(t, b.root, "m2.txt", []byte("old\n"))
	writeDisk(t, b.root, "m2.txt", []byte("externally changed\n"))
	mres, _ := b.run(t, "write", mustJSON(map[string]any{
		"files": []map[string]any{
			{"path": "m1.txt", "content": "v1\n"},
			{"path": "m2.txt", "content": "mine\n", "expectedVersion": testSHAHex([]byte("old\n"))},
		},
	}))
	if mres.Status != message.ResultError || !strings.Contains(mres.Text, "OK") || !strings.Contains(mres.Text, "FAILED") {
		t.Fatalf("multi partial result wrong: %+v", mres)
	}
	if d, _ := os.ReadFile(filepath.Join(b.root, "m1.txt")); string(d) != "v1\n" {
		t.Fatalf("m1 should be created: %q", d)
	}
	if d, _ := os.ReadFile(filepath.Join(b.root, "m2.txt")); string(d) != "externally changed\n" {
		t.Fatalf("m2 should not be overwritten: %q", d)
	}
}

func TestEditModesAndPatchApplyK09(t *testing.T) {
	repRegs := BuiltinRegistrations(BuiltinConfig{EditMode: "replace"})
	patRegs := BuiltinRegistrations(BuiltinConfig{EditMode: "patch"})
	var repSchema, patSchema string
	for _, r := range repRegs {
		if r.Name == "edit" {
			repSchema = r.Schema
		}
	}
	for _, r := range patRegs {
		if r.Name == "edit" {
			patSchema = r.Schema
		}
	}
	if strings.Contains(repSchema, "patch") || strings.Contains(patSchema, "oldText") || repSchema == patSchema {
		t.Fatalf("schemas not isolated by EditMode:\nreplace=%s\npatch=%s", repSchema, patSchema)
	}

	bRep := newBench(t, BuiltinConfig{EditMode: "replace"})
	writeDisk(t, bRep.root, "p.txt", []byte("a\nb\nc\n"))
	bRep.run(t, "read", `{"path":"p.txt"}`)
	badMode, _ := bRep.run(t, "edit", `{"path":"p.txt","patch":"@@ -1 +1 @@\n-a\n+x\n"}`)
	if badMode.Status != message.ResultError {
		t.Fatal("replace mode accepted patch arg")
	}

	bPat := newBench(t, BuiltinConfig{EditMode: "patch"})
	writeDisk(t, bPat.root, "p.txt", []byte("a\nb\nc\nd\ne\n"))
	bPat.run(t, "read", `{"path":"p.txt"}`)
	patch := "--- a/p.txt\n+++ b/p.txt\n@@ -2,3 +2,3 @@\n b\n-c\n+CHANGED\n d\n"
	pres, _ := bPat.run(t, "edit", mustJSON(map[string]any{"path": "p.txt", "patch": patch}))
	if pres.Status != message.ResultOK {
		t.Fatalf("patch apply failed: %+v", pres)
	}
	if d, _ := os.ReadFile(filepath.Join(bPat.root, "p.txt")); string(d) != "a\nb\nCHANGED\nd\ne\n" {
		t.Fatalf("patch result wrong: %q", d)
	}
	if !strings.Contains(pres.Text, "@@") {
		t.Fatalf("patch edit did not return unified diff: %q", pres.Text)
	}

	oldPatchModeCall, _ := bPat.run(t, "edit", `{"path":"p.txt","oldText":"a","newText":"z"}`)
	if oldPatchModeCall.Status != message.ResultError {
		t.Fatal("patch mode accepted oldText")
	}
	before, _ := os.ReadFile(filepath.Join(bPat.root, "p.txt"))
	badPatch := "@@ -2,2 +2,2 @@\n NOPE\n-missing\n+WRONG\n"
	badRes, _ := bPat.run(t, "edit", mustJSON(map[string]any{"path": "p.txt", "patch": badPatch}))
	if badRes.Status != message.ResultError || (!strings.Contains(badRes.Text, "version_conflict") && !strings.Contains(strings.ToLower(badRes.Text), "context")) {
		t.Fatalf("bad context patch should fail with conflict/context: %+v", badRes)
	}
	after, _ := os.ReadFile(filepath.Join(bPat.root, "p.txt"))
	if !bytes.Equal(before, after) {
		t.Fatal("failed patch modified file")
	}
}

func TestGlobGitignoreSensitiveAndOrder(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	writeDisk(t, b.root, ".gitignore", []byte("# comment\n*.log\n!keep.log\nignored/\nsecret-dir/**/*.tmp\n"))
	writeDisk(t, b.root, "a.txt", []byte("a"))
	writeDisk(t, b.root, "b.log", []byte("b"))
	writeDisk(t, b.root, "keep.log", []byte("k"))
	writeDisk(t, b.root, "sub/c.txt", []byte("c"))
	writeDisk(t, b.root, "ignored/d.txt", []byte("d"))
	writeDisk(t, b.root, "secret-dir/x/y.tmp", []byte("t"))
	writeDisk(t, b.root, ".git/config", []byte("[core]"))
	writeDisk(t, b.root, ".env", []byte("A=1"))
	writeDisk(t, b.root, ".env.example", []byte("A="))
	writeDisk(t, b.root, ".ssh/id_ed25519", []byte("key"))
	if err := os.Symlink(filepath.Join(b.root, ".env"), filepath.Join(b.root, "alias-link.txt")); err != nil {
		t.Fatal(err)
	}

	g, _ := b.run(t, "glob", `{"pattern":"**/*"}`)
	if g.Status != message.ResultOK {
		t.Fatalf("glob failed: %+v", g)
	}
	paths := nonEmptyLines(g.Text)
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	if strings.Join(paths, ",") != strings.Join(sorted, ",") {
		t.Fatalf("glob output not sorted: %v", paths)
	}
	joined := "\n" + strings.Join(paths, "\n") + "\n"
	for _, want := range []string{"\na.txt\n", "\nsub/c.txt\n", "\nkeep.log\n", "\n.env.example\n"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("glob missing %q in %v", want, paths)
		}
	}
	for _, p := range paths {
		switch p {
		case "b.log", "d.txt", "ignored/d.txt", ".git/config", ".env", ".ssh/id_ed25519", "alias-link.txt", "secret-dir/x/y.tmp":
			t.Fatalf("glob included forbidden entry %q in %v", p, paths)
		}
		if strings.HasPrefix(p, ".git/") || strings.HasPrefix(p, "ignored/") || strings.HasPrefix(p, ".ssh/") {
			t.Fatalf("sensitive/ignored dir leaked: %v", paths)
		}
	}

	// Deterministic repeat + overflow artifact.
	g2, _ := b.run(t, "glob", `{"pattern":"**/*"}`)
	if g2.Text != g.Text {
		t.Fatal("glob non-deterministic")
	}
	for i := range 20 {
		writeDisk(t, b.root, fmt.Sprintf("many/f%02d.txt", i), []byte("x"))
	}
	gOver, _ := b.run(t, "glob", `{"pattern":"many/*","limit":5}`)
	if gOver.Status != message.ResultOK || len(gOver.Artifacts) != 1 || !strings.Contains(gOver.Text, "未") && !strings.Contains(strings.ToLower(gOver.Text), "truncat") {
		t.Fatalf("glob overflow expected artifact and note: %+v", gOver)
	}
	fullList := string(b.store.blobs[gOver.Artifacts[0].ID])
	if len(nonEmptyLines(fullList)) != 20 {
		t.Fatalf("glob overflow artifact should hold all 20 paths: %q", fullList)
	}
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func TestGrepRegexBinaryGitignoreAndSensitive(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	writeDisk(t, b.root, "src/a.go", []byte("package src\n// TODO fix this\nvar Todo = 1\n"))
	writeDisk(t, b.root, "src/b.txt", []byte("todo lowercase\n"))
	writeDisk(t, b.root, "skip.log", []byte("TODO ignored log\n"))
	writeDisk(t, b.root, ".gitignore", []byte("*.log\n"))
	writeDisk(t, b.root, ".env", []byte("TODO=secret-token\n"))
	writeDisk(t, b.root, "binary.bin", append([]byte("TODO\x00"), []byte{0x01, 0x02}...))
	if err := os.Symlink(filepath.Join(b.root, ".env"), filepath.Join(b.root, "link.txt")); err != nil {
		t.Fatal(err)
	}

	r, _ := b.run(t, "grep", `{"pattern":"(?i)todo","glob":"*.go"}`)
	if r.Status != message.ResultOK {
		t.Fatalf("grep failed: %+v", r)
	}
	lines := nonEmptyLines(r.Text)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "src/a.go:2:") || !strings.HasPrefix(lines[1], "src/a.go:3:") {
		t.Fatalf("unexpected grep lines: %v", lines)
	}

	all, _ := b.run(t, "grep", `{"pattern":"TODO"}`)
	if all.Status != message.ResultOK {
		t.Fatal(all)
	}
	if strings.Contains(all.Text, "binary.bin") || strings.Contains(all.Text, "skip.log") || strings.Contains(all.Text, ".env") || strings.Contains(all.Text, "link.txt") || strings.Contains(all.Text, "secret-token") {
		t.Fatalf("grep leaked binary/ignored/sensitive content: %q", all.Text)
	}
	if !strings.Contains(all.Text, "src/a.go:2:") {
		t.Fatalf("grep missed valid match: %q", all.Text)
	}

	// Explicit sensitive path (direct or symlink alias) must be rejected and never opened.
	for _, p := range []string{".env", "link.txt"} {
		er, _ := b.run(t, "grep", mustJSON(map[string]any{"pattern": "TODO", "path": p}))
		if er.Status != message.ResultError || strings.Contains(er.Text, "secret-token") {
			t.Fatalf("explicit grep on %s not rejected: %+v", p, er)
		}
	}

	// Overflow artifact holds all matches.
	for i := range 10 {
		writeDisk(t, b.root, fmt.Sprintf("hits/h%d.txt", i), []byte("needle here\n"))
	}
	ov, _ := b.run(t, "grep", `{"pattern":"needle","limit":3}`)
	if ov.Status != message.ResultOK || len(ov.Artifacts) != 1 || len(nonEmptyLines(ov.Text)) < 3 {
		t.Fatalf("grep overflow: %+v", ov)
	}
	fullMatches := nonEmptyLines(string(b.store.blobs[ov.Artifacts[0].ID]))
	if len(fullMatches) != 10 {
		t.Fatalf("expected 10 full matches in artifact, got %d", len(fullMatches))
	}
}

func TestProjectDenyAndCanceledContext(t *testing.T) {
	b := newBench(t, BuiltinConfig{
		ProjectDeny: func(cwd string) []string { return []string{"private/*.key"} },
	})
	writeDisk(t, b.root, "private/a.key", []byte("secret"))
	writeDisk(t, b.root, "private/ok.txt", []byte("ok"))
	for _, name := range []string{"read", "write", "edit"} {
		var args string
		switch name {
		case "read":
			args = `{"path":"private/a.key"}`
		case "write":
			args = `{"path":"private/a.key","content":"x","expectedVersion":"x"}`
		case "edit":
			args = `{"path":"private/a.key","oldText":"a","newText":"b"}`
		}
		res, _ := b.run(t, name, args)
		if res.Status != message.ResultError {
			t.Fatalf("%s bypassed projectDeny: %+v", name, res)
		}
	}
	g, _ := b.run(t, "glob", `{"pattern":"private/*"}`)
	if strings.Contains(g.Text, "a.key") {
		t.Fatalf("glob leaked projectDeny file: %q", g.Text)
	}
	gr, _ := b.run(t, "grep", `{"pattern":"secret","path":"private"}`)
	if gr.Status != message.ResultOK || strings.Contains(gr.Text, "a.key") {
		t.Fatalf("grep projectDeny should skip denied file cleanly: %+v", gr)
	}

	// Canceled before side effect -> ResultCanceled, no file written.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cr, _ := b.runCtx(ctx, t, "write", `{"path":"canceled.txt","content":"x"}`)
	if cr.Status != message.ResultCanceled {
		t.Fatalf("expected ResultCanceled, got %+v", cr)
	}
	if _, err := os.Stat(filepath.Join(b.root, "canceled.txt")); !os.IsNotExist(err) {
		t.Fatal("canceled write created file")
	}
}
func TestUnifiedDiffRoundTripManyShapes(t *testing.T) {
	cases := [][2]string{
		{"", "a\nb\nc\n"},
		{"a\nb\nc\n", ""},
		{"a\nb\nc\n", "x\na\nb\nc\ny\n"},
		{"a\nb\nc\n", "a\nc\n"},
		{"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n", "1\nX\n3\n4\n5\n6\n7\n8\nY\n10\n"},
		{"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n", "0\n2\n3\nCHANGED\n5\n6\n7\n8\n9\n10\nextra\n"},
		{"same\nsame\n", "same\n"},
	}
	for i, tc := range cases {
		diff := unifiedDiff(tc[0], tc[1], "a/f", "b/f")
		got := applyUnifiedForTest(t, tc[0], diff)
		if strings.Join(splitTestLines(got), "|") != strings.Join(splitTestLines(tc[1]), "|") {
			t.Fatalf("case %d roundtrip mismatch:\nbase=%q\nnew=%q\ngot=%q\ndiff:\n%s", i, tc[0], tc[1], got, diff)
		}
	}
}

func TestEditMultiPartialAndPatchOffsetSearch(t *testing.T) {
	b := newBench(t, BuiltinConfig{})
	writeDisk(t, b.root, "r1.txt", []byte("hello world\n"))
	writeDisk(t, b.root, "r2.txt", []byte("dup dup\n"))
	b.run(t, "read", `{"path":"r1.txt"}`)
	b.run(t, "read", `{"path":"r2.txt"}`)
	res, _ := b.run(t, "edit", mustJSON(map[string]any{
		"files": []map[string]any{
			{"path": "r1.txt", "oldText": "world", "newText": "gax"},
			{"path": "r2.txt", "oldText": "dup", "newText": "one"},
		},
	}))
	if res.Status != message.ResultError || !strings.Contains(res.Text, "OK r1.txt") || !strings.Contains(res.Text, "FAILED r2.txt") {
		t.Fatalf("multi edit partial report wrong: %+v", res)
	}
	if d, _ := os.ReadFile(filepath.Join(b.root, "r1.txt")); string(d) != "hello gax\n" {
		t.Fatalf("r1 not updated: %q", d)
	}
	if d, _ := os.ReadFile(filepath.Join(b.root, "r2.txt")); string(d) != "dup dup\n" {
		t.Fatalf("r2 should be untouched: %q", d)
	}

	// Patch with slightly stale line numbers but matching context finds offset.
	bp := newBench(t, BuiltinConfig{EditMode: "patch"})
	writeDisk(t, bp.root, "off.txt", []byte("top\nalpha\nbeta\ngamma\n"))
	bp.run(t, "read", `{"path":"off.txt"}`)
	p := "@@ -1,2 +1,2 @@\n alpha\n-beta\n+BETA\n"
	ok, _ := bp.run(t, "edit", mustJSON(map[string]any{"path": "off.txt", "patch": p}))
	if ok.Status != message.ResultOK {
		t.Fatalf("offset context patch failed: %+v", ok)
	}
	if d, _ := os.ReadFile(filepath.Join(bp.root, "off.txt")); string(d) != "top\nalpha\nBETA\ngamma\n" {
		t.Fatalf("offset patch wrong output: %q", d)
	}
}

func TestBeforeRenameParentSwapRefused(t *testing.T) {
	store := newFakeBlobStore()
	cfg := BuiltinConfig{PublishBlob: store.publish}
	swapped := false
	cfg.beforeRename = func(path string) {
		swapped = true
		parent := filepath.Dir(path)
		// Move original parent aside and create a new directory at the same path.
		aside := parent + "-moved"
		_ = os.Rename(parent, aside)
		_ = os.MkdirAll(parent, 0o755)
		_ = os.WriteFile(path, []byte("IN NEW DIR\n"), 0o644)
	}
	b := newBench(t, cfg)
	targetDir := filepath.Join(b.root, "swapdir")
	writeDisk(t, targetDir, "f.txt", []byte("orig\n"))
	r, _ := b.run(t, "read", `{"path":"swapdir/f.txt"}`)
	if r.Status != message.ResultOK {
		t.Fatal(r)
	}
	w, _ := b.run(t, "write", `{"path":"swapdir/f.txt","content":"mine\n"}`)
	if !swapped {
		t.Fatal("hook not run")
	}
	if w.Status != message.ResultError || !strings.Contains(w.Text, "version_conflict") {
		t.Fatalf("expected parent identity conflict: %+v", w)
	}
	data, _ := os.ReadFile(filepath.Join(targetDir, "f.txt"))
	if string(data) != "IN NEW DIR\n" {
		t.Fatalf("new dir target must not be overwritten: %q", data)
	}
}
