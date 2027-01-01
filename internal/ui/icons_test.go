package ui

import "testing"

func TestAllDesignLucideIconsBuildNonEmptyPaths(t *testing.T) {
	want := []string{
		"archive", "archive-restore", "arrow-up", "chevron-down", "chevron-right", "chevron-up",
		"circle-plus", "circle-x", "file-pen", "file-search", "file-text", "folder", "folder-open", "git-branch",
		"info", "keyboard", "message-square-plus", "messages-square", "panel-left", "pencil",
		"plug", "plug-zap", "plus", "refresh-cw", "settings", "sliders-horizontal", "sparkles",
		"square", "square-plus", "square-terminal", "sun-moon", "text-cursor-input",
		"text-search", "trash", "triangle-exclamation-point", "x",
	}
	if len(lucideIconSources) != len(want) {
		t.Fatalf("icon vocabulary size = %d, want %d", len(lucideIconSources), len(want))
	}
	for _, name := range want {
		p, err := iconBasePath(name)
		if err != nil || p.Empty() {
			t.Fatalf("icon %s: err=%v empty=%v", name, err, p.Empty())
		}
		b := p.Bounds()
		if b.X < -1 || b.Y < -1 || b.X+b.W > 25 || b.Y+b.H > 25 || b.W <= 0 || b.H <= 0 {
			t.Fatalf("icon %s bounds out of 24x24 box: %+v", name, b)
		}
		sp := transformPath(p, 16.0/24.0)
		sb := sp.Bounds()
		if sb.W <= 0 || sb.H <= 0 {
			t.Fatalf("icon %s scaled empty", name)
		}
	}
	// Circle icon must span roughly the full diameter, proving arc center math is right.
	c, err := iconBasePath("info")
	if err != nil {
		t.Fatal(err)
	}
	cb := c.Bounds()
	if cb.X < 1.5 || cb.X+cb.W > 22.5 {
		t.Fatalf("circle icon arc bounds wrong: %+v", cb)
	}
}
