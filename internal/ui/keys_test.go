package ui

import (
	"testing"

	"github.com/amu/gax/internal/term"
	"github.com/amuluze/kite/ui/terminal"
)

// TestToTermKeyEventEncodesThroughTerm pins the gax side of the key path:
// kite/ui/terminal's normalized event must encode to the same bytes the PTY
// expects as the former direct Kite mapping did.
func TestToTermKeyEventEncodesThroughTerm(t *testing.T) {
	cases := []struct {
		name string
		in   terminal.KeyEvent
		want []byte
	}{
		{"enter", terminal.KeyEvent{Key: terminal.KeyEnter}, []byte("\r")},
		{"backspace", terminal.KeyEvent{Key: terminal.KeyBackspace}, []byte("\x7f")},
		{"tab", terminal.KeyEvent{Key: terminal.KeyTab}, []byte("\t")},
		{"esc", terminal.KeyEvent{Key: terminal.KeyEscape}, []byte("\x1b")},
		{"ctrl-c chord", terminal.KeyEvent{Text: "c", Mods: terminal.Ctrl}, []byte("\x03")},
		{"ctrl-d chord", terminal.KeyEvent{Text: "d", Mods: terminal.Ctrl}, []byte("\x04")},
		{"printable a", terminal.KeyEvent{Text: "a", Typed: "a"}, []byte("a")},
		{"cjk typed", terminal.KeyEvent{Text: "中", Typed: "中"}, []byte("中")},
		{"shift-tab", terminal.KeyEvent{Key: terminal.KeyTab, Mods: terminal.Shift}, []byte("\x1b[Z")},
		{"f12", terminal.KeyEvent{Key: terminal.KeyF12}, []byte("\x1b[24~")},
	}
	for _, tc := range cases {
		got := term.EncodeKeyEvent(toTermKeyEvent(tc.in), 0, false, '\x7f')
		if string(got) != string(tc.want) {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	// Modifier mapping.
	m := toTermKeyEvent(terminal.KeyEvent{Key: terminal.KeyLeft, Mods: terminal.Alt | terminal.Shift})
	if m.Key != term.KeyLeft || m.Modifiers&(term.ModifierAlt|term.ModifierShift) != (term.ModifierAlt|term.ModifierShift) {
		t.Fatalf("alt+shift left mapping wrong: %+v", m)
	}
	// App cursor keys mode maps arrows to SS3.
	up := toTermKeyEvent(terminal.KeyEvent{Key: terminal.KeyUp})
	if b := term.EncodeKeyEvent(up, 0, true, '\x7f'); string(b) != "\x1bOA" {
		t.Fatalf("app cursor up = %q, want \\x1bOA", b)
	}
	// Every named key on the view side lands on a named key on the term side.
	for k := terminal.KeyUnknown + 1; k <= terminal.KeyMetaRight; k++ {
		if got := toTermKeyEvent(terminal.KeyEvent{Key: k}).Key; got == term.KeyUnknown {
			t.Fatalf("view key %d has no internal/term identity", k)
		}
	}
}
