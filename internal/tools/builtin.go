package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

// BuiltinConfig configures the non-bash built-in tools.
type BuiltinConfig struct {
	// PublishBlob durably publishes a Blob (Store sync+link done by caller).
	PublishBlob func(ctx context.Context, sid message.SessionID, mediaType string, r io.Reader) (message.Blob, error)
	// EditMode is "" or "replace" (default) or "patch".
	EditMode string
	// ProjectDeny optionally returns extra project deny patterns.
	ProjectDeny func(cwd string) []string
	// ReadVirtual optionally serves non-filesystem URIs such as skill://... .
	ReadVirtual func(ctx context.Context, path string) (text string, err error)

	beforeRename func(path string)
}

type versionBook struct {
	mu sync.Mutex
	m  map[string]string
}

func (v *versionBook) get(path string) (string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	h, ok := v.m[path]
	return h, ok
}

func (v *versionBook) set(path, hash string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.m[path] = hash
}

// ReservedToolNames lists the names a session merges from built-ins (the five
// file tools plus the Agent bash tool registered by internal/coding). Custom
// registrations using these names are rejected at sdk.New.
func ReservedToolNames() []string {
	return []string{"read", "write", "edit", "glob", "grep", "bash"}
}

// BuiltinRegistrations returns read, write, edit, glob and grep in order.
// One call per session shares a single version book across those tools.
func BuiltinRegistrations(cfg BuiltinConfig) []tool.Registration {
	book := &versionBook{m: map[string]string{}}
	mk := func(name, desc, schema string, effect tool.Effect, limit int, res func(message.Call) ([]tool.Resource, error)) tool.Registration {
		return tool.Registration{
			Name:        name,
			Version:     "1",
			Description: desc,
			Schema:      schema,
			Source:      "builtin",
			Effect:      effect,
			Concurrency: tool.Concurrency{Limit: limit},
			Resources:   res,
			New: func(sid message.SessionID) (tool.Tool, error) {
				return &builtinTool{name: name, cfg: cfg, book: book, sid: sid}, nil
			},
		}
	}
	return []tool.Registration{
		mk("read", "Read a UTF-8 text window (with line numbers and content version hash) or a PNG/JPEG/GIF/WebP image. Sensitive credential files are denied.",
			readSchema, tool.Read, 0, readResources("read")),
		mk("write", "Atomically write one file or several files with version checks, durable evidence and a unified diff. Supports {path, content, expectedVersion, overwrite} or {files:[{path, content, expectedVersion}]}.",
			writeSchema, tool.Write, 1, writeResources("write")),
		editRegistration(cfg.EditMode, mk),
		mk("glob", "List files matching a glob pattern under a base directory, respecting .gitignore and credential deny rules. Returns sorted relative slash paths.",
			globSchema, tool.Read, 0, unknownScopeResources),
		mk("grep", "Search file contents with a Go RE2 regular expression, respecting .gitignore, sensitive path rules and binary skipping.",
			grepSchema, tool.Read, 0, unknownScopeResources),
	}
}

func editRegistration(mode string, mk func(string, string, string, tool.Effect, int, func(message.Call) ([]tool.Resource, error)) tool.Registration) tool.Registration {
	if mode == "patch" {
		return mk("edit", "Apply a unified diff patch to one file or several files with version and context checks, durable evidence and a unified diff result.",
			editPatchSchema, tool.Write, 1, writeResources("edit"))
	}
	return mk("edit", "Replace exact oldText with newText (unique by default, or all occurrences with replaceAll) in one file or several files, with version checks and a unified diff.",
		editReplaceSchema, tool.Write, 1, writeResources("edit"))
}

const readSchema = `{"type":"object","properties":{"path":{"type":"string","description":"File path to read"},"offset":{"type":"integer","minimum":1,"description":"1-based starting line (default 1)"},"limit":{"type":"integer","minimum":1,"maximum":2000,"description":"Maximum lines to return (default 400, max 2000)"}},"required":["path"],"additionalProperties":false}`

