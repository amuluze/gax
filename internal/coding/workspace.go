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

func approvalStrict(m session.ApprovalMode) int {
	switch m {
	case "", session.ApprovalYolo:
		return 0
	case session.ApprovalWrite:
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
			return session.ApprovalYolo
		}
		return a
	}
	return b
}

// checkApprovalOverride rejects an explicit per-open selection that is invalid
// or looser than the effective floor, before anything is created or leased.
func checkApprovalOverride(override, floor session.ApprovalMode) error {
	if override == "" {
		return nil
	}
	if err := validateMode(override); err != nil {
		return err
	}
	if approvalStrict(override) < approvalStrict(floor) {
		return session.ErrConflict
	}
	return nil
}

// initApproval installs the layered default and the per-open override, then
// resolves the effective selection.
func (c *coordinator) initApproval(defaultMode, override session.ApprovalMode) {
	c.approvalDefault = approvalModeName(defaultMode)
	c.approvalOverride = override
	c.approvalMode = c.resolveApprovalMode()
}

// resolveApprovalMode applies the G31 precedence: the per-open override, then
// the stored session selection, then the layered default, each clamped by the
// floor. A stored value that is not a valid mode counts as absent.
func (c *coordinator) resolveApprovalMode() session.ApprovalMode {
	mode := approvalModeName(c.approvalDefault)
	if stored := session.ApprovalMode(c.meta.ApprovalMode); stored != "" && validMode(stored) {
		mode = stored
	}
	if c.approvalOverride != "" {
		mode = c.approvalOverride
	}
	return stricterApproval(mode, c.approvalFloor)
}
