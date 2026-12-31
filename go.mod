module github.com/amu/gax

go 1.26.0

// Kite pseudo-version pins origin/main commit 4b631661e9a84c11eb90de2b2199b6f00e35e757
// (merged PR #45; descendant of v1.5.2). No local replace required.
require (
	github.com/amuluze/kite v1.5.3-0.20261230152923-4b631661e9a8
	github.com/creack/pty v1.1.24
	gopkg.in/yaml.v3 v3.0.1
)

require github.com/ebitengine/purego v0.11.1

require golang.org/x/image v0.41.0