const writeSchema = `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"expectedVersion":{"type":"string"},"overwrite":{"type":"boolean"},"files":{"type":"array","items":{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"},"expectedVersion":{"type":"string"}},"required":["path","content"],"additionalProperties":false}}},"additionalProperties":false}`

const editReplaceSchema = `{"type":"object","properties":{"path":{"type":"string"},"oldText":{"type":"string"},"newText":{"type":"string"},"replaceAll":{"type":"boolean"},"expectedVersion":{"type":"string"},"files":{"type":"array","items":{"type":"object","properties":{"path":{"type":"string"},"oldText":{"type":"string"},"newText":{"type":"string"},"replaceAll":{"type":"boolean"},"expectedVersion":{"type":"string"}},"required":["path","oldText","newText"],"additionalProperties":false}}},"additionalProperties":false}`

const editPatchSchema = `{"type":"object","properties":{"path":{"type":"string"},"patch":{"type":"string"},"expectedVersion":{"type":"string"},"files":{"type":"array","items":{"type":"object","properties":{"path":{"type":"string"},"patch":{"type":"string"},"expectedVersion":{"type":"string"}},"required":["path","patch"],"additionalProperties":false}}},"additionalProperties":false}`

const globSchema = `{"type":"object","properties":{"pattern":{"type":"string","description":"Glob pattern (supports **)"},"path":{"type":"string","description":"Base directory (default .)"},"limit":{"type":"integer","minimum":1,"maximum":2000}},"required":["pattern"],"additionalProperties":false}`

const grepSchema = `{"type":"object","properties":{"pattern":{"type":"string","description":"Go RE2 regular expression"},"path":{"type":"string"},"glob":{"type":"string","description":"File name pattern filter"},"limit":{"type":"integer","minimum":1,"maximum":1000}},"required":["pattern"],"additionalProperties":false}`

type builtinTool struct {
	name string
	cfg  BuiltinConfig
	book *versionBook
	sid  message.SessionID
}

func (t *builtinTool) Execute(ctx context.Context, inv tool.Invocation, _ func(tool.Progress) error) (message.Result, error) {
	if err := ctx.Err(); err != nil {
		return message.Result{For: inv.Call.ID, Status: message.ResultCanceled, Text: "canceled before execution: " + err.Error()}, nil
	}
	switch t.name {
	case "read":
		return t.execRead(ctx, inv), nil
	case "write":
		return t.execWrite(ctx, inv), nil
	case "edit":
		return t.execEdit(ctx, inv), nil
	case "glob":
		return t.execGlob(ctx, inv), nil
	case "grep":
		return t.execGrep(ctx, inv), nil
	default:
		return errResult(inv, "unknown builtin tool %q", t.name), nil
	}
}

func (t *builtinTool) sessionID(inv tool.Invocation) message.SessionID {
	if inv.SessionID != "" {
		return inv.SessionID
	}
	return t.sid
}

func cwdOf(inv tool.Invocation) string {
	if inv.CWD != "" {
		return inv.CWD
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}

func errResult(inv tool.Invocation, format string, args ...any) message.Result {
	return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: fmt.Sprintf(format, args...)}
}

func okResult(inv tool.Invocation, text string) message.Result {
	return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: text}
}

func canceledResult(inv tool.Invocation) message.Result {
	return message.Result{For: inv.Call.ID, Status: message.ResultCanceled, Text: "canceled before side effect"}
}

func shaHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// decodeStrict enforces one JSON object, rejects unknown fields, and checks trailing tokens.
func decodeStrict(raw string, dst any) error {
	if _, err := DecodeArguments(raw); err != nil {
		return errors.New("arguments must be a single non-null JSON object")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

func unknownScopeResources(message.Call) ([]tool.Resource, error) {
	return nil, errors.New("unknown scope")
}

func readResources(_ string) func(message.Call) ([]tool.Resource, error) {
	return func(call message.Call) ([]tool.Resource, error) {
		paths, err := extractCallPaths(call.Arguments, false)
		if err != nil {
			return nil, err
		}
		return canonicalResources(paths), nil
	}
}

func writeResources(_ string) func(message.Call) ([]tool.Resource, error) {
	return func(call message.Call) ([]tool.Resource, error) {
		paths, err := extractCallPaths(call.Arguments, true)
		if err != nil {
			return nil, err
		}
		return canonicalResources(paths), nil
	}
}

func extractCallPaths(raw string, allowFiles bool) ([]string, error) {
	obj, err := DecodeArguments(raw)
	if err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	if filesVal, ok := obj["files"]; ok {
		if _, hasPath := obj["path"]; hasPath {
			return nil, errors.New("cannot mix path with files")
		}
		if !allowFiles {
			return nil, errors.New("files is not allowed for this tool")
		}
		arr, ok := filesVal.([]any)
		if !ok || len(arr) == 0 {
			return nil, errors.New("files must be a non-empty array")
		}
		paths := make([]string, 0, len(arr))
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, errors.New("files entries must be objects")
			}
			p, ok := m["path"].(string)
			if !ok || p == "" {
				return nil, errors.New("files entry requires string path")
			}
			paths = append(paths, p)
		}
		return paths, nil
	}
	p, ok := obj["path"].(string)
	if !ok || p == "" {
		return nil, errors.New("path is required and must be a non-empty string")
	}
	return []string{p}, nil
}

