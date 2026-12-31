package sdk

import (
	"fmt"

	"github.com/amu/gax/internal/tools"
	"github.com/amu/gax/sdk/session"
	"github.com/amu/gax/sdk/tool"
)

// validateToolRegistrations rejects name conflicts at assembly time (go-kernel
// §1.1 装配顺序): duplicates among custom registrations and collisions with the
// built-in tool names a session merges in ordinary mode.
func validateToolRegistrations(regs []tool.Registration) error {
	seen := make(map[string]string, len(regs))
	for _, r := range regs {
		if prev, ok := seen[r.Name]; ok {
			return fmt.Errorf("%w: tools: duplicate tool %q between Source %q and Source %q", session.ErrConflict, r.Name, prev, r.Source)
		}
		seen[r.Name] = r.Source
	}
	for _, name := range tools.ReservedToolNames() {
		if src, ok := seen[name]; ok {
			return fmt.Errorf("%w: tools: tool %q from Source %q conflicts with builtin tool", session.ErrConflict, name, src)
		}
	}
	return nil
}
