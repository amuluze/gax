package tools

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

type diffOp struct {
	kind byte // ' ', '-', '+'
	line string
}

// unifiedDiff computes a pure-Go LCS unified diff with 3 context lines.
func unifiedDiff(oldStr, newStr, oldLabel, newLabel string) string {
	a := splitLines(oldStr)
	b := splitLines(newStr)
	ops := diffOps(a, b)
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n", oldLabel, newLabel)
	for _, h := range buildHunks(ops, 3) {
		sb.WriteString(h)
	}
	return sb.String()
}

func boundedDiff(diff string, maxBytes int) string {
	if len(diff) <= maxBytes {
		return diff
	}
	return diff[:maxBytes] + fmt.Sprintf("\n... (diff truncated: %d of %d bytes shown)\n", maxBytes, len(diff))
}

func diffOps(a, b []string) []diffOp {
	// Trim common prefix and suffix first to shrink LCS state.
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	midA := a[p : len(a)-s]
	midB := b[p : len(b)-s]
	ops := make([]diffOp, 0, p+s+len(midA)+len(midB))
	for i := 0; i < p; i++ {
		ops = append(ops, diffOp{' ', a[i]})
	}
	ops = append(ops, lcsMiddleOps(midA, midB)...)
	for i := len(a) - s; i < len(a); i++ {
		ops = append(ops, diffOp{' ', a[i]})
	}
	return ops
}

func lcsMiddleOps(a, b []string) []diffOp {
	n, m := len(a), len(b)
	out := make([]diffOp, 0, n+m)
	if n == 0 {
		for _, l := range b {
			out = append(out, diffOp{'+', l})
		}
		return out
	}
	if m == 0 {
		for _, l := range a {
			out = append(out, diffOp{'-', l})
		}
		return out
	}
	if n*m > 4_000_000 {
		// Bounded-memory fallback for very large divergent middles.
		for _, l := range a {
			out = append(out, diffOp{'-', l})
		}
		for _, l := range b {
			out = append(out, diffOp{'+', l})
		}
		return out
	}
	width := m + 1
	dp := make([]int, (n+1)*width)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			idx := i*width + j
			if a[i] == b[j] {
				dp[idx] = dp[(i+1)*width+(j+1)] + 1
			} else if dp[(i+1)*width+j] >= dp[i*width+(j+1)] {
				dp[idx] = dp[(i+1)*width+j]
			} else {
				dp[idx] = dp[i*width+(j+1)]
			}
		}
	}
	i, j := 0, 0
	for i < n && j < m {
		if a[i] == b[j] {
			out = append(out, diffOp{' ', a[i]})
			i++
			j++
		} else if dp[(i+1)*width+j] >= dp[i*width+(j+1)] {
			out = append(out, diffOp{'-', a[i]})
			i++
		} else {
			out = append(out, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, diffOp{'+', b[j]})
	}
	return out
}

