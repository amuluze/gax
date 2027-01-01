package ui

import (
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/amu/gax/sdk/message"
	"github.com/amu/gax/sdk/session"
)

func TestImportBoundariesAndDependencyGraph(t *testing.T) {
	// 1) internal/ui Kite imports only kite/ui (and its markdown / terminal optional packages); no kite/app, no internal kernel packages.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if strings.Contains(p, "kite") && p != "github.com/amuluze/kite/ui" && p != "github.com/amuluze/kite/ui/markdown" && p != "github.com/amuluze/kite/ui/terminal" {
				t.Fatalf("%s imports disallowed Kite package %q", f, p)
			}
			for _, forbid := range []string{"internal/coding", "internal/store", "internal/jobs", "internal/shell", "github.com/vivaui"} {
				if strings.Contains(p, forbid) {
					t.Fatalf("%s imports disallowed internal package %q", f, p)
				}
			}
		}
	}

	// 2) internal/term non-stdlib dependencies = only itself (zero Kite/viva/GUI).
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "github.com/amu/gax/internal/term").CombinedOutput()
	if err != nil {
		t.Fatalf("go list internal/term: %v %s", err, out)
	}
	deps := strings.Fields(string(out))
	if len(deps) != 1 || deps[0] != "github.com/amu/gax/internal/term" {
		t.Fatalf("internal/term non-stdlib deps must be only itself, got %v", deps)
	}

	// 3) Default cmd/gax dependency graph has no Kite, internal/ui, PTY host or terminal UI packages.
	out2, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "github.com/amu/gax/cmd/gax").CombinedOutput()
	if err != nil {
		t.Fatalf("go list cmd/gax: %v %s", err, out2)
	}
	for _, p := range strings.Fields(string(out2)) {
		for _, bad := range []string{"github.com/amuluze/kite", "github.com/amu/gax/internal/ui", "github.com/creack/pty", "github.com/amu/gax/internal/termhost", "github.com/amu/gax/internal/term"} {
			if p == bad || strings.HasPrefix(p, bad+"/") {
				t.Fatalf("default headless CLI graph contains forbidden dependency %q", p)
			}
		}
	}
}

func TestSelectBranchItemsExcludesForeignBranchNotes(t *testing.T) {
	// Main chain: A -> B (leaf). Tool result R has Advance=false on chain. Verification note V hangs on R.
	// Foreign note F hangs on old branch result R_old.
	entries := []session.HistoryItem{
		{ID: "A", Type: "message", Advance: true, OnPath: true},
		{ID: "B", ParentID: "A", Type: "message", Advance: true, OnPath: true},
		{ID: "R", ParentID: "B", Type: "message", Advance: false, OnPath: false}, // tool result
		{ID: "V", ParentID: "R", Type: "note", Advance: false, Source: "verification"},
		{ID: "RO", ParentID: "A", Type: "message", Advance: true, OnPath: false},      // sibling branch tip (other branch)
		{ID: "F", ParentID: "RO", Type: "note", Advance: false, Source: "job_result"}, // other branch side note on old leaf
	}
	got := selectBranchItems(entries, "B")
	ids := map[message.EntryID]bool{}
	for _, it := range got {
		ids[it.ID] = true
	}
	for _, want := range []message.EntryID{"A", "B", "R", "V"} {
		if !ids[want] {
			t.Fatalf("expected %s included on current branch, got %+v", want, ids)
		}
	}
	if ids["RO"] || ids["F"] {
		t.Fatalf("other-branch entries leaked into current branch view: %+v", ids)
	}
}
