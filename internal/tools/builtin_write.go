package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/tool"
)

type writeItemArgs struct {
	Path            string  `json:"path"`
	Content         *string `json:"content"`
	ExpectedVersion string  `json:"expectedVersion"`
}

type writeCallArgs struct {
	Path            string          `json:"path"`
	Content         *string         `json:"content"`
	ExpectedVersion string          `json:"expectedVersion"`
	Overwrite       bool            `json:"overwrite"`
	Files           []writeItemArgs `json:"files"`
}

type editReplaceItem struct {
	Path            string  `json:"path"`
	OldText         *string `json:"oldText"`
	NewText         *string `json:"newText"`
	ReplaceAll      bool    `json:"replaceAll"`
	ExpectedVersion string  `json:"expectedVersion"`
}

type editReplaceCall struct {
	Path            string            `json:"path"`
	OldText         *string           `json:"oldText"`
	NewText         *string           `json:"newText"`
	ReplaceAll      bool              `json:"replaceAll"`
	ExpectedVersion string            `json:"expectedVersion"`
	Files           []editReplaceItem `json:"files"`
}

type editPatchItem struct {
	Path            string  `json:"path"`
	Patch           *string `json:"patch"`
	ExpectedVersion string  `json:"expectedVersion"`
}

type editPatchCall struct {
	Path            string          `json:"path"`
	Patch           *string         `json:"patch"`
	ExpectedVersion string          `json:"expectedVersion"`
	Files           []editPatchItem `json:"files"`
}

type fileWorkItem struct {
	path            string
	expectedVersion string
	// compute returns new bytes or a business error message (no write on error).
	compute func(baseline []byte) ([]byte, string)
}

func (t *builtinTool) execWrite(ctx context.Context, inv tool.Invocation) message.Result {
	var args writeCallArgs
	if err := decodeStrict(inv.Call.Arguments, &args); err != nil {
		return errResult(inv, "invalid write arguments: %v", err)
	}
	var rawItems []writeItemArgs
	if args.Files != nil {
		if args.Path != "" || args.Content != nil {
			return errResult(inv, "cannot mix top-level path/content with files in write arguments")
		}
		if len(args.Files) == 0 {
			return errResult(inv, "files must be a non-empty array")
		}
		rawItems = args.Files
	} else {
		if args.Path == "" {
			return errResult(inv, "path is required for single-file write")
		}
		rawItems = []writeItemArgs{{Path: args.Path, Content: args.Content, ExpectedVersion: args.ExpectedVersion}}
	}
	work := make([]fileWorkItem, 0, len(rawItems))
	seenPaths := map[string]bool{}
	cwd := cwdOf(inv)
	paths := make([]string, 0, len(rawItems))
	for i, it := range rawItems {
		if it.Path == "" {
			return errResult(inv, "write item %d has empty path", i)
		}
		if it.Content == nil {
			return errResult(inv, "write item %d (%s) is missing required content", i, it.Path)
		}
		canon := policyPath(it.Path, cwd)
		if seenPaths[canon] {
			return errResult(inv, "duplicate target path in write files: %s", it.Path)
		}
		seenPaths[canon] = true
		paths = append(paths, it.Path)
		content := *it.Content
		work = append(work, fileWorkItem{
			path:            it.Path,
			expectedVersion: it.ExpectedVersion,
			compute: func(baseline []byte) ([]byte, string) {
				return []byte(content), ""
			},
		})
	}
	// Policy deny check happens before any file write so no sensitive path is ever written.
	if t.deniedAny(inv, cwd, paths) {
		return errResult(inv, "write denied: sensitive or project-denied path in arguments")
	}
	return t.runWriteBatch(ctx, inv, work)
}