func canonicalResources(paths []string) []tool.Resource {
	cwd, _ := os.Getwd()
	seen := map[string]bool{}
	out := make([]tool.Resource, 0, len(paths))
	for _, p := range paths {
		key := policyPath(p, cwd)
		if !seen[key] {
			seen[key] = true
			out = append(out, tool.Resource{Kind: "path", Key: key})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// rawSensitivePath applies the credential base-name rules without symlink resolution
// so aliases literally named .env / id_rsa are also caught.
func rawSensitivePath(path, cwd string) bool {
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	path = filepath.Clean(path)
	base := filepath.Base(path)
	if base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example") {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(path, sep+"credentials") && strings.Contains(path, sep+".aws"+sep) {
		return true
	}
	if strings.Contains(path, sep+".ssh"+sep) && (strings.HasPrefix(base, "id_") || base == "config") {
		return true
	}
	return false
}

func (t *builtinTool) projectDeny(cwd string) []string {
	if t.cfg.ProjectDeny == nil {
		return nil
	}
	return t.cfg.ProjectDeny(cwd)
}

func (t *builtinTool) denied(inv tool.Invocation, cwd, target string) bool {
	pd := t.projectDeny(cwd)
	if SensitivePaths(inv.Call, cwd, nil, pd...) {
		return true
	}
	if target == "" {
		return false
	}
	if sensitivePath(target, cwd) || rawSensitivePath(target, cwd) {
		return true
	}
	for _, pat := range pd {
		if denyPathMatch(target, cwd, pat) {
			return true
		}
	}
	return false
}

// deniedAny also checks the scheduler's SensitivePaths view with resolved resources.
func (t *builtinTool) deniedAny(inv tool.Invocation, cwd string, paths []string) bool {
	res := make([]tool.Resource, 0, len(paths))
	for _, p := range paths {
		res = append(res, tool.Resource{Kind: "path", Key: policyPath(p, cwd)})
	}
	pd := t.projectDeny(cwd)
	if SensitivePaths(inv.Call, cwd, res, pd...) {
		return true
	}
	for _, p := range paths {
		if t.denied(inv, cwd, p) {
			return true
		}
	}
	return false
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	if parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func fileSnippet(data []byte, maxLines int) string {
	lines := splitLines(string(data))
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	var b strings.Builder
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		r := []rune(l)
		if len(r) > 200 {
			l = string(r[:200]) + "…"
		}
		fmt.Fprintf(&b, "%d\t%s\n", i+1, l)
	}
	return b.String()
}

// readBaseline returns current bytes, existence and mode for a target file.
func readBaseline(canon string) (data []byte, exists bool, mode fs.FileMode, err error) {
	info, err := os.Stat(canon)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, 0, nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	if info.IsDir() {
		return nil, false, 0, errors.New("target is a directory")
	}
	mode = info.Mode().Perm()
	data, err = os.ReadFile(canon)
	if err != nil {
		return nil, false, 0, err
	}
	return data, true, mode, nil
}

// checkWriteVersion verifies the version gate before computing new bytes.
func (t *builtinTool) checkWriteVersion(canon string, baseline []byte, exists bool, expected string) (string, string) {
	diskHash := ""
	if exists {
		diskHash = shaHex(baseline)
	}
	if expected == "" && exists {
		if bh, ok := t.book.get(canon); ok {
			expected = bh
		} else {
			return "version_required", fmt.Sprintf("version_required: %s exists (version %s); provide expectedVersion or read it first\n%s", canon, diskHash, fileSnippet(baseline, 40))
		}
	}
	if !exists {
		if expected != "" {
			return "version_conflict", fmt.Sprintf("version_conflict: %s does not exist but expectedVersion=%s was given", canon, expected)
		}
		return "", ""
	}
	if diskHash != expected {
		return "version_conflict", fmt.Sprintf("version_conflict: %s current version %s does not match expected %s\n%s", canon, diskHash, expected, fileSnippet(baseline, 40))
	}
	return "", ""
}

type commitOutcome struct {
	ok         bool
	unknown    bool
	canceled   bool
	text       string
	diff       string
	version    string
	baseID     string
	intendedID string
}

// commitBytes performs K52 evidence publication, temp fsync, pre-rename identity
// and content recheck, atomic rename, parent dir fsync and post-publish verification.
func (t *builtinTool) commitBytes(ctx context.Context, inv tool.Invocation, cwd, canon, displayPath string, baseline []byte, exists bool, mode fs.FileMode, newBytes []byte) commitOutcome {
	sid := t.sessionID(inv)
	priorHash := ""
	if exists {
		priorHash = shaHex(baseline)
	}
	intendedHash := shaHex(newBytes)

	var baseID, intendedID string
	if t.cfg.PublishBlob != nil {
		if exists {
			blob, err := t.cfg.PublishBlob(ctx, sid, "application/octet-stream", bytes.NewReader(baseline))
			if err != nil {
				return commitOutcome{text: fmt.Sprintf("evidence publish failed (baseline); zero writes performed: %v", err)}
			}
			baseID = blob.ID
		}
		blob, err := t.cfg.PublishBlob(ctx, sid, "application/octet-stream", bytes.NewReader(newBytes))
		if err != nil {
			return commitOutcome{text: fmt.Sprintf("evidence publish failed (intended); zero writes performed: %v", err)}
		}
		intendedID = blob.ID
	} else if exists {
		return commitOutcome{text: "evidence store unavailable (PublishBlob nil); refusing overwrite of existing file"}
	}
	evidenceText := fmt.Sprintf("base=%s intended=%s", baseID, intendedID)

	if ctx.Err() != nil {
		return commitOutcome{canceled: true, text: "canceled before write; " + evidenceText}
	}

	parent := filepath.Dir(canon)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return commitOutcome{text: fmt.Sprintf("create parent directory failed: %v", err), baseID: baseID, intendedID: intendedID}
	}
	parentBefore, err := os.Stat(parent)
	if err != nil {
		return commitOutcome{text: fmt.Sprintf("stat parent directory failed: %v", err), baseID: baseID, intendedID: intendedID}
	}

	tmp, err := os.CreateTemp(parent, ".gax-write-*")
	if err != nil {
		return commitOutcome{text: fmt.Sprintf("create temp file failed: %v", err), baseID: baseID, intendedID: intendedID}
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	perm := fs.FileMode(0o600)
	if exists && mode != 0 {
		perm = mode.Perm()
	}
	if _, err = tmp.Write(newBytes); err != nil {
		cleanup()
		return commitOutcome{text: fmt.Sprintf("write temp file failed: %v", err), baseID: baseID, intendedID: intendedID}
	}
	if err = tmp.Chmod(perm); err != nil {
		cleanup()
		return commitOutcome{text: fmt.Sprintf("chmod temp file failed: %v", err), baseID: baseID, intendedID: intendedID}
	}
	if err = tmp.Sync(); err != nil {
		cleanup()
		return commitOutcome{text: fmt.Sprintf("fsync temp file failed: %v", err), baseID: baseID, intendedID: intendedID}
	}
	if err = tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return commitOutcome{text: fmt.Sprintf("close temp file failed: %v", err), baseID: baseID, intendedID: intendedID}
	}
	defer func() { _ = os.Remove(tmpName) }()

	if t.cfg.beforeRename != nil {
		t.cfg.beforeRename(canon)
	}

	// Final pre-rename recheck of parent identity and target fingerprint.
	if ctx.Err() != nil {
		return commitOutcome{canceled: true, text: "canceled before rename; " + evidenceText}
	}
	parentAfter, err := os.Stat(parent)
	if err != nil || !os.SameFile(parentBefore, parentAfter) {
		return commitOutcome{text: fmt.Sprintf("version_conflict: parent directory identity changed before rename; target untouched (%s)", evidenceText), baseID: baseID, intendedID: intendedID}
	}
	if exists {
		cur, err := os.ReadFile(canon)
		if err != nil {
			return commitOutcome{text: fmt.Sprintf("version_conflict: target unreadable before rename (%v); target untouched (%s)", err, evidenceText), baseID: baseID, intendedID: intendedID}
		}
		curHash := shaHex(cur)
		if curHash != priorHash {
			return commitOutcome{text: fmt.Sprintf("version_conflict: target changed externally before rename (current %s, expected %s); target untouched (%s)\n%s", curHash, priorHash, evidenceText, fileSnippet(cur, 40)), baseID: baseID, intendedID: intendedID}
		}
	} else {
		if _, err := os.Lstat(canon); err == nil {
			return commitOutcome{text: fmt.Sprintf("version_conflict: target appeared before rename; refusing overwrite (%s)", evidenceText), baseID: baseID, intendedID: intendedID}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return commitOutcome{text: fmt.Sprintf("version_conflict: cannot verify target absence before rename (%v); target untouched (%s)", err, evidenceText), baseID: baseID, intendedID: intendedID}
		}
	}

	if err := os.Rename(tmpName, canon); err != nil {
		return commitOutcome{text: fmt.Sprintf("rename failed (target not replaced): %v (%s)", err, evidenceText), baseID: baseID, intendedID: intendedID}
	}
	// From here on, outcome is on disk; failures report ResultUnknown without rollback.
	if dir, err := os.Open(parent); err == nil {
		syncErr := dir.Sync()
		_ = dir.Close()
		if syncErr != nil {
			return commitOutcome{unknown: true, text: fmt.Sprintf("write published but parent directory fsync failed: %v; verify target (%s)", syncErr, evidenceText), baseID: baseID, intendedID: intendedID}
		}
	} else {
		return commitOutcome{unknown: true, text: fmt.Sprintf("write published but parent directory could not be opened for fsync: %v (%s)", err, evidenceText), baseID: baseID, intendedID: intendedID}
	}

	back, err := os.ReadFile(canon)
	if err != nil {
		return commitOutcome{unknown: true, text: fmt.Sprintf("write renamed but post-publish read failed: %v; verify target (%s)", err, evidenceText), baseID: baseID, intendedID: intendedID}
	}
	if shaHex(back) != intendedHash {
		return commitOutcome{unknown: true, text: fmt.Sprintf("post-publish verification mismatch on %s; do not assume intended bytes (%s)", canon, evidenceText), baseID: baseID, intendedID: intendedID}
	}

	t.book.set(canon, intendedHash)
	slashPath := filepath.ToSlash(filepath.Clean(displayPath))
	diff := unifiedDiff(string(baseline), string(newBytes), "a/"+strings.TrimPrefix(slashPath, "/"), "b/"+strings.TrimPrefix(slashPath, "/"))
	var b strings.Builder
	fmt.Fprintf(&b, "version=%s %s\n%s", intendedHash, evidenceText, diff)
	if diff == "" || strings.Count(diff, "\n") <= 2 {
		b.WriteString("(no content changes)\n")
	}
	return commitOutcome{ok: true, text: b.String(), diff: diff, version: intendedHash, baseID: baseID, intendedID: intendedID}
}
