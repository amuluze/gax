package coding

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/amu/gax/sdk/session"
)

// canonicalWorkspace verifies path identity, not only spelling. A missing
// logical directory can still be used by offline sessions, but replacement of
// an existing directory changes its identity and revokes a previously valid ID.
func canonicalWorkspace(cwd string) string {
	if cwd == "" {
		return ""
	}
	path := filepath.Clean(cwd)
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	identity := ""
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		if info, err := os.Stat(path); err == nil {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				identity = fmt.Sprintf("%d:%d", st.Dev, st.Ino)
			}
		}
	}
	sum := sha256.Sum256([]byte("gax-workspace\x00" + path + "\x00" + identity))
	return hex.EncodeToString(sum[:])
}

func (c *coordinator) verifyWorkspace() bool {
	id := canonicalWorkspace(c.meta.CWD)
	return id != "" && id == c.workspaceID
}

func approvalStrict(m session.ApprovalMode) int {
	switch m {
	case session.ApprovalYolo:
		return 0
	case "", session.ApprovalWrite:
		return 1
	case session.ApprovalAlwaysAsk:
		return 2
	default:
		return 1
	}
}

func stricterApproval(a, b session.ApprovalMode) session.ApprovalMode {
	if approvalStrict(a) >= approvalStrict(b) {
		if a == "" {
			return session.ApprovalWrite
		}
		return a
	}
	return b
}