func (t *builtinTool) execEdit(ctx context.Context, inv tool.Invocation) message.Result {
	cwd := cwdOf(inv)
	if t.cfg.EditMode == "patch" {
		var args editPatchCall
		if err := decodeStrict(inv.Call.Arguments, &args); err != nil {
			return errResult(inv, "invalid patch-mode edit arguments: %v", err)
		}
		var rawItems []editPatchItem
		if args.Files != nil {
			if args.Path != "" || args.Patch != nil {
				return errResult(inv, "cannot mix top-level path/patch with files")
			}
			if len(args.Files) == 0 {
				return errResult(inv, "files must be a non-empty array")
			}
			rawItems = args.Files
		} else {
			rawItems = []editPatchItem{{Path: args.Path, Patch: args.Patch, ExpectedVersion: args.ExpectedVersion}}
		}
		work := make([]fileWorkItem, 0, len(rawItems))
		seen := map[string]bool{}
		paths := make([]string, 0, len(rawItems))
		for i, it := range rawItems {
			if it.Path == "" {
				return errResult(inv, "edit item %d has empty path", i)
			}
			if it.Patch == nil || strings.TrimSpace(*it.Patch) == "" {
				return errResult(inv, "edit item %d (%s) requires non-empty patch", i, it.Path)
			}
			canon := policyPath(it.Path, cwd)
			if seen[canon] {
				return errResult(inv, "duplicate target path in edit files: %s", it.Path)
			}
			seen[canon] = true
			paths = append(paths, it.Path)
			patchText := *it.Patch
			work = append(work, fileWorkItem{
				path:            it.Path,
				expectedVersion: it.ExpectedVersion,
				compute: func(baseline []byte) ([]byte, string) {
					next, err := applyUnifiedPatch(string(baseline), patchText)
					if err != nil {
						return nil, err.Error()
					}
					return []byte(next), ""
				},
			})
		}
		if t.deniedAny(inv, cwd, paths) {
			return errResult(inv, "edit denied: sensitive or project-denied path in arguments")
		}
		return t.runWriteBatch(ctx, inv, work)
	}

	// Default replace mode; "patch" field is rejected by DisallowUnknownFields above.
	var args editReplaceCall
	if err := decodeStrict(inv.Call.Arguments, &args); err != nil {
		return errResult(inv, "invalid replace-mode edit arguments: %v", err)
	}
	var rawItems []editReplaceItem
	if args.Files != nil {
		if args.Path != "" || args.OldText != nil || args.NewText != nil {
			return errResult(inv, "cannot mix top-level path/oldText/newText with files")
		}
		if len(args.Files) == 0 {
			return errResult(inv, "files must be a non-empty array")
		}
		rawItems = args.Files
	} else {
		rawItems = []editReplaceItem{{
			Path: args.Path, OldText: args.OldText, NewText: args.NewText,
			ReplaceAll: args.ReplaceAll, ExpectedVersion: args.ExpectedVersion,
		}}
	}
	work := make([]fileWorkItem, 0, len(rawItems))
	seen := map[string]bool{}
	paths := make([]string, 0, len(rawItems))
	for i, it := range rawItems {
		if it.Path == "" {
			return errResult(inv, "edit item %d has empty path", i)
		}
		if it.OldText == nil || *it.OldText == "" {
			return errResult(inv, "edit item %d (%s) requires non-empty oldText", i, it.Path)
		}
		if it.NewText == nil {
			return errResult(inv, "edit item %d (%s) requires newText", i, it.Path)
		}
		canon := policyPath(it.Path, cwd)
		if seen[canon] {
			return errResult(inv, "duplicate target path in edit files: %s", it.Path)
		}
		seen[canon] = true
		paths = append(paths, it.Path)
		oldText, newText, replaceAll := *it.OldText, *it.NewText, it.ReplaceAll
		work = append(work, fileWorkItem{
			path:            it.Path,
			expectedVersion: it.ExpectedVersion,
			compute: func(baseline []byte) ([]byte, string) {
				s := string(baseline)
				count := strings.Count(s, oldText)
				if replaceAll {
					if count == 0 {
						return nil, fmt.Sprintf("oldText not found: 0 occurrences of target text; no write performed")
					}
					return []byte(strings.ReplaceAll(s, oldText, newText)), ""
				}
				if count != 1 {
					return nil, fmt.Sprintf("oldText occurrence count = %d (expected exactly 1 without replaceAll); no write performed", count)
				}
				idx := strings.Index(s, oldText)
				next := s[:idx] + newText + s[idx+len(oldText):]
				return []byte(next), ""
			},
		})
	}
	if t.deniedAny(inv, cwd, paths) {
		return errResult(inv, "edit denied: sensitive or project-denied path in arguments")
	}
	return t.runWriteBatch(ctx, inv, work)
}