func buildHunks(ops []diffOp, ctx int) []string {
	oldPos := make([]int, len(ops)+1)
	newPos := make([]int, len(ops)+1)
	for i, op := range ops {
		oldPos[i+1] = oldPos[i]
		newPos[i+1] = newPos[i]
		if op.kind != '+' {
			oldPos[i+1]++
		}
		if op.kind != '-' {
			newPos[i+1]++
		}
	}
	var changes []int
	for i, op := range ops {
		if op.kind != ' ' {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	var out []string
	pos := 0
	for i := 0; i < len(changes); {
		start := changes[i] - ctx
		if start < pos {
			start = pos
		}
		if start < 0 {
			start = 0
		}
		last := changes[i]
		j := i + 1
		for j < len(changes) && changes[j]-changes[j-1]-1 <= 2*ctx {
			last = changes[j]
			j++
		}
		end := last + ctx + 1
		if end > len(ops) {
			end = len(ops)
		}
		oldCount, newCount := 0, 0
		for _, op := range ops[start:end] {
			if op.kind != '+' {
				oldCount++
			}
			if op.kind != '-' {
				newCount++
			}
		}
		oStart := oldPos[start] + 1
		if oldCount == 0 {
			oStart = oldPos[start]
		}
		nStart := newPos[start] + 1
		if newCount == 0 {
			nStart = newPos[start]
		}
		var hb strings.Builder
		fmt.Fprintf(&hb, "@@ -%d,%d +%d,%d @@\n", oStart, oldCount, nStart, newCount)
		for _, op := range ops[start:end] {
			hb.WriteByte(op.kind)
			hb.WriteString(op.line)
			hb.WriteByte('\n')
		}
		out = append(out, hb.String())
		pos = end
		i = j
	}
	return out
}

type patchHunk struct {
	oldStart, oldCount int
	newStart, newCount int
	oldLines           []string
	newLines           []string
	newNoEOL           bool
}

var errHunkHeader = errors.New("invalid @@ hunk header")

func parseRangeHeader(tok string, prefix byte) (start, count int, err error) {
	if len(tok) == 0 || tok[0] != prefix {
		return 0, 0, errHunkHeader
	}
	body := tok[1:]
	parts := strings.Split(body, ",")
	if len(parts) > 2 {
		return 0, 0, errHunkHeader
	}
	start, err = strconv.Atoi(parts[0])
	if err != nil || start < 0 {
		return 0, 0, errHunkHeader
	}
	count = 1
	if len(parts) == 2 {
		count, err = strconv.Atoi(parts[1])
		if err != nil || count < 0 {
			return 0, 0, errHunkHeader
		}
	}
	return start, count, nil
}

func parseUnifiedPatch(patch string) ([]patchHunk, error) {
	rawLines := strings.Split(patch, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}
	var hunks []patchHunk
	for i := 0; i < len(rawLines); i++ {
		l := rawLines[i]
		if strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ") || strings.HasPrefix(l, "diff ") || strings.HasPrefix(l, "index ") || strings.TrimSpace(l) == "" {
			continue
		}
		if !strings.HasPrefix(l, "@@") {
			return nil, fmt.Errorf("unexpected line outside patch hunk: %q", l)
		}
		rest := strings.TrimPrefix(l, "@@")
		end := strings.Index(rest, "@@")
		if end < 0 {
			return nil, fmt.Errorf("%w: %s", errHunkHeader, l)
		}
		fields := strings.Fields(strings.TrimSpace(rest[:end]))
		if len(fields) < 2 {
			return nil, fmt.Errorf("%w: %s", errHunkHeader, l)
		}
		os_, oc, err := parseRangeHeader(fields[0], '-')
		if err != nil {
			return nil, fmt.Errorf("%w: %s", errHunkHeader, l)
		}
		ns, nc, err := parseRangeHeader(fields[1], '+')
		if err != nil {
			return nil, fmt.Errorf("%w: %s", errHunkHeader, l)
		}
		h := patchHunk{oldStart: os_, oldCount: oc, newStart: ns, newCount: nc}
		seenOld, seenNew := 0, 0
		lastKind := byte(0)
		for i+1 < len(rawLines) {
			nl := rawLines[i+1]
			if strings.HasPrefix(nl, "@@") {
				break
			}
			if len(nl) > 0 && nl[0] == '\\' {
				if lastKind == '+' || lastKind == ' ' {
					h.newNoEOL = true
				}
				i++
				continue
			}
			if seenOld >= oc && seenNew >= nc {
				break
			}
			if nl == "" {
				return nil, fmt.Errorf("empty line inside hunk at %q", l)
			}
			switch nl[0] {
			case ' ':
				h.oldLines = append(h.oldLines, nl[1:])
				h.newLines = append(h.newLines, nl[1:])
				seenOld++
				seenNew++
			case '-':
				h.oldLines = append(h.oldLines, nl[1:])
				seenOld++
			case '+':
				h.newLines = append(h.newLines, nl[1:])
				seenNew++
			default:
				return nil, fmt.Errorf("invalid hunk line %q", nl)
			}
			lastKind = nl[0]
			i++
		}
		if seenOld != oc || seenNew != nc {
			return nil, fmt.Errorf("hunk line count mismatch for %q: got old=%d new=%d, header old=%d new=%d", l, seenOld, seenNew, oc, nc)
		}
		hunks = append(hunks, h)
	}
	if len(hunks) == 0 {
		return nil, errors.New("patch contains no hunks")
	}
	return hunks, nil
}

func applyUnifiedPatch(content, patch string) (string, error) {
	hunks, err := parseUnifiedPatch(patch)
	if err != nil {
		return "", err
	}
	endsNL := strings.HasSuffix(content, "\n")
	cur := splitLines(content)
	delta := 0
	for idx, h := range hunks {
		expected := h.oldStart - 1 + delta
		if h.oldCount == 0 {
			expected = h.oldStart + delta
		}
		maxStart := len(cur) - len(h.oldLines)
		if maxStart < 0 {
			return "", fmt.Errorf("version_conflict: patch context mismatch at hunk %d (file shorter than context)", idx+1)
		}
		found := -1
		maxDist := expected
		if len(cur)-expected > maxDist {
			maxDist = len(cur) - expected
		}
		for d := 0; d <= maxDist && found < 0; d++ {
			for _, cand := range []int{expected - d, expected + d} {
				if cand < 0 || cand > maxStart {
					continue
				}
				if linesEqual(cur[cand:cand+len(h.oldLines)], h.oldLines) {
					found = cand
					break
				}
			}
		}
		if found < 0 {
			return "", fmt.Errorf("version_conflict: patch context mismatch at hunk %d (expected near line %d)", idx+1, h.oldStart)
		}
		next := make([]string, 0, len(cur)-len(h.oldLines)+len(h.newLines))
		next = append(next, cur[:found]...)
		next = append(next, h.newLines...)
		next = append(next, cur[found+len(h.oldLines):]...)
		cur = next
		delta += len(h.newLines) - len(h.oldLines)
		if h.newNoEOL {
			endsNL = false
		}
	}
	res := strings.Join(cur, "\n")
	if endsNL && len(cur) > 0 {
		res += "\n"
	}
	return res, nil
}

func linesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
