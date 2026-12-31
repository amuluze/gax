package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

const (
	maxImageBytes   = 20 << 20
	maxReadLineRune = 2000
)

func imageMIME(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

func (t *builtinTool) execRead(ctx context.Context, inv tool.Invocation) message.Result {
	args := struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}{Offset: 1, Limit: 400}
	if err := decodeStrict(inv.Call.Arguments, &args); err != nil {
		return errResult(inv, "invalid read arguments: %v", err)
	}
	if args.Path == "" {
		return errResult(inv, "read path is required")
	}
	if args.Offset < 1 {
		return errResult(inv, "read offset must be >= 1 (1-based line)")
	}
	if args.Limit < 1 {
		return errResult(inv, "read limit must be >= 1")
	}
	if args.Limit > 2000 {
		args.Limit = 2000
	}
	if strings.HasPrefix(args.Path, "skill://") {
		if t.cfg.ReadVirtual == nil {
			return errResult(inv, "skill URI resolution is not available")
		}
		text, err := t.cfg.ReadVirtual(ctx, args.Path)
		if err != nil {
			return errResult(inv, "skill read failed: %v", err)
		}
		// Apply 1-based line window for consistent read semantics.
		lines := strings.Split(text, "\n")
		start := args.Offset - 1
		if start >= len(lines) {
			return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: fmt.Sprintf("type=skill uri=%s total_lines=%d (offset beyond end)\n", args.Path, len(lines))}
		}
		end := min(len(lines), start+args.Limit)
		body := strings.Join(lines[start:end], "\n")
		truncNote := ""
		if end < len(lines) {
			truncNote = fmt.Sprintf("\n... 未完整读取：显示第 %d-%d/%d 行，继续读取请增大 offset\n", start+1, end, len(lines))
		}
		return message.Result{For: inv.Call.ID, Status: message.ResultOK, Text: fmt.Sprintf("gax-version: %s\ntype=skill uri=%s lines=%d-%d/%d\n%s%s", shaHex([]byte(text)), args.Path, start+1, end, len(lines), body, truncNote)}
	}
	cwd := cwdOf(inv)
	if t.denied(inv, cwd, args.Path) {
		return errResult(inv, "read denied: sensitive or project-denied path %q", args.Path)
	}
	if ctx.Err() != nil {
		return canceledResult(inv)
	}
	canon := policyPath(args.Path, cwd)
	info, err := os.Stat(canon)
	if err != nil {
		return errResult(inv, "read stat failed: %v", err)
	}
	if info.IsDir() {
		return errResult(inv, "read target %q is a directory", args.Path)
	}
	if info.Size() > maxImageBytes && imageMIMEFromHeader(canon) != "" {
		return errResult(inv, "image exceeds 20 MiB size limit")
	}
	data, err := os.ReadFile(canon)
	if err != nil {
		return errResult(inv, "read failed: %v", err)
	}
	if ctx.Err() != nil {
		return canceledResult(inv)
	}
	version := shaHex(data)

	if mime := imageMIME(data); mime != "" {
		if len(data) > maxImageBytes {
			return errResult(inv, "image exceeds 20 MiB size limit (%d bytes)", len(data))
		}
		if t.cfg.PublishBlob == nil {
			return errResult(inv, "PublishBlob is required to return image content")
		}
		blob, err := t.cfg.PublishBlob(ctx, t.sessionID(inv), mime, bytes.NewReader(data))
		if err != nil {
			return errResult(inv, "publish image blob failed: %v", err)
		}
		t.book.set(canon, version)
		return message.Result{
			For:    inv.Call.ID,
			Status: message.ResultOK,
			Text:   fmt.Sprintf("gax-version: %s\ntype=%s size=%d path=%s\n", version, mime, len(data), args.Path),
			Images: []message.Attachment{{Ref: blob}},
		}
	}

	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return errResult(inv, "file %q is non-UTF-8 or contains NUL bytes (binary); refusing to fabricate text/image preview", args.Path)
	}
	t.book.set(canon, version)

	lines := splitLines(string(data))
	total := len(lines)
	startIdx := args.Offset - 1
	if startIdx > total {
		startIdx = total
	}
	endIdx := startIdx + args.Limit
	if endIdx > total {
		endIdx = total
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "gax-version: %s\n", version)
	fmt.Fprintf(&b, "lines: %d-%d of %d\n", windowFirstLine(startIdx, total), endIdx, total)
	truncatedLine := false
	for i := startIdx; i < endIdx; i++ {
		l := stringLineNoCR(lines[i])
		r := []rune(l)
		if len(r) > maxReadLineRune {
			l = string(r[:maxReadLineRune])
			truncatedLine = true
		}
		fmt.Fprintf(&b, "%d\t%s\n", i+1, l)
	}

	partial := startIdx > 0 || endIdx < total || truncatedLine
	res := message.Result{For: inv.Call.ID, Status: message.ResultOK}
	if partial {
		if t.cfg.PublishBlob == nil {
			return errResult(inv, "partial read cannot be completed with an overflow artifact because PublishBlob is nil")
		}
		blob, err := t.cfg.PublishBlob(ctx, t.sessionID(inv), "text/plain", bytes.NewReader(data))
		if err != nil {
			return errResult(inv, "overflow artifact publish failed; refusing to claim complete read: %v", err)
		}
		res.Artifacts = []message.Blob{blob}
		fmt.Fprintf(&b, "未完整读取: 返回窗口 %d-%d / 共 %d 行（存在窗口外内容或行截断）；完整原文见 Artifacts（blob %s）。\n",
			windowFirstLine(startIdx, total), endIdx, total, blob.ID)
	}
	res.Text = b.String()
	return res
}

func windowFirstLine(startIdx, total int) int {
	if total == 0 {
		return 0
	}
	return startIdx + 1
}

func stringLineNoCR(s string) string {
	if len(s) > 0 && s[len(s)-1] == '\r' {
		return s[:len(s)-1]
	}
	return s
}

func imageMIMEFromHeader(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	var head [16]byte
	n, _ := f.Read(head[:])
	if n <= 0 {
		return ""
	}
	return imageMIME(head[:n])
}