func (t *builtinTool) runWriteBatch(ctx context.Context, inv tool.Invocation, work []fileWorkItem) message.Result {
	cwd := cwdOf(inv)
	single := len(work) == 1
	var sb strings.Builder
	anyFailed, anyUnknown, anyCanceled := false, false, false

	for _, w := range work {
		if ctx.Err() != nil && !single {
			// Canceled before starting another file: report remaining items truthfully without writing.
			anyCanceled = true
			fmt.Fprintf(&sb, "FAILED %s: canceled before execution\n", w.path)
			continue
		}
		canon := policyPath(w.path, cwd)
		baseline, exists, mode, err := readBaseline(canon)
		if err != nil {
			anyFailed = true
			fmt.Fprintf(&sb, "FAILED %s: %v\n", w.path, err)
			continue
		}
		reason, verrMsg := t.checkWriteVersion(canon, baseline, exists, w.expectedVersion)
		if reason != "" {
			anyFailed = true
			if single {
				return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: verrMsg}
			}
			fmt.Fprintf(&sb, "FAILED %s: %s\n", w.path, verrMsg)
			continue
		}
		newBytes, computeErr := w.compute(baseline)
		if computeErr != "" {
			anyFailed = true
			if single {
				return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: computeErr}
			}
			fmt.Fprintf(&sb, "FAILED %s: %s\n", w.path, computeErr)
			continue
		}
		out := t.commitBytes(ctx, inv, cwd, canon, w.path, baseline, exists, mode, newBytes)
		if out.canceled {
			anyCanceled = true
			if single {
				return message.Result{For: inv.Call.ID, Status: message.ResultCanceled, Text: out.text}
			}
			fmt.Fprintf(&sb, "FAILED %s: canceled (%s)\n", w.path, out.text)
			continue
		}
		if out.unknown {
			anyUnknown = true
			if single {
				return message.Result{For: inv.Call.ID, Status: message.ResultUnknown, Text: out.text}
			}
			fmt.Fprintf(&sb, "UNKNOWN %s: %s\n", w.path, out.text)
			continue
		}
		if !out.ok {
			anyFailed = true
			if single {
				return message.Result{For: inv.Call.ID, Status: message.ResultError, Text: out.text}
			}
			fmt.Fprintf(&sb, "FAILED %s: %s\n", w.path, out.text)
			continue
		}
		if single {
			res := message.Result{For: inv.Call.ID, Status: message.ResultOK}
			// Bound enormous diffs in model-visible text while keeping header + summary.
			res.Text = boundCommitText(out.text, out.diff)
			return res
		}
		fmt.Fprintf(&sb, "OK %s:\n%s\n", w.path, boundCommitText(out.text, out.diff))
	}

	status := message.ResultOK
	if anyUnknown {
		status = message.ResultUnknown
	} else if anyFailed {
		status = message.ResultError
	} else if anyCanceled {
		status = message.ResultCanceled
	}
	return message.Result{For: inv.Call.ID, Status: status, Text: sb.String()}
}

func boundCommitText(full, diff string) string {
	const maxDiffInText = 16000
	bounded := boundedDiff(diff, maxDiffInText)
	idx := strings.Index(full, "--- a/")
	if idx < 0 {
		return full
	}
	return full[:idx] + bounded
}
