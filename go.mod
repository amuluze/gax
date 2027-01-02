module github.com/amu/gax

go 1.26.0

// Kite pseudo-version pins origin/main commit 4b631661e9a84c11eb90de2b2199b6f00e35e757
// (merged PR #45; descendant of v1.5.2). No local replace required.
require (
	github.com/amuluze/kite v1.5.4-0.20270102020459-a3324148f4e7
	github.com/creack/pty v1.1.24
	gopkg.in/yaml.v3 v3.0.1
)

require github.com/ebitengine/purego v0.11.1

require (
	golang.org/x/image v0.41.0
	modernc.org/sqlite v1.64.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)
