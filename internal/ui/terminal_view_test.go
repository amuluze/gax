package ui

import (
	"testing"

	"github.com/amu/gax/internal/termhost"
)

// TestTerminalRailCoalescesSnapshotsAndRejectsStale guards the flicker fix:
// bursts of terminal snapshots queue at most one UI apply, and an older
// snapshot must never overwrite a newer grid/resize state.
func TestTerminalRailCoalescesSnapshotsAndRejectsStale(t *testing.T) {
	var queued []func()
	rail := NewTerminalRail(func(fn func()) bool {
		queued = append(queued, fn)
		return true
	}, nil, "", LightPalette())
	defer rail.CloseOnUI()

	if !rail.postSnapshotOnUI(termhost.Snapshot{Revision: 1, Cols: 80, Rows: 24}) {
		t.Fatal("first snapshot post rejected")
	}
	if !rail.postSnapshotOnUI(termhost.Snapshot{Revision: 2, Cols: 81, Rows: 24}) {
		t.Fatal("second snapshot post rejected")
	}
	if len(queued) != 1 {
		t.Fatalf("queued UI closures = %d, want 1 (coalesced latest)", len(queued))
	}
	queued[0]()
	if rail.snap.Revision != 2 || rail.snap.Cols != 81 {
		t.Fatalf("applied snapshot = rev %d cols %d, want latest rev 2 cols 81", rail.snap.Revision, rail.snap.Cols)
	}

	// A late closure captured before Resize must not regress the applied grid.
	rail.applyTermSnapshotOnUI(termhost.Snapshot{Revision: 1, Cols: 80, Rows: 24})
	if rail.snap.Revision != 2 || rail.snap.Cols != 81 {
		t.Fatalf("stale snapshot overwrote newer grid: rev %d cols %d", rail.snap.Revision, rail.snap.Cols)
	}
}
