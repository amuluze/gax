package ui

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/amu/gax/sdk/message"
	kui "github.com/amuluze/kite/ui"
)

// toolCallArgsForID returns raw arguments JSON of a tool call from session history.
func toolCallArgsForID(ctrl *SessionController, callID string) string {
	for _, h := range ctrl.HistSig.Get() {
		if h.Message == nil {
			continue
		}
		for _, part := range h.Message.Parts {
			if c, ok := part.(message.Call); ok && string(c.ID) == callID {
				return c.Arguments
			}
		}
	}
	return ""
}

// summarizeToolArgs extracts the human primary argument (path/command/pattern).
func summarizeToolArgs(rawJSON string) string {
	rawJSON = strings.TrimSpace(rawJSON)
	if rawJSON == "" || rawJSON == "{}" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &m); err != nil {
		return rawJSON
	}
	for _, k := range []string{"command", "path", "file_path", "pattern", "query"} {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return rawJSON
}

func toolCallArgSummary(ctrl *SessionController, callID string) string {
	return summarizeToolArgs(toolCallArgsForID(ctrl, callID))
}

func toolCallArgPath(ctrl *SessionController, callID string) string {
	raw := toolCallArgsForID(ctrl, callID)
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err == nil {
		if v, ok := m["path"].(string); ok {
			return v
		}
	}
	return ""
}

// branchTracker caches git branch names per workspace path; UI updates flow through sig.
type branchTracker struct {
	mu       sync.Mutex
	vals     map[string]string
	inflight map[string]bool
	sig      *kui.Signal[int]
}

func newBranchTracker() *branchTracker {
	return &branchTracker{
		vals:     map[string]string{},
		inflight: map[string]bool{},
		sig:      kui.NewSignal(0),
	}
}

// branchForCWD returns the cached current branch for cwd and starts an async
// lookup on cache miss. Must be called on the UI thread (may subscribe sig when
// called inside a reactive closure).
func (a *DesktopApp) branchForCWD(cwd string) string {
	if cwd == "" || a.branchTracker == nil {
		return ""
	}
	t := a.branchTracker
	_ = t.sig.Get()
	t.mu.Lock()
	if v, ok := t.vals[cwd]; ok {
		t.mu.Unlock()
		return v
	}
	if !t.inflight[cwd] {
		t.inflight[cwd] = true
		go t.fetchBranch(a, cwd)
	}
	t.mu.Unlock()
	return ""
}

func (t *branchTracker) fetchBranch(a *DesktopApp, path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	out, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "--abbrev-ref", "HEAD").Output()
	cancel()
	branch := strings.TrimSpace(string(out))
	if err != nil || branch == "HEAD" {
		branch = ""
	}
	t.mu.Lock()
	t.vals[path] = branch
	delete(t.inflight, path)
	t.mu.Unlock()
	a.postUI(func() {
		if a.branchTracker != nil {
			a.branchTracker.sig.Set(a.branchTracker.sig.Peek() + 1)
		}
	})
}

// submitNewChatDraft opens a session in the current/first workspace and submits
// text as its first Prompt (consumed once session attaches). Draft is preserved
// if no workspace is selected (asks user to add one first).
func (a *DesktopApp) submitNewChatDraft(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	ws := a.WorkspacesSig.Peek()
	if len(ws) == 0 {
		// Keep draft in composer and prompt for workspace selection (§5.3 无工作区).
		a.AddWDPathSig.Set("")
		a.AddWDSig.Set(true)
		return
	}
	a.pendingPrompt = text
	a.pendingStarter = ""
	a.NewSession(ws[0].Path)
}

// homeShorten replaces $HOME prefix with ~ for display paths.
func homeShorten(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && (p == home || strings.HasPrefix(p, home+string(os.PathSeparator))) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
